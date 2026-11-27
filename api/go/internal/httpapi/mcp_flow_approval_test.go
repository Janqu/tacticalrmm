package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func TestMCPFlowServiceEvidence(t *testing.T) {
	for _, test := range []struct {
		status, detail string
		confirmed      bool
	}{
		{"passing", "Status: running", false},
		{"failing", "Status: stopped", true},
		{"failing", "Status: paused", true},
		{"failing", "Status: start_pending", false},
		{"failing", "Access is denied", false},
	} {
		reply := map[string]any{"status": "ok", "result": map[string]any{"status": test.status, "more_info": test.detail}}
		port, output, _ := flowDeviceOutcome(reply, FlowNode{Type: "recheck"}, flowCheckSpec{CheckType: "winsvc"})
		if port != "success" || output["confirmed_problem"] != test.confirmed {
			t.Fatalf("%+v produced %s %+v", test, port, output)
		}
	}
}

func TestMCPFlowScheduledPhonePostgres(t *testing.T) {
	db := healthReportTestDB(t)
	addr := os.Getenv("QDT_SECURITY_TEST_REDIS")
	if addr == "" {
		t.Skip("set QDT_SECURITY_TEST_REDIS to a disposable local Redis address")
	}
	t.Setenv("QDT_MCP_PHONE_USER_ID", "29")
	t.Setenv("QDT_MCP_PHONE_REQUIRE_SIGNATURES", "true")
	t.Setenv("QDT_MCP_PHONE_URL", "https://web.example/mcp/approvals")
	t.Setenv("QDT_MCP_PUBLIC_URL", "https://mcp.example")
	t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", "schedule_flow_run")
	const agentID = "agent-visible-policy-fixture"
	const origin = "https://web.example"
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.Token{}); err != nil {
		t.Fatal(err)
	}
	for _, migration := range []string{"046_mcp_oauth", "072_automation_flows", "073_automation_flow_debug", "074_automation_flow_intent", "078_automation_flow_queue", "079_automation_flow_pause_request", "082_mcp_flow_approval"} {
		sql, err := os.ReadFile("../../migrations/" + migration + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
	}
	exec("ALTER TABLE agents_agent ADD maintenance_mode boolean NOT NULL DEFAULT false, ADD workstation_policy_id bigint")
	exec("UPDATE agents_agent SET agent_id=? WHERE id=21", agentID)
	exec(`ALTER TABLE checks_check ADD error_threshold integer NOT NULL DEFAULT 95, ADD warning_threshold integer NOT NULL DEFAULT 85,
 ADD pass_if_svc_not_exist boolean NOT NULL DEFAULT false, ADD pass_if_start_pending boolean NOT NULL DEFAULT false`)
	exec("UPDATE checks_check SET check_type='winsvc',svc_name='Spooler',agent_id=21 WHERE id=31")
	owner := accounts.User{ID: 29, Username: "flow-test", IsActive: true, IsSuperuser: true}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	graph := FlowGraph{1, []FlowNode{
		{"start", "start", map[string]any{"trigger": "manual"}},
		{"services", "recheck", map[string]any{"check_id": 31}},
		{"confirmed", "condition", map[string]any{"source": "services", "field": "confirmed_problem", "operator": "eq", "value": true}},
		{"ticket", "ticket", map[string]any{"title": "Spooler angehalten"}},
	}, []FlowEdge{{"start", "success", "services"}, {"services", "success", "confirmed"}, {"confirmed", "true", "ticket"}}}
	pinned, err := flowCheckSnapshots(db, []string{agentID}, graph)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(graph)
	snapshot, _ := json.Marshal(pinned)
	scope, _ := json.Marshal([]string{agentID})
	exec("INSERT INTO go_automation_flow(id,owner_id,name,graph,agent_ids,version) VALUES(1,29,'Dienstzustand',?::jsonb,?::jsonb,1)", string(data), string(scope))
	exec("INSERT INTO go_automation_flow_version(flow_id,version,graph,agent_ids,check_snapshots,publisher_id) VALUES(1,1,?::jsonb,?::jsonb,?::jsonb,29)", string(data), string(scope), string(snapshot))
	client := mcpOAuthClient{ID: mcpOAuthRandom(), Name: "Test client", RedirectURIs: json.RawMessage(`[]`)}
	grant := mcpOAuthGrant{ID: mcpOAuthRandom(), ClientID: client.ID, UserID: &owner.ID, Approved: true, ExpiresAt: time.Now().Add(time.Hour)}
	key := mcpOAuthRandom()
	for _, row := range []any{&client, &grant, &mcpOAuthToken{Hash: mcpOAuthHash(key), GrantID: grant.ID, Kind: "access", ExpiresAt: grant.ExpiresAt}} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := securityServer(db)
	s.Login.Redis = redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { s.Login.Redis.Close() })
	phone := mcpOAuthRandom()
	if err := s.Login.Redis.Set(t.Context(), "qdt:mcp:phone:{29}:device", mcpOAuthHash(phone), time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	privateKey, publicKey := testMCPPhoneKey(t)
	if err := s.Login.Redis.Set(t.Context(), "qdt:mcp:phone:{29}:public-key", publicKey, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerAutomationFlows(app)
	s.registerMCP(app, []string{origin})
	session := "Token " + securitySession(t, db, owner.ID, false)
	call := func(host, method, path, body, auth, cookie string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, host+path, strings.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: mcpPhoneCookie, Value: cookie})
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != code {
			t.Fatalf("%s %s: %d %s (want %d) %v", method, path, res.StatusCode, out, code, err)
		}
		return string(out)
	}
	due := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	mcpTool := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"schedule_flow_run","arguments":{"flow_id":1,"agent_id":%q,"run_at":%q}}}`, agentID, due)
	for range 2 {
		response := call("https://mcp.example", "POST", "/mcp", mcpTool, "Bearer "+key, "", 200)
		if !strings.Contains(response, `\"approval_id\":1`) || strings.Contains(response, `"isError":true`) {
			t.Fatal(response)
		}
	}
	const approvalURL = "/accounts/mcp-approvals/flows/"
	const phoneHost = "https://api.example"
	if got := call(phoneHost, "GET", approvalURL, "", session, phone, 200); !strings.Contains(got, `"status":"scheduled"`) {
		t.Fatal(got)
	}
	nonce := mcpScheduledChallenge(phone, "1")
	approve := fmt.Sprintf(`{"allow":true,"nonce":%q,"signature":%q}`, nonce, testMCPPhoneSign(t, privateKey, "flow", "1", nonce, true))
	call(phoneHost, "POST", approvalURL+"1/", approve, session, phone, 409)
	var count int64
	if err := db.Model(&automationFlowRun{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("a scheduled request ran without approval", count, err)
	}
	exec("UPDATE go_mcp_flow_approval SET due_at=now()-interval '1 second' WHERE id=1")
	if got := call(phoneHost, "GET", approvalURL, "", session, phone, 200); !strings.Contains(got, `"nonce":"`+nonce+`"`) {
		t.Fatal(got)
	}
	call(phoneHost, "POST", approvalURL+"1/", approve, session, "", 403)
	call(phoneHost, "POST", approvalURL+"1/", `{"allow":true}`, session, phone, 403)
	wrongNonce := mcpOAuthRandom()
	wrongChallenge := fmt.Sprintf(`{"allow":true,"nonce":%q,"signature":%q}`, wrongNonce, testMCPPhoneSign(t, privateKey, "flow", "1", wrongNonce, true))
	call(phoneHost, "POST", approvalURL+"1/", wrongChallenge, session, phone, 403)
	if got := call(phoneHost, "POST", approvalURL+"1/", approve, session, phone, 200); !strings.Contains(got, `"run_id":1`) {
		t.Fatal(got)
	}
	call(phoneHost, "POST", approvalURL+"1/", approve, session, phone, 409)
	if err := db.Model(&automationFlowRun{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal("the approval did not enqueue exactly one run", count, err)
	}
}
