package httpapi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BackupMonitorStats struct {
	Profiles, Unhealthy, Created, Resolved, ExpiredVerifications int64
	DryRun                                                       bool
}

type backupMonitorState struct {
	ID, AgentID, SiteID                         int64
	Name, Client, Site, Hostname, Schedule      string
	UpdatedAt                                   time.Time
	Enabled, MaintenanceMode                    bool
	ArchivedAt                                  *time.Time
	LastScheduled, LastSuccess, RecoveredAt     *time.Time
	TerminalHealth                              string
	QueuedLate, RunningLate, VerificationFailed bool
}

func backupMonitorProblem(p backupMonitorState, now time.Time, maxRun time.Duration) (string, string) {
	severity := "warning"
	var problems []string
	due, err := backupOverdueAt(p.Schedule, true, p.UpdatedAt, p.LastScheduled, now)
	if err != nil {
		problems = append(problems, "Zeitplan ist ungültig.")
		severity = "error"
	} else if due != nil {
		problems = append(problems, "Geplanter Start fehlt seit "+due.Format("02.01.2006 15:04 UTC")+".")
	}
	if p.QueuedLate {
		problems = append(problems, "Backup wartet länger als 30 Minuten auf den Start.")
		severity = "error"
	}
	if p.RunningLate {
		problems = append(problems, "Backup überschreitet die erlaubte Laufzeit.")
		severity = "error"
	}
	switch p.TerminalHealth {
	case "failed":
		problems = append(problems, "Letzter abgeschlossener Backup-Lauf ist fehlgeschlagen.")
		severity = "error"
	case "warning":
		problems = append(problems, "Letzter abgeschlossener Backup-Lauf enthält Warnungen oder wurde abgebrochen.")
	}
	// The schedule supplies the age budget, including weekly/monthly calendars;
	// allow the configured runtime in addition to the existing 15-minute grace.
	stale, err := backupOverdueAt(p.Schedule, true, p.UpdatedAt, p.LastSuccess, now.Add(-maxRun))
	if err == nil && stale != nil {
		problems = append(problems, "Keine rechtzeitig erfolgreiche Sicherung für den fälligen Zeitraum.")
		severity = "error"
	}
	if p.VerificationFailed {
		problems = append(problems, "Letzte Integritätsprüfung mindestens einer Kopie fehlgeschlagen oder abgebrochen.")
		severity = "error"
	}
	if len(problems) == 0 {
		return "", ""
	}
	return severity, strings.Join(problems, "\n")
}

