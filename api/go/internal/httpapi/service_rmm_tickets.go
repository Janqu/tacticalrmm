package httpapi

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func serviceRMMText(value string, limit int) string {
	value = strings.ReplaceAll(strings.ToValidUTF8(value, "�"), "\x00", "")
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return value
}

type serviceRMMResult struct {
	CheckType, Disk, Name, MoreInfo, Stdout, Stderr string
	ErrorThreshold, WarningThreshold, Retcode       int
}

func serviceRMMDetails(tx *gorm.DB, alert map[string]any, agentID int64) (serviceRMMResult, error) {
	var result serviceRMMResult
	if id := checkResultInt(alert["assigned_check_id"]); id > 0 {
		err := tx.Raw(`SELECT c.check_type,c.disk,c.error_threshold,c.warning_threshold,s.name,r.more_info,r.stdout,r.stderr,r.retcode
 FROM checks_check c LEFT JOIN scripts_script s ON s.id=c.script_id
 LEFT JOIN checks_checkresult r ON r.assigned_check_id=c.id AND r.agent_id=? WHERE c.id=?`, agentID, id).Scan(&result).Error
		return result, err
	}
	if id := checkResultInt(alert["assigned_task_id"]); id > 0 {
		err := tx.Raw(`SELECT t.name,r.stdout,r.stderr,r.retcode FROM autotasks_automatedtask t
 LEFT JOIN autotasks_taskresult r ON r.task_id=t.id AND r.agent_id=? WHERE t.id=?`, agentID, id).Scan(&result).Error
		return result, err
	}
	return result, nil
}

// The caller's transaction stores the result, alert and internal ticket together.
func syncServiceRMMTicket(tx *gorm.DB, alertID int64, agent, template map[string]any, kind string, now time.Time) error {
	if template[kind+"_create_ticket"] != true || agent["maintenance_mode"] == true {
		return nil
	}
	alert, err := readRow(tx, "alerts_alert", alertID, true)
	if err != nil {
		return err
	}
	agentID := int64(checkResultInt(agent["id"]))
	if int64(checkResultInt(alert["agent_id"])) != agentID {
		return errors.New("ticket alert does not belong to its agent")
	}
	if alert["snoozed"] == true {
		return nil
	}
	var link struct {
		RecordID    *int64
		RecoveredAt *time.Time
	}
	found := tx.Table("go_service_rmm_ticket").Where("alert_id=?", alertID).Take(&link)
	if found.Error != nil && !errors.Is(found.Error, gorm.ErrRecordNotFound) {
		return found.Error
	}
	if found.Error == nil {
		if alert["resolved"] != true || link.RecoveredAt != nil {
			return nil
		}
		if link.RecordID != nil {
			comment := map[string]any{"record_id": *link.RecordID, "body": "RMM: Das Problem wird nicht mehr gemeldet. Die Prüfung ist wieder erfolgreich bzw. das Gerät wieder erreichbar. Bitte die Behebung prüfen und das Ticket abschließen.", "author": "system:rmm", "source": "rmm", "created_at": now, "public": false}
			if err := tx.Table("go_service_comment").Create(comment).Error; err != nil {
				return err
			}
			if err := tx.Table("go_service_record").Where("id=?", *link.RecordID).Updates(map[string]any{"updated_at": now, "version": gorm.Expr("version+1")}).Error; err != nil {
				return err
			}
		}
		return tx.Table("go_service_rmm_ticket").Where("alert_id=?", alertID).Update("recovered_at", now).Error
	}
	if alert["resolved"] == true {
		return nil
	}
	var context struct {
		ClientID, SiteID               int64
		ClientName, SiteName, Hostname string
	}
	if err := tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id JOIN clients_client c ON c.id=s.client_id").Where("a.id=?", agentID).
		Select("s.client_id,s.id AS site_id,c.name AS client_name,s.name AS site_name,a.hostname").Take(&context).Error; err != nil {
		return err
	}
	result, err := serviceRMMDetails(tx, alert, agentID)
	if err != nil {
		return err
	}
	title := checkResultText(alert["message"])
	if result.CheckType == "diskspace" {
		title = fmt.Sprintf("Festplattenspeicher: %s · %s", context.Hostname, result.Disk)
	}
	if strings.TrimSpace(title) == "" {
		title = "RMM-Problem: " + context.Hostname
	}
	priority := "normal"
	if alert["severity"] == "error" {
		priority = "high"
	}
	body := fmt.Sprintf("Automatisch durch RMM angelegt.\n\nKunde: %s\nStandort: %s\nGerät: %s\nAlarm: %d\nSchweregrad: %s\n\n%s", context.ClientName, context.SiteName, context.Hostname, alertID, checkResultText(alert["severity"]), checkResultText(alert["message"]))
	if result.CheckType == "diskspace" {
		body += fmt.Sprintf("\n\nLaufwerk: %s\nWarnung bei weniger als %d %% freiem Speicher; Fehler bei weniger als %d %%.", result.Disk, result.WarningThreshold, result.ErrorThreshold)
	}
	if result.MoreInfo != "" {
		body += "\n\nPrüfergebnis:\n" + serviceRMMText(result.MoreInfo, 4000)
	}
	if result.CheckType == "script" || kind == "task" {
		body += fmt.Sprintf("\n\nSkript/Aufgabe: %s\nRückgabecode: %d\n\nAusgabe:\n%s\n\nFehlerausgabe:\n%s", result.Name, result.Retcode, serviceRMMText(result.Stdout, 4000), serviceRMMText(result.Stderr, 4000))
	}
	body = serviceRMMText(body, 20000)
	record := map[string]any{"kind": "tickets", "site_id": context.SiteID, "agent_id": agentID, "title": serviceRMMText(title, 200), "body": body, "body_text": body, "body_format": "markdown", "status": "open", "priority": priority, "category": "RMM", "ticket_type": "incident", "tags": gorm.Expr("?::jsonb", `["rmm"]`), "version": 1, "author": "system:rmm", "portal_client_id": context.ClientID, "portal_visible": false, "created_at": now, "updated_at": now}
	if err := tx.Table("go_service_record").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(record).Error; err != nil {
		return err
	}
	recordID := checkResultInt(record["id"])
	if err := serviceAutoAssign(tx, int64(recordID), "rmm"); err != nil {
		return err
	}
	if err := tx.Exec("INSERT INTO go_service_rmm_ticket(alert_id,record_id) VALUES(?,?)", alertID, recordID).Error; err != nil {
		return err
	}
	return audit.Write(tx, audit.Entry{Username: "system:rmm", ObjectType: "service_desk", Action: "add", Message: "RMM incident ticket created", AfterValue: map[string]any{"id": recordID, "alert_id": alertID, "agent_id": agentID, "kind": kind}})
}
