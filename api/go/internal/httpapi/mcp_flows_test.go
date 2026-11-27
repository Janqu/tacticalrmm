package httpapi

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"
)

func TestMCPFlowLifecycleRoutes(t *testing.T) {
	tests := []struct {
		name, method, path string
		body               map[string]any
	}{
		{"list_flows", "GET", "/automation/flows/", nil},
		{"get_flow", "GET", "/automation/flows/7/", nil},
		{"validate_flow", "POST", "/automation/flows/validate/", map[string]any{"graph": map[string]any{}}},
		{"create_flow", "POST", "/automation/flows/", map[string]any{"name": "Check", "graph": map[string]any{}, "layout": map[string]any{}, "agent_ids": []any{}}},
		{"update_flow", "PUT", "/automation/flows/7/", map[string]any{"name": "Check", "graph": map[string]any{}, "layout": map[string]any{}, "agent_ids": []any{}, "draft_revision": 3}},
		{"publish_flow", "POST", "/automation/flows/7/publish/", map[string]any{"draft_revision": 3}},
		{"set_flow_enabled", "POST", "/automation/flows/7/enable/", map[string]any{"draft_revision": 3, "enabled": true}},
		{"delete_flow_draft", "DELETE", "/automation/flows/7/", map[string]any{"draft_revision": 3}},
		{"run_flow", "POST", "/automation/flows/7/run/", map[string]any{"agent_ids": []any{}}},
		{"list_flow_runs", "GET", "/automation/flows/7/runs/", nil},
		{"get_flow_run", "GET", "/automation/flow-runs/9/", nil},
		{"pause_flow_run", "POST", "/automation/flow-runs/9/pause/", map[string]any{}},
		{"continue_flow_run", "POST", "/automation/flow-runs/9/continue/", map[string]any{}},
		{"confirm_flow_run", "POST", "/automation/flow-runs/9/confirm/", map[string]any{"node_id": "task", "outcome": "success"}},
		{"abort_flow_run", "POST", "/automation/flow-runs/9/abort/", map[string]any{}},
	}
	args := map[string]any{"flow_id": 7, "run_id": 9, "draft_revision": 3, "name": "Check", "graph": map[string]any{}, "layout": map[string]any{}, "agent_ids": []any{}, "enabled": true, "node_id": "task", "outcome": "success"}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, err := executeMCPTool(tc.name, args, func(method, path string, query url.Values, body any) (any, error) {
				calls++
				if method != tc.method || path != tc.path || len(query) != 0 {
					t.Fatalf("got %s %s %v, want %s %s", method, path, query, tc.method, tc.path)
				}
				if tc.body != nil && !reflect.DeepEqual(body, tc.body) {
					t.Fatalf("body %#v, want %#v", body, tc.body)
				}
				return map[string]bool{"ok": true}, nil
			})
			if err != nil || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, definition := range catalog {
		seen[definition.Name] = true
	}
	for _, tc := range tests {
		if !seen[tc.name] {
			t.Errorf("missing tool %s", tc.name)
		}
	}
}
