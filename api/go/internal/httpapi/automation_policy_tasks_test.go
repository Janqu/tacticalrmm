package httpapi

import (
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TestPolicyTaskRunPostgres covers POST /automation/tasks/<pk>/run/: related
// agents only, TaskResult rows committed before one batch publish, and no
// resend after a failed publication. Set TRMM_POLICY_ALERT_TEST_DSN to a
// disposable loopback database.
func TestPolicyTaskRunPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_POLICY_ALERT_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_POLICY_ALERT_TEST_DSN for a disposable test database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("policy_task_test_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	for _, statement := range []string{
		`CREATE TABLE automation_policy (id int PRIMARY KEY)`,
		`CREATE TABLE automation_policy_excluded_agents (policy_id int, agent_id int)`,
		`CREATE TABLE automation_policy_excluded_sites (policy_id int, site_id int)`,
		`CREATE TABLE automation_policy_excluded_clients (policy_id int, client_id int)`,
		`CREATE TABLE core_coresettings (id int, server_policy_id int, workstation_policy_id int)`,
		`CREATE TABLE clients_client (id int PRIMARY KEY, block_policy_inheritance bool DEFAULT false, server_policy_id int, workstation_policy_id int)`,
		`CREATE TABLE clients_site (id int PRIMARY KEY, client_id int, block_policy_inheritance bool DEFAULT false, server_policy_id int, workstation_policy_id int)`,
		`CREATE TABLE agents_agent (id int PRIMARY KEY, agent_id text, site_id int, monitoring_type text, policy_id int, block_policy_inheritance bool DEFAULT false)`,
		`CREATE TABLE autotasks_automatedtask (id int PRIMARY KEY, policy_id int, agent_id int)`,
		`CREATE TABLE autotasks_taskresult (id serial PRIMARY KEY, agent_id int, task_id int, execution_time text, status text, sync_status text, UNIQUE(agent_id, task_id))`,
		`INSERT INTO automation_policy VALUES (1)`,
		`INSERT INTO core_coresettings VALUES (1, NULL, NULL)`,
		`INSERT INTO clients_client (id, workstation_policy_id) VALUES (1, 1), (2, NULL)`,
		`INSERT INTO clients_site (id, client_id) VALUES (11, 1), (21, 2)`,
		`INSERT INTO agents_agent (id, agent_id, site_id, monitoring_type) VALUES
		 (1, 'policy-run-agent-one-00001', 11, 'workstation'), (2, 'policy-run-agent-two-00002', 11, 'workstation'),
		 (3, 'policy-run-excluded-00003', 11, 'workstation'), (4, 'policy-run-other-client-4', 21, 'workstation'),
		 (5, 'policy-run-server-000005', 11, 'server')`,
		`INSERT INTO automation_policy_excluded_agents VALUES (1, 3)`,
		`INSERT INTO autotasks_automatedtask VALUES (7, 1, NULL), (8, NULL, 1)`,
		`INSERT INTO autotasks_taskresult (agent_id, task_id, execution_time, status, sync_status) VALUES (1, 7, '1.5', 'completed', 'synced')`,
	} {
		exec(statement)
	}
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.APIKey{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	manager, viewer := int64(1), int64(2)
	for _, row := range []any{
		&accounts.Role{ID: 1, CanManageAutomationPolicies: true}, &accounts.Role{ID: 2, CanListAutomationPolicies: true},
		&accounts.User{ID: 1, Username: "manager", RoleID: &manager, IsActive: true}, &accounts.APIKey{ID: 1, UserID: 1, Key: accounts.HashAPIKey("policy-manager")},
		&accounts.User{ID: 2, Username: "viewer", RoleID: &viewer, IsActive: true}, &accounts.APIKey{ID: 2, UserID: 2, Key: accounts.HashAPIKey("policy-viewer")},
	} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerAutomationPolicyTasks(app)
	call := func(path, key string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", path, nil)
		req.Header.Set("X-API-KEY", key)
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("POST %s status %d want %d: %s", path, res.StatusCode, want, body)
		}
		return string(body)
	}
	results := func() int64 {
		var n int64
		tx.Table("autotasks_taskresult").Count(&n)
		return n
	}

	call("/automation/tasks/7/run/", "policy-viewer", 403)
	// Missing and agent-owned tasks are Celery no-ops: success, nothing written.
	for _, path := range []string{"/automation/tasks/999/run/", "/automation/tasks/8/status/"} {
		if got := call(path, "policy-manager", 200); got != `"Affected agent tasks will run shortly"` {
			t.Fatal(got)
		}
	}
	call("/automation/tasks/7/run/", "policy-manager", 501)
	if results() != 1 {
		t.Fatal("unconfigured messaging wrote task results")
	}

	url, received := bulkPeer(t)
	s.NATS = &agentbus.Client{URL: url}
	call("/automation/tasks/7/run/", "policy-manager", 200)
	got := map[string]bool{}
	for _, message := range drain(received, 3, t) {
		if message["func"] != "runtask" || fmt.Sprint(message["taskpk"]) != "7" {
			t.Fatalf("payload %v", message)
		}
		got[message["subject"].(string)] = true
	}
	// Policy.related_agents() without a monitoring type also includes servers
	// under a client that only assigns the workstation policy.
	if !got["policy-run-agent-one-00001"] || !got["policy-run-agent-two-00002"] || !got["policy-run-server-000005"] {
		t.Fatalf("published to %v", got)
	}
	var existing struct{ Status, SyncStatus string }
	tx.Table("autotasks_taskresult").Where("agent_id = 1 AND task_id = 7").Take(&existing)
	if results() != 3 || existing.Status != "completed" || existing.SyncStatus != "synced" {
		t.Fatalf("task results %d %+v", results(), existing)
	}

	// Connection failure: rows stay committed, no publication, no retry.
	exec("DELETE FROM autotasks_taskresult WHERE agent_id = 2")
	s.NATS = &agentbus.Client{URL: "nats://127.0.0.1:1"}
	call("/automation/tasks/7/status/", "policy-manager", 503)
	if results() != 3 {
		t.Fatal("task result was not committed before publication")
	}
	select {
	case message := <-received:
		t.Fatalf("unexpected publication %v", message)
	case <-time.After(100 * time.Millisecond):
	}
}
