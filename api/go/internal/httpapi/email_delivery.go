package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"gorm.io/gorm"
)

type alertMailContext struct {
	alert, agent, source, template, core map[string]any
	prefix                               string
}

func loadAlertMail(tx *gorm.DB, alertID int64) (alertMailContext, error) {
	var m alertMailContext
	var err error
	if m.alert, err = readRow(tx, "alerts_alert", alertID, false); err != nil {
		return m, err
	}
	origin, err := loadSNMPAlertOrigin(tx, alertID)
	if err != nil {
		return m, err
	}
	if origin != nil {
		if origin.Device == nil {
			return m, gorm.ErrRecordNotFound
		}
		m.prefix, m.source = "snmp", origin.Device
		m.source["notification_client_name"] = origin.Client["name"]
		m.agent, err = snmpOriginAgent(tx, m.alert, origin)
		if err != nil {
			return m, err
		}
		if m.agent != nil {
			m.template, err = effectiveCheckAlertTemplate(tx, m.agent)
			if err != nil {
				return m, err
			}
		}
		m.core, err = readCore(tx, false)
		return m, err
	}
	agentID := int64(checkResultInt(m.alert["agent_id"]))
	if agentID == 0 {
		return m, gorm.ErrRecordNotFound
	}
	if m.agent, err = readRow(tx, "agents_agent", agentID, false); err != nil {
		return m, err
	}
	if m.core, err = readCore(tx, false); err != nil {
		return m, err
	}
	if m.template, err = effectiveCheckAlertTemplate(tx, m.agent); err != nil {
		return m, err
	}
	if id := int64(checkResultInt(m.alert["assigned_check_id"])); id > 0 {
		m.prefix = "check"
		m.source, err = readRow(tx, "checks_check", id, false)
	} else if id := int64(checkResultInt(m.alert["assigned_task_id"])); id > 0 {
		m.prefix = "task"
		m.source, err = readRow(tx, "autotasks_automatedtask", id, false)
	} else if m.alert["alert_type"] == "sensor" {
		// Sensor alerts follow the template's check settings (always email/text, severities, on resolved).
		m.prefix = "check"
		m.source = map[string]any{"sensor": true}
	} else if m.alert["alert_type"] == "availability" {
		m.prefix = "agent"
		m.source = map[string]any{"email_alert": m.agent["overdue_email_alert"]}
	} else {
		err = gorm.ErrRecordNotFound
	}
	return m, err
}

