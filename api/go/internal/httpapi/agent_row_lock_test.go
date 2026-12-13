package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Agent callbacks and the availability sweep must not wait for a check-in or
// telemetry writer that holds the agents_agent row (UPDATE last_seen).
// Every server connection runs with lock_timeout=2s, so a reintroduced agent row
// lock fails these requests instead of hanging.
func TestAgentRowLockScopePostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_LOCK_SCOPE_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_LOCK_SCOPE_TEST_DSN (URL form) for a disposable PostgreSQL")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	adminPool, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adminPool.Close() })
	schema := fmt.Sprintf("agent_row_lock_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE SCHEMA " + schema,
		"SET search_path TO " + schema,
		strings.ReplaceAll(string(initial), "public", schema),
		`ALTER TABLE checks_check ADD COLUMN hardware_config jsonb NOT NULL DEFAULT '{}'::jsonb`,
		`DROP TABLE core_coresettings CASCADE`,
		`CREATE TABLE core_coresettings(id int, server_policy_id int, workstation_policy_id int)`,
		`INSERT INTO core_coresettings(id) VALUES(1)`,
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Lock test',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Local',1,false,'{}')`,
	} {
		if err := admin.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Enrollment stores agent tokens by hash (migration 150, on the 070 trigger function).
	for _, file := range []string{"070_service_device_sessions.sql", "150_agent_token_hashes.sql"} {
		sql, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := admin.Exec(string(sql)).Error; err != nil {
			t.Fatal(file, err)
		}
	}
	t.Cleanup(func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})

	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	db, err := gorm.Open(postgres.Open(dsn+sep+"search_path="+schema+"&lock_timeout=2000"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerCheckResults(app)
	s.registerAgentCallbacks(app)
	app.Post("/enroll/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "test-installer", IsSuperuser: true}})
		return c.Next()
	}, s.enrollAgent)
	call := func(method, path, body, token string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Token "+token)
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(out)
	}
	const agentID = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN"
	var agent struct {
		PK    int64  `json:"pk"`
		Token string `json:"token"`
	}
	body, err := json.Marshal(enrollmentInput())
	if err != nil {
		t.Fatal(err)
	}
	if code, out := call("POST", "/enroll/", string(body), ""); code != 200 || json.Unmarshal([]byte(out), &agent) != nil || agent.Token == "" {
		t.Fatalf("enroll: %d %s", code, out)
	}
	if err := db.Exec(`INSERT INTO checks_check(id,agent_id,check_type,disk,run_interval,overridden_by_policy,email_alert,text_alert,dashboard_alert,fails_b4_alert,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy,error_threshold,alert_severity)
 VALUES(71,?,'diskspace','/',120,false,false,false,true,1,false,false,false,10,'warning')`, agent.PK).Error; err != nil {
		t.Fatal(err)
	}

	// A check-in/telemetry writer and a technician check edit stay uncommitted.
	holder := db.Begin()
	// Registered after the schema drop, so it runs first and releases the row locks.
	t.Cleanup(func() { holder.Rollback() })
	if err := holder.Exec("UPDATE agents_agent SET last_seen=now() WHERE id=?", agent.PK).Error; err != nil {
		t.Fatal(err)
	}
	if err := holder.Exec("UPDATE checks_check SET text_alert=false WHERE id=71").Error; err != nil {
		t.Fatal(err)
	}

	t.Run("checkrunner", func(t *testing.T) {
		for _, percent := range []int{99, 10} {
			payload := fmt.Sprintf(`{"id":71,"agent_id":%q,"exists":true,"percent_used":%d,"more_info":"lock test"}`, agentID, percent)
			if code, out := call("PATCH", "/api/v3/checkrunner/", payload, agent.Token); code != 200 {
				t.Fatalf("checkrunner waited for the agent or check row: %d %s", code, out)
			}
		}
		var status string
		if err := db.Table("checks_checkresult").Select("status").Where("agent_id=? AND assigned_check_id=71", agent.PK).Scan(&status).Error; err != nil || status != "passing" {
			t.Fatalf("result %q: %v", status, err)
		}
	})
	t.Run("software report", func(t *testing.T) {
		if code, out := call("POST", "/api/v3/software/", `{"software":[{"name":"lock-test"}]}`, agent.Token); code != 200 {
			t.Fatalf("software report waited for the agent row: %d %s", code, out)
		}
	})
	t.Run("availability sweep", func(t *testing.T) {
		if _, err := s.ProcessAgentAvailability(context.Background(), time.Now(), false); err != nil {
			t.Fatalf("availability sweep waited for the agent row: %v", err)
		}
	})
}
