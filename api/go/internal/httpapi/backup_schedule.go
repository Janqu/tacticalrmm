package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BackupScheduleStats struct {
	Eligible  int  `json:"eligible"`
	Published int  `json:"published"`
	Uncertain int  `json:"uncertain"`
	Failed    int  `json:"failed"`
	Skipped   int  `json:"skipped"`
	DryRun    bool `json:"dry_run"`
}

func backupScheduleDue(schedule string, now time.Time, last *time.Time) (bool, error) {
	kind, tod, err := parseBackupSchedule(schedule)
	if err != nil || kind == "" {
		return false, err
	}
	now = now.UTC().Truncate(time.Minute)
	if kind == "hourly" {
		start := now.Truncate(time.Hour)
		return last == nil || last.UTC().Before(start), nil
	}
	target := time.Date(now.Year(), now.Month(), now.Day(), tod.Hour(), tod.Minute(), 0, 0, time.UTC)
	return !now.Before(target) && now.Before(target.Add(time.Hour)) && (last == nil || last.UTC().Before(target)), nil
}

func parseBackupSchedule(schedule string) (string, time.Time, error) {
	schedule = strings.ToLower(strings.TrimSpace(schedule))
	if schedule == "" {
		return "", time.Time{}, nil
	}
	if schedule == "hourly" {
		return "hourly", time.Time{}, nil
	}
	if strings.HasPrefix(schedule, "daily ") {
		schedule = strings.TrimSpace(strings.TrimPrefix(schedule, "daily "))
	}
	tod, err := time.Parse("15:04", schedule)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("invalid backup schedule %q", schedule)
	}
	return "daily", tod, nil
}

func backupScheduleErrors(schedule string) []string {
	if _, _, err := parseBackupSchedule(schedule); err != nil {
		return []string{"Zeitplan muss leer, hourly oder daily HH:MM sein."}
	}
	return nil
}

func (s *Server) RunScheduledBackups(ctx context.Context, now time.Time, dryRun bool) (BackupScheduleStats, error) {
	if !dryRun && (s.NATS == nil || strings.TrimSpace(s.NATS.URL) == "") {
		return BackupScheduleStats{}, agentbus.ErrUnavailable
	}
	if !dryRun && strings.TrimSpace(s.AgentAPIURL) == "" {
		return BackupScheduleStats{}, errors.New("AGENT_API_URL is required for scheduled backups")
	}
	if dryRun {
		return s.runScheduledBackups(ctx, now, true, func(context.Context, string, map[string]any, time.Duration) error { return nil })
	}
	return s.runScheduledBackups(ctx, now, dryRun, s.NATS.Publish)
}

func (s *Server) runScheduledBackups(ctx context.Context, now time.Time, dryRun bool, publish func(context.Context, string, map[string]any, time.Duration) error) (BackupScheduleStats, error) {
	stats := BackupScheduleStats{DryRun: dryRun}
	now = now.UTC().Truncate(time.Microsecond)
	var candidates []struct {
		ID int64
	}
	if err := s.DB.WithContext(ctx).Table("qdt_backup_profile").Select("id").Where("enabled = true AND btrim(schedule) <> ''").Order("id").Find(&candidates).Error; err != nil {
		return stats, err
	}
	// ponytail: serial publication keeps duplicate prevention simple; add
	// bounded concurrency only if large fleets miss the scheduler minute.
	for _, candidate := range candidates {
		var profile backupProfile
		var agentSubject string
		var runID int64
		eligible := false
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			err := tx.Table("qdt_backup_profile p").
				Select("p.*, a.agent_id AS agent, a.hostname AS agent_hostname").
				Joins("JOIN agents_agent a ON a.id = p.agent_id").
				Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("p.id = ? AND p.enabled = true", candidate.ID).
				Take(&profile).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			agentSubject = profile.Agent
			var latest struct {
				CreatedAt *time.Time
			}
			if err := tx.Table("qdt_backup_run").Select("created_at").Where("profile_id = ? AND trigger = 'scheduled'", profile.ID).Order("created_at DESC").Limit(1).Find(&latest).Error; err != nil {
				return err
			}
			due, err := backupScheduleDue(profile.Schedule, now, latest.CreatedAt)
			if err != nil {
				return err
			}
			if !due {
				stats.Skipped++
				return nil
			}
			if !dryRun {
				if _, err := backupExpireStaleRuns(tx, profile.ID, now); err != nil {
					return err
				}
			}
			if active, err := backupProfileHasActiveRun(tx, profile.ID); err != nil {
				return err
			} else if active {
				stats.Skipped++
				return nil
			}
			eligible = true
			if dryRun {
				return nil
			}
			return tx.Raw("INSERT INTO qdt_backup_run(profile_id, agent_id, trigger, created_at) VALUES (?, ?, 'scheduled', ?) RETURNING id", profile.ID, profile.AgentID, now).Scan(&runID).Error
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
		sendErr := publish(ctx, agentSubject, backupJobPayload(s.AgentAPIURL, profile, runID), 10*time.Second)
		state, message := "queued", ""
		if sendErr != nil {
			state, message = "failed", "NATS ist nicht erreichbar."
			var publishErr *agentbus.PublishError
			if errors.As(sendErr, &publishErr) && publishErr.Ambiguous {
				state, message = "queued", "Backup-Start wurde gesendet, aber die Broker-Bestätigung ist unklar."
			}
		}
		if message != "" {
			finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = s.DB.WithContext(finishCtx).Table("qdt_backup_run").Where("id = ?", runID).Updates(map[string]any{"status": state, "error": message, "exit_code": 1}).Error
			cancel()
			if err != nil {
				return stats, err
			}
		}
		switch {
		case sendErr == nil:
			stats.Published++
		case state == "queued":
			stats.Uncertain++
		default:
			stats.Failed++
		}
	}
	return stats, nil
}
