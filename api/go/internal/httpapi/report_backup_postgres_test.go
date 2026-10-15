package httpapi

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Exercises the real query against the real migrations: column names, the
// lateral joins picking the newest success, and the scope rules.
func TestBackupReportProfilesPostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("requires disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := "backup_report_" + fmt.Sprint(time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE accounts_user(id bigint PRIMARY KEY); INSERT INTO accounts_user VALUES(1);
 CREATE TABLE clients_client(id bigint PRIMARY KEY,name text); INSERT INTO clients_client VALUES(1,'Kunde');
 CREATE TABLE clients_site(id bigint PRIMARY KEY,client_id bigint,name text); INSERT INTO clients_site VALUES(1,1,'Zentrale'),(2,1,'Aussenstelle');
 CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint);
 INSERT INTO agents_agent VALUES(1,'one','SRV01',1),(2,'two','SRV02',2);`)
	for _, name := range []string{
		"012_backup.sql", "013_backup_chunk_limit.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql",
		"016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql",
		"019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql",
		"026_backup_verification.sql",
	} {
		data, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}

	now := time.Now().UTC()
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,site_id,repo_id,name,enabled,schedule,source_hostname) VALUES
 (1,1,1,'00000000-0000-0000-0000-000000000001','Dateien',true,'',''),
 (2,NULL,1,'00000000-0000-0000-0000-000000000002','NAS',true,'','nas-alt'),
 (3,1,1,'00000000-0000-0000-0000-000000000003','Archiviert',true,'',''),
 (4,2,2,'00000000-0000-0000-0000-000000000004','Anderer Standort',true,'','')`)
	exec("UPDATE qdt_backup_profile SET archived_at=? WHERE id=3", now)
	// Profile 1: an older success, a newer success, a failure inside and one
	// outside the window, plus a scheduled run for the overdue look-back.
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,trigger,created_at,finished_at) VALUES
 (10,1,1,'success','manual',?,?),
 (11,1,1,'success','scheduled',?,?),
 (12,1,1,'failed','manual',?,NULL),
 (13,1,1,'failed','manual',?,NULL),
 (14,1,1,'running','manual',?,NULL)`,
		now.Add(-48*time.Hour), now.Add(-47*time.Hour),
		now.Add(-5*time.Hour), now.Add(-4*time.Hour),
		now.Add(-3*time.Hour), now.AddDate(0, 0, -30), now.Add(-time.Hour))
	exec("INSERT INTO qdt_backup_restore(run_id,agent_id,operation,source,status,updated_at) VALUES(11,1,'verify','primary','success',?)", now.Add(-2*time.Hour))
	// A warning-only success on the agentless profile: the health expression
	// must classify it as warning without a replica row.
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,trigger,created_at,finished_at,error) VALUES
 (20,2,NULL,'success','scheduled',?,?,'Teilweise übersprungen')`, now.Add(-time.Hour), now.Add(-30*time.Minute))

	profiles, err := backupReportProfiles(tx, []int64{1}, now.AddDate(0, 0, -7))
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]backupReportProfile{}
	for _, profile := range profiles {
		byID[profile.ProfileID] = profile
	}
	if len(profiles) != 2 {
		t.Fatalf("archived and out-of-scope profiles must not appear: %#v", profiles)
	}
	first := byID[1]
	if first.Host != "SRV01" || first.Site != "Zentrale" || !first.Enabled {
		t.Fatalf("profile 1 %#v", first)
	}
	if first.LastSuccessAt == nil || first.LastSuccessAt.UTC().Sub(now.Add(-4*time.Hour)).Abs() > time.Second {
		t.Fatalf("newest success wins: %#v", first.LastSuccessAt)
	}
	if first.LastSuccessHealth != "success" {
		t.Fatalf("health %q", first.LastSuccessHealth)
	}
	if first.LastStatus != "running" {
		t.Fatalf("newest run of any status: %q", first.LastStatus)
	}
	if first.Failures != 1 {
		t.Fatalf("only failures inside the window count: %d", first.Failures)
	}
	if first.VerifyStatus != "success" || first.VerifiedAt == nil {
		t.Fatalf("verification of the newest success: %q %#v", first.VerifyStatus, first.VerifiedAt)
	}
	if first.LastScheduled == nil {
		t.Fatal("scheduled run must be reported for the overdue look-back")
	}
	second := byID[2]
	if second.Host != "nas-alt" || second.AgentPK != nil {
		t.Fatalf("agentless profile keeps its stored source name: %#v", second)
	}
	if second.LastSuccessHealth != "warning" {
		t.Fatalf("a success carrying an error is a warning: %q", second.LastSuccessHealth)
	}
}
