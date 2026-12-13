package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/sensors"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Ingest, debounce, hourly aggregate, events, alert open/resolve and retention
// against the real migration.
func TestSensorIngestAndAlertsPostgres(t *testing.T) {
	tx, exec := sensorTestTx(t)
	if err := tx.Exec(`INSERT INTO go_automation_flow_run(trigger) VALUES('sensor')`).Error; err != nil {
		t.Fatalf("sensor flow trigger not allowed: %v", err)
	}
	ctx := context.Background()
	t0 := time.Now().UTC().Truncate(time.Hour).Add(-50 * time.Minute)
	ingest := func(at time.Time, c, d float64, wantEvents int) {
		t.Helper()
		rep := sensors.Report{AgentID: "agent-sensors-test-abcdefgh", CollectedAt: at, Readings: []sensors.Reading{
			{Sensor: "disk_usage", Subject: "C:", Metric: "used_percent", Value: &c, Unit: "%", State: "ok", Message: fmt.Sprintf("C: zu %.0f %% belegt", c)},
			{Sensor: "disk_usage", Subject: "D:", Metric: "used_percent", Value: &d, Unit: "%", State: "ok"},
			{Sensor: "disk_health", Subject: "Disk 0", Metric: "health", Text: "PASSED", State: "ok", Attrs: map[string]string{"model": "Samsung"}},
		}}
		events, err := sensors.Ingest(ctx, tx, 3, rep)
		if err != nil || events != wantEvents {
			t.Fatalf("ingest at %s: events %d err %v, want %d", at, events, err, wantEvents)
		}
	}
	state := func(subject string) (s string, alert *int64) {
		t.Helper()
		var row struct {
			State   string
			AlertID *int64
		}
		if err := tx.Raw("SELECT state,alert_id FROM qdt_sensor_latest WHERE agent_id=3 AND sensor='disk_usage' AND subject=?", subject).Scan(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.State, row.AlertID
	}
	s := &Server{DB: tx, Logger: slog.Default()}
	ingest(t0, 96, 96, 0)
	if st, _ := state("C:"); st != "unknown" {
		t.Fatalf("first critical reading must stay pending, got %s", st)
	}
	ingest(t0.Add(5*time.Minute), 97, 96, 1)
	if c, _ := state("C:"); c != "critical" {
		t.Fatalf("C: %s, want critical after two readings", c)
	}
	if d, _ := state("D:"); d != "ok" {
		t.Fatalf("D: %s, the device threshold must win", d)
	}
	var hourly struct {
		Min, Max, Avg float64
		Samples       int
	}
	if err := tx.Raw("SELECT min,max,avg,samples FROM qdt_sensor_hourly WHERE agent_id=3 AND subject='C:' AND hour=?", t0.Truncate(time.Hour)).Scan(&hourly).Error; err != nil {
		t.Fatal(err)
	}
	if hourly.Samples != 2 || hourly.Min != 96 || hourly.Max != 97 || hourly.Avg != 96.5 {
		t.Fatalf("hourly aggregate %+v", hourly)
	}
	var textual int64
	tx.Raw("SELECT count(*) FROM qdt_sensor_hourly WHERE metric='health'").Scan(&textual)
	if textual != 0 {
		t.Fatal("textual readings must not be aggregated")
	}
	if err := s.dispatchSensorEvents(ctx); err != nil {
		t.Fatal(err)
	}
	_, alertID := state("C:")
	if alertID == nil {
		t.Fatal("critical sensor must open an alert")
	}
	var alert struct {
		AlertType, Severity, Message string
		Resolved, Hidden             bool
	}
	tx.Raw("SELECT alert_type,severity,message,resolved,hidden FROM alerts_alert WHERE id=?", *alertID).Scan(&alert)
	if alert.AlertType != "sensor" || alert.Severity != "error" || alert.Resolved || alert.Hidden || alert.Message != "PC01 · Sensor disk_usage C:: C: zu 97 % belegt" {
		t.Fatalf("alert %+v", alert)
	}
	var pending int64
	tx.Raw("SELECT count(*) FROM qdt_sensor_event WHERE NOT dispatched").Scan(&pending)
	if pending != 0 {
		t.Fatal("event not marked dispatched")
	}
	// Recovery also needs two readings, then resolves the same alert.
	ingest(t0.Add(10*time.Minute), 40, 96, 0)
	ingest(t0.Add(15*time.Minute), 41, 96, 1)
	if err := s.dispatchSensorEvents(ctx); err != nil {
		t.Fatal(err)
	}
	if st, link := state("C:"); st != "ok" || link != nil {
		t.Fatalf("after recovery: %s %v", st, link)
	}
	var resolved bool
	tx.Raw("SELECT resolved FROM alerts_alert WHERE id=?", *alertID).Scan(&resolved)
	var events []struct{ FromState, ToState string }
	tx.Raw("SELECT from_state,to_state FROM qdt_sensor_event ORDER BY id").Scan(&events)
	if !resolved || len(events) != 2 || events[0].FromState != "unknown" || events[0].ToState != "critical" || events[1].ToState != "ok" {
		t.Fatalf("resolved %v events %+v", resolved, events)
	}

	// Retention: hourly 90 days, events 180 days, unreported readings 30 days (alert resolved).
	now := time.Now().UTC()
	exec(`INSERT INTO alerts_alert(id,agent_id,alert_type,resolved,snoozed,hidden) VALUES(900,3,'sensor',false,false,false)`)
	exec(`INSERT INTO qdt_sensor_latest(agent_id,sensor,subject,metric,state,agent_state,updated_at,alert_id) VALUES(3,'fan','Old Fan','rpm','critical','critical',?,900)`, now.AddDate(0, 0, -31))
	exec(`INSERT INTO qdt_sensor_hourly(agent_id,sensor,subject,metric,hour,min,max,avg,samples) VALUES(3,'cpu','','usage_percent',?,1,1,1,1)`, now.AddDate(0, 0, -91))
	exec(`INSERT INTO qdt_sensor_event(agent_id,sensor,metric,from_state,to_state,at,dispatched) VALUES(3,'cpu','usage_percent','ok','warning',?,true)`, now.AddDate(0, 0, -181))
	removed, err := sensors.Prune(ctx, tx, now)
	if err != nil || removed != 3 {
		t.Fatalf("prune removed %d err %v", removed, err)
	}
	tx.Raw("SELECT resolved FROM alerts_alert WHERE id=900").Scan(&resolved)
	if !resolved {
		t.Fatal("alert of a pruned reading must be resolved")
	}
	var left int64
	tx.Raw("SELECT count(*) FROM qdt_sensor_latest WHERE agent_id=3").Scan(&left)
	if left != 3 {
		t.Fatalf("current readings pruned: %d left", left)
	}
}

func sensorTestTx(t *testing.T) (*gorm.DB, func(string, ...any)) {
	t.Helper()
	dsn := os.Getenv("TRMM_SIEM_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_SIEM_TEST_POSTGRES to a disposable local PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() { tx.Rollback() })
	var migration []byte
	for _, name := range []string{"141_agent_sensors.sql", "142_sensor_rules_probes.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		migration = append(append(migration, raw...), '\n')
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	nonce := time.Now().UnixNano()
	for _, statement := range []string{
		fmt.Sprintf("CREATE SCHEMA sensors_%d", nonce),
		fmt.Sprintf("SET LOCAL search_path TO sensors_%d", nonce),
		`CREATE TABLE clients_client(id bigint PRIMARY KEY, name text, block_policy_inheritance bool DEFAULT false,
			server_policy_id bigint, workstation_policy_id bigint, alert_template_id bigint)`,
		`CREATE TABLE clients_site(id bigint PRIMARY KEY, client_id bigint, name text, block_policy_inheritance bool DEFAULT false,
			server_policy_id bigint, workstation_policy_id bigint, alert_template_id bigint)`,
		`CREATE TABLE agents_agent(id integer PRIMARY KEY, agent_id text, hostname text, site_id bigint, plat text,
			monitoring_type text, policy_id bigint, maintenance_mode bool DEFAULT false, block_policy_inheritance bool DEFAULT false)`,
		`CREATE TABLE core_coresettings(id bigint PRIMARY KEY, server_policy_id bigint, workstation_policy_id bigint, alert_template_id bigint, default_time_zone text DEFAULT 'Europe/Berlin')`,
		`CREATE TABLE accounts_role(id bigint PRIMARY KEY, name text, is_superuser bool DEFAULT false)`,
		`CREATE TABLE accounts_user(id bigint PRIMARY KEY, username text, email text, role_id bigint, is_active bool DEFAULT true, is_superuser bool DEFAULT false, is_installer_user bool DEFAULT false, agent_id integer)`,
		`CREATE TABLE agents_pushtoken(id bigint PRIMARY KEY, user_id bigint)`,
		`CREATE TABLE qdt_push_delivery_queue(alert_id integer, token_id bigint, user_id bigint, site_id bigint, PRIMARY KEY(alert_id,token_id))`,
		`CREATE TABLE alerts_alert(id serial PRIMARY KEY, agent_id integer, alert_type text, message text, alert_time timestamptz,
			severity text, hidden bool, resolved bool, resolved_on timestamptz, snoozed bool, snooze_until timestamptz)`,
		`CREATE TABLE go_automation_flow_run(id bigserial PRIMARY KEY, trigger text NOT NULL CHECK (trigger IN ('manual','schedule','alarm','webhook')))`,
		string(migration),
		`INSERT INTO clients_client(id,name) VALUES(1,'Kunde')`,
		`INSERT INTO clients_site(id,client_id,name) VALUES(2,1,'Standort')`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id,plat,monitoring_type) VALUES(3,'agent-sensors-test-abcdefgh','PC01',2,'windows','workstation')`,
		`INSERT INTO core_coresettings(id) VALUES(1)`,
		// Device threshold beats the seeded global one for D: only.
		`INSERT INTO qdt_sensor_threshold(scope,scope_id,sensor,metric,subject_pattern,warning,critical) VALUES('agent',3,'disk_usage','used_percent','D:',99,100)`,
	} {
		exec(statement)
	}
	return tx, exec
}
