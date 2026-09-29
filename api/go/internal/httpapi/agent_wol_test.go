package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestWOLRouteRequiresAuthentication(t *testing.T) {
	app := New(nil, nil, Config{})
	res, err := app.Test(httptest.NewRequest("POST", "/agents/BMyfUhLMLXxOOrTGOnRPXJqubskaRgrAUBRGWqDn/wol/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("POST WOL status%d want401", res.StatusCode)
	}
}

func TestWOLPermissionScopeAndAuditPostgres(t *testing.T) {
	tx := wolTestDB(t)
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.APIKey{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	visible, hidden := "agent-visible-abcdefghijklmnop", "agent-hidden-abcdefghijklmnop"
	node := strings.Repeat("ab", 48)
	exec("ALTER TABLE agents_agent ADD COLUMN mesh_node_id text")
	exec("UPDATE agents_agent SET agent_id=?,mesh_node_id=? WHERE id=21", visible, node)
	exec("UPDATE agents_agent SET agent_id=?,mesh_node_id=? WHERE id=22", hidden, strings.Repeat("cd", 48))
	exec("ALTER TABLE core_coresettings ADD COLUMN mesh_site text, ADD COLUMN mesh_username text, ADD COLUMN mesh_token text")
	exec("UPDATE core_coresettings SET mesh_site='https://mesh.example.test',mesh_username='meshadmin',mesh_token='never-log-this-key'")
	roleID := int64(7)
	role := accounts.Role{ID: roleID, CanSendWol: true}
	user := accounts.User{ID: 9, Username: "wol-test", RoleID: &roleID, IsActive: true}
	key := accounts.APIKey{ID: 1, UserID: 9, Key: "wol-test-key"}
	for _, row := range []any{&role, &user, &key} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	calls := 0
	var wakeErr error
	app.Post("/agents/:agent_id/wol/", s.authenticate, require("can_send_wol"), func(c fiber.Ctx) error {
		return s.dispatchAgentWOL(c, func(ctx context.Context, site, username, token, target string) error {
			calls++
			if target != node || site != "https://mesh.example.test" || username != "meshadmin" || token != "never-log-this-key" {
				t.Error("unscoped or incorrect WOL transport arguments")
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Error("WOL request has no bounded deadline")
			}
			return wakeErr
		})
	})
	call := func(id, credential string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/agents/"+id+"/wol/", nil)
		if credential != "" {
			req.Header.Set("X-API-KEY", credential)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("WOL status%d want%d body%s", res.StatusCode, want, body)
		}
		if strings.Contains(string(body), "never-log-this-key") {
			t.Fatal("Mesh credential leaked")
		}
		return string(body)
	}
	call(visible, "", 401)
	call(hidden, key.Key, 403)
	call("nonexistent-agent-abcdefghijklmnop", key.Key, 404)
	exec("UPDATE accounts_role SET can_send_wol=false WHERE id=7")
	call(visible, key.Key, 403)
	if calls != 0 {
		t.Fatal("denied WOL reached transport")
	}
	exec("UPDATE accounts_role SET can_send_wol=true WHERE id=7")
	if result := call(visible, key.Key, 200); !strings.Contains(result, "Wake-on-LAN sent to Visible agent") {
		t.Fatal("frontend response contract changed")
	}
	if calls != 1 {
		t.Fatal("WOL was not dispatched exactly once")
	}
	wakeErr = errors.New("transport failure with never-log-this-key")
	call(visible, key.Key, 502)
	if calls != 2 {
		t.Fatal("ambiguous WOL was retried")
	}
	wakeErr = nil
	exec("UPDATE agents_agent SET mesh_node_id='' WHERE id=21")
	call(visible, key.Key, 400)
	exec("UPDATE agents_agent SET mesh_node_id=? WHERE id=21", node)
	exec("UPDATE core_coresettings SET mesh_site='https://user:password@mesh.example.test'")
	call(visible, key.Key, 503)
	exec("UPDATE core_coresettings SET mesh_site='https://mesh.example.test'")
	var rows []audit.Entry
	if err := tx.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Username != "wol-test" || rows[0].AgentID == nil || *rows[0].AgentID != visible {
		t.Fatal("missing scoped WOL audit")
	}
	if calls != 2 {
		t.Fatal("invalid node/config reached transport")
	}
	exec("ALTER TABLE logs_auditlog ADD CONSTRAINT reject_wol_audit CHECK(action<>'wake_on_lan') NOT VALID")
	call(visible, key.Key, 500)
	if calls != 2 {
		t.Fatal("WOL dispatched despite failed audit")
	}
}

func wolTestDB(t testing.TB) *gorm.DB {
	t.Helper()
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for local test container")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() { tx.Rollback() })
	schema := fmt.Sprintf("wol_test_%d", time.Now().UnixNano())
	for _, statement := range []string{
		"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema,
		`CREATE TABLE clients_site (id bigint PRIMARY KEY,client_id bigint)`,
		`CREATE TABLE agents_agent (id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint)`,
		`CREATE TABLE accounts_role_can_view_clients (role_id bigint,client_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites (role_id bigint,site_id bigint)`,
		`CREATE TABLE core_coresettings (id bigint)`,
		`INSERT INTO clients_site VALUES (11,1),(12,1)`,
		`INSERT INTO accounts_role_can_view_sites VALUES (7,11)`,
		`INSERT INTO core_coresettings VALUES (1)`,
		`INSERT INTO agents_agent VALUES (21,'agent-visible','Visible agent',11),(22,'agent-hidden','Hidden agent',12)`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	return tx
}