func (m alertMailContext) allowed(recovery bool, now time.Time) bool {
	if m.prefix == "snmp" {
		return !recovery && m.source["email_alerts"] == true && m.alert["email_sent"] == nil && coreMailSettings(m.core).Configured()
	}

	if m.agent["maintenance_mode"] == true || m.alert["snoozed"] == true || m.alert["resolved"] != recovery || !coreMailSettings(m.core).Configured() {
		return false
	}
	severity := checkResultText(m.alert["severity"])
	if (severity == "warning" && m.core["notify_on_warning_alerts"] != true) || (severity == "info" && m.core["notify_on_info_alerts"] != true) {
		return false
	}
	if len(m.template) > 0 && m.prefix == "agent" && severity != "error" {
		return false
	}
	if len(m.template) > 0 && m.prefix != "agent" {
		levels := checkResultArray(m.template[m.prefix+"_email_alert_severity"])
		if len(levels) == 0 {
			levels = []any{"error", "warning"}
		}
		found := false
		for _, level := range levels {
			if level == severity {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if recovery {
		return (m.template[m.prefix+"_email_on_resolved"] == true || (m.prefix == "agent" && m.agent["overdue_email_alert"] == true)) && m.alert["resolved_email_sent"] == nil
	}
	if m.source["email_alert"] != true && m.template[m.prefix+"_always_email"] != true {
		return false
	}
	if m.alert["email_sent"] == nil {
		return true
	}
	interval, _ := strconv.ParseFloat(fmt.Sprint(m.template[m.prefix+"_periodic_alert_days"]), 64)
	sent, err := time.Parse(time.RFC3339Nano, checkResultText(m.alert["email_sent"]))
	return err == nil && interval > 0 && now.Sub(sent).Hours()/24 > interval
}

// Called on every eligible failure callback, not just transitions, so periodic
// reminders retain Django's interval behavior. Never scans historical alerts.
func (s *Server) enqueueEmailAlert(tx *gorm.DB, alertID int64, recovery bool) error {
	if !s.EmailDeliveriesEnabled {
		return nil
	}
	m, err := loadAlertMail(tx, alertID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !m.allowed(recovery, time.Now()) {
		return nil
	}
	if m.prefix == "snmp" {
		return tx.Exec(`INSERT INTO qdt_email_delivery_queue(alert_id,recovery) VALUES(?,false) ON CONFLICT(alert_id,recovery) DO NOTHING`, alertID).Error
	}
	return tx.Exec(`INSERT INTO qdt_email_delivery_queue(alert_id,recovery) VALUES(?,?)
	 ON CONFLICT(alert_id,recovery) DO UPDATE SET state='pending',created_at=now(),expires_at=now()+interval '10 minutes',attempted_at=NULL,completed_at=NULL,last_error=''
	 WHERE qdt_email_delivery_queue.state IN ('sent','cancelled')`, alertID, recovery).Error
}

func (s *Server) RunEmailDeliveries(ctx context.Context) error {
	if !s.EmailDeliveriesEnabled {
		return nil
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.deliverOneEmail(ctx, mailer.Send); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("SMTP queue processing failed")
			}
			if err := s.deliverOneScriptEmail(ctx, mailer.Send); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("Script email queue processing failed")
			}
		}
	}
}

func (s *Server) deliverOneEmail(ctx context.Context, send func(context.Context, mailer.Settings, mailer.Message) error) error {
	if !s.EmailDeliveriesEnabled {
		return nil
	}
	ctx, cancelAttempt := context.WithTimeout(ctx, 30*time.Second)
	defer cancelAttempt()
	var claim struct {
		AlertID   int64
		Recovery  bool
		ExpiresAt time.Time
	}
	var settings mailer.Settings
	var message mailer.Message
	ready := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Raw(`SELECT alert_id,recovery,expires_at FROM qdt_email_delivery_queue WHERE state='pending' ORDER BY created_at,alert_id,recovery LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&claim)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		queue := func() *gorm.DB {
			return tx.Table("qdt_email_delivery_queue").Where("alert_id=? AND recovery=?", claim.AlertID, claim.Recovery)
		}
		cancel := func(reason string) error {
			return queue().Updates(map[string]any{"state": "cancelled", "completed_at": time.Now().UTC(), "last_error": reason}).Error
		}
		if time.Now().After(claim.ExpiresAt) {
			return cancel("Delivery expired; no backlog replay.")
		}
		m, err := loadAlertMail(tx, claim.AlertID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cancel("Alert target no longer exists.")
		}
		if err != nil {
			return err
		}
		if !m.allowed(claim.Recovery, time.Now()) {
			return cancel("Current alert/settings no longer permit delivery.")
		}
		settings = coreMailSettings(m.core)
		message, err = alertMailMessage(tx, m, claim.Recovery)
		if err != nil {
			return queue().Updates(map[string]any{"state": "failed", "completed_at": time.Now().UTC(), "last_error": "Cannot render alert email."}).Error
		}
		if err := queue().Updates(map[string]any{"state": "sending", "attempted_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		ready = true
		return nil
	})
	if err != nil || !ready {
		return err
	}
	// This claim is committed before I/O. Failed/abandoned claims require manual
	// review: SMTP cannot prove that retrying an ambiguous result is safe.
	deliveryErr := send(ctx, settings, message)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
		state, problem := "sent", ""
		if deliveryErr != nil {
			state, problem = "failed", "SMTP delivery failed; not retried (outcome may be ambiguous)."
		}
		if err := tx.Table("qdt_email_delivery_queue").Where("alert_id=? AND recovery=? AND state='sending'", claim.AlertID, claim.Recovery).Updates(map[string]any{"state": state, "completed_at": time.Now().UTC(), "last_error": problem}).Error; err != nil {
			return err
		}
		if deliveryErr == nil {
			field := "email_sent"
			if claim.Recovery {
				field = "resolved_email_sent"
			}
			return tx.Table("alerts_alert").Where("id=?", claim.AlertID).Update(field, time.Now().UTC()).Error
		}
		return nil
	})
}
