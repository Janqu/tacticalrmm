package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// enqueueMatrixAlert must run inside the same transaction as the alert transition.
// Call for callback transitions or the explicit current-availability sweep.
// Existing Python deliveries are deduplicated, never adopted into the native queue.
func (s *Server) enqueueMatrixAlert(tx *gorm.DB, alertID int64, recovery bool) error {
	if !s.MatrixDeliveriesEnabled {
		return nil
	}
	alert, err := readRow(tx, "alerts_alert", alertID, false)
	if err != nil {
		return err
	}
	target, err := loadMatrixAlertContext(tx, alert)
	if err != nil {
		return err
	}
	if !target.valid || alert["snoozed"] == true || target.agent["maintenance_mode"] == true || alert["resolved"] != recovery {
		return nil
	}
	channels := target.channels
	severity := checkResultText(alert["severity"])
	event, label := "failure:"+severity, "Alarm"
	if recovery {
		event, label = "resolved", "Entwarnung"
	}
	body := fmt.Sprintf("%s · %s\n%s\n%s\nAlert #%d", label, severity, target.where, checkResultText(alert["message"]), alertID)
	runes := []rune(body)
	if len(runes) > 12000 {
		body = string(runes[:12000])
	}
	for _, channel := range channels {
		if !recovery && !matrixSeverityAllowed(channel.Severities, severity) {
			continue
		}
		if recovery {
			if !channel.SendResolved {
				continue
			}
			var count int64
			if err := tx.Table("alerts_matrixdelivery d").Joins("JOIN qdt_matrix_delivery_queue q ON q.delivery_id=d.id").Where("d.alert_id=? AND d.channel_id=? AND d.event LIKE 'failure:%' AND q.state IN ('pending','sent')", alertID, channel.ID).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				continue
			}
		}
		var ids []int64
		if err := tx.Raw(`INSERT INTO alerts_matrixdelivery(channel_id,alert_id,event,transaction_id,body,last_error) VALUES(?,?,?,?::uuid,?,'') ON CONFLICT(channel_id,alert_id,event) DO NOTHING RETURNING id`, channel.ID, alertID, event, uuid.NewString(), body).Scan(&ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			continue
		}
		if err := tx.Exec(`INSERT INTO qdt_matrix_delivery_queue(delivery_id,homeserver,room_id,token_key) VALUES(?,?,?,?)`, ids[0], channel.Homeserver, channel.RoomID, channel.TokenKey).Error; err != nil {
			return err
		}
	}
	return nil
}

type matrixDeliveryChannel struct {
	ID                           int64
	Homeserver, RoomID, TokenKey string
	Enabled, SendResolved        bool
	Severities                   json.RawMessage
}

func matrixSeverityAllowed(raw json.RawMessage, severity string) bool {
	var levels []string
	if json.Unmarshal(raw, &levels) != nil {
		return false
	}
	for _, level := range levels {
		if level == severity {
			return true
		}
	}
	return false
}

// RunMatrixDeliveries is opt-in and only consumes explicitly queued native rows.
// At most one HTTP delivery every five seconds per worker; failed attempts retain
// their Matrix transaction ID. No network operation occurs when disabled.
func (s *Server) RunMatrixDeliveries(ctx context.Context) error {
	if !s.MatrixDeliveriesEnabled {
		return nil
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.deliverOneMatrix(ctx, http.DefaultClient); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("Matrix outbox processing failed")
			}
		}
	}
}

type matrixQueuedDelivery struct {
	ID, AlertID, ChannelID                                   int64
	Attempts                                                 int
	Event, TransactionID, Body, Homeserver, RoomID, TokenKey string
	ExpiresAt                                                time.Time
}

