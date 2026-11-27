package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPWritePolicy(t *testing.T) {
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	for _, allow := range []string{"", "*", "run_*", "RUN_COMMAND", "restore_backup_typo"} {
		t.Run("denied="+allow, func(t *testing.T) {
			t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", allow)
			handler := newMCPHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("blocked tool reached API") }), allowMCPTest)
			for _, def := range catalog {
				if def.ReadOnly {
					continue
				}
				result := mcpPolicyCall(t, handler, def.Name, map[string]any{"confirmed": true, "allow_write": true})
				if !strings.Contains(result, "Tool disabled by server policy") {
					t.Fatalf("%s was not policy-blocked: %s", def.Name, result)
				}
			}
		})
	}
	t.Run("explicit grant retains role checks", func(t *testing.T) {
		t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", " verify_backup ")
		calls := 0
		handler := newMCPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Header.Get("X-API-KEY") != "scoped-key" || r.URL.Path != "/qdt_backup/runs/9/verify/" {
				t.Fatal("wrong dispatch")
			}
			w.WriteHeader(http.StatusForbidden)
		}), allowMCPTest)
		result := mcpPolicyCall(t, handler, "verify_backup", map[string]any{"run_id": 9})
		if calls != 1 || !strings.Contains(result, "returned 403") {
			t.Fatalf("role denial lost: %s", result)
		}
		result = mcpPolicyCall(t, handler, "restore_backup", map[string]any{"run_id": 9, "paths": []string{}})
		if calls != 1 || !strings.Contains(result, "Tool disabled by server policy") {
			t.Fatalf("grant leaked: %s", result)
		}
	})
}

func mcpPolicyCall(t *testing.T, handler http.Handler, name string, args any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-API-KEY", "scoped-key")
	req.Header.Set("X-MCP-Allow-Write", "true")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != 200 {
		t.Fatalf("status=%d body=%s", out.Code, out.Body.String())
	}
	var response struct {
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil || !response.Result.IsError {
		t.Fatalf("expected tool error: %s", out.Body.String())
	}
	return out.Body.String()
}
