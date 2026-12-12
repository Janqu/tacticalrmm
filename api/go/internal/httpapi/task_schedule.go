package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"gorm.io/gorm"
)

type ScheduledTaskStats struct {
	Eligible  int `json:"eligible"`
	Published int `json:"published"`
	Uncertain int `json:"uncertain"`
	Failed    int `json:"failed"`
	Blocked   int `json:"blocked"`
}

// scheduledTaskDue follows tacticalrmm.scheduler's legacy task helpers, which
// deliberately ignore daily/weekly intervals and use numbered month-week blocks.
func scheduledTaskDue(task, result map[string]any, timezone string, now time.Time) (bool, error) {
	if result["locked_at"] != nil {
		locked, err := time.Parse(time.RFC3339Nano, checkResultText(result["locked_at"]))
		if err != nil {
			return false, err
		}
		if locked.After(now.Add(-55 * time.Second)) {
			return false, nil
		}
	}
	kind := checkResultText(task["task_type"])
	if kind == "onboarding" {
		return result["last_run"] == nil && result["run_status"] != "running" && result["run_status"] != "completed", nil
	}
	switch kind {
	case "daily", "weekly", "monthly", "monthlydow", "runonce":
	default:
		return false, nil
	}
	if kind == "runonce" && result["last_run"] != nil {
		return false, nil
	}
	if timezone == "" || timezone == "Local" {
		return false, errors.New("invalid task timezone")
	}
	zone, err := time.LoadLocation(timezone)
	if err != nil {
		return false, fmt.Errorf("task timezone: %w", err)
	}
	run, err := time.Parse(time.RFC3339Nano, checkResultText(task["run_time_date"]))
	if err != nil {
		return false, fmt.Errorf("task run date: %w", err)
	}
	// Django stores run_time_date in UTC but treats its fields as agent wall time.
	run = run.UTC()
	local := now.In(zone)
	if kind == "daily" && checkResultText(task["task_repetition_interval"]) != "" && checkResultText(task["task_repetition_duration"]) != "" {
		return dailyTaskRepetitionDue(task, run, local)
	}
	if local.Hour() != run.Hour() || local.Minute() != run.Minute() {
		return false, nil
	}
	mask := func(key string, bit uint64) (bool, error) {
		if task[key] == nil {
			return false, fmt.Errorf("task missing %s", key)
		}
		return uint64(checkResultInt(task[key]))&bit != 0, nil
	}
	switch kind {
	case "runonce":
		return local.Year() == run.Year() && local.Month() == run.Month() && local.Day() == run.Day(), nil
	case "daily":
		return true, nil
	case "weekly":
		return mask("run_time_bit_weekdays", 1<<uint(local.Weekday()))
	case "monthly", "monthlydow":
		month, err := mask("monthly_months_of_year", 1<<uint(local.Month()-1))
		if err != nil || !month {
			return false, err
		}
		last := time.Date(local.Year(), local.Month()+1, 0, 12, 0, 0, 0, time.UTC).Day()
		if kind == "monthly" {
			bits := uint64(1) << uint(local.Day()-1)
			if local.Day() == last {
				bits |= 0x80000000
			}
			return mask("monthly_days_of_month", bits)
		}
		day, err := mask("run_time_bit_weekdays", 1<<uint(local.Weekday()))
		if err != nil || !day {
			return false, err
		}
		week, lastWeek := (local.Day()-1)/7, (last-1)/7
		if week == lastWeek {
			week = 4
		}
		return mask("monthly_weeks_of_month", 1<<uint(week))
	}
	return false, nil
}

func (s *Server) RunScheduledTasks(ctx context.Context, now time.Time, dryRun bool) (ScheduledTaskStats, error) {
	if !dryRun && (s.NATS == nil || strings.TrimSpace(s.NATS.URL) == "") {
		return ScheduledTaskStats{}, agentbus.ErrUnavailable
	}
	return s.runScheduledTasks(ctx, now, dryRun, s.NATS.Publish)
}

