package httpapi

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"gorm.io/gorm"
)

type WindowsTaskSyncStats struct {
	AlreadyRunning bool `json:"already_running"`
	Eligible       int  `json:"eligible"`
	Synced         int  `json:"synced"`
	Deleted        int  `json:"deleted"`
	Failed         int  `json:"failed"`
	Uncertain      int  `json:"uncertain"`
	Superseded     int  `json:"superseded"`
	Unsupported    int  `json:"unsupported"`
}

func windowsTaskPayload(task map[string]any, now time.Time) (map[string]any, error) {
	kind := checkResultText(task["task_type"])
	trigger := kind
	if kind == "checkfailure" {
		trigger = "manual"
	}
	expires := checkResultText(task["expire_date"])
	out := map[string]any{"pk": checkResultInt(task["id"]), "type": "rmm", "name": task["win_task_name"],
		"overwrite_task": true, "enabled": task["enabled"], "trigger": trigger,
		"multiple_instances":        checkResultInt(task["task_instance_policy"]),
		"delete_expired_task_after": expires != "" && task["remove_if_not_scheduled"] == true,
		"start_when_available":      kind != "manual" && (kind == "runonce" || task["run_asap_after_missed"] == true)}
	switch kind {
	case "daily", "weekly", "monthly", "monthlydow", "runonce":
	default:
		return out, nil
	}
	date := func(prefix, value string, fallback time.Time) error {
		if value != "" {
			var err error
			fallback, err = time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return fmt.Errorf("invalid task %s date: %w", prefix, err)
			}
		}
		fallback = fallback.UTC()
		out[prefix+"_year"], out[prefix+"_month"], out[prefix+"_day"] = fallback.Year(), int(fallback.Month()), fallback.Day()
		out[prefix+"_hour"], out[prefix+"_min"] = fallback.Hour(), fallback.Minute()
		return nil
	}
	if err := date("start", checkResultText(task["run_time_date"]), now); err != nil {
		return nil, err
	}
	if expires != "" {
		if err := date("expire", expires, now); err != nil {
			return nil, err
		}
	}
	duration := func(value string) string {
		value = strings.ToUpper(value)
		if strings.Contains(value, "D") {
			return "P" + strings.ReplaceAll(value, "D", "DT")
		}
		return "PT" + value
	}
	if value := checkResultText(task["random_task_delay"]); value != "" {
		out["random_delay"] = duration(value)
	}
	interval, length := checkResultText(task["task_repetition_interval"]), checkResultText(task["task_repetition_duration"])
	if interval != "" && length != "" {
		out["repetition_interval"], out["repetition_duration"], out["stop_at_duration_end"] = duration(interval), duration(length), task["stop_task_at_duration_end"]
	}
	// JSON row numbers must be native integers on the MessagePack wire.
	number := func(key string) any {
		if task[key] == nil {
			return nil
		}
		return checkResultInt(task[key])
	}
	switch kind {
	case "daily":
		out["day_interval"] = number("daily_interval")
	case "weekly":
		out["week_interval"], out["days_of_week"] = number("weekly_interval"), number("run_time_bit_weekdays")
	case "monthly":
		if task["monthly_days_of_month"] == nil {
			return nil, errors.New("monthly task has no days")
		}
		days := int64(checkResultInt(task["monthly_days_of_month"]))
		out["run_on_last_day_of_month"] = days >= 0x80000000
		if days >= 0x80000000 {
			days -= 0x80000000
		}
		out["days_of_month"], out["months_of_year"] = days, number("monthly_months_of_year")
	case "monthlydow":
		out["days_of_week"], out["months_of_year"], out["weeks_of_month"] = number("run_time_bit_weekdays"), number("monthly_months_of_year"), number("monthly_weeks_of_month")
	}
	return out, nil
}

