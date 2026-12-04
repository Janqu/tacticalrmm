package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestDashboardPresenceScopeAndTransitionsPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	s := &Server{DB: db}
	p := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanListAgents: true}}
	assertStatus := func(want string) {
		t.Helper()
		rows, err := s.dashboardPresence(t.Context(), p)
		if err != nil || len(rows) != 1 || rows[0].AgentID != "agent-visible" || rows[0].Status != want {
			t.Fatalf("presence: %+v, error: %v, want visible %s", rows, err, want)
		}
	}
	assertStatus("online")
	for _, tc := range []struct {
		age    time.Duration
		status string
	}{{10 * time.Minute, "offline"}, {time.Hour, "overdue"}, {0, "online"}} {
		if err := db.Exec("UPDATE agents_agent SET last_seen=? WHERE id=21", time.Now().Add(-tc.age)).Error; err != nil {
			t.Fatal(err)
		}
		assertStatus(tc.status)
	}
	if err := db.Exec("UPDATE agents_agent SET last_seen=NULL WHERE id=21").Error; err != nil {
		t.Fatal(err)
	}
	assertStatus("offline")
	app := fiber.New()
	app.Get("/core/dashinfo/", func(c fiber.Ctx) error {
		c.Locals("principal", p)
		return s.dashboardInfo(c)
	})
	assertForbidden := func() {
		t.Helper()
		response, err := app.Test(httptest.NewRequest("GET", "/core/dashinfo/?status=1", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != 403 {
			t.Fatalf("non-dashboard principal received status %d", response.StatusCode)
		}
	}
	assertForbidden()
	p.Token = &accounts.Token{}
	p.Role.CanListAgents = false
	assertForbidden()
	p.Role.CanListAgents = true
	agentID := int64(21)
	p.User.AgentID = &agentID
	assertForbidden()
	p.User.AgentID = nil
	res, err := app.Test(httptest.NewRequest("GET", "/core/dashinfo/?status=1", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var snapshot struct {
		GeneratedAt  time.Time                `json:"generated_at"`
		Agents       []dashboardAgentPresence `json:"agents"`
		Servers      int                      `json:"total_server_count"`
		Workstations int                      `json:"total_workstation_count"`
	}
	if err := json.NewDecoder(res.Body).Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" ||
		snapshot.GeneratedAt.IsZero() || len(snapshot.Agents) != 1 || snapshot.Agents[0].AgentID != "agent-visible" ||
		snapshot.Servers+snapshot.Workstations != 1 {
		t.Fatalf("scope or snapshot projection mismatch: status=%d snapshot=%+v", res.StatusCode, snapshot)
	}
	p.Role.CanListAgents = false
	if rows, err := s.dashboardPresence(t.Context(), p); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("presence without list permission: %+v, %v", rows, err)
	}
	p.User.IsSuperuser = true
	if rows, err := s.dashboardPresence(t.Context(), p); err != nil || len(rows) != 2 {
		t.Fatalf("superuser presence: %+v, %v", rows, err)
	}
}

func TestDashboardProjectionPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	for _, sql := range []string{
		`CREATE TABLE accounts_user (id bigint PRIMARY KEY, dark_mode bool, show_community_scripts bool, default_agent_tbl_tab text, client_tree_sort text, client_tree_splitter integer, loading_bar_color text, clear_search_when_switching bool, date_format text, dash_info_color text, dash_positive_color text, dash_negative_color text, dash_warning_color text, agent_dblclick_action text, url_action_id bigint, password text)`,
		`INSERT INTO accounts_user(id,dark_mode,client_tree_splitter,url_action_id,password) VALUES(9,true,30,42,'must-not-be-returned')`,
		`ALTER TABLE core_coresettings ADD COLUMN ai_provider text, ADD COLUMN block_local_user_logon bool, ADD COLUMN sso_enabled bool, ADD COLUMN date_format text, ADD COLUMN smtp_password text`,
		`ALTER TABLE core_coresettings ADD COLUMN open_ai_token text, ADD COLUMN open_ai_model text, ADD COLUMN minimax_token text, ADD COLUMN minimax_model text, ADD COLUMN hetzner_token text, ADD COLUMN hetzner_model text`,
		`UPDATE core_coresettings SET ai_provider='test',block_local_user_logon=false,sso_enabled=true,date_format='yyyy-MM-dd',smtp_password='must-not-be-returned'`,
		`UPDATE core_coresettings SET open_ai_token='test-token-must-not-be-returned',open_ai_model='test-model'`,
		`CREATE TABLE core_codesigntoken (id bigint,token text)`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: db}
	app := fiber.New()
	app.Get("/core/dashinfo/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{
			User: accounts.User{ID: 9}, Role: &accounts.Role{CanManageScripts: c.Get("X-Test-Script-Editor") == "1"},
		})
		return s.dashboardInfo(c)
	})
	res, err := app.Test(httptest.NewRequest("GET", "/core/dashinfo/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got map[string]any
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("status=%d body=%v", res.StatusCode, got)
	}
	for key, want := range map[string]any{"dark_mode": true, "client_tree_splitter": float64(30), "url_action": float64(42), "date_format": nil, "ai_provider": "test", "sso_enabled": true, "block_local_user_logon": false, "default_date_format": "yyyy-MM-dd", "token_is_expired": false, "open_ai_integration_enabled": false} {
		if value, exists := got[key]; !exists || value != want {
			t.Fatalf("%s=%v want %v", key, value, want)
		}
	}
	request := httptest.NewRequest("GET", "/core/dashinfo/", nil)
	request.Header.Set("X-Test-Script-Editor", "1")
	allowed, err := app.Test(request)
	if err != nil {
		t.Fatal(err)
	}
	defer allowed.Body.Close()
	got = map[string]any{}
	if err := json.NewDecoder(allowed.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if allowed.StatusCode != 200 || got["open_ai_integration_enabled"] != true {
		t.Fatalf("script editor did not receive the AI capability: %d", allowed.StatusCode)
	}
	for _, key := range []string{"password", "smtp_password", "open_ai_token", "minimax_token", "hetzner_token"} {
		if _, exists := got[key]; exists {
			t.Fatalf("unexpected secret field %s", key)
		}
	}
}
