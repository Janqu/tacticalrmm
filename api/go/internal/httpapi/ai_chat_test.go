package httpapi

import (
	"context"
	"encoding/json"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/cmdsafety"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
)

type aiRecorded struct{ method, uri, body, auth string }

// aiFakeAPI stands in for the REST routes the tools call in-process.
func aiFakeAPI(t *testing.T) (aiCall, *[]aiRecorded) {
	t.Helper()
	var seen []aiRecorded
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		seen = append(seen, aiRecorded{c.Method(), string(c.Request().URI().RequestURI()), string(c.Body()), c.Get("Authorization")})
		return c.Next()
	})
	app.Get("/clients/", func(c fiber.Ctx) error {
		return c.JSON([]any{fiber.Map{"id": 1, "name": "A", "agent_count": 2, "extra": "x", "sites": []any{fiber.Map{"id": 3, "name": "S", "secret": "z"}}}})
	})
	app.Get("/agents/", func(c fiber.Ctx) error {
		return c.JSON([]any{fiber.Map{"agent_id": "a1", "hostname": "web-01", "plat": "linux", "id": 11}, fiber.Map{"agent_id": "a2", "hostname": "db-01"}})
	})
	app.Patch("/alerts/", func(c fiber.Ctx) error {
		return c.JSON([]any{fiber.Map{"id": 1, "alert_time": "2024-01-01"}, fiber.Map{"id": 2, "alert_time": "2024-03-01"}, fiber.Map{"id": 3, "alert_time": nil}})
	})
	app.Get("/agents/:id/eventlog/:log/:days/", func(c fiber.Ctx) error {
		return c.JSON([]any{fiber.Map{"n": 1, "eventType": "Error"}, fiber.Map{"n": 2, "eventType": "Info"}, fiber.Map{"n": 3, "eventType": "error"}})
	})
	app.Get("/agents/:id/ping/", func(c fiber.Ctx) error { return c.Status(403).JSON(fiber.Map{"detail": "nope"}) })
	app.Post("/agents/:id/cmd/", func(c fiber.Ctx) error { return c.JSON("me") })
	app.Post("/scripts/", func(c fiber.Ctx) error { return c.JSON("Script added") })
	app.Get("/scripts/", func(c fiber.Ctx) error {
		return c.JSON([]any{fiber.Map{"id": 1, "name": "x"}, fiber.Map{"id": 9, "name": "cleanup"}})
	})
	app.Post("/checks/:id/run/", func(c fiber.Ctx) error { c.Status(200); return nil })
	return aiInternalCall(context.Background(), adaptor.FiberApp(app), "Token caller", ""), &seen
}

func aiArgs(t *testing.T, raw string) map[string]any {
	t.Helper()
	calls := aiExtractToolCalls(`<tool_call>{"name":"x","arguments":` + raw + `}</tool_call>`)
	if len(calls) != 1 {
		t.Fatalf("bad args %s", raw)
	}
	return calls[0].Arguments
}

func aiJSON(v any) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.Encode(v)
	return strings.TrimSuffix(out.String(), "\n")
}

