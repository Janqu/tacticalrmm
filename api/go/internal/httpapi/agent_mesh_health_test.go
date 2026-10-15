package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNormalizeMeshHealthReport(t *testing.T) {
	now := time.Date(2026, 10, 12, 21, 55, 0, 0, time.UTC)
	raw := map[string]json.RawMessage{
		"exists":          json.RawMessage(`true`),
		"stale":           json.RawMessage(`false`),
		"service_ok":      json.RawMessage(`true`),
		"service":         json.RawMessage(`"active"`),
		"node_id":         json.RawMessage(`"node123"`),
		"session":         json.RawMessage(`"wayland"`),
		"mesh_ver":        json.RawMessage(`"1.2.5"`),
		"sha256":          json.RawMessage(`"` + strings.Repeat("ab", 32) + `"`),
		"expected_sha256": json.RawMessage(`"` + strings.Repeat("cd", 32) + `"`),
		"path":            json.RawMessage(`"/opt/tactical/meshagent"`),
		"ignored":         json.RawMessage(`"drop-me"`),
	}
	got, err := normalizeMeshHealthReport(raw, now)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(got, &out); err != nil {
		t.Fatal(err)
	}
	if out["reported_at"] != "2026-10-12T21:55:00Z" {
		t.Fatalf("reported_at %v", out["reported_at"])
	}
	if out["exists"] != true || out["service_ok"] != true || out["stale"] != false {
		t.Fatalf("bools %#v", out)
	}
	if out["service"] != "active" || out["session"] != "wayland" || out["mesh_ver"] != "1.2.5" {
		t.Fatalf("strings %#v", out)
	}
	if _, ok := out["ignored"]; ok {
		t.Fatal("unknown fields must be dropped")
	}

	if _, err := normalizeMeshHealthReport(map[string]json.RawMessage{}, now); err == nil {
		t.Fatal("exists required")
	}
	if _, err := normalizeMeshHealthReport(map[string]json.RawMessage{
		"exists": json.RawMessage(`"yes"`),
	}, now); err == nil {
		t.Fatal("invalid bool accepted")
	}
	if _, err := normalizeMeshHealthReport(map[string]json.RawMessage{
		"exists":  json.RawMessage(`true`),
		"service": json.RawMessage(`"` + strings.Repeat("x", 65) + `"`),
	}, now); err == nil {
		t.Fatal("oversized service accepted")
	}
}
