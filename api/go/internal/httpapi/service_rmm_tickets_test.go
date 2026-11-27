package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestServiceRMMTicketOptIn(t *testing.T) {
	if err := syncServiceRMMTicket(nil, 1, nil, nil, "check", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"check", "task", "agent"} {
		value, problem := alertTemplateParsers()[kind+"_create_ticket"](json.RawMessage(`true`))
		if problem != nil || value != true || alertTemplateModel.defaults[kind+"_create_ticket"] != false {
			t.Fatal("ticket automation must require explicit opt-in", kind, problem)
		}
	}
	value := serviceRMMText(strings.Repeat("ä", 201)+"\x00", 200)
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) != 200 || strings.ContainsRune(value, 0) || !strings.HasSuffix(value, "…") {
		t.Fatal("unsafe or broken ticket text")
	}
}

func testServiceRMMTicketsPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	var agentID int64
	if err := tx.Table("agents_agent").Select("id").Where("agent_id='context-agent-31'").Scan(&agentID).Error; err != nil || agentID == 0 {
		t.Fatal("missing RMM fixture", err)
	}
	agent, err := readRow(tx, "agents_agent", agentID, false)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO checks_check(id,agent_id,check_type,disk,run_interval,overridden_by_policy,email_alert,text_alert,dashboard_alert,fails_b4_alert,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy,error_threshold,warning_threshold,alert_severity)
 VALUES(8991,?,'diskspace','C:',120,false,false,false,false,2,false,false,false,10,20,'warning')`, agentID)
	exec(`INSERT INTO checks_checkresult(agent_id,assigned_check_id,status,fail_count,more_info) VALUES(?,8991,'failing',2,'C: only 1 GB / 1% free')`, agentID)
	template := map[string]any{"check_create_ticket": true, "task_create_ticket": true, "agent_create_ticket": true}
	now := time.Now().UTC()
	createAlert := func(check any, kind string) int64 {
		t.Helper()
		row := map[string]any{"agent_id": agentID, "assigned_check_id": check, "alert_type": kind, "message": "Fixture disk full", "severity": "error", "alert_time": now, "resolved": false, "snoozed": false, "hidden": true}
		if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
			t.Fatal(err)
		}
		return int64(checkResultInt(row["id"]))
	}
	id := createAlert(8991, "check")
	sync := func(id int64, kind string) {
		t.Helper()
		if err := syncServiceRMMTicket(tx, id, agent, template, kind, now); err != nil {
			t.Fatal(err)
		}
	}
	sync(id, "check")
	sync(id, "check")
	var record serviceRecord
	if err := tx.Table("go_service_record r").Select("r.*").Joins("JOIN go_service_rmm_ticket l ON l.record_id=r.id").Where("l.alert_id=?", id).Take(&record).Error; err != nil {
		t.Fatal(err)
	}
	if record.PortalVisible || record.RequesterID != nil || record.PortalClientID == nil || *record.PortalClientID != 31 || record.SiteID != 31 || record.AgentID == nil || *record.AgentID != agentID || record.Priority != "high" || record.TicketType != "incident" || !strings.Contains(record.Title, "Festplattenspeicher") || !strings.Contains(record.Body, "1 GB") || !strings.Contains(record.Body, "Context customer") {
		t.Fatalf("incorrect incident or customer association: %+v", record)
	}
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", record.ID)
	sync(id, "check")
	exec("UPDATE alerts_alert SET resolved=true,resolved_on=? WHERE id=?", now, id)
	sync(id, "check")
	sync(id, "check")
	var comments int64
	if err := tx.Table("go_service_comment").Where("record_id=? AND source='rmm' AND NOT public", record.ID).Count(&comments).Error; err != nil || comments != 1 {
		t.Fatal("recovery missing or duplicated", comments, err)
	}
	if err := tx.Table("go_service_record").Where("id=?", record.ID).Take(&record).Error; err != nil || record.Status != "closed" || record.Version != 2 {
		t.Fatal("automation changed technician status or lost version", record, err)
	}
	newID := createAlert(8991, "check")
	agent["maintenance_mode"] = true
	sync(newID, "check")
	agent["maintenance_mode"] = false
	exec("UPDATE alerts_alert SET snoozed=true WHERE id=?", newID)
	sync(newID, "check")
	var links int64
	if err := tx.Table("go_service_rmm_ticket").Where("alert_id=?", newID).Count(&links).Error; err != nil || links != 0 {
		t.Fatal("maintenance or snooze bypass", err)
	}
	exec("UPDATE alerts_alert SET snoozed=false WHERE id=?", newID)
	sync(newID, "check")
	if err := tx.Table("go_service_rmm_ticket").Where("alert_id IN ?", []int64{id, newID}).Count(&links).Error; err != nil || links != 2 {
		t.Fatal("new incident not created or duplicate generated", links, err)
	}
	// A script deliberately requests attention by failing its configured check.
	exec("UPDATE checks_check SET check_type='script' WHERE id=8991")
	exec("UPDATE checks_checkresult SET stdout='Manual intervention required',stderr='',retcode=42 WHERE assigned_check_id=8991 AND agent_id=?", agentID)
	scriptID := createAlert(8991, "check")
	sync(scriptID, "check")
	var body string
	if err := tx.Raw("SELECT r.body FROM go_service_record r JOIN go_service_rmm_ticket l ON l.record_id=r.id WHERE l.alert_id=?", scriptID).Scan(&body).Error; err != nil || !strings.Contains(body, "Manual intervention required") || !strings.Contains(body, "42") {
		t.Fatal("script evidence missing", body, err)
	}
	availabilityID := createAlert(nil, "availability")
	sync(availabilityID, "agent")
	agent["id"] = agentID + 100000
	if err := syncServiceRMMTicket(tx, availabilityID, agent, template, "agent", now); err == nil {
		t.Fatal("accepted an alert from another agent")
	}
}