func TestAIChatToolDispatch(t *testing.T) {
	call, seen := aiFakeAPI(t)
	run := func(name, args string) map[string]any {
		*seen = nil
		return aiRunTool(name, aiArgs(t, args), call)
	}
	if got := aiJSON(run("list_clients", `{}`)); got != `{"ok":true,"result":[{"agent_count":2,"failing_checks":null,"id":1,"maintenance_mode":null,"name":"A","sites":[{"agent_count":null,"failing_checks":null,"id":3,"name":"S"}]}]}` {
		t.Fatalf("list_clients %s", got)
	}
	if (*seen)[0].auth != "Token caller" {
		t.Fatal("caller credential not forwarded")
	}
	out := run("list_agents", `{"client_id":2,"search":"WEB"}`)
	if (*seen)[0].uri != "/agents/?client=2" || !strings.Contains(aiJSON(out), `"hostname":"web-01"`) || strings.Contains(aiJSON(out), "db-01") || strings.Contains(aiJSON(out), `"id"`) {
		t.Fatalf("list_agents %s %v", aiJSON(out), *seen)
	}
	out = run("list_alerts", `{"limit":2}`)
	if (*seen)[0].body != `{"resolvedFilter":false,"snoozedFilter":false,"timeFilter":30}` || !strings.Contains(aiJSON(out), `[{"agent_id":null,"alert_time":"2024-03-01"`) || strings.Contains(aiJSON(out), `"id":3`) {
		t.Fatalf("list_alerts %s %v", aiJSON(out), *seen)
	}
	out = run("get_event_log", `{"agent_id":"abc","event_type":"ERROR","limit":1}`)
	if (*seen)[0].uri != "/agents/abc/eventlog/Application/1/" || aiJSON(out["result"]) != `[{"eventType":"error","n":3}]` {
		t.Fatalf("event log %s %v", aiJSON(out), *seen)
	}
	out = run("run_command", `{"agent_id":"abc","command":"whoami","shell":"bash"}`)
	if out["ok"] != true || (*seen)[0].body != `{"cmd":"whoami","run_as_user":false,"shell":"bash","timeout":30}` {
		t.Fatalf("run_command %s %v", aiJSON(out), *seen)
	}
	out = run("save_script", `{"name":"cleanup","script_body":"echo hi","shell":"shell"}`)
	if aiJSON(out) != `{"ok":true,"result":{"id":9,"name":"cleanup"}}` || len(*seen) != 2 {
		t.Fatalf("save_script %s", aiJSON(out))
	}
	out = run("run_checks", `{"agent_id":"abc"}`)
	if aiJSON(out) != `{"ok":true,"result":{"ok":true}}` || (*seen)[0].body != "" {
		t.Fatalf("empty body %s %v", aiJSON(out), *seen)
	}

	// The catastrophic-command block holds for every write path, before any request.
	for name, args := range map[string]string{
		"run_command":          `{"agent_id":"abc","command":"vssadmin delete shadows /all","shell":"cmd"}`,
		"run_script_code":      `{"agent_id":"abc","code":"rm -rf /"}`,
		"save_script":          `{"name":"x","script_body":"diskpart","shell":"cmd"}`,
		"save_automation_item": `{"kind":"task","data":{"policy":1,"task_type":"manual","actions":[{"type":"cmd","command":"format C: /q"}]}}`,
	} {
		out := run(name, args)
		if out["ok"] != false || out["error"] != cmdsafety.ErrDangerous.Error() || len(*seen) != 0 {
			t.Fatalf("%s not blocked: %s", name, aiJSON(out))
		}
	}
	for name, want := range map[string]string{
		`ping_agent {"agent_id":"abc"}`:                             `GET /agents/abc/ping/ failed [403]: {"detail":"nope"}`,
		`no_such_tool {}`:                                           "Unknown tool: no_such_tool",
		`ping_agent {"agent_id":"abc","x":1}`:                       "ping_agent() got an unexpected keyword argument 'x'",
		`ping_agent {}`:                                             "ping_agent() missing required argument: 'agent_id'",
		`ping_agent {"agent_id":"../clients"}`:                      "ping_agent() got an invalid value for argument 'agent_id'",
		`list_alerts {"days":1.5}`:                                  "list_alerts() got an invalid value for argument 'days'",
		`update_alert {"alert_id":1,"action":"delete"}`:             "update_alert() got an invalid value for argument 'action'",
		`update_alert {"alert_id":1,"action":"snooze"}`:             "snooze_days must be positive",
		`save_script {"name":"Vorlagen"}`:                           "name, script_body and shell are required to create a script",
		`update_snmp_device {"device_id":1}`:                        "nothing to update: pass at least one field",
		`discover_snmp_device {"agent_id":"a","ip":"{{global.x}}"}`: "template syntax ({{...}}) is not allowed in ip or community",
	} {
		parts := strings.SplitN(name, " ", 2)
		out := run(parts[0], parts[1])
		if out["ok"] != false || out["error"] != want {
			t.Fatalf("%s: %s", name, aiJSON(out))
		}
	}
	// Defaults are applied to a copy: the stored/proposed arguments stay as sent.
	args := aiArgs(t, `{"agent_id":"abc","command":"whoami","shell":"bash"}`)
	aiRunTool("run_command", args, call)
	if len(args) != 3 {
		t.Fatalf("arguments mutated: %v", args)
	}
	if len(aiChatTools) != 55 || !aiChatToolIndex["list_clients"].ReadOnly || aiChatToolIndex["run_command"].ReadOnly {
		t.Fatal("catalog drift")
	}
}

