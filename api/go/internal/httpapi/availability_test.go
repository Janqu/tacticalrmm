package httpapi

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAvailabilityEmail(t *testing.T) {
	now := time.Now().UTC()
	m := alertMailContext{prefix: "agent", agent: map[string]any{"hostname": "host", "overdue_email_alert": true}, source: map[string]any{"email_alert": true}, alert: map[string]any{"severity": "error", "resolved": false}, template: map[string]any{}, core: map[string]any{"smtp_host": "localhost", "smtp_port": 25, "smtp_from_email": "test@example.com"}}
	if !m.allowed(false, now) {
		t.Fatal("outage rejected")
	}
	m.alert["email_sent"] = now.Add(-24 * time.Hour).Format(time.RFC3339Nano)
	m.template["agent_periodic_alert_days"] = 1
	if m.allowed(false, now) {
		t.Fatal("period boundary sent early")
	}
	if !m.allowed(false, now.Add(time.Second)) {
		t.Fatal("periodic agent reminder not due")
	}
	delete(m.alert, "email_sent")
	message := availabilityMailMessage(m, "Client", "Site", false)
	if message.Subject != "Client, Site, host - data overdue" || message.Body != "Data has not been received from client Client, site Site, agent host within the expected time." {
		t.Fatalf("%+v", message)
	}
	m.alert["resolved"] = true
	if !m.allowed(true, now) {
		t.Fatal("agent recovery flag ignored")
	}
	message = availabilityMailMessage(m, "Client", "Site", true)
	if message.Subject != "Client, Site, host - data received" || message.Body != "Data has been received from client Client, site Site, agent host after an interruption in data transmission." {
		t.Fatalf("%+v", message)
	}
	m.agent["overdue_email_alert"] = false
	if m.allowed(true, now) {
		t.Fatal("unconfigured recovery accepted")
	}
	m.template["agent_email_on_resolved"] = true
	if !m.allowed(true, now) {
		t.Fatal("template recovery ignored")
	}
	m.template["id"] = 1
	m.alert["severity"] = "warning"
	m.core["notify_on_warning_alerts"] = true
	if m.allowed(true, now) {
		t.Fatal("template allowed non-error availability")
	}
	m.alert["severity"] = "error"
	m.alert["snoozed"] = true
	if m.allowed(true, now) {
		t.Fatal("snoozed alert sent")
	}
}