// SyncWindowsTasks claims each change before contacting the agent. A lost reply
// can mean an onboarding task already ran: syncing/syncuncertain are deliberately
// not reclaimed automatically. Inspect the agent before resetting either state.
func (s *Server) SyncWindowsTasks(ctx context.Context, now time.Time, dryRun bool) (WindowsTaskSyncStats, error) {
	if !dryRun && (s.NATS == nil || strings.TrimSpace(s.NATS.URL) == "") {
		return WindowsTaskSyncStats{}, agentbus.ErrUnavailable
	}
	var stats WindowsTaskSyncStats
	err := s.DB.WithContext(ctx).Connection(func(db *gorm.DB) (runErr error) {
		// ponytail: serialize native Windows reconciliation; per-agent locks only
		// if measured fleet throughput requires concurrent reconciliation.
		var acquired bool
		if err := db.Raw("SELECT pg_try_advisory_lock(?)", int64(0x51445457494e)).Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			stats.AlreadyRunning = true
			return nil
		}
		defer func() {
			unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := db.WithContext(unlockCtx).Exec("SELECT pg_advisory_unlock(?)", int64(0x51445457494e)).Error; err != nil {
				// Do not return a session retaining our lock to the connection pool.
				if conn, ok := db.Statement.ConnPool.(*sql.Conn); ok {
					_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				}
				runErr = errors.Join(runErr, fmt.Errorf("unlock Windows task sync: %w", err))
			}
		}()
		worker := *s
		worker.DB = db
		var err error
		stats, err = worker.syncWindowsTasks(ctx, now, dryRun, s.NATS.Request)
		return err
	})
	return stats, err
}

