package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestMCPBackupDefaults(t *testing.T) {
	var definitions []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &definitions); err != nil {
		t.Fatal(err)
	}
	for _, def := range definitions {
		if def.Name != "update_backup_profile" {
			continue
		}
		r, err := def.InputSchema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		a := map[string]any{"profile_id": float64(1), "expected_version": float64(99), "name": "Conflict"}
		if err := r.ApplyDefaults(&a); err != nil {
			t.Fatal(err)
		}
		if len(a) != 3 {
			t.Fatalf("unexpected defaults: %#v", a)
		}
	}
}

func TestMCPBackupHookConfiguration(t *testing.T) {
	for _, hooks := range []map[string]any{
		{"pre": map[string]any{"script_id": float64(11), "timeout": float64(180)}, "post": map[string]any{"script_id": float64(12), "timeout": float64(60)}, "pre_failure": "abort", "post_when": "always"},
		{"pre": nil, "post": nil},
	} {
		called := false
		_, err := executeMCPTool("update_backup_profile", map[string]any{"profile_id": float64(7), "expected_version": float64(4), "hooks": hooks}, func(method, path string, q url.Values, body any) (any, error) {
			called = true
			data := body.(map[string]any)
			if method != "PATCH" || path != "/qdt_backup/profiles/7/" || data["expected_version"] != float64(4) || len(data) != 2 {
				t.Fatalf("unexpected hook update: %s %s %v", method, path, data)
			}
			raw, err := json.Marshal(data["hooks"])
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := parseBackupHooks(raw)
			if err != nil {
				t.Fatal(err)
			}
			if hooks["pre"] != nil && (parsed.Pre.ScriptID != 11 || parsed.Post.ScriptID != 12 || parsed.PreFailure != "abort" || parsed.PostWhen != "always") {
				t.Fatalf("hook settings lost: %+v", parsed)
			}
			if hooks["pre"] == nil && (parsed.Pre != nil || parsed.Post != nil) {
				t.Fatal("explicit hook removal lost")
			}
			return map[string]any{"ok": true}, nil
		})
		if err != nil || !called {
			t.Fatalf("called=%v err=%v", called, err)
		}
	}
}

func TestMCPBackupProfileRestoreAndSecrets(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-KEY") != "scoped-key" {
			t.Fatal("lost caller")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/qdt_backup/profiles/7/":
			if r.Method != "PATCH" || body["expected_version"] != float64(4) || body["chunk_bytes"] != float64(1048576) || body["agent"] != nil {
				t.Fatalf("profile: %v", body)
			}
			var schedule backupCalendar
			if json.Unmarshal([]byte(body["schedule"].(string)), &schedule) != nil || schedule.Timezone != "Europe/Berlin" || schedule.Kind != "weekly" {
				t.Fatal("schedule translation")
			}
		case "/qdt_backup/runs/9/restore/":
			if r.Method != "POST" || body["target_agent"] != "recovery" || body["source"] != "replica" || len(body["paths"].([]any)) != 2 {
				t.Fatalf("restore: %v", body)
			}
		case "/qdt_backup/runs/9/verify/":
			if r.Method != "POST" || body["target_agent"] != "recovery" || body["source"] != "replica" || len(body) != 2 {
				t.Fatalf("verify: %v", body)
			}
		case "/qdt_backup/runs/9/inspect/":
			if body["operation"] != "list" || body["view"] != "tree" || body["offset"] != float64(100) || body["query"] != "invoice" {
				t.Fatalf("browse: %v", body)
			}
		case "/qdt_backup/s3/":
			w.Write([]byte(`{"bucket":"default","access_key":"do-not-return","secret_key":"do-not-return"}`))
			return
		case "/qdt_backup/storages/":
			w.Write([]byte(`[{"id":2,"bucket":"named","access_key":"do-not-return","secret_key":"do-not-return"}]`))
			return
		default:
			t.Fatalf("unexpected route %s", r.URL.Path)
		}
		w.Write([]byte(`{"ok":true}`))
	})
	call := func(method, path string, query url.Values, body any) (any, error) {
		return mcpAPI(t.Context(), api, "scoped-key", method, path, query, body)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"update_backup_profile", map[string]any{"profile_id": float64(7), "expected_version": float64(4), "block_size_kib": float64(1024), "schedule": map[string]any{"kind": "weekly", "time": "02:00", "timezone": "Europe/Berlin", "weekdays": []any{float64(1), float64(5)}}}},
		{"restore_backup", map[string]any{"run_id": float64(9), "target_agent": "recovery", "source": "replica", "paths": []any{"C:/data/file.txt", "C:/data/folder"}}},
		{"verify_backup", map[string]any{"run_id": float64(9), "target_agent": "recovery", "source": "replica"}},
		{"browse_backup_files", map[string]any{"run_id": float64(9), "query": "invoice", "offset": float64(100)}},
		{"list_backup_storages", map[string]any{}},
	} {
		value, err := executeMCPTool(tc.name, tc.args, call)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(value)
		if strings.Contains(string(raw), "do-not-return") {
			t.Fatal("storage credential leaked")
		}
	}
	if _, err := executeMCPTool("update_backup_profile", map[string]any{"profile_id": float64(7), "expected_version": float64(4)}, call); err == nil {
		t.Fatal("empty change accepted")
	}
}
