package httpapi

import (
	"net/url"
	"testing"
)

func TestMCPAgentTaskTarget(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      map[string]any
		wantError bool
	}{
		{"agent", map[string]any{"agent": "agent-123", "task_type": "manual"}, false},
		{"policy", map[string]any{"policy": float64(1), "task_type": "manual"}, false},
		{"missing", map[string]any{"task_type": "manual"}, true},
		{"ambiguous", map[string]any{"policy": float64(1), "agent": "agent-123", "task_type": "manual"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			_, err := executeMCPTool("save_automation_item", map[string]any{"kind": "task", "data": tc.body}, func(method, path string, q url.Values, body any) (any, error) {
				called = true
				if method != "POST" || path != "/tasks/" {
					t.Fatalf("unexpected route %s %s", method, path)
				}
				return nil, nil
			})
			if (err != nil) != tc.wantError || called == tc.wantError {
				t.Fatalf("err=%v called=%v", err, called)
			}
		})
	}
}
