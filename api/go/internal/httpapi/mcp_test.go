package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPProtocolCatalogAndSecurity(t *testing.T) {
	t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", "update_inventory_asset")
	var paths []string
	var queries []string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "caller-key" {
			t.Error("caller credential not forwarded")
		}
		paths = append(paths, r.URL.Path)
		queries = append(queries, r.URL.RawQuery)
		if r.RequestURI != r.URL.RequestURI() {
			t.Error("server-side RequestURI missing from in-process dispatch")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "PATCH" {
			w.WriteHeader(409)
			io.WriteString(w, `{"secret":"must not leak"}`)
			return
		}
		io.WriteString(w, `{"count":1,"results":[{"id":1}]}`)
	})
	handler := newMCPHandler(api, allowMCPTest)
	rpc := func(method string, params any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("X-API-KEY", "caller-key")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != 200 {
			t.Fatalf("%s: %d %s", method, out.Code, out.Body.String())
		}
		var response map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response["error"] != nil {
			t.Fatalf("RPC error: %v", response["error"])
		}
		return response["result"].(map[string]any)
	}
	result := rpc("tools/list", map[string]any{})
	tools := result["tools"].([]any)
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	if len(tools) != len(catalog) {
		t.Fatalf("tool count %d", len(tools))
	}
	for _, tool := range tools {
		definition := tool.(map[string]any)
		annotations := definition["annotations"].(map[string]any)
		if annotations["readOnlyHint"] == false && annotations["destructiveHint"] != true {
			t.Fatalf("write incorrectly marked safe: %v", definition["name"])
		}
	}
	call := func(name string, args any) map[string]any {
		return rpc("tools/call", map[string]any{"name": name, "arguments": args})
	}
	result = call("list_inventory_assets", map[string]any{"search": "printer", "source": "agent"})
	if result["isError"] == true || len(paths) != 1 || paths[0] != "/qdt_inventory/assets/" || !strings.Contains(queries[0], "source=agent") {
		t.Fatalf("read failed: %v %v", result, paths)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"get_inventory_asset", map[string]any{"asset_id": "../core/settings"}},
		{"get_snmp_device", map[string]any{"device_id": -1}},
		{"update_inventory_asset", map[string]any{"asset_id": 1, "changes": map[string]any{"name": "x"}}},
		{"update_inventory_asset", map[string]any{"asset_id": 1, "expected_version": 1, "changes": map[string]any{"expected_version": 2}}},
		{"create_inventory_from_agent", map[string]any{"agent_id": "../accounts/users"}},
		{"run_command", map[string]any{"agent_id": "a", "command": "mkfs.ext4 /dev/sda", "shell": "bash"}},
		{"control_service", map[string]any{"agent_id": "a", "service_name": "../../core/settings", "action": "start"}},
		{"start_backup", map[string]any{"profile_id": "../key"}},
		{"verify_backup", map[string]any{"run_id": "../key"}},
		{"verify_backup", map[string]any{"run_id": 1, "source": "other"}},
		{"verify_backup", map[string]any{"run_id": 1, "destination": "/overwrite"}},
		{"verify_backup", map[string]any{"run_id": 1, "target_agent": "../foreign"}},
		{"restore_backup", map[string]any{"run_id": 1}},
		{"restore_backup", map[string]any{"run_id": 1, "paths": []any{"a"}, "target_agent": "../foreign"}},
		{"preview_backup_file", map[string]any{"run_id": 1, "path": "bad\x00file"}},
		{"update_backup_profile", map[string]any{"profile_id": 1, "name": "lost update"}},
		{"update_backup_profile", map[string]any{"profile_id": 1, "expected_version": 1, "hooks": map[string]any{"pre": map[string]any{"script_id": 1, "timeout": 999}}}},
	} {
		if result := call(tc.name, tc.args); result["isError"] != true {
			t.Fatalf("accepted unsafe %s: %v", tc.name, result)
		}
		if len(paths) != 1 {
			t.Fatal("invalid argument reached API")
		}
	}
	result = call("update_inventory_asset", map[string]any{"asset_id": 1, "expected_version": 2, "changes": map[string]any{"notes": "new"}})
	raw, _ := json.Marshal(result)
	if result["isError"] != true || !bytes.Contains(raw, []byte("409")) || bytes.Contains(raw, []byte("must not leak")) {
		t.Fatalf("conflict not preserved or leaked: %s", raw)
	}
}

