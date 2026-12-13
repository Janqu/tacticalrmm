package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/gofiber/fiber/v3"
)

func TestAgentTokenRotationDue(t *testing.T) {
	now := time.Now()
	agent := int64(1)
	old := now.Add(-40 * 24 * time.Hour)
	recent := now.Add(-time.Minute)
	cases := []struct {
		name string
		p    accounts.AgentTokenPrincipal
		want bool
	}{
		{"fresh", accounts.AgentTokenPrincipal{AgentID: &agent, Match: "current", TokenCreated: now}, false},
		{"age", accounts.AgentTokenPrincipal{AgentID: &agent, Match: "current", TokenCreated: old}, true},
		{"admin", accounts.AgentTokenPrincipal{AgentID: &agent, Match: "current", TokenCreated: now, RotationRequired: true}, true},
		{"version", accounts.AgentTokenPrincipal{AgentID: &agent, Match: "current", TokenCreated: now, VersionChanged: true}, true},
		{"pending recently", accounts.AgentTokenPrincipal{AgentID: &agent, Match: "current", TokenCreated: old, PendingCreated: &recent}, false},
		{"previous token", accounts.AgentTokenPrincipal{AgentID: &agent, Match: "previous", TokenCreated: old}, false},
		{"no agent", accounts.AgentTokenPrincipal{Match: "current", TokenCreated: old}, false},
	}
	for _, tc := range cases {
		if got := agentTokenRotationDue(&tc.p, 30*24*time.Hour, now); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
	if agentTokenRotationDue(&cases[1].p, 0, now) {
		t.Error("age rule must be off with 0")
	}
	if d, err := AgentTokenRotationFromEnv(func(string) string { return "" }); err != nil || d != 30*24*time.Hour {
		t.Fatal("default must be 30 days")
	}
	if _, err := AgentTokenRotationFromEnv(func(string) string { return "-1" }); err == nil {
		t.Fatal("negative days accepted")
	}
}

// PostgreSQL: issue, first use promotes, grace window, confirm, admin flag. Temporary tables
// in a rolled-back transaction.
func TestAgentTokenRotationPostgres(t *testing.T) {
	dsn := os.Getenv("AGENT_TOKEN_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AGENT_TOKEN_TEST_DATABASE_URL for PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal("test database unavailable")
	}
	pool, _ := db.DB()
	defer pool.Close()
	tx := db.WithContext(ctx).Begin()
	defer tx.Rollback()
	if err := tx.Exec(`CREATE TEMP TABLE accounts_user (id integer PRIMARY KEY, agent_id integer, is_active boolean, username text);
 CREATE TEMP TABLE agents_agent (id integer PRIMARY KEY, version text, plat text, hostname text, agent_id text);
 CREATE TEMP TABLE authtoken_token (key varchar(40) PRIMARY KEY, user_id integer UNIQUE, created timestamptz NOT NULL, key_hash text UNIQUE, nats_password_hash text,
  pending_key_hash text UNIQUE, pending_nats_password_hash text, pending_created timestamptz, previous_key_hash text, previous_valid_until timestamptz,
  rotation_required boolean NOT NULL DEFAULT false, rotated_version text);
 CREATE TEMP TABLE logs_auditlog (id serial PRIMARY KEY,username text,agent text,agent_id text,entry_time timestamptz,action text,object_type text,before_value jsonb,after_value jsonb,message text,debug_info jsonb);
 INSERT INTO agents_agent VALUES (1,'2.11.0','windows','pc-1','agent-id-1'),(2,'2.11.0','linux','pc-2','agent-id-2');
 INSERT INTO accounts_user VALUES (10,1,true,'agent-1'),(20,2,true,'agent-2');`).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO authtoken_token (key,user_id,created,key_hash,rotated_version) VALUES ('legacy-plaintext-token',10,now(),?,'2.11.0'),('hashed:x',20,now(),?,'2.11.0')`,
		accounts.HashAPIKey("legacy-plaintext-token"), accounts.HashAPIKey("other")).Error; err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(&logs, nil)), AgentTokenRotation: 30 * 24 * time.Hour}
	audited := func(message string) int64 {
		var count int64
		tx.Raw("SELECT count(*) FROM logs_auditlog WHERE action='agent_token_rotation' AND username='agent-1' AND agent='pc-1' AND agent_id='agent-id-1' AND message=?", message).Scan(&count)
		return count
	}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, Username: "admin", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/api/v3/token/rotate/", s.authenticateAgentCallback, s.rotateAgentToken)
	app.Post("/api/v3/token/rotate/confirm/", s.authenticateAgentCallback, s.confirmAgentToken)
	app.Post("/agents/tokens/rotate/", s.requestAgentTokenRotation)
	call := func(path, token, body string) (int, string, string) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Token "+token)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data), res.Header.Get(agentTokenRotateHeader)
	}

	if status, _, rotate := call("/api/v3/token/rotate/confirm/", "legacy-plaintext-token", ""); status != 200 || rotate != "" {
		t.Fatalf("fresh token: %d rotate=%q", status, rotate)
	}
	// Admin flag for Windows agents only.
	if status, body, _ := call("/agents/tokens/rotate/", "", `{"platform":"windows"}`); status != 200 || !strings.Contains(body, `"marked":1`) {
		t.Fatalf("admin flag: %d %s", status, body)
	}
	status, body, rotate := call("/api/v3/token/rotate/", "legacy-plaintext-token", "")
	if status != 200 || rotate != "1" {
		t.Fatalf("rotate: %d %s rotate=%q", status, body, rotate)
	}
	var issued struct{ Token string }
	if json.Unmarshal([]byte(body), &issued) != nil || len(issued.Token) != 40 {
		t.Fatalf("issued %s", body)
	}
	if audited("Rotated agent token issued (pending until first use)") != 1 {
		t.Fatal("token issue not audited")
	}
	// Until the new token is used the old one stays current and no new rotation is offered.
	if status, _, rotate := call("/api/v3/token/rotate/confirm/", "legacy-plaintext-token", ""); status != 200 || rotate != "" {
		t.Fatalf("old token before promotion: %d rotate=%q", status, rotate)
	}
	if status, _, _ := call("/api/v3/token/rotate/confirm/", issued.Token, ""); status != 200 {
		t.Fatalf("confirm new: %d", status)
	}
	if audited("Rotated agent token promoted at first use") != 1 {
		t.Fatal("token promotion not audited")
	}
	call("/api/v3/token/rotate/confirm/", issued.Token, "")
	if audited("Rotated agent token promoted at first use") != 1 {
		t.Fatal("ordinary use of the current token audited as promotion")
	}
	var row struct {
		Key, KeyHash, NATSPasswordHash string
		PendingKeyHash                 *string
		RotationRequired               bool
	}
	tx.Raw("SELECT key, key_hash, COALESCE(nats_password_hash,'') AS nats_password_hash, pending_key_hash, rotation_required FROM authtoken_token WHERE user_id=10").Scan(&row)
	if !strings.HasPrefix(row.Key, "hashed:") || row.KeyHash != accounts.HashAPIKey(issued.Token) || !strings.HasPrefix(row.NATSPasswordHash, "$2") || row.PendingKeyHash != nil || row.RotationRequired {
		t.Fatalf("after promotion %+v", row)
	}
	// Grace window: old token works but cannot rotate or confirm; expired it is rejected.
	if status, _, _ := call("/api/v3/token/rotate/", "legacy-plaintext-token", ""); status != 403 {
		t.Fatalf("old token rotated: %d", status)
	}
	if status, _, _ := call("/api/v3/token/rotate/confirm/", "legacy-plaintext-token", ""); status != 409 {
		t.Fatalf("old token confirm: %d", status)
	}
	if strings.Contains(logs.String(), "replaced token after the grace window") {
		t.Fatal("warned inside the grace window")
	}
	tx.Exec("UPDATE authtoken_token SET previous_valid_until=now()-interval '1 second' WHERE user_id=10")
	if status, _, _ := call("/api/v3/token/rotate/confirm/", "legacy-plaintext-token", ""); status != 401 && status != 403 {
		t.Fatalf("expired old token: %d", status)
	}
	// Das alte Token nach Ablauf der Schonfrist: möglicherweise kopiert, eigene Warnung.
	if !strings.Contains(logs.String(), "replaced token after the grace window") || !strings.Contains(logs.String(), "user_id=10") {
		t.Fatalf("expired previous token not reported: %s", logs.String())
	}
	logs.Reset()
	if status, _, _ := call("/api/v3/token/rotate/confirm/", "never-issued", ""); status != 401 && status != 403 {
		t.Fatalf("unknown token: %d", status)
	}
	if strings.Contains(logs.String(), "grace window") {
		t.Fatal("unknown token reported as replaced token")
	}
	// Version change asks for rotation again.
	tx.Exec("UPDATE agents_agent SET version='2.12.0' WHERE id=1")
	if _, _, rotate := call("/api/v3/token/rotate/confirm/", issued.Token, ""); rotate != "1" {
		t.Fatal("version change did not request rotation")
	}
	if status, _, _ := call("/agents/tokens/rotate/", "", `{"platform":"beos"}`); status != 400 {
		t.Fatalf("invalid platform: %d", status)
	}
}
