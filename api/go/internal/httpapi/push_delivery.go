package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"gorm.io/gorm"
)

type pushAlert struct {
	ID, SiteID                                                   int64
	Severity, Message, AlertType, Hostname, ClientName, SiteName string
	Hidden, Resolved, Snoozed, MaintenanceMode                   bool
}

func loadPushAlert(tx *gorm.DB, id int64) (pushAlert, error) {
	var alert pushAlert
	origin, err := loadSNMPAlertOrigin(tx, id)
	if err != nil {
		return alert, err
	}
	if origin != nil {
		if origin.Device == nil {
			return alert, gorm.ErrRecordNotFound
		}
		row, err := readRow(tx, "alerts_alert", id, false)
		if err != nil {
			return alert, err
		}
		agent, err := snmpOriginAgent(tx, row, origin)
		if err != nil {
			return alert, err
		}
		return pushAlert{ID: id, SiteID: origin.SiteID, Severity: checkResultText(row["severity"]), Message: checkResultText(row["message"]), AlertType: checkResultText(row["alert_type"]), Hostname: checkResultText(origin.Device["name"]), ClientName: checkResultText(origin.Client["name"]), SiteName: checkResultText(origin.Site["name"]), Hidden: row["hidden"] == true, Resolved: row["resolved"] == true, Snoozed: row["snoozed"] == true, MaintenanceMode: agent["maintenance_mode"] == true}, nil
	}

	result := tx.Raw(`SELECT l.id,l.severity,l.message,l.alert_type,l.hidden,l.resolved,l.snoozed,a.site_id,a.hostname,a.maintenance_mode,s.name site_name,c.name client_name FROM alerts_alert l JOIN agents_agent a ON a.id=l.agent_id JOIN clients_site s ON s.id=a.site_id JOIN clients_client c ON c.id=s.client_id WHERE l.id=?`, id).Scan(&alert)
	if result.Error != nil {
		return alert, result.Error
	}
	if result.RowsAffected == 0 {
		return alert, gorm.ErrRecordNotFound
	}
	return alert, nil
}

func pushUserAllowed(tx *gorm.DB, userID, siteID int64) (bool, error) {
	p := &accounts.Principal{}
	if err := tx.First(&p.User, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if !p.User.IsActive || p.User.IsInstallerUser || p.User.AgentID != nil {
		return false, nil
	}
	if p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		if err := tx.First(p.Role, *p.User.RoleID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return false, nil
			}
			return false, err
		}
	}
	if !p.Can("can_list_alerts") {
		return false, nil
	}
	var count int64
	err := clientSiteScopeForPrincipal(tx.Table("clients_site x"), p, false, false).Where("x.id=?", siteID).Count(&count).Error
	return count > 0, err
}

// enqueuePushAlert only belongs in the transaction creating a visible alert.
// Unlike the Python broadcast, every token owner must be allowed to see its site.
func (s *Server) enqueuePushAlert(tx *gorm.DB, alertID int64) error {
	if !s.PushDeliveriesEnabled || s.PushSender == nil {
		return nil
	}
	alert, err := loadPushAlert(tx, alertID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if alert.Hidden || alert.Resolved || alert.Snoozed || alert.MaintenanceMode {
		return nil
	}
	var tokens []struct{ ID, UserID int64 }
	if err := tx.Table("agents_pushtoken").Select("id,user_id").Order("id").Find(&tokens).Error; err != nil {
		return err
	}
	for _, token := range tokens {
		allowed, err := pushUserAllowed(tx, token.UserID, alert.SiteID)
		if err != nil {
			return err
		}
		if !allowed {
			continue
		}
		if err := tx.Exec(`INSERT INTO qdt_push_delivery_queue(alert_id,token_id,user_id,site_id) VALUES(?,?,?,?) ON CONFLICT(alert_id,token_id) DO NOTHING`, alertID, token.ID, token.UserID, alert.SiteID).Error; err != nil {
			return err
		}
	}
	return nil
}

func pushAlertMessage(a pushAlert) (string, string) {
	severity := []rune(strings.ToLower(a.Severity))
	title := " alert"
	if len(severity) > 0 {
		title = strings.ToUpper(string(severity[0])) + string(severity[1:]) + title
	}
	message := a.Message
	if message == "" {
		message = a.AlertType + " - " + a.Message
	}
	body := []rune(fmt.Sprintf("%s / %s / %s\n%s", a.ClientName, a.SiteName, a.Hostname, message))
	return title, string(body[:min(200, len(body))])
}

// ponytail: one send per five seconds per process; batch claims if queue load
// approaches the ten-minute expiry window.
func (s *Server) RunPushDeliveries(ctx context.Context) error {
	if !s.PushDeliveriesEnabled || s.PushSender == nil {
		return nil
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.deliverOnePush(ctx, s.PushSender.Send); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("Push outbox processing failed")
			}
		}
	}
}

