package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TRMM_POLICY_CACHE_TEST_DSN: disposable PostgreSQL; TRMM_POLICY_CACHE_TEST_REDIS:
// disposable Redis (the test flushes its database).
func TestPolicyChangeHooksPostgres(t *testing.T) {
	dsn, redisURL := os.Getenv("TRMM_POLICY_CACHE_TEST_DSN"), os.Getenv("TRMM_POLICY_CACHE_TEST_REDIS")
	if dsn == "" || redisURL == "" {
		t.Skip("set TRMM_POLICY_CACHE_TEST_DSN and TRMM_POLICY_CACHE_TEST_REDIS for disposable PostgreSQL/Redis")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	schema := fmt.Sprintf("policy_cache_test_%d", time.Now().UnixNano())
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"000_initial.sql", "001_mesh_sync.sql"} {
		sql, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if file == "000_initial.sql" {
			exec(strings.ReplaceAll(string(sql), "public", schema))
			exec("SET LOCAL search_path TO " + schema)
		} else {
			exec(strings.NewReplacer("BEGIN;", "", "COMMIT;", "").Replace(string(sql)))
		}
	}
	// Seed only what the hooks read; relax unrelated NOT NULL columns.
	exec(`DO $$ DECLARE r record; BEGIN FOR r IN SELECT table_name, column_name FROM information_schema.columns
 WHERE table_schema=current_schema() AND table_name IN ('core_coresettings','agents_agent','alerts_alerttemplate','automation_policy')
 AND is_nullable='NO' AND column_name<>'id' LOOP
 EXECUTE format('ALTER TABLE %I ALTER COLUMN %I DROP NOT NULL', r.table_name, r.column_name); END LOOP; END $$`)
	exec(`INSERT INTO core_coresettings(id,sso_enabled,block_local_user_logon) VALUES(1,false,false)`)
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'C1',false,'{}'),(2,'C2',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'S1',1,false,'{}'),(2,'S2',1,false,'{}'),(3,'S3',2,false,'{}')`)
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,monitoring_type,block_policy_inheritance) VALUES
 (1,'a1','ws1',1,'workstation',false),(2,'a2','srv2',2,'server',false),(3,'a3','ws3',3,'workstation',false)`)
	for _, id := range []int{91, 92, 93} {
		exec(`INSERT INTO alerts_alerttemplate(id,name,is_active,exclude_workstations,exclude_servers) VALUES(?,'T',true,false,false)`, id)
	}
	exec(`INSERT INTO automation_policy(id,name,active,enforced,alert_template_id) VALUES(51,'P',true,false,93)`)

	options, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	cache := redis.NewClient(options)
	defer cache.Close()
	ctx := context.Background()
	if err := cache.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Cache: cache, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	root := func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "root", IsSuperuser: true}})
		return c.Next()
	}
	app.Put("/core/settings/", root, s.updateCoreSettings)
	app.Put("/clients/:pk/", root, s.updateClient)
	app.Put("/clients/sites/:pk/", root, s.updateSite)
	call := func(path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("PUT %s %s: %d %s", path, body, res.StatusCode, raw)
		}
	}
	templates := func(want string) {
		t.Helper()
		var got []string
		if err := tx.Raw(`SELECT COALESCE(alert_template_id::text,'-') FROM agents_agent ORDER BY id`).Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, ",") != want {
			t.Fatalf("agent templates %v, want %s", got, want)
		}
	}
	keys := []string{":1:core_settings", ":1:agent_a1_checks", ":1:site_workstation_windows_1_checks",
		":1:site_workstation_windows_3_checks", ":1:site_server_windows_2_checks", ":1:site_server_windows_1_checks", ":1:other"}
	fill := func() {
		for _, key := range keys {
			cache.Set(ctx, key, "x", 0)
		}
	}
	left := func(want ...string) {
		t.Helper()
		got, _ := cache.Keys(ctx, "*").Result()
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("cache keys %v, want %v", got, want)
		}
	}

	// Default alert template: every agent re-materialized, core cache purged.
	fill()
	call("/core/settings/", `{"alert_template":91}`, 200)
	templates("91,91,91")
	left(keys[1:]...)

	// Default workstation policy: agent_* and site_workstation_* purged, server keys kept.
	fill()
	call("/core/settings/", `{"workstation_policy":51,"alert_template":null}`, 200)
	templates("93,-,93")
	left(":1:site_server_windows_2_checks", ":1:site_server_windows_1_checks", ":1:other")

	// Client policy: only the client's site keys of that kind.
	fill()
	call("/clients/1/", `{"client":{"server_policy":51}}`, 200)
	templates("93,93,93")
	left(":1:core_settings", ":1:agent_a1_checks", ":1:site_workstation_windows_1_checks", ":1:site_workstation_windows_3_checks", ":1:other")

	// A site template outranks client/default policies; template-only changes purge nothing.
	fill()
	call("/clients/sites/3/", `{"site":{"alert_template":92}}`, 200)
	templates("93,93,92")
	left(keys...)

	// Moving a site to another client re-evaluates templates.
	exec(`UPDATE clients_client SET alert_template_id=92 WHERE id=2`)
	call("/clients/sites/2/", `{"site":{"client":2}}`, 200)
	templates("93,92,92")

	// Unchanged policy fields do nothing.
	exec(`UPDATE agents_agent SET alert_template_id=NULL`)
	call("/core/settings/", `{"smtp_host":"mail.example.com"}`, 200)
	templates("-,-,-")

	// Enabling SSO without a sponsorship token is refused without changes.
	call("/core/settings/", `{"sso_enabled":true}`, 423)
	var sso bool
	if err := tx.Raw("SELECT sso_enabled FROM core_coresettings").Scan(&sso).Error; err != nil || sso {
		t.Fatalf("sso_enabled=%v err=%v", sso, err)
	}
}