func TestAvailabilityTransitions(t *testing.T) {
	if os.Getenv("TRMM_AVAILABILITY_DB_TEST") != "1" {
		t.Skip("isolated PostgreSQL test opt-in")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("availability_test_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	for _, q := range []string{
		`CREATE TABLE clients_client(id int,name text,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE clients_site(id int,name text,client_id int,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE agents_agent(id int,agent_id text,hostname text,site_id int,plat text,monitoring_type text,policy_id int,block_policy_inheritance bool,maintenance_mode bool,last_seen timestamptz,offline_time int,overdue_time int,version text,overdue_email_alert bool,overdue_text_alert bool,overdue_dashboard_alert bool)`,
		`CREATE TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int,smtp_host text,smtp_port int,smtp_from_email text,smtp_requires_auth bool)`,
		`CREATE TABLE alerts_alert(id serial PRIMARY KEY,agent_id int,alert_type text,alert_time timestamptz,severity text,message text,snoozed bool,snooze_until timestamptz,resolved bool,resolved_on timestamptz,hidden bool,email_sent timestamptz,resolved_email_sent timestamptz)`,
		`CREATE TABLE alerts_matrixchannel(id int,name text,homeserver text,room_id text,token_key text,enabled bool,severities jsonb,send_resolved bool)`,
		`CREATE TABLE alerts_alerttemplate_matrix_channels(alerttemplate_id int,matrixchannel_id int)`,
		`CREATE TABLE agents_agent_matrix_channels(agent_id int,matrixchannel_id int)`,
		`CREATE TABLE alerts_matrixdelivery(id serial PRIMARY KEY,channel_id int,alert_id int,event text,transaction_id uuid UNIQUE,body text,sent_at timestamptz,last_error text,UNIQUE(channel_id,alert_id,event))`,
		`INSERT INTO clients_client VALUES(1,'Client',false,NULL,NULL)`,
		`INSERT INTO clients_site VALUES(1,'Site',1,false,NULL,NULL)`,
		`INSERT INTO core_coresettings VALUES(1,NULL,NULL,'localhost',25,'test@example.com',false)`,
		`INSERT INTO alerts_matrixchannel VALUES(1,'Test','https://example.invalid','!room:test','test-token',true,'["error"]',true)`,
	} {
		exec(q)
	}
	for _, path := range []string{"../../migrations/004_matrix_delivery_queue.sql", "../../migrations/006_email_delivery_queue.sql"} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(body))
	}
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	add := func(id int, seen any, maintenance bool, version string) {
		exec(`INSERT INTO agents_agent VALUES(?,?,?,1,'linux','server',NULL,false,?,?,5,30,?,true,false,true)`, id, fmt.Sprintf("agent-%d", id), fmt.Sprintf("host-%d", id), maintenance, seen, version)
	}
	add(1, now.Add(-31*time.Minute), false, "2.0.0")
	add(2, nil, false, "2.0.0")
	add(3, now.Add(-10*time.Minute), false, "2.0.0")
	add(4, now.Add(-30*time.Minute), false, "2.0.0")
	add(5, now.Add(-31*time.Minute), true, "2.0.0")
	exec(`INSERT INTO agents_agent_matrix_channels VALUES(1,1)`)
	s := &Server{DB: tx, EmailDeliveriesEnabled: true, MatrixDeliveriesEnabled: true}
	run := func(dry bool) AvailabilityStats {
		t.Helper()
		stats, err := s.ProcessAgentAvailability(context.Background(), now, dry)
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	count := func(table string, want int64) {
		t.Helper()
		var n int64
		if err := tx.Table(table).Count(&n).Error; err != nil || n != want {
			t.Fatalf("%s count %d want %d: %v", table, n, want, err)
		}
	}
	if stats := run(true); stats.Created != 1 {
		t.Fatalf("dry %+v", stats)
	}
	count("alerts_alert", 0)
	if stats := run(false); stats.Created != 1 {
		t.Fatalf("create %+v", stats)
	}
	count("qdt_email_delivery_queue", 1)
	count("qdt_matrix_delivery_queue", 1)
	if stats := run(false); stats.Created != 0 {
		t.Fatalf("repeat %+v", stats)
	}
	count("alerts_alert", 1)
	count("qdt_email_delivery_queue", 1)
	exec(`UPDATE agents_agent SET last_seen=?,version='1.5.9' WHERE id=1`, now)
	if stats := run(false); stats.Resolved != 0 {
		t.Fatalf("legacy recovery %+v", stats)
	}
	exec(`UPDATE agents_agent SET version='1.6.0rc1' WHERE id=1`)
	if stats := run(false); stats.Resolved != 0 {
		t.Fatalf("prerelease recovery %+v", stats)
	}
	exec(`UPDATE agents_agent SET version='1.6.0' WHERE id=1`)
	exec(`UPDATE alerts_alert SET snoozed=true,snooze_until=?`, now.Add(time.Hour))
	if stats := run(false); stats.Resolved != 1 {
		t.Fatalf("recovery %+v", stats)
	}
	count("qdt_email_delivery_queue", 2)
	count("qdt_matrix_delivery_queue", 2)
	var resolved bool
	if err := tx.Raw(`SELECT resolved AND NOT snoozed AND snooze_until IS NULL FROM alerts_alert`).Scan(&resolved).Error; err != nil || !resolved {
		t.Fatal("resolution failed", err)
	}
	exec(`UPDATE agents_agent SET last_seen=? WHERE id=1`, now.Add(-time.Hour))
	if stats := run(false); stats.Created != 1 {
		t.Fatalf("new outage %+v", stats)
	}
	exec(`INSERT INTO alerts_alert(agent_id,alert_type,resolved,snoozed,severity,hidden) VALUES(1,'availability',false,true,'warning',true)`)
	if stats := run(false); stats.Resolved != 1 {
		t.Fatalf("duplicates %+v", stats)
	}

	// A channel added during an ongoing outage must get its first failure.
	exec(`INSERT INTO alerts_matrixchannel VALUES(2,'Late','https://example.invalid','!late:test','test-token',true,'["error"]',true)`)
	exec(`INSERT INTO agents_agent_matrix_channels VALUES(1,2)`)
	exec(`UPDATE alerts_alert SET snoozed=false WHERE resolved=false`)
	run(false)
	var late int64
	if err := tx.Table("alerts_matrixdelivery").Where("channel_id=2").Count(&late).Error; err != nil || late != 1 {
		t.Fatal("late channel not queued", late, err)
	}
	// A recovery-only action still needs a hidden failure alert to resolve later.
	exec(`ALTER TABLE clients_site ADD COLUMN alert_template_id int`)
	exec(`CREATE TABLE alerts_alerttemplate(id int,is_active bool,exclude_servers bool,exclude_workstations bool,agent_script_actions bool,resolved_action_id int)`)
	exec(`CREATE TABLE alerts_alerttemplate_excluded_agents(alerttemplate_id int,agent_id int)`)
	exec(`CREATE TABLE alerts_alerttemplate_excluded_sites(alerttemplate_id int,site_id int)`)
	exec(`CREATE TABLE alerts_alerttemplate_excluded_clients(alerttemplate_id int,client_id int)`)
	exec(`INSERT INTO alerts_alerttemplate VALUES(1,true,false,false,true,123)`)
	exec(`UPDATE clients_site SET alert_template_id=1`)
	add(6, now.Add(-time.Hour), false, "2.0.0")
	exec(`UPDATE agents_agent SET overdue_email_alert=false,overdue_dashboard_alert=false WHERE id=6`)
	if stats := run(false); stats.Created != 1 || stats.Limited < 1 {
		t.Fatalf("recovery-only action %+v", stats)
	}
	var hidden bool
	if err := tx.Table("alerts_alert").Select("hidden").Where("agent_id=6 AND resolved=false").Scan(&hidden).Error; err != nil || !hidden {
		t.Fatal("missing hidden action alert", err)
	}
	exec(`UPDATE clients_site SET alert_template_id=NULL`)
	// Enqueue failure rolls back the alert transition too.
	exec(`UPDATE alerts_alert SET resolved=true`)
	exec(`ALTER TABLE qdt_email_delivery_queue ADD CONSTRAINT reject_queue CHECK(false) NOT VALID`)
	if _, err := s.ProcessAgentAvailability(context.Background(), now, false); err == nil {
		t.Fatal("queue failure concealed")
	}
	var n int64
	if err := tx.Table("alerts_alert").Where("resolved=false").Count(&n).Error; err != nil || n != 0 {
		t.Fatal("failed enqueue left live alert", n, err)
	}
}
