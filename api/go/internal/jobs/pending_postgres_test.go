package jobs

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPendingConfirmedOfflinePostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_WOL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_WOL_TEST_POSTGRES for a disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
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
	schema := fmt.Sprintf("pending_update_test_%d", time.Now().UnixNano())
	for _, query := range []string{
		"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema,
		`CREATE TABLE agents_agent(id bigint PRIMARY KEY,version text,last_seen timestamptz,offline_time bigint,overdue_time bigint)`,
		`CREATE TABLE logs_pendingaction(id bigint PRIMARY KEY,agent_id bigint,action_type text,status text,entry_time timestamptz,details jsonb)`,
	} {
		if err := tx.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	for _, row := range []struct {
		id              int
		version, target string
		seen            time.Time
	}{
		{1, "2.11.1-qdt15", "2.11.1-qdt15", now.Add(-time.Hour)},
		{2, "2.11.1-qdt6", "2.11.1-qdt15", now},
		{3, "2.11.1-qdt15", "2.11.1-qdt15", now.Add(-3 * time.Hour)},
		{4, "2.11.1-qdt15", "", now.Add(-time.Hour)},
	} {
		if err := tx.Exec("INSERT INTO agents_agent VALUES(?,?,?,?,?)", row.id, row.version, row.seen, 4, 30).Error; err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(`INSERT INTO logs_pendingaction VALUES(?,?,'agentupdate','pending',?,jsonb_build_object('version',?::text))`, row.id, row.id, now.Add(-2*time.Hour), row.target).Error; err != nil {
			t.Fatal(err)
		}
	}
	report, err := ResolvePendingActions(t.Context(), tx, PendingOptions{LatestVersion: "2.11.1-qdt15", Now: now, DryRun: true})
	if err != nil || report.Eligible != 1 || report.Updated != 0 {
		t.Fatalf("preview: %+v %v", report, err)
	}
	report, err = ResolvePendingActions(t.Context(), tx, PendingOptions{LatestVersion: "2.11.1-qdt15", Now: now})
	if err != nil || report.Selected != 4 || report.Updated != 1 {
		t.Fatalf("resolve: %+v %v", report, err)
	}
	var completed []int
	if err := tx.Raw("SELECT id FROM logs_pendingaction WHERE status='completed' ORDER BY id").Scan(&completed).Error; err != nil || fmt.Sprint(completed) != "[1]" {
		t.Fatal("unconfirmed version marked complete", completed, err)
	}
}

func TestPendingSkipsLockedAgentPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_WOL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_WOL_TEST_POSTGRES for a disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	schema := fmt.Sprintf("pending_busy_test_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP SCHEMA " + schema + " CASCADE")
	for _, query := range []string{
		"CREATE TABLE " + schema + ".agents_agent(id bigint PRIMARY KEY,version text,last_seen timestamptz,offline_time bigint,overdue_time bigint)",
		"CREATE TABLE " + schema + ".logs_pendingaction(id bigint PRIMARY KEY,agent_id bigint,action_type text,status text,entry_time timestamptz,details jsonb)",
		"INSERT INTO " + schema + ".agents_agent VALUES(1,'2.11.1-qdt15',NOW(),4,30),(2,'2.11.1-qdt15',NOW(),4,30)",
		"INSERT INTO " + schema + ".logs_pendingaction SELECT id,id,'agentupdate','pending',NOW()-interval '1 hour','{\"version\":\"2.11.1-qdt15\"}'::jsonb FROM " + schema + ".agents_agent",
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	busy := db.Begin()
	defer busy.Rollback()
	if err := busy.Exec("SELECT id FROM " + schema + ".agents_agent WHERE id=1 FOR UPDATE").Error; err != nil {
		t.Fatal(err)
	}
	check := db.Begin()
	defer check.Rollback()
	if err := check.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	report, err := ResolvePendingActions(t.Context(), check, PendingOptions{LatestVersion: "2.11.1-qdt15"})
	if err != nil || report.Selected != 1 || report.Updated != 1 {
		t.Fatalf("busy device blocked reconciliation: %+v %v", report, err)
	}
	var completed []int
	if err := check.Raw("SELECT id FROM logs_pendingaction WHERE status='completed'").Scan(&completed).Error; err != nil || fmt.Sprint(completed) != "[2]" {
		t.Fatal(completed, err)
	}
}