func (s *Server) deliverOneMatrix(ctx context.Context, client *http.Client) error {
	if !s.MatrixDeliveriesEnabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var queued []matrixQueuedDelivery
		if err := tx.Raw(`SELECT d.id,d.alert_id,d.channel_id,d.event,d.transaction_id::text,d.body,q.attempts,q.expires_at,q.homeserver,q.room_id,q.token_key FROM qdt_matrix_delivery_queue q JOIN alerts_matrixdelivery d ON d.id=q.delivery_id WHERE q.state='pending' AND q.next_attempt_at<=now() ORDER BY q.delivery_id LIMIT 1 FOR UPDATE OF q SKIP LOCKED`).Scan(&queued).Error; err != nil {
			return err
		}
		if len(queued) == 0 {
			return nil
		}
		d := queued[0]
		finish := func(state, message string) error {
			if err := tx.Table("alerts_matrixdelivery").Where("id=?", d.ID).Update("last_error", message).Error; err != nil {
				return err
			}
			return tx.Table("qdt_matrix_delivery_queue").Where("delivery_id=?", d.ID).Update("state", state).Error
		}
		if time.Now().After(d.ExpiresAt) {
			return finish("failed", "Native delivery expired after 10 minutes; no backlog replay.")
		}
		alert, err := readRow(tx, "alerts_alert", d.AlertID, false)
		if err != nil {
			return err
		}
		target, err := loadMatrixAlertContext(tx, alert)
		if err != nil {
			return err
		}
		if !target.valid {
			return finish("cancelled", "Alert target no longer assigned.")
		}
		if target.agent["maintenance_mode"] == true || alert["snoozed"] == true {
			return finish("cancelled", "Delivery suppressed by maintenance or snooze.")
		}
		var channel matrixDeliveryChannel
		linked := false
		for _, candidate := range target.channels {
			if candidate.ID == d.ChannelID {
				channel = candidate
				linked = true
				break
			}
		}
		if !linked {
			return finish("cancelled", "Channel no longer assigned.")
		}
		if channel.Homeserver != d.Homeserver || channel.RoomID != d.RoomID || channel.TokenKey != d.TokenKey {
			return finish("cancelled", "Channel disabled or destination changed.")
		}
		if d.Event == "resolved" {
			if !channel.SendResolved || alert["resolved"] != true {
				return finish("cancelled", "Recovery no longer applicable.")
			}
			var predecessors []struct{ State string }
			if err := tx.Raw(`SELECT q.state FROM alerts_matrixdelivery d JOIN qdt_matrix_delivery_queue q ON q.delivery_id=d.id WHERE d.alert_id=? AND d.channel_id=? AND d.event LIKE 'failure:%'`, d.AlertID, d.ChannelID).Scan(&predecessors).Error; err != nil {
				return err
			}
			if len(predecessors) == 0 {
				return finish("cancelled", "No native failure delivery exists.")
			}
			for _, p := range predecessors {
				if p.State == "failed" || p.State == "cancelled" {
					return finish("failed", "Recovery blocked: failure delivery was not sent.")
				}
			}
			for _, p := range predecessors {
				if p.State != "sent" {
					return tx.Table("qdt_matrix_delivery_queue").Where("delivery_id=?", d.ID).Update("next_attempt_at", time.Now().Add(5*time.Second)).Error
				}
			}
		} else if !strings.HasPrefix(d.Event, "failure:") || !matrixSeverityAllowed(channel.Severities, strings.TrimPrefix(d.Event, "failure:")) {
			return finish("cancelled", "Severity no longer enabled.")
		}
		var tokens []string
		if err := tx.Table("core_globalkvstore").Where("name=?", d.TokenKey).Limit(2).Pluck("value", &tokens).Error; err != nil {
			return err
		}
		var sendErr error
		if len(tokens) != 1 || strings.TrimSpace(tokens[0]) == "" {
			sendErr = errors.New("Global bot token missing, empty or ambiguous.")
		} else {
			// Sender checks room encryption first and rejects redirects/plain HTTP.
			sendCtx, stop := context.WithTimeout(ctx, 20*time.Second)
			sendErr = sendMatrixMessage(sendCtx, client, d.Homeserver, d.RoomID, strings.TrimSpace(tokens[0]), d.Body, d.TransactionID)
			stop()
		}
		now := time.Now().UTC()
		if sendErr == nil {
			if err := tx.Table("alerts_matrixdelivery").Where("id=?", d.ID).Updates(map[string]any{"sent_at": now, "last_error": ""}).Error; err != nil {
				return err
			}
			return tx.Table("qdt_matrix_delivery_queue").Where("delivery_id=?", d.ID).Updates(map[string]any{"state": "sent", "attempts": d.Attempts + 1}).Error
		}
		if err := tx.Table("alerts_matrixdelivery").Where("id=?", d.ID).Update("last_error", sendErr.Error()).Error; err != nil {
			return err
		}
		changes := map[string]any{"attempts": d.Attempts + 1, "next_attempt_at": now.Add(time.Duration(d.Attempts+1) * 15 * time.Second)}
		if d.Attempts+1 >= 5 {
			changes["state"] = "failed"
		}
		return tx.Table("qdt_matrix_delivery_queue").Where("delivery_id=?", d.ID).Updates(changes).Error
	})
}