func TestAIChatParsing(t *testing.T) {
	content := "Erst\n<tool_call>\n{\"name\": \"ping_agent\", \"arguments\": {\"agent_id\": \"a\"}}\n</tool_call> dann " +
		`<tool_call>{"name": "x"}</tool_call><tool_call>{"name": "y", "arguments": []}</tool_call><tool_call>{broken}</tool_call>` +
		`<tool_call>{"name": "list_clients", "arguments": {}}</tool_call>`
	calls := aiExtractToolCalls(content)
	if len(calls) != 2 || calls[0].Name != "ping_agent" || calls[1].Name != "list_clients" {
		t.Fatalf("extract %+v", calls)
	}
	if got := aiStripToolCalls(content); got != "Erst\n dann" {
		t.Fatalf("strip %q", got)
	}
	scrubbed := aiJSON(aiScrub(map[string]any{"community": "supersecret", "api_key": "abc", "nested": []any{map[string]any{"Password": "", "token": 5}}, "name": "plain"}))
	if scrubbed != `{"api_key":"•••","community":"•••••••cret","name":"plain","nested":[{"Password":"","token":5}]}` {
		t.Fatalf("scrub %s", scrubbed)
	}
	if !strings.Contains(aiChatSystemPrompt, "- run_command: Run a shell command") || !strings.Contains(aiChatSystemPrompt, "read_only: False") {
		t.Fatal("system prompt")
	}
}

func TestAIProviderPost(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			w.WriteHeader(401)
		}
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &got)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer server.Close()
	p := aiProviderFrom(map[string]any{"ai_provider": "minimax", "minimax_token": "sk-test", "minimax_model": "m1", "open_ai_token": "other"})
	if p.label != "MiniMax" || p.url != aiProviderURLs["minimax"] {
		t.Fatalf("provider %+v", p)
	}
	p.url = server.URL
	status, body, err := p.post(context.Background(), []aiMessage{{"user", "hi"}}, 0.3, time.Second)
	if err != nil || status != 200 || got["model"] != "m1" || got["temperature"] != 0.3 || got["max_tokens"] != float64(4000) || string(body) == "" {
		t.Fatalf("post %d %v %v", status, err, got)
	}
	if p.redact("key sk-test leaked") != "key [redacted] leaked" {
		t.Fatal("redact")
	}
	p.url = "http://127.0.0.1:1"
	if _, _, err := p.post(context.Background(), nil, 0.3, time.Second); err == nil || strings.Contains(err.Error(), "sk-test") {
		t.Fatalf("transport error %v", err)
	}
}

func TestAIChatRoleAllowed(t *testing.T) {
	gf, tech := int64(1), int64(2)
	p := func(role *int64, superuser bool) *accounts.Principal {
		return &accounts.Principal{User: accounts.User{RoleID: role, IsSuperuser: superuser}}
	}
	t.Setenv("QDT_AI_CHAT_ROLE_IDS", "")
	if !aiChatRoleAllowed(p(&tech, false)) {
		t.Fatal("empty setting must keep old behaviour")
	}
	t.Setenv("QDT_AI_CHAT_ROLE_IDS", " 1 ")
	if !aiChatRoleAllowed(p(&gf, false)) || aiChatRoleAllowed(p(&tech, false)) ||
		aiChatRoleAllowed(p(nil, true)) || aiChatRoleAllowed(nil) {
		t.Fatal("chat must be bound to the configured role")
	}
}

// Tool results reach the external LLM only after the secret scrub.
func TestAIToolResultsAreScrubbedForLLM(t *testing.T) {
	outcome := map[string]any{"result": map[string]any{"community": "supersecret", "items": []any{map[string]any{"api_key": "abcdef1234"}}, "name": "plain"}}
	for _, message := range []aiMessage{aiConfirmedToolMessage("get_snmp_device", outcome), aiToolResultsMessage([]map[string]any{{"name": "get_snmp_device", "arguments": map[string]any{}, "outcome": outcome}})} {
		if strings.Contains(message.Content, "supersecret") || strings.Contains(message.Content, "abcdef1234") || !strings.Contains(message.Content, "plain") || !strings.Contains(message.Content, "1234") {
			t.Fatalf("unscrubbed tool result: %s", message.Content)
		}
	}
}
