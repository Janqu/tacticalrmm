package httpapi

import (
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBackupProfileMutationsPostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	for _, storage := range []string{"NULL", "1"} {
		t.Run("storage="+storage, func(t *testing.T) {
			tx := db.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			exec := func(sql string) {
				t.Helper()
				if err := tx.Exec(sql).Error; err != nil {
					t.Fatal(err)
				}
			}
			schema := fmt.Sprintf("backup_lock_test_%d", time.Now().UnixNano())
			exec("CREATE SCHEMA " + schema)
			exec("SET LOCAL search_path TO " + schema)
			exec(`CREATE TABLE accounts_user(id bigint PRIMARY KEY); INSERT INTO accounts_user VALUES(1)`)
			exec(`CREATE TABLE clients_client(id bigint PRIMARY KEY,name text); INSERT INTO clients_client VALUES(1,'Client 1'),(2,'Client 2');
 CREATE TABLE clients_site(id bigint PRIMARY KEY); INSERT INTO clients_site VALUES(1)`)
			exec(`CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint); INSERT INTO agents_agent VALUES(1,'backup-test-agent','Test',1)`)
			for _, name := range []string{"012_backup.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql", "016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql", "019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql"} {
				sql, err := os.ReadFile("../../migrations/" + name)
				if err != nil {
					t.Fatal(err)
				}
				exec(string(sql))
			}
			exec(`INSERT INTO qdt_backup_storage(id,name) VALUES(1,'Test')`)
			exec(`INSERT INTO qdt_backup_profile(id,agent_id,repo_id,storage_id) VALUES(1,1,'00000000-0000-0000-0000-000000000001',` + storage + `)`)
			exec("ALTER SEQUENCE qdt_backup_profile_id_seq RESTART WITH 100")
			exec(`INSERT INTO qdt_backup_run(profile_id,agent_id) VALUES(1,1)`)
			s := &Server{DB: tx, NATS: &agentbus.Client{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
			app.Use(func(c fiber.Ctx) error {
				c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: true}})
				return c.Next()
			})
			app.Patch("/:pk/", s.backupWriteProfile)
			app.Post("/profiles/", s.backupWriteProfile)
			app.Post("/:pk/start/", s.backupStart)
			app.Delete("/:pk/", s.backupDeleteProfile)
			call := func(method, path, body string, want int) {
				t.Helper()
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				res, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				data, _ := io.ReadAll(res.Body)
				if res.StatusCode != want {
					t.Fatalf("%s %s: status %d want %d: %s", method, path, res.StatusCode, want, data)
				}
			}
			call("PATCH", "/1/", `{"name":"Updated"}`, 200)
			// New profiles start paused; enabling needs a secured key, running ones stay enabled.
			call("POST", "/profiles/", `{"agent":"backup-test-agent","name":"New","paths":["/data"],"enabled":true}`, 201)
			var created backupProfile
			if err := tx.Table("qdt_backup_profile").Where("name='New'").Take(&created).Error; err != nil || created.Enabled {
				t.Fatalf("new profile not paused: %+v, %v", created, err)
			}
			path := fmt.Sprintf("/%d/", created.ID)
			call("PATCH", path, `{"enabled":true}`, 409)
			call("PATCH", path, `{"name":"Still paused"}`, 200)
			exec(fmt.Sprintf("UPDATE qdt_backup_profile SET recovery_package='sealed' WHERE id=%d", created.ID))
			call("PATCH", path, `{"enabled":true}`, 200)
			call("POST", "/1/start/", "", 409)
			call("DELETE", "/1/", "", 409)
			exec("DELETE FROM qdt_backup_run")
			// An unconfigured broker fails only after the run has been created.
			call("POST", "/1/start/", "", 503)
			var run backupRun
			if err := tx.Table("qdt_backup_run").Take(&run).Error; err != nil || run.Status != "failed" {
				t.Fatalf("run was not created and marked failed: %+v, %v", run, err)
			}
			call("DELETE", "/1/", "", 200)
		})
	}
}