func (s *Server) syncWindowsTasks(ctx context.Context, now time.Time, dryRun bool, request func(context.Context, string, map[string]any, time.Duration) (any, error)) (WindowsTaskSyncStats, error) {
	stats := WindowsTaskSyncStats{}
	var agents []string
	if err := s.DB.WithContext(ctx).Table("agents_agent").Where("plat = 'windows'").Order("id").Pluck("agent_id", &agents).Error; err != nil {
		return stats, err
	}
	for _, subject := range agents {
		agent, err := resolveAgentPolicies(s.DB.WithContext(ctx), subject)
		if err != nil {
			return stats, err
		}
		var policies []int64
		for _, p := range agent.Policies {
			policies = append(policies, p.ID)
		}
		query := s.DB.WithContext(ctx).Table("autotasks_automatedtask").Where("agent_id=?", agent.ID)
		if len(policies) > 0 {
			query = query.Or("policy_id IN ? AND 'windows'=ANY(task_supported_platforms)", policies)
		}
		var tasks []int64
		if err := query.Order("id").Pluck("id", &tasks).Error; err != nil {
			return stats, err
		}
		for _, id := range tasks {
			var payload map[string]any
			var claimedTask map[string]any
			var original string
			err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				a, err := readRow(tx, "agents_agent", agent.ID, true)
				if err != nil {
					return err
				}
				if a["plat"] != "windows" {
					return nil
				}
				seen, err := time.Parse(time.RFC3339Nano, checkResultText(a["last_seen"]))
				if err != nil || agentStatus(&agentListRow{LastSeen: &seen, OfflineTime: int64(checkResultInt(a["offline_time"])), OverdueTime: int64(checkResultInt(a["overdue_time"]))}, now) != "online" {
					return nil
				}
				if supported, _ := versionAtLeast(checkResultText(a["version"]), []int64{1, 6, 0}); !supported {
					return nil
				}
				task, err := effectiveAgentTask(tx, agent.ID, id, subject, true)
				if taskDispatchNotFound(err) {
					return nil
				}
				if err != nil {
					return err
				}
				claimedTask = task
				if task["task_type"] == "onboarding" {
					if supported, _ := versionAtLeast(checkResultText(a["version"]), []int64{2, 6, 0}); !supported {
						return nil
					}
				}
				var results []struct{ SyncStatus string }
				if err := tx.Raw("SELECT sync_status FROM autotasks_taskresult WHERE agent_id=? AND task_id=? FOR UPDATE", agent.ID, id).Scan(&results).Error; err != nil {
					return err
				}
				original = "initial"
				if len(results) > 0 {
					original = results[0].SyncStatus
				}
				var blocked bool
				if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM qdt_windows_task_sync_claim WHERE agent_id=? AND task_id=?)", agent.ID, id).Scan(&blocked).Error; err != nil {
					return err
				}
				if blocked {
					stats.Uncertain++
					return nil
				}
				if original != "initial" && original != "notsynced" && original != "pendingdeletion" {
					return nil
				}
				// One agent cannot acknowledge removing a shared policy task from
				// the whole fleet. Keep it intact until per-agent removal exists.
				if original == "pendingdeletion" && checkResultInt(task["policy_id"]) != 0 {
					stats.Unsupported++
					return nil
				}
				if original == "pendingdeletion" {
					payload = map[string]any{"func": "delschedtask", "schedtaskpayload": map[string]any{"name": task["win_task_name"]}}
				} else {
					body, err := windowsTaskPayload(task, now)
					if err != nil {
						return err
					}
					payload = map[string]any{"func": "schedtask", "schedtaskpayload": body}
				}
				if dryRun {
					return nil
				}
				claim := tx.Exec("INSERT INTO qdt_windows_task_sync_claim(agent_id,task_id,claimed_at) VALUES(?,?,?) ON CONFLICT DO NOTHING", agent.ID, id, now)
				if claim.Error != nil {
					return claim.Error
				}
				if claim.RowsAffected == 0 {
					payload = nil
					return nil
				}
				return tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status) VALUES(?,?,'0.0000','pending','syncing') ON CONFLICT(agent_id,task_id) DO UPDATE SET sync_status='syncing'`, agent.ID, id).Error
			})
			if err != nil {
				return stats, err
			}
			if payload == nil {
				continue
			}
			stats.Eligible++
			if dryRun {
				continue
			}
			reply, sendErr := request(ctx, subject, payload, 10*time.Second)
			text, valid := reply.(string)
			state := original
			ok := valid && (text == "ok" || original == "pendingdeletion" && strings.Contains(text, "The system cannot find the file specified"))
			if ok {
				state = "synced"
			} else if sendErr != nil || !valid {
				state = "syncuncertain"
			}
			finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
				// Lock in callback order and preserve a newer config edit's state.
				if _, err := readRow(tx, "agents_agent", agent.ID, true); err != nil {
					return err
				}
				currentTask, err := readRow(tx, "autotasks_automatedtask", id, true)
				if errors.Is(err, gorm.ErrRecordNotFound) {
					stats.Superseded++
					return nil
				}
				if err != nil {
					return err
				}
				if state == "syncuncertain" {
					// An in-flight config edit is not execution acknowledgement.
					// Override its rearm even if it changed the sync-status itself.
					if err := tx.Exec("UPDATE autotasks_taskresult SET sync_status='syncuncertain' WHERE agent_id=? AND task_id=?", agent.ID, id).Error; err != nil {
						return err
					}
					stats.Uncertain++
					return nil
				}
				if err := tx.Exec("DELETE FROM qdt_windows_task_sync_claim WHERE agent_id=? AND task_id=?", agent.ID, id).Error; err != nil {
					return err
				}
				if !reflect.DeepEqual(currentTask, claimedTask) {
					// Config edits can bypass Django's sync-status hooks. Never let an
					// old response mark that newer task installed or delete it.
					if err := tx.Exec("UPDATE autotasks_taskresult SET sync_status='notsynced' WHERE agent_id=? AND task_id=? AND sync_status='syncing'", agent.ID, id).Error; err != nil {
						return err
					}
					stats.Superseded++
					return nil
				}
				result := tx.Exec("UPDATE autotasks_taskresult SET sync_status=? WHERE agent_id=? AND task_id=? AND sync_status='syncing'", state, agent.ID, id)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected == 0 {
					stats.Superseded++
					return nil
				}
				if ok && original == "pendingdeletion" {
					var alerts []int64
					if err := tx.Raw("SELECT id FROM alerts_alert WHERE assigned_task_id=? ORDER BY id FOR UPDATE", id).Scan(&alerts).Error; err != nil {
						return err
					}
					if _, err := database.DeleteAlerts(tx, alerts); err != nil {
						return err
					}
					if err := tx.Exec("DELETE FROM autotasks_taskresult WHERE task_id=?", id).Error; err != nil {
						return err
					}
					if err := tx.Exec("DELETE FROM autotasks_automatedtask WHERE id=?", id).Error; err != nil {
						return err
					}
					stats.Deleted++
				} else if ok {
					stats.Synced++
				} else if state == "syncuncertain" {
					stats.Uncertain++
				} else {
					stats.Failed++
				}
				return nil
			})
			cancel()
			if err != nil {
				return stats, err
			}
		}
	}
	return stats, nil
}
