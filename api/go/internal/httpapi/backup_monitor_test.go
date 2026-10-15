package httpapi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBackupMonitorProblem(t *testing.T) {
	now := time.Date(2026, 10, 4, 12, 20, 0, 0, time.UTC)
	recent := now.Add(-20 * time.Minute)
	base := backupMonitorState{Schedule: "hourly", UpdatedAt: now.Add(-48 * time.Hour), LastScheduled: &recent, LastSuccess: &recent}
	for _, tc := range []struct {
		name   string
		change func(*backupMonitorState)
		want   string
	}{
		{"healthy", func(*backupMonitorState) {}, ""},
		{"missing start", func(p *backupMonitorState) { p.LastScheduled = nil }, "warning"},
		{"no successful backup", func(p *backupMonitorState) { p.LastSuccess = nil }, "error"},
		{"queued", func(p *backupMonitorState) { p.QueuedLate = true }, "error"},
		{"running", func(p *backupMonitorState) { p.RunningLate = true }, "error"},
		{"failed", func(p *backupMonitorState) { p.TerminalHealth = "failed" }, "error"},
		{"warning", func(p *backupMonitorState) { p.TerminalHealth = "warning" }, "warning"},
		{"verification", func(p *backupMonitorState) { p.VerificationFailed = true }, "error"},
		{"bad schedule", func(p *backupMonitorState) { p.Schedule = "bad" }, "error"},
		{"manual", func(p *backupMonitorState) { p.Schedule = ""; p.LastSuccess = nil; p.LastScheduled = nil }, ""},
		{"new profile", func(p *backupMonitorState) { p.UpdatedAt = now; p.LastSuccess = nil; p.LastScheduled = nil }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.change(&p)
			got, _ := backupMonitorProblem(p, now, 24*time.Hour)
			if got != tc.want {
				t.Fatalf("%s want %s", got, tc.want)
			}
		})
	}
}

func TestBackupMonitorPostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	tx := db.Begin()
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("backup_monitor_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE accounts_user(id bigint PRIMARY KEY);
 CREATE TABLE clients_client(id bigint PRIMARY KEY,name text,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int);
 CREATE TABLE clients_site(id bigint PRIMARY KEY,client_id bigint,name text,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int);
 CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint,plat text,monitoring_type text,policy_id int,block_policy_inheritance bool,maintenance_mode bool);
 CREATE TABLE core_coresettings(id int PRIMARY KEY,server_policy_id int,workstation_policy_id int);
 INSERT INTO core_coresettings VALUES(1,NULL,NULL);
 INSERT INTO clients_client VALUES(1,'Client',false,NULL,NULL),(2,'Other',false,NULL,NULL);
 INSERT INTO clients_site VALUES(1,1,'Site',false,NULL,NULL),(2,2,'Other',false,NULL,NULL);
 INSERT INTO agents_agent VALUES(1,'agent-one','Host',1,'linux','server',NULL,false,false);
 CREATE TABLE alerts_alert(id bigserial PRIMARY KEY,agent_id bigint,alert_type text,message text,alert_time timestamptz,severity text,hidden bool,resolved bool,snoozed bool,resolved_on timestamptz);
 CREATE TABLE alerts_matrixchannel(id int PRIMARY KEY,name text,homeserver text,room_id text,token_key text,enabled bool,severities jsonb,send_resolved bool);
 CREATE TABLE agents_agent_matrix_channels(agent_id bigint,matrixchannel_id int);
 CREATE TABLE alerts_alerttemplate_matrix_channels(alerttemplate_id int,matrixchannel_id int);
 CREATE TABLE alerts_matrixdelivery(id serial PRIMARY KEY,channel_id int,alert_id bigint,event text,transaction_id uuid UNIQUE,body text,last_error text,UNIQUE(channel_id,alert_id,event));
 INSERT INTO alerts_matrixchannel VALUES(1,'Test','https://matrix.invalid','!test:invalid','bot',true,'["warning","error"]',true);
 INSERT INTO agents_agent_matrix_channels VALUES(1,1);`)
	for _, name := range []string{"004_matrix_delivery_queue.sql", "012_backup.sql", "013_backup_chunk_limit.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql", "016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql", "019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql", "026_backup_verification.sql", "029_backup_monitor.sql"} {
		data, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	now := time.Now().UTC().Truncate(time.Hour).Add(20 * time.Minute)
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,repo_id,name,schedule,updated_at) VALUES(1,1,'00000000-0000-0000-0000-000000000001','Daily','hourly',?)`, now.Add(-48*time.Hour))
	s := &Server{DB: tx, MatrixDeliveriesEnabled: true, AgentAPIURL: "https://api.invalid"}
	monitor := func(at time.Time, dry bool) BackupMonitorStats {
		t.Helper()
		stats, err := s.MonitorBackups(context.Background(), at, 24*time.Hour, dry)
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	count := func(table string, want int64) {
		t.Helper()
		var n int64
		if err := tx.Table(table).Count(&n).Error; err != nil || n != want {
			t.Fatalf("%s=%d want %d err=%v", table, n, want, err)
		}
	}
	if stats := monitor(now, true); stats.Created != 1 {
		t.Fatalf("dry run missed incident: %+v", stats)
	}
	count("alerts_alert", 0)
	if monitor(now, false).Created != 1 {
		t.Fatal("incident not created")
	}
	monitor(now, false)
	count("alerts_alert", 1)
	count("qdt_matrix_delivery_queue", 1)
	// Starting work is not recovery.
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,trigger,created_at) VALUES(1,1,1,'running','scheduled',?)`, now)
	monitor(now.Add(time.Minute), false)
	count("qdt_matrix_delivery_queue", 1)
	exec("UPDATE qdt_backup_run SET status='success',finished_at=? WHERE id=1", now.Add(2*time.Minute))
	if monitor(now.Add(3*time.Minute), false).Resolved != 1 {
		t.Fatal("successful recovery not resolved")
	}
	count("qdt_matrix_delivery_queue", 2)
	monitor(now.Add(4*time.Minute), false)
	count("qdt_matrix_delivery_queue", 2)
	// New failure creates a new episode, maintenance suppresses it.
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,created_at,finished_at) VALUES(2,1,1,'failed',?,?)`, now.Add(5*time.Minute), now.Add(5*time.Minute))
	exec("UPDATE agents_agent SET maintenance_mode=true")
	if monitor(now.Add(6*time.Minute), false).Created != 0 {
		t.Fatal("maintenance notified")
	}
	exec("UPDATE agents_agent SET maintenance_mode=false")
	if monitor(now.Add(6*time.Minute), false).Created != 1 {
		t.Fatal("new failure not notified")
	}
	count("alerts_alert", 2)
	count("qdt_matrix_delivery_queue", 3)
	// Pending destinations and dashboard reads retain original ownership after an agent move.
	exec("UPDATE agents_agent SET site_id=2")
	exec("UPDATE alerts_alert SET alert_type='custom' WHERE id=2")
	if valid, err := backupMatrixContextValid(tx, 2); err != nil || valid {
		t.Fatal("moved agent leaked Matrix context", err)
	}
	scoped, err := restrictSNMPAlertOrigins(tx, tx.Table("alerts_alert a"), "a.id", tx.Table("clients_site").Select("id").Where("id=2"))
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := scoped.Count(&n).Error; err != nil || n != 0 {
		t.Fatal("moved agent leaked alert", err)
	}
	exec("UPDATE agents_agent SET site_id=1")
	exec("UPDATE alerts_alert SET alert_type='backup' WHERE id=2")
	// Cross-client moves archive profiles by design; explicitly restore this fixture.
	exec("UPDATE qdt_backup_profile SET agent_id=1,enabled=true,archived_at=NULL")
	exec("UPDATE qdt_backup_run SET agent_id=1")
	// Expired verifications become terminal. Later callbacks cannot revive them.
	exec(`INSERT INTO qdt_backup_restore(run_id,agent_id,operation,created_at,updated_at) VALUES(1,1,'verify',?,?)`, now.Add(-25*time.Hour), now.Add(-25*time.Hour))
	if stats := monitor(now, false); stats.ExpiredVerifications != 1 {
		t.Fatalf("stale verification not expired: %+v", stats)
	}
	var status string
	tx.Table("qdt_backup_restore").Select("status").Limit(1).Scan(&status)
	if status != "failed" {
		t.Fatal(status)
	}
	// Exercise real claim SQL with fake agent boundaries: no network or files.
	exec("UPDATE qdt_backup_restore SET status='success',updated_at=?", now.Add(-8*24*time.Hour))
	exec("UPDATE qdt_backup_run SET status='success',finished_at=? WHERE id=2", now)
	published := 0
	capable := func(context.Context, string) bool { return true }
	publish := func(_ context.Context, agent string, payload map[string]any) error {
		published++
		if agent != "agent-one" || payload["func"] != "backup_verify" || payload["restore_id"] == nil || !strings.HasPrefix(payload["manifest_url"].(string), "https://api.invalid/qdt_backup/agent/access/") {
			t.Fatal("wrong payload", payload)
		}
		return errors.New("ambiguous timeout")
	}
	schedule := func(dry bool) BackupVerifyStats {
		t.Helper()
		stats, err := s.scheduleBackupVerifications(context.Background(), now, 168*time.Hour, 1, dry, capable, publish)
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	if schedule(true).Eligible != 1 {
		t.Fatal("dry run missing eligible verification")
	}
	if published != 0 {
		t.Fatal("dry run published")
	}
	if schedule(false).Uncertain != 1 {
		t.Fatal("ambiguous result not retained")
	}
	if schedule(false).Eligible != 0 || published != 1 {
		t.Fatal("active claim replayed")
	}
	exec("UPDATE qdt_backup_restore SET status='success',updated_at=?", now)
	if schedule(false).Eligible != 0 {
		t.Fatal("verified profile repeated before interval")
	}
	exec(`INSERT INTO qdt_backup_replica(run_id,agent_id,repo_id,path,status) VALUES(2,1,'00000000-0000-0000-0000-000000000001','/test','success')`)
	capable = func(context.Context, string) bool { return false }
	if schedule(false).Eligible != 0 {
		t.Fatal("unsupported agent received verification")
	}
	capable = func(context.Context, string) bool { return true }
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id,status) VALUES(3,1,1,'running')`)
	if schedule(false).Eligible != 0 {
		t.Fatal("verification started during backup")
	}
	exec("UPDATE qdt_backup_run SET status='canceled' WHERE id=3")
	if schedule(false).Uncertain != 1 {
		t.Fatal("replica not scheduled independently")
	}
	var source string
	if err := tx.Table("qdt_backup_access").Select("source").Where("run_id=2 AND source='replica'").Scan(&source).Error; err != nil || source != "replica" {
		t.Fatal("replica claim uses wrong copy", err)
	}
	exec("UPDATE qdt_backup_profile SET enabled=false")
	before := monitor(now, false)
	if before.Resolved != 0 {
		t.Fatal("disabled profile produced false recovery")
	}
	count("qdt_matrix_delivery_queue", 3)
	// Keep historical customer ownership even after a profile is removed.
	exec("UPDATE alerts_alert SET alert_type='custom' WHERE id=2")
	exec("DELETE FROM qdt_backup_profile WHERE id=1")
	if valid, err := backupMatrixContextValid(tx, 2); err != nil || valid {
		t.Fatal("deleted profile retained a live Matrix destination", err)
	}
	if err := scoped.Count(&n).Error; err != nil || n != 0 {
		t.Fatal("deleted profile lost historical customer scope", err)
	}
}
