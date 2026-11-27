package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const remediationOutboxWarningAfter = 15 * time.Minute

// Row locks and the durable warned_at marker give each dispatch one warning,
// including after manual alert resolution/deletion or overlapping API workers.
func (s *Server) MonitorRemediationOutbox(ctx context.Context, now time.Time) error {
	var candidates []struct{ AgentID, DispatchID int64 }
	if err := s.DB.WithContext(ctx).Raw(`SELECT o.agent_id,o.dispatch_id
 FROM go_remediation_outbox_status o LEFT JOIN alerts_alert l ON l.id=o.alert_id
 WHERE (o.warned_at IS NULL AND o.first_seen_at<=? AND o.summary->>'phase'<>'done')
 OR (l.id IS NOT NULL AND NOT l.resolved)
 ORDER BY o.agent_id,o.dispatch_id`, now.Add(-remediationOutboxWarningAfter)).Scan(&candidates).Error; err != nil {
		return err
	}
	for _, c := range candidates {
		if err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var row struct {
				Summary             json.RawMessage
				FirstSeenAt, SeenAt time.Time
				WarnedAt            *time.Time
				AlertID             *int64
			}
			q := tx.Table("go_remediation_outbox_status").Where("agent_id=? AND dispatch_id=?", c.AgentID, c.DispatchID)
			if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			var meta remediationOutboxSummary
			if err := json.Unmarshal(row.Summary, &meta); err != nil {
				return err
			}
			if row.AlertID != nil {
				// Respect snooze, manual resolution and deletion; never reopen an alert.
				if meta.Phase == "done" {
					result := tx.Table("alerts_alert").Where("id=? AND agent_id=? AND NOT resolved", *row.AlertID, c.AgentID).Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil, "message": fmt.Sprintf("Fehlerbehebung remediation-%d: Der Agent hat die Zustellung aller gespeicherten Meldungen bestätigt. Dies bestätigt keinen neuen Gerätezustand.", c.DispatchID)})
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected > 0 {
						return s.enqueueMatrixAlert(tx, *row.AlertID, true)
					}
					return nil
				}
			}
			if meta.Phase == "done" {
				return nil
			}
			var agent struct {
				Hostname        string
				MaintenanceMode bool
			}
			if err := tx.Table("agents_agent").Select("hostname,maintenance_mode").Where("id=?", c.AgentID).Take(&agent).Error; err != nil {
				return err
			}
			if agent.MaintenanceMode {
				return nil
			}
			message := fmt.Sprintf("Fehlerbehebung remediation-%d · %s\nZustellproblem seit %s. Zuletzt gemeldeter Pufferzustand: %s (Stand %s).\n%s\nAgentstatus im Zustellpuffer prüfen; die Reparatur wird nicht erneut gestartet.", c.DispatchID, agent.Hostname, row.FirstSeenAt.UTC().Format(time.RFC3339), meta.Phase, row.SeenAt.UTC().Format(time.RFC3339), meta.LastError)
			if now.Sub(row.SeenAt) > 2*time.Minute {
				message += "\nStatus ist veraltet; die aktuelle Zustellung ist unbekannt."
			}
			if row.WarnedAt != nil {
				if row.AlertID == nil {
					return nil
				}
				return tx.Table("alerts_alert").Where("id=? AND agent_id=? AND NOT resolved", *row.AlertID, c.AgentID).Update("message", message).Error
			}
			if now.Sub(row.FirstSeenAt) < remediationOutboxWarningAfter {
				return nil
			}
			// No task/check relation: notification alerts must never enqueue repair actions.
			alert := map[string]any{"agent_id": c.AgentID, "alert_type": "custom", "severity": "warning", "message": message, "alert_time": now, "hidden": false, "resolved": false, "snoozed": false}
			if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(alert).Error; err != nil {
				return err
			}
			id := int64(checkResultInt(alert["id"]))
			if err := tx.Table("go_remediation_outbox_status").Where("agent_id=? AND dispatch_id=?", c.AgentID, c.DispatchID).Updates(map[string]any{"warned_at": now, "alert_id": id}).Error; err != nil {
				return err
			}
			if err := s.enqueueMatrixAlert(tx, id, false); err != nil {
				return err
			}
			return s.enqueuePushAlert(tx, id)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) RunRemediationOutboxMonitor(ctx context.Context) error {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.MonitorRemediationOutbox(attempt, time.Now().UTC())
		cancel()
		if err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.Error("Remediation outbox monitoring failed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
