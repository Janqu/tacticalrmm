package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
)

func (m alertMailContext) smsAllowed(recovery bool, now time.Time) bool {
	if m.prefix == "snmp" || m.agent["maintenance_mode"] == true || m.alert["snoozed"] == true || m.alert["resolved"] != recovery || !coreSMSSettings(m.core).configured() {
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
		levels := checkResultArray(m.template[m.prefix+"_text_alert_severity"])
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
		return (m.template[m.prefix+"_text_on_resolved"] == true || (m.prefix == "agent" && m.agent["overdue_text_alert"] == true)) && m.alert["resolved_sms_sent"] == nil
	}
	enabled := m.source["text_alert"] == true || m.template[m.prefix+"_always_text"] == true || (m.prefix == "agent" && m.agent["overdue_text_alert"] == true)
	if !enabled {
		return false
	}
	if m.alert["sms_sent"] == nil {
		return true
	}
	interval, _ := strconv.ParseFloat(fmt.Sprint(m.template[m.prefix+"_periodic_alert_days"]), 64)
	sent, err := time.Parse(time.RFC3339Nano, checkResultText(m.alert["sms_sent"]))
	return err == nil && interval > 0 && now.Sub(sent).Hours()/24 > interval
}

func (s *Server) enqueueSMSAlert(tx *gorm.DB, alertID int64, recovery bool) error {
	if !s.SMSDeliveriesEnabled {
		return nil
	}
	m, err := loadAlertMail(tx, alertID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !m.smsAllowed(recovery, time.Now()) {
		return nil
	}
	return tx.Exec(`INSERT INTO qdt_sms_delivery_queue(alert_id,recovery) VALUES(?,?)
 ON CONFLICT(alert_id,recovery) DO UPDATE SET state='pending',created_at=now(),expires_at=now()+interval '10 minutes',attempted_at=NULL,completed_at=NULL,last_error=''
 WHERE qdt_sms_delivery_queue.state IN ('sent','cancelled')`, alertID, recovery).Error
}

func (s *Server) RunSMSDeliveries(ctx context.Context) error {
	if !s.SMSDeliveriesEnabled {
		return nil
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.deliverOneSMS(ctx, sendSMS); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("SMS queue processing failed")
			}
		}
	}
}

func (s *Server) deliverOneSMS(ctx context.Context, send func(context.Context, smsSettings, smsMessage) error) error {
	if !s.SMSDeliveriesEnabled {
		return nil
	}
	ctx, cancelAttempt := context.WithTimeout(ctx, 30*time.Second)
	defer cancelAttempt()
	var claim struct {
		AlertID   int64
		Recovery  bool
		ExpiresAt time.Time
	}
	var settings smsSettings
	var message smsMessage
	ready := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Raw(`SELECT alert_id,recovery,expires_at FROM qdt_sms_delivery_queue WHERE state='pending' ORDER BY created_at,alert_id,recovery LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&claim)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		queue := func() *gorm.DB {
			return tx.Table("qdt_sms_delivery_queue").Where("alert_id=? AND recovery=?", claim.AlertID, claim.Recovery)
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
		if !m.smsAllowed(claim.Recovery, time.Now()) {
			return cancel("Current alert/settings no longer permit delivery.")
		}
		settings = coreSMSSettings(m.core)
		message, err = alertSMSMessage(tx, m, claim.Recovery)
		if err != nil {
			return queue().Updates(map[string]any{"state": "failed", "completed_at": time.Now().UTC(), "last_error": "Cannot render alert SMS."}).Error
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
	// review: SMS cannot prove that retrying an ambiguous result is safe.
	deliveryErr := send(ctx, settings, message)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
		state, problem := "sent", ""
		if deliveryErr != nil {
			state, problem = "failed", "SMS delivery failed; not retried (outcome may be ambiguous)."
		}
		if err := tx.Table("qdt_sms_delivery_queue").Where("alert_id=? AND recovery=? AND state='sending'", claim.AlertID, claim.Recovery).Updates(map[string]any{"state": state, "completed_at": time.Now().UTC(), "last_error": problem}).Error; err != nil {
			return err
		}
		if deliveryErr == nil {
			field := "sms_sent"
			if claim.Recovery {
				field = "resolved_sms_sent"
			}
			return tx.Table("alerts_alert").Where("id=?", claim.AlertID).Update(field, time.Now().UTC()).Error
		}
		return nil
	})
}
