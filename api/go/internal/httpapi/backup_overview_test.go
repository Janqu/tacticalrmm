package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBackupOverviewPostgres(t *testing.T) {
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
	schema := "backup_overview_" + fmt.Sprint(time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	// Keep all fixtures inside a transaction-local schema.
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE accounts_user(id bigint PRIMARY KEY); INSERT INTO accounts_user VALUES(1);
 CREATE TABLE clients_client(id bigint PRIMARY KEY,name text); INSERT INTO clients_client VALUES(1,'Visible'),(2,'Hidden');
 CREATE TABLE clients_site(id bigint PRIMARY KEY,client_id bigint,name text); INSERT INTO clients_site VALUES(1,1,'Main'),(2,2,'Hidden');
 CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint); INSERT INTO agents_agent VALUES(1,'one','Server',1),(2,'two','Secret',2);
 CREATE TABLE accounts_role_can_view_clients(role_id bigint,client_id bigint); INSERT INTO accounts_role_can_view_clients VALUES(7,1);
 CREATE TABLE accounts_role_can_view_sites(role_id bigint,site_id bigint);`)
	for _, name := range []string{"012_backup.sql", "013_backup_chunk_limit.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql", "016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql", "019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql", "026_backup_verification.sql"} {
		data, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,repo_id,name) VALUES
 (1,1,'00000000-0000-0000-0000-000000000001','Daily'),
 (2,2,'00000000-0000-0000-0000-000000000002','Hidden'),
 (3,1,'00000000-0000-0000-0000-000000000003','Old'),
 (4,1,'00000000-0000-0000-0000-000000000004','Empty');`)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	exec("INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,created_at) SELECT n,1,1,'success',?::timestamptz FROM generate_series(1,501) n", today)
	for i, kind := range []string{"failed", "canceled", "running", "queued", "success", "success", "success", "success"} {
		exec("INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,created_at) VALUES(?,1,1,?,?)", 600+i, kind, today.Add(time.Hour))
	}
	exec(`UPDATE qdt_backup_run SET hook_results='[{"status":"failed"}]' WHERE id=604;
 UPDATE qdt_backup_run SET log_tail='2 Pfade übersprungen' WHERE id=605;
 UPDATE qdt_backup_run SET error='Warning' WHERE id=606;
 INSERT INTO qdt_backup_replica(run_id,agent_id,repo_id,path,status) VALUES(607,1,'00000000-0000-0000-0000-000000000001','/copy','failed');`)
	exec("INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,created_at) VALUES(700,2,2,'failed',?),(701,3,1,'success',?),(702,1,1,'success',?)", today, today.AddDate(0, 0, -20), today.Add(-time.Nanosecond*1000))
	exec("INSERT INTO qdt_backup_restore(run_id,agent_id,operation,source,status) VALUES(607,1,'verify','primary','failed'),(607,1,'verify','replica','success')")
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	var role *accounts.Role = &accounts.Role{ID: 7}
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1}, Role: role})
		return c.Next()
	})
	app.Get("/overview/", s.backupOverview)
	app.Get("/runs/", s.backupRuns)
	call := func(path string, want int) []byte {
		t.Helper()
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s: %d %s", path, res.StatusCode, b)
		}
		return b
	}
	var result struct {
		Profiles []backupOverviewProfile
		Days     []string
	}
	if err := json.Unmarshal(call("/overview/", 200), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Profiles) != 3 || len(result.Days) != 14 {
		t.Fatalf("scope/window: %+v", result)
	}
	var daily *backupOverviewProfile
	for i := range result.Profiles {
		p := &result.Profiles[i]
		switch p.ID {
		case 1:
			daily = p
		case 3:
			if p.Latest == nil || p.Latest.ID != 701 || len(p.Days) != 0 {
				t.Fatalf("old latest lost: %+v", p)
			}
		case 4:
			if p.Latest != nil || p.Days == nil || len(p.Days) != 0 {
				t.Fatalf("empty history: %+v", p)
			}
		default:
			t.Fatalf("hidden profile leaked: %+v", p)
		}
	}
	if daily == nil || daily.Latest.ID != 607 || daily.Latest.Health != "warning" || len(daily.Days) != 2 {
		t.Fatalf("daily history: %+v", daily)
	}
	if daily.Latest.VerificationStatus != "failed" || daily.Latest.VerificationAt == nil {
		t.Fatalf("primary verification hidden by replica result: %+v", daily.Latest)
	}
	day := daily.Days[1]
	if day.Success != 501 || day.Warning != 5 || day.Failed != 1 || day.Active != 2 || day.Day != today.Format("2006-01-02") {
		t.Fatalf("counts: %+v", day)
	}
	var runs []backupRun
	if err := json.Unmarshal(call("/runs/?profile=1&day="+today.AddDate(0, 0, -1).Format("2006-01-02"), 200), &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != 702 {
		t.Fatalf("UTC boundary: %+v", runs)
	}
	if err := json.Unmarshal(call("/runs/?profile=2", 200), &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 0 {
		t.Fatal("hidden runs leaked")
	}
	call("/runs/?day=2026-02-30", 400)
	role = nil
	if err := json.Unmarshal(call("/overview/", 200), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Profiles) != 0 {
		t.Fatal("roleless principal sees profiles")
	}
}