func TestMCPIngressRejectsAnonymousAndForeignOrigins(t *testing.T) {
	app := New(nil, nil, Config{AgentAPIURL: "https://api.example.test", Origins: []string{"https://rmm.example.test"}})
	for _, tc := range []struct {
		host, origin string
		status       int
	}{
		{"api.example.test", "", 401},
		{"api.example.test", "https://evil.test", 403},
		{"evil.test", "", 403},
		{"api.example.test", "https://rmm.example.test", 401},
		{"api.example.test", "https://rmm.example.test#fragment", 403},
		{"api.example.test", "https://rmm.example.test?", 403},
		{"api.example.test", "https://rmm.example.test/", 403},
		{"api.example.test", "null", 403},
	} {
		req := httptest.NewRequest("POST", "https://"+tc.host+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Fatalf("%s origin=%s got %d want %d", tc.host, tc.origin, res.StatusCode, tc.status)
		}
	}
}

func TestMCPPromptsLegacyParity(t *testing.T) {
	handler := newMCPHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("prompt must not call API") }), allowMCPTest)
	rpc := func(method string, params any, wantError bool) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		var response map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if (response["error"] != nil) != wantError {
			t.Fatalf("%s: %s", method, out.Body.String())
		}
		return response
	}
	listed := rpc("prompts/list", map[string]any{}, false)["result"].(map[string]any)["prompts"].([]any)
	if len(listed) != 6 {
		t.Fatalf("prompt count: %d", len(listed))
	}
	for _, tc := range []struct {
		name string
		args map[string]string
		text []string
	}{
		{"triage_device", map[string]string{"hostname": "server01"}, []string{"'server01' in QDT RMM", "get_agent_history", "without asking first"}},
		{"register_snmp_device", map[string]string{"ip": "192.0.2.1", "site_hint": "Office"}, []string{"192.0.2.1", "Office", "-1, -2 or -3", "confirm before"}},
		{"find_management_cards", map[string]string{"cidr": "192.0.2.0/24", "site_hint": "Office"}, []string{"over 192.0.2.0/24 at: Office", "max /22", "without confirmation"}},
		{"fleet_health", map[string]string{}, []string{"across all clients", "Read only: do not change anything"}}, {"plan_backup", map[string]string{"hostname": "server01"}, []string{"device 'server01'", "explicit confirmation", "Never ask for the password"}}, {"recover_backup", map[string]string{"hostname": "server01", "what": "invoices"}, []string{"Wanted: invoices.", "check_backup_recovery", "explicit confirmation"}},
		{"fleet_health", map[string]string{"client_name": "QDT"}, []string{"client 'QDT'", "Start with list_clients"}},
	} {
		result := rpc("prompts/get", map[string]any{"name": tc.name, "arguments": tc.args}, false)
		raw, _ := json.Marshal(result)
		for _, expected := range tc.text {
			if !strings.Contains(string(raw), expected) {
				t.Fatalf("%s lacks %q: %s", tc.name, expected, raw)
			}
		}
		if strings.Contains(string(raw), "Tactical RMM") {
			t.Fatal("old branding")
		}
	}
	rpc("prompts/get", map[string]any{"name": "triage_device", "arguments": map[string]string{}}, true)
	rpc("prompts/get", map[string]any{"name": "fleet_health", "arguments": map[string]string{"unknown": "value"}}, true)
}

func allowMCPTest(context.Context, string, string, bool) error { return nil }
