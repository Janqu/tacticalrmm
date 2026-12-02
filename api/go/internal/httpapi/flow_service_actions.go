package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func flowTicket(tx *gorm.DB, w flowWork, n FlowNode) (int64, error) {
	var target struct {
		ID, SiteID, ClientID int64
		Hostname             string
	}
	if err := tx.Table("agents_agent a").Select("a.id,a.site_id,s.client_id,a.hostname").Joins("JOIN clients_site s ON s.id=a.site_id").Where("a.agent_id=?", w.AgentID).Take(&target).Error; err != nil {
		return 0, err
	}
	var event struct {
		AlertID int64 `json:"alert_id"`
		CheckID int64 `json:"check_id"`
	}
	if err := json.Unmarshal(w.Context, &event); err != nil {
		return 0, err
	}
	if w.Trigger == "alarm" && event.AlertID != 0 {
		alert, err := readRow(tx, "alerts_alert", event.AlertID, true)
		if err != nil {
			return 0, err
		}
		if int64(checkResultInt(alert["agent_id"])) != target.ID || int64(checkResultInt(alert["assigned_check_id"])) != event.CheckID {
			return 0, errors.New("Alarmzuordnung hat sich geändert.")
		}
		var existing struct{ RecordID *int64 }
		q := tx.Table("go_service_rmm_ticket").Where("alert_id=?", event.AlertID).Take(&existing)
		if q.Error == nil {
			if existing.RecordID == nil {
				return 0, errors.New("Das zugeordnete Ticket wurde gelöscht.")
			}
			return *existing.RecordID, nil
		}
		if !errors.Is(q.Error, gorm.ErrRecordNotFound) {
			return 0, q.Error
		}
	}
	now := time.Now().UTC()
	body := fmt.Sprintf("%s\n\nGerät: %s\nFlow-Lauf: %d", flowText(n.Config, "description"), target.Hostname, w.ID)
	priority := flowText(n.Config, "priority")
	if priority == "" {
		priority = "normal"
	}
	record := map[string]any{"kind": "tickets", "site_id": target.SiteID, "agent_id": target.ID, "title": flowText(n.Config, "title"), "body": body, "body_text": body, "body_format": "markdown", "status": "open", "priority": priority, "category": "RMM", "ticket_type": "incident", "tags": gorm.Expr("?::jsonb", `["rmm","flow"]`), "version": 1, "author": "system:flow", "portal_client_id": target.ClientID, "portal_visible": false, "created_at": now, "updated_at": now}
	if err := tx.Table("go_service_record").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(record).Error; err != nil {
		return 0, err
	}
	id := int64(checkResultInt(record["id"]))
	if err := serviceAutoAssign(tx, id, "flow"); err != nil {
		return 0, err
	}
	if event.AlertID != 0 && w.Trigger == "alarm" {
		if err := tx.Exec("INSERT INTO go_service_rmm_ticket(alert_id,record_id) VALUES(?,?)", event.AlertID, id).Error; err != nil {
			return 0, err
		}
	}
	return id, audit.Write(tx, audit.Entry{Username: "system:flow", ObjectType: "service_desk", Action: "add", Message: "Flow created internal ticket", AfterValue: map[string]any{"id": id, "run_id": w.ID, "agent_id": target.ID}})
}

func (s *Server) flowNotification(tx *gorm.DB, w flowWork, n FlowNode) (func(context.Context) error, error) {
	body := fmt.Sprintf("%s\nFlow #%d · Lauf #%d · %s", flowText(n.Config, "message"), w.FlowID, w.ID, w.AgentID)
	if n.Config["channel"] == "email" {
		if !s.EmailDeliveriesEnabled {
			return nil, errors.New("E-Mail-Zustellung ist deaktiviert.")
		}
		core, err := readCore(tx, false)
		if err != nil {
			return nil, errors.New("E-Mail-Konfiguration fehlt.")
		}
		settings := coreMailSettings(core)
		if !settings.Configured() || len(settings.Recipients) == 0 {
			return nil, errors.New("E-Mail-Empfänger oder Versandkonto fehlt.")
		}
		return func(ctx context.Context) error {
			return mailer.Send(ctx, settings, mailer.Message{Subject: "QDT RMM · Flow-Benachrichtigung", Body: body})
		}, nil
	}
	if !s.MatrixDeliveriesEnabled {
		return nil, errors.New("Matrix-Zustellung ist deaktiviert.")
	}
	var channel matrixChannelRow
	if err := tx.Table("alerts_matrixchannel").Where("id=? AND enabled", checkResultInt(n.Config["channel_id"])).Take(&channel).Error; err != nil || validateMatrixDestination(channel.Homeserver, channel.RoomID) != "" {
		return nil, errors.New("Matrix-Kanal ist nicht verfügbar.")
	}
	var tokens []string
	if err := tx.Table("core_globalkvstore").Where("name=?", channel.TokenKey).Limit(2).Pluck("value", &tokens).Error; err != nil || len(tokens) != 1 || strings.TrimSpace(tokens[0]) == "" {
		return nil, errors.New("Matrix-Zugang fehlt.")
	}
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		return sendMatrixMessage(ctx, http.DefaultClient, channel.Homeserver, channel.RoomID, strings.TrimSpace(tokens[0]), body, fmt.Sprintf("flow-%d-%s", w.ID, n.ID))
	}, nil
}