func (s *Server) deliverOnePush(ctx context.Context, send func(context.Context, string, string, string) error) error {
	if !s.PushDeliveriesEnabled || s.PushSender == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var claim struct {
		ID, AlertID, TokenID, UserID, SiteID int64
		Attempts                             int
		ExpiresAt                            time.Time
	}
	var token, title, body string
	ready := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Raw(`SELECT id,alert_id,token_id,user_id,site_id,attempts,expires_at FROM qdt_push_delivery_queue WHERE state='pending' AND next_attempt_at<=now() ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&claim)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		cancelDelivery := func(reason string) error {
			return tx.Table("qdt_push_delivery_queue").Where("id=?", claim.ID).Updates(map[string]any{"state": "cancelled", "completed_at": time.Now().UTC(), "last_error": reason}).Error
		}
		if time.Now().After(claim.ExpiresAt) {
			return cancelDelivery("Delivery expired; no backlog replay.")
		}
		var registered struct {
			Token  string
			UserID int64
		}
		result = tx.Table("agents_pushtoken").Select("token,user_id").Where("id=?", claim.TokenID).Scan(&registered)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 || registered.UserID != claim.UserID {
			return cancelDelivery("Device registration owner changed.")
		}
		alert, err := loadPushAlert(tx, claim.AlertID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cancelDelivery("Alert target no longer exists.")
		}
		if err != nil {
			return err
		}
		if alert.Hidden || alert.Resolved || alert.Snoozed || alert.MaintenanceMode || alert.SiteID != claim.SiteID {
			return cancelDelivery("Current alert no longer permits delivery.")
		}
		allowed, err := pushUserAllowed(tx, claim.UserID, claim.SiteID)
		if err != nil {
			return err
		}
		if !allowed {
			return cancelDelivery("Device owner no longer has access.")
		}
		token = registered.Token
		title, body = pushAlertMessage(alert)
		if err := tx.Table("qdt_push_delivery_queue").Where("id=?", claim.ID).Updates(map[string]any{"state": "sending", "attempted_at": time.Now().UTC(), "attempts": claim.Attempts + 1}).Error; err != nil {
			return err
		}
		ready = true
		return nil
	})
	if err != nil || !ready {
		return err
	}
	// FCM has no idempotency key. Commit before I/O and never replay an ambiguous
	// timeout or interrupted claim. Explicit server rejection may be retried.
	sendErr := send(ctx, token, title, body)
	finishCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	return s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
		changes := map[string]any{"state": "sent", "completed_at": time.Now().UTC(), "last_error": ""}
		if sendErr != nil {
			changes["state"] = "failed"
			changes["last_error"] = "Push delivery failed; not retried (outcome may be ambiguous)."
			var rejection *PushDeliveryError
			if errors.As(sendErr, &rejection) {
				if rejection.Unregistered {
					if err := tx.Exec(`DELETE FROM agents_pushtoken WHERE id=? AND user_id=? AND token=?`, claim.TokenID, claim.UserID, token).Error; err != nil {
						return err
					}
					changes["last_error"] = "Device registration unregistered."
				}
				if rejection.RetryAfter > 0 && claim.Attempts+1 < 5 {
					next := time.Now().Add(max(rejection.RetryAfter, time.Minute<<claim.Attempts))
					if next.Before(claim.ExpiresAt) {
						changes["state"] = "pending"
						changes["next_attempt_at"] = next
						changes["completed_at"] = nil
						changes["last_error"] = "Push rejected; deferred retry."
					}
				}
			}
		}
		return tx.Table("qdt_push_delivery_queue").Where("id=? AND state='sending'", claim.ID).Updates(changes).Error
	})
}
