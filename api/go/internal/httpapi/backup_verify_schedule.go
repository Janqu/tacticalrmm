package httpapi

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BackupVerifyStats struct {
	Eligible, Published, Uncertain, Skipped int
	DryRun                                  bool
}

func (s *Server) ScheduleBackupVerifications(ctx context.Context, now time.Time, interval time.Duration, limit int, dryRun bool) (BackupVerifyStats, error) {
	if !dryRun && s.NATS == nil {
		return BackupVerifyStats{}, errors.New("agent messaging required")
	}
	request := func(ctx context.Context, agent string) bool {
		reply, err := s.NATS.Request(ctx, agent, map[string]any{"func": "backup_capabilities"}, 5*time.Second)
		caps, ok := reply.(map[string]any)
		return err == nil && ok && caps["backup_verify"] == true && caps["restore_v2"] == true
	}
	publish := func(ctx context.Context, agent string, payload map[string]any) error {
		return s.NATS.Publish(ctx, agent, payload, 10*time.Second)
	}
	return s.scheduleBackupVerifications(ctx, now, interval, limit, dryRun, request, publish)
}

func (s *Server) scheduleBackupVerifications(ctx context.Context, now time.Time, interval time.Duration, limit int, dryRun bool, capable func(context.Context, string) bool, publish func(context.Context, string, map[string]any) error) (BackupVerifyStats, error) {
	stats := BackupVerifyStats{DryRun: dryRun}
	if interval < 24*time.Hour || interval > 90*24*time.Hour || limit < 1 || limit > 100 {
		return stats, errors.New("verification interval must be 24h..2160h; batch 1..100")
	}
	api, err := url.Parse(s.AgentAPIURL)
	if !dryRun && (err != nil || api.Scheme != "https" || api.Host == "" || api.User != nil || api.RawQuery != "" || api.Fragment != "") {
		return stats, errors.New("HTTPS AGENT_API_URL required")
	}
	var ids []int64
	if err := s.DB.WithContext(ctx).Table("qdt_backup_profile").Where("enabled AND archived_at IS NULL AND agent_id IS NOT NULL").Order("id").Pluck("id", &ids).Error; err != nil {
		return stats, err
	}
	// ponytail: one claim at a time; increase batch only when the weekly sweep lags.
	for _, id := range ids {
		if stats.Eligible >= limit {
			break
		}
		var payload map[string]any
		var subject string
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var p struct {
				AgentID int64
				RepoID  uuid.UUID
			}
			result := tx.Table("qdt_backup_profile").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND enabled AND archived_at IS NULL", id).Take(&p)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				return nil
			}
			if result.Error != nil {
				return result.Error
			}
			// Serialize automatic claims per agent as well as per profile.
			if err := tx.Exec("SELECT pg_advisory_xact_lock(73129, (? % 2147483647)::integer)", p.AgentID).Error; err != nil {
				return err
			}
			result = tx.Raw(`SELECT a.agent_id FROM agents_agent a JOIN qdt_backup_profile p ON p.agent_id=a.id AND p.site_id=a.site_id WHERE p.id=? AND NOT a.maintenance_mode`, id).Scan(&subject)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				stats.Skipped++
				return nil
			}
			var active bool
			if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM qdt_backup_run WHERE agent_id=? AND status IN ('queued','running')) OR EXISTS(SELECT 1 FROM qdt_backup_restore WHERE agent_id=? AND status IN ('queued','running'))`, p.AgentID, p.AgentID).Scan(&active).Error; err != nil {
				return err
			}
			if active {
				stats.Skipped++
				return nil
			}
			var run struct{ ID int64 }
			if err := tx.Table("qdt_backup_run").Select("id").Where("profile_id=? AND agent_id=? AND status='success'", id, p.AgentID).Order("created_at DESC,id DESC").Limit(1).Scan(&run).Error; err != nil {
				return err
			}
			if run.ID == 0 {
				stats.Skipped++
				return nil
			}
			source := ""
			for _, candidate := range []string{"primary", "replica"} {
				if candidate == "replica" {
					var n int64
					if err := tx.Table("qdt_backup_replica").Where("run_id=? AND status='success'", run.ID).Count(&n).Error; err != nil {
						return err
					}
					if n == 0 {
						continue
					}
				}
				var recent bool
				// Successful verification buys one interval; failed/ambiguous attempts get
				// at least a day's cooldown. A new backup alone never resets this budget.
				if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM qdt_backup_restore v JOIN qdt_backup_run r ON r.id=v.run_id WHERE r.profile_id=? AND v.operation='verify' AND v.source=? AND ((v.status='success' AND v.updated_at>?) OR v.created_at>?))`, id, candidate, now.Add(-interval), now.Add(-24*time.Hour)).Scan(&recent).Error; err != nil {
					return err
				}
				if !recent {
					source = candidate
					break
				}
			}
			if source == "" {
				stats.Skipped++
				return nil
			}
			if dryRun {
				stats.Eligible++
				return nil
			}
			if !capable(ctx, subject) {
				stats.Skipped++
				return nil
			}
			// Lock the run against retention/deletion until the active claim exists.
			if err := tx.Table("qdt_backup_run").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND status='success'", run.ID).Take(&run).Error; err != nil {
				return err
			}
			var err error
			payload, err = backupAccessPayload(tx, s.AgentAPIURL, run.ID, p.AgentID, p.RepoID, source)
			if err != nil {
				return err
			}
			var restoreID int64
			if err := tx.Raw(`INSERT INTO qdt_backup_restore(run_id,agent_id,operation,source,created_at,updated_at) VALUES(?,?,'verify',?,?,?) ON CONFLICT DO NOTHING RETURNING id`, run.ID, p.AgentID, source, now, now).Scan(&restoreID).Error; err != nil {
				return err
			}
			if restoreID == 0 {
				payload = nil
				stats.Skipped++
				return nil
			}
			payload["func"] = "backup_verify"
			payload["restore_id"] = restoreID
			payload["endpoint"] = strings.TrimRight(s.AgentAPIURL, "/") + "/qdt_backup/agent/restores/" + strconv.FormatInt(restoreID, 10) + "/"
			stats.Eligible++
			return nil
		})
		if err != nil {
			return stats, err
		}
		if payload == nil {
			continue
		}
		if err := publish(ctx, subject, payload); err != nil {
			// A timeout cannot prove non-delivery. Retain the claim and never replay it.
			stats.Uncertain++
		} else {
			stats.Published++
		}
	}
	return stats, nil
}