func (s *Server) runScheduledTasks(ctx context.Context, now time.Time, dryRun bool, publish func(context.Context, string, map[string]any, time.Duration) error) (ScheduledTaskStats, error) {
	stats := ScheduledTaskStats{}
	now = now.UTC().Truncate(time.Microsecond)
	var candidates []struct{ ID, AgentID, TaskID int64 }
	if err := s.DB.WithContext(ctx).Raw(`SELECT r.id,r.agent_id,r.task_id FROM autotasks_taskresult r JOIN autotasks_automatedtask t ON t.id=r.task_id JOIN agents_agent a ON a.id=r.agent_id WHERE t.enabled AND a.plat IN ('linux','darwin') ORDER BY r.id`).Scan(&candidates).Error; err != nil {
		return stats, err
	}
	// ponytail: dispatch serially (up to 5s per publication); use bounded
	// concurrency if measured fleet latency exceeds the scheduler minute.
	defaultZone, zoneLoaded := "", false
	for _, candidate := range candidates {
		var subject, occurrence string
		eligible := false
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// Lock and read only what scheduling uses, not the inventory columns.
			var agents []struct{ Plat, AgentID, TimeZone string }
			if err := tx.Raw("SELECT plat,agent_id,COALESCE(time_zone,'') AS time_zone FROM agents_agent WHERE id=? FOR UPDATE", candidate.AgentID).Scan(&agents).Error; err != nil {
				return err
			}
			if len(agents) == 0 {
				return nil
			}
			agent := agents[0]
			if agent.Plat != "linux" && agent.Plat != "darwin" {
				return nil
			}
			subject = agent.AgentID
			task, err := effectiveAgentTask(tx, candidate.AgentID, candidate.TaskID, subject, true)
			if taskDispatchNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if task["enabled"] != true {
				return nil
			}
			result, err := readRow(tx, "autotasks_taskresult", candidate.ID, true)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if int64(checkResultInt(result["agent_id"])) != candidate.AgentID || int64(checkResultInt(result["task_id"])) != candidate.TaskID {
				return nil
			}
			zone := agent.TimeZone
			if zone == "" {
				if !zoneLoaded {
					core, err := readCore(tx, false)
					if err != nil {
						return err
					}
					defaultZone, zoneLoaded = checkResultText(core["default_time_zone"]), true
				}
				zone = defaultZone
			}
			due, err := scheduledTaskDue(task, result, zone, now)
			if err != nil || !due {
				return err
			}
			occurrence = now.Truncate(time.Minute).Format(time.RFC3339)
			if task["task_type"] == "runonce" || task["task_type"] == "onboarding" {
				occurrence = "one-shot"
			}
			var blocked bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM qdt_scheduled_task_claim WHERE agent_id=? AND task_id=? AND occurrence=?)", candidate.AgentID, candidate.TaskID, occurrence).Scan(&blocked).Error; err != nil {
				return err
			}
			if blocked {
				stats.Blocked++
				return nil
			}
			if dryRun {
				eligible = true
				return nil
			}
			claim := tx.Exec("INSERT INTO qdt_scheduled_task_claim(agent_id,task_id,occurrence,claimed_at,state) VALUES(?,?,?,?,'claimed') ON CONFLICT DO NOTHING", candidate.AgentID, candidate.TaskID, occurrence, now)
			if claim.Error != nil {
				return claim.Error
			}
			if claim.RowsAffected == 0 {
				stats.Blocked++
				return nil
			}
			if err := tx.Exec("UPDATE autotasks_taskresult SET run_status='running',locked_at=? WHERE id=?", now, candidate.ID).Error; err != nil {
				return err
			}
			eligible = true
			return nil
		})
		if err != nil {
			return stats, err
		}
		if !eligible {
			continue
		}
		stats.Eligible++
		if dryRun {
			continue
		}
		// The durable claim is committed before the agent can fetch/run/callback.
		sendErr := publish(ctx, subject, map[string]any{"func": "runtask", "taskpk": candidate.TaskID}, 5*time.Second)
		state := "published"
		if sendErr != nil {
			state = "uncertain"
			var publishErr *agentbus.PublishError
			if errors.As(sendErr, &publishErr) && !publishErr.Ambiguous {
				state = "failed"
			}
		}
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = s.DB.WithContext(finishCtx).Exec("UPDATE qdt_scheduled_task_claim SET state=?,finished_at=? WHERE agent_id=? AND task_id=? AND occurrence=? AND state='claimed'", state, time.Now().UTC(), candidate.AgentID, candidate.TaskID, occurrence).Error
		cancel()
		if err != nil {
			return stats, err
		}
		switch state {
		case "published":
			stats.Published++
		case "uncertain":
			stats.Uncertain++
		case "failed":
			stats.Failed++
		}
	}
	return stats, nil
}

// Daily repetitions use agent wall-clock minutes, as the base schedule does.
// UTC occurrence claims still distinguish both folds of a DST clock change.
func dailyTaskRepetitionDue(task map[string]any, run, local time.Time) (bool, error) {
	parse := func(value string) (int, error) {
		if len(value) < 2 {
			return 0, errors.New("invalid daily task repetition")
		}
		multiplier := 0
		switch value[len(value)-1] {
		case 'M':
			multiplier = 1
		case 'H':
			multiplier = 60
		case 'D':
			multiplier = 1440
		}
		n, err := strconv.Atoi(value[:len(value)-1])
		if err != nil || multiplier == 0 || n <= 0 || n > 1440/multiplier {
			return 0, errors.New("daily task repetition must be between one minute and one day")
		}
		return n * multiplier, nil
	}
	interval, err := parse(checkResultText(task["task_repetition_interval"]))
	if err != nil {
		return false, err
	}
	duration, err := parse(checkResultText(task["task_repetition_duration"]))
	if err != nil {
		return false, err
	}
	elapsed := (local.Hour()*60 + local.Minute() - run.Hour()*60 - run.Minute() + 1440) % 1440
	return elapsed < duration && elapsed%interval == 0, nil
}