// A profile lock serializes incident transitions across overlapping invocations.
// Reuse the existing Matrix outbox for destination checks, retries and deduplication.
func (s *Server) MonitorBackups(ctx context.Context, now time.Time, maxRun time.Duration, dryRun bool) (BackupMonitorStats, error) {
	stats := BackupMonitorStats{DryRun: dryRun}
	if maxRun < time.Hour || maxRun > 7*24*time.Hour {
		return stats, fmt.Errorf("maximum backup runtime must be between 1h and 168h")
	}
	var ids []int64
	if err := s.DB.WithContext(ctx).Table("qdt_backup_profile").Order("id").Pluck("id", &ids).Error; err != nil {
		return stats, err
	}
	for _, id := range ids {
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var p backupMonitorState
			result := tx.Table("qdt_backup_profile").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", id).Take(&p)
			if result.Error != nil {
				return result.Error
			}
			var open []struct {
				ID        int64
				AlertTime time.Time
			}
			if err := tx.Raw(`SELECT a.id,a.alert_time FROM alerts_alert a JOIN qdt_backup_alert_context c ON c.alert_id=a.id WHERE c.profile_id=? AND NOT a.resolved ORDER BY a.id`, id).Scan(&open).Error; err != nil {
				return err
			}
			if !p.Enabled || p.ArchivedAt != nil || p.AgentID == 0 {
				// Disabling monitoring is not evidence of successful recovery.
				if !dryRun {
					for _, a := range open {
						if err := tx.Table("alerts_alert").Where("id=?", a.ID).Updates(map[string]any{"resolved": true, "resolved_on": now, "message": "Backup-Überwachung beendet; keine Wiederherstellung bestätigt."}).Error; err != nil {
							return err
						}
					}
				}
				return nil
			}
			var names struct {
				Hostname, Client, Site string
				MaintenanceMode        bool
			}
			result = tx.Raw(`SELECT a.hostname,a.maintenance_mode,c.name AS client,x.name AS site FROM agents_agent a JOIN clients_site x ON x.id=a.site_id JOIN clients_client c ON c.id=x.client_id WHERE a.id=? AND a.site_id=?`, p.AgentID, p.SiteID).Scan(&names)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 || names.MaintenanceMode {
				return nil
			}
			p.Hostname, p.Client, p.Site = names.Hostname, names.Client, names.Site
			stats.Profiles++
			expiry := tx.Table("qdt_backup_restore v").Where("v.operation='verify' AND v.status IN ('queued','running') AND v.created_at<? AND v.run_id IN (SELECT id FROM qdt_backup_run WHERE profile_id=?)", now.Add(-24*time.Hour), id)
			if dryRun {
				var n int64
				if err := expiry.Count(&n).Error; err != nil {
					return err
				}
				stats.ExpiredVerifications += n
			} else {
				result := expiry.Updates(map[string]any{"status": "failed", "error": "Integritätsprüfung nach 24 Stunden ohne Abschluss beendet.", "updated_at": now})
				if result.Error != nil {
					return result.Error
				}
				stats.ExpiredVerifications += result.RowsAffected
			}
			var health backupMonitorState
			if err := tx.Raw(`SELECT
    (SELECT max(created_at) FROM qdt_backup_run WHERE profile_id=? AND trigger='scheduled') AS last_scheduled,
    (SELECT max(r.created_at) FROM qdt_backup_run r LEFT JOIN qdt_backup_replica cp ON cp.run_id=r.id WHERE r.profile_id=? AND (`+backupHealthSQL+`)='success') AS last_success,
    (SELECT max(finished_at) FROM qdt_backup_run WHERE profile_id=? AND status='success') AS recovered_at,
    EXISTS(SELECT 1 FROM qdt_backup_run WHERE profile_id=? AND status='queued' AND created_at<?) AS queued_late,
    EXISTS(SELECT 1 FROM qdt_backup_run WHERE profile_id=? AND status='running' AND COALESCE(started_at,created_at)<?) AS running_late,
    (SELECT `+backupHealthSQL+` FROM qdt_backup_run r LEFT JOIN qdt_backup_replica cp ON cp.run_id=r.id WHERE r.profile_id=? AND r.status NOT IN ('queued','running') ORDER BY r.created_at DESC,r.id DESC LIMIT 1) AS terminal_health,
    EXISTS(SELECT 1 FROM (SELECT DISTINCT ON (v.source) v.status FROM qdt_backup_restore v JOIN qdt_backup_run r ON r.id=v.run_id WHERE r.profile_id=? AND v.operation='verify' AND v.status NOT IN ('queued','running') ORDER BY v.source,v.created_at DESC,v.id DESC) last WHERE status IN ('failed','canceled')) AS verification_failed`, id, id, id, id, now.Add(-30*time.Minute), id, now.Add(-maxRun), id, id).Scan(&health).Error; err != nil {
				return err
			}
			p.LastScheduled, p.LastSuccess, p.RecoveredAt = health.LastScheduled, health.LastSuccess, health.RecoveredAt
			p.TerminalHealth, p.QueuedLate, p.RunningLate, p.VerificationFailed = health.TerminalHealth, health.QueuedLate, health.RunningLate, health.VerificationFailed
			severity, problem := backupMonitorProblem(p, now, maxRun)
			prefix := fmt.Sprintf("Backup %q · %s / %s / %s\n", p.Name, p.Client, p.Site, p.Hostname)
			if problem != "" {
				stats.Unhealthy++
				if dryRun {
					if len(open) == 0 {
						stats.Created++
					}
					return nil
				}
				var alertID int64
				if len(open) == 0 {
					row := map[string]any{"agent_id": p.AgentID, "alert_type": "backup", "message": prefix + problem, "alert_time": now, "severity": severity, "hidden": false, "resolved": false, "snoozed": false}
					if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
						return err
					}
					alertID = int64(checkResultInt(row["id"]))
					if err := tx.Exec("INSERT INTO qdt_backup_alert_context(alert_id,profile_id,agent_id,site_id) VALUES(?,?,?,?)", alertID, id, p.AgentID, p.SiteID).Error; err != nil {
						return err
					}
					stats.Created++
				} else {
					alertID = open[0].ID
					if err := tx.Table("alerts_alert").Where("id=?", alertID).Updates(map[string]any{"message": prefix + problem, "severity": severity}).Error; err != nil {
						return err
					}
				}
				return s.enqueueMatrixAlert(tx, alertID, false)
			}
			var verification struct{ At *time.Time }
			if err := tx.Raw(`SELECT max(v.updated_at) AS at FROM qdt_backup_restore v JOIN qdt_backup_run r ON r.id=v.run_id WHERE r.profile_id=? AND v.operation='verify' AND v.status='success'`, id).Scan(&verification).Error; err != nil {
				return err
			}
			for _, a := range open {
				if (p.RecoveredAt == nil || p.RecoveredAt.Before(a.AlertTime)) && (verification.At == nil || verification.At.Before(a.AlertTime)) {
					continue
				}
				stats.Resolved++
				if dryRun {
					continue
				}
				if err := tx.Table("alerts_alert").Where("id=?", a.ID).Updates(map[string]any{"resolved": true, "resolved_on": now, "message": prefix + "Überwachung wieder ohne Befund; erfolgreicher Backup- oder Prüflauf liegt vor."}).Error; err != nil {
					return err
				}
				if err := s.enqueueMatrixAlert(tx, a.ID, true); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func backupMatrixContextValid(tx *gorm.DB, alertID int64) (bool, error) {
	var valid bool
	err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM alerts_alert l WHERE l.id=? AND
 ((l.alert_type<>'backup' AND NOT EXISTS(SELECT 1 FROM qdt_backup_alert_context c WHERE c.alert_id=l.id)) OR
 EXISTS(SELECT 1 FROM qdt_backup_alert_context c JOIN qdt_backup_profile p ON p.id=c.profile_id JOIN agents_agent a ON a.id=c.agent_id WHERE c.alert_id=l.id AND p.enabled AND p.archived_at IS NULL AND p.agent_id=c.agent_id AND p.site_id=c.site_id AND a.site_id=c.site_id AND l.agent_id=c.agent_id)))`, alertID).Scan(&valid).Error
	return valid, err
}
