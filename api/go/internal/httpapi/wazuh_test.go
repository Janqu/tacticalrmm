package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestWazuhAlertRow(t *testing.T) {
	var a wazuhAlert
	raw := `{"id":"1765586653.123","timestamp":"2026-12-13T00:44:13.123+0000","rule":{"id":"60122","level":12,
"description":"Logon failure","groups":["windows","authentication_failed"],"mitre":{"id":["T1110"]}},
"agent":{"id":"001","labels":{"qdt":{"agent_id":"abc"}}},
"data":{"srcip":"192.0.2.7","srcport":"4444","win":{"system":{"eventID":"4625"},"eventdata":{"image":"C:\\x.exe"}}},"full_log":"line\u0007"}`
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	row := wazuhAlertRow(a, &wazuhTarget{ID: 5, SiteID: 9})
	if row["severity"] != "high" || row["vector"] != "wazuh_rule_60122" || row["source_ip"] != "192.0.2.7" ||
		row["source_port"] != 4444 || row["event_id"] != 4625 || row["process"] != `C:\x.exe` {
		t.Fatalf("unexpected row: %#v", row)
	}
	if row["time"].(time.Time).Format(time.RFC3339) != "2026-12-13T00:44:13Z" || row["detail"] != "Logon failure (Level 12) · MITRE T1110 · windows, authentication_failed — line" {
		t.Fatalf("unexpected time/detail: %v %q", row["time"], row["detail"])
	}
	again := wazuhAlertRow(a, &wazuhTarget{ID: 5, SiteID: 9})
	if seq := row["sequence"].(int64); seq <= 0 || seq > siemMaxSequence || seq != again["sequence"] {
		t.Fatalf("sequence not stable: %v", row["sequence"])
	}
	if wazuhLabel(a.Agent.Labels) != "abc" || wazuhLabel(map[string]any{"qdt.agent_id": "x y"}) != "" {
		t.Fatal("label parsing")
	}
}

func TestWazuhConnectorPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SIEM_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_SIEM_TEST_POSTGRES to a disposable local PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	migration, err := os.ReadFile("../../migrations/137_wazuh.sql")
	if err != nil {
		t.Fatal(err)
	}
	nonce := time.Now().UnixNano()
	for _, statement := range []string{
		fmt.Sprintf("CREATE SCHEMA wazuh_%d", nonce),
		fmt.Sprintf("SET LOCAL search_path TO wazuh_%d", nonce),
		`CREATE TABLE clients_client(id bigint PRIMARY KEY, name text)`,
		`CREATE TABLE clients_site(id bigint PRIMARY KEY, client_id bigint, name text)`,
		`CREATE TABLE agents_agent(id integer PRIMARY KEY, agent_id text, hostname text, site_id bigint, plat text)`,
		`CREATE TABLE accounts_role_can_view_sites(role_id bigint, site_id bigint)`,
		`CREATE TABLE accounts_role_can_view_clients(role_id bigint, client_id bigint)`,
		`CREATE TABLE core_globalkvstore(id serial PRIMARY KEY, name varchar(25), value text, created_by text,
			created_time timestamptz, modified_by text, modified_time timestamptz)`,
		`CREATE TABLE logs_auditlog(id bigserial PRIMARY KEY, username text, agent text, agent_id text, entry_time timestamptz,
			action text, object_type text, before_value jsonb, after_value jsonb, message text, debug_info jsonb)`,
		`CREATE TABLE scripts_script(id bigint, name text, shell text, supported_platforms text[], args text[], env_vars text[])`,
		`CREATE TABLE go_siem_alert(id bigserial PRIMARY KEY, agent_id integer, site_id bigint, stream_id text, sequence bigint,
			time timestamptz, source text, kind text, vector text, severity text, stage text, direction text, source_ip text,
			source_port int, destination_ip text, destination_port int, protocol text, process text, detail text, event_id int,
			UNIQUE(agent_id, stream_id, sequence))`,
		`INSERT INTO clients_client VALUES (1,'A'),(2,'B')`,
		`INSERT INTO clients_site VALUES (21,1,'A1'),(22,2,'B1')`,
		`INSERT INTO agents_agent VALUES (111,'rmm-a','srv01',21,'windows'),(112,'rmm-dc-a','DC01',21,'windows'),
			(222,'rmm-dc-b','dc01',22,'windows'),(223,'rmm-ws','ws07',22,'linux')`,
		`INSERT INTO accounts_role_can_view_sites VALUES (2, 22)`,
		string(migration),
		`UPDATE qdt_wazuh_connector SET token_digest='` + wazuhDigest("0123456789abcdef0123456789abcdef") + `'`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		if c.Get("X-Test-Role") != "" {
			user := accounts.User{ID: 1, Username: "admin", IsSuperuser: c.Get("X-Test-Role") == "admin"}
			c.Locals("principal", &accounts.Principal{User: user, Role: &accounts.Role{ID: 2, CanListAlerts: true, CanManageAlerts: true}})
		}
		return c.Next()
	})
	app.Post("/sync/", s.wazuhConnectorSync)
	app.Get("/wazuh/agents/", s.wazuhAgents)
	app.Post("/wazuh/agents/:wid/commands/", s.wazuhQueueCommand)
	app.Put("/wazuh/agents/:wid/", s.wazuhMapAgent)

	call := func(method, path, role, token string, body any, status int, out any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if role != "" {
			req.Header.Set("X-Test-Role", role)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.StatusCode, status, data)
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	const token = "0123456789abcdef0123456789abcdef"
	call("POST", "/sync/", "", "ffffffffffffffffffffffffffffffff", map[string]any{}, 401, nil)

	alert := func(id, agent string, level int, labels map[string]any) map[string]any {
		return map[string]any{"id": id, "timestamp": "2026-12-13T00:44:13.123+0000", "rule": map[string]any{"id": "5710", "level": level, "description": "x"},
			"agent": map[string]any{"id": agent, "labels": labels}}
	}
	var reply struct {
		MinLevel int `json:"min_level"`
		Accepted int `json:"accepted"`
		Unmapped int `json:"unmapped"`
		Commands []wazuhCommand
	}
	call("POST", "/sync/", "", token, map[string]any{
		"manager": map[string]any{"name": "console", "version": "v4.14.7", "registration_host": "console.qdt.computer"},
		"agents": []map[string]any{
			{"id": "000", "name": "console", "status": "active"},
			{"id": "001", "name": "SRV01.corp.local", "status": "active", "version": "Wazuh v4.14.7", "groups": []string{"default", "bad group"}},
			{"id": "002", "name": "dc01", "status": "disconnected", "version": "Wazuh v4.12.0"},
			{"id": "003", "name": "unknown-host", "status": "active"},
			{"id": "004", "name": "renamed", "status": "active"},
		},
		"groups": []map[string]any{{"name": "default", "agents": 3}},
		"alerts": []any{
			alert("1.1", "001", 10, nil), alert("1.2", "001", 3, nil), alert("1.3", "002", 12, nil),
			alert("1.4", "000", 15, nil), alert("1.5", "004", 9, map[string]any{"qdt": map[string]any{"agent_id": "rmm-ws"}}),
		},
	}, 200, &reply)
	if reply.MinLevel != 7 || reply.Accepted != 2 || reply.Unmapped != 1 {
		t.Fatalf("first sync: %+v", reply)
	}
	var mapped []struct {
		WazuhID, MappedBy string
		AgentID           *int64
	}
	tx.Raw("SELECT wazuh_id, mapped_by, agent_id FROM qdt_wazuh_agent ORDER BY wazuh_id").Scan(&mapped)
	want := map[string]string{"000": "", "001": "hostname", "002": "", "003": "", "004": "label"}
	for _, m := range mapped {
		if want[m.WazuhID] != m.MappedBy {
			t.Fatalf("mapping %s = %q, want %q", m.WazuhID, m.MappedBy, want[m.WazuhID])
		}
	}
	var version string
	tx.Raw("SELECT value FROM core_globalkvstore WHERE name='wazuh_version'").Scan(&version)
	if version != "4.14.7" {
		t.Fatalf("keystore version %q", version)
	}

	call("POST", "/sync/", "", token, map[string]any{"agents": []map[string]any{}}, 400, nil)

	// Resending the same alert is idempotent; the RMM-side level filter holds.
	call("POST", "/sync/", "", token, map[string]any{"alerts": []any{alert("1.1", "001", 10, nil)}}, 200, &reply)
	var alerts int64
	tx.Table("go_siem_alert").Count(&alerts)
	if alerts != 2 {
		t.Fatalf("alerts = %d, want 2", alerts)
	}

	// Scope: role 2 sees only site 22; the manager and unmapped agents stay admin-only.
	call("POST", "/wazuh/agents/001/commands/", "viewer", "", map[string]any{"op": "restart"}, 403, nil)
	call("POST", "/wazuh/agents/003/commands/", "viewer", "", map[string]any{"op": "restart"}, 404, nil)
	call("POST", "/wazuh/agents/004/commands/", "viewer", "", map[string]any{"op": "delete"}, 403, nil)
	call("POST", "/wazuh/agents/000/commands/", "admin", "", map[string]any{"op": "restart"}, 400, nil)
	call("POST", "/wazuh/agents/004/commands/", "viewer", "", map[string]any{"op": "assign_group", "group": "a;b"}, 400, nil)
	var queued struct{ ID int64 }
	call("POST", "/wazuh/agents/004/commands/", "viewer", "", map[string]any{"op": "assign_group", "group": "linux"}, 200, &queued)
	var dup struct{ ID int64 }
	call("POST", "/wazuh/agents/004/commands/", "viewer", "", map[string]any{"op": "assign_group", "group": "linux"}, 200, &dup)
	if queued.ID == 0 || dup.ID != queued.ID {
		t.Fatalf("duplicate command not merged: %d %d", queued.ID, dup.ID)
	}
	var page struct {
		Agents  []wazuhAgentRow
		Missing []wazuhMissingRow
	}
	call("GET", "/wazuh/agents/", "viewer", "", nil, 200, &page)
	if len(page.Agents) != 1 || page.Agents[0].WazuhID != "004" || len(page.Missing) != 1 || page.Missing[0].AgentID != "rmm-dc-b" {
		t.Fatalf("viewer page: %+v", page)
	}
	call("GET", "/wazuh/agents/", "admin", "", nil, 200, &page)
	if len(page.Agents) != 5 || len(page.Missing) != 2 {
		t.Fatalf("admin page: %d agents %d missing", len(page.Agents), len(page.Missing))
	}

	// The command goes out once, comes back with its result and is not resent.
	call("POST", "/sync/", "", token, map[string]any{}, 200, &reply)
	if len(reply.Commands) != 1 || reply.Commands[0].Op != "assign_group" || reply.Commands[0].WazuhID != "004" || reply.Commands[0].Arg != "linux" {
		t.Fatalf("commands: %+v", reply.Commands)
	}
	call("POST", "/sync/", "", token, map[string]any{"acks": []any{map[string]any{"id": queued.ID, "ok": true, "result": "done"}}}, 200, &reply)
	if len(reply.Commands) != 0 {
		t.Fatalf("command resent: %+v", reply.Commands)
	}

	// A manual mapping survives later inventory syncs.
	call("PUT", "/wazuh/agents/002/", "viewer", "", map[string]any{"agent_id": "rmm-dc-b"}, 403, nil)
	call("PUT", "/wazuh/agents/002/", "admin", "", map[string]any{"agent_id": "rmm-dc-b"}, 200, nil)
	call("POST", "/sync/", "", token, map[string]any{"agents": []map[string]any{{"id": "000", "name": "console"}, {"id": "002", "name": "dc01"}}}, 200, &reply)
	var agentID int64
	tx.Raw("SELECT agent_id FROM qdt_wazuh_agent WHERE wazuh_id='002' AND mapped_by='manual'").Scan(&agentID)
	if agentID != 222 {
		t.Fatalf("manual mapping lost: %d", agentID)
	}
}
