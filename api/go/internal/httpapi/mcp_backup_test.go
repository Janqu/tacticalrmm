package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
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

func TestMCPBackupLegacyProfilesAreReadOnly(t *testing.T) {
	refuse := func(method, path string, q url.Values, body any) (any, error) {
		t.Fatalf("legacy write reached the API: %s %s", method, path)
		return nil, nil
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"create_backup_profile", map[string]any{"agent": "A1", "name": "neu", "paths": []any{"C:/"}}},
		{"start_backup", map[string]any{"profile_id": "7"}},
		{"update_backup_profile", map[string]any{"profile_id": "7", "expected_version": float64(4), "hooks": map[string]any{"pre": nil}}},
		{"update_backup_profile", map[string]any{"profile_id": "7", "expected_version": float64(4), "enabled": true}},
		{"update_backup_profile", map[string]any{"profile_id": "7", "expected_version": float64(4), "enabled": false, "name": "x"}},
	} {
		if _, err := executeMCPTool(tc.name, tc.args, refuse); !errors.Is(err, mcpBackupLegacyLocked) {
			t.Errorf("%s %v: %v", tc.name, tc.args, err)
		}
	}
	// Pausing and archiving still reach the legacy routes.
	for name, args := range map[string]map[string]any{
		"update_backup_profile":  {"profile_id": "7", "expected_version": float64(4), "enabled": false},
		"archive_backup_profile": {"profile_id": "7"},
	} {
		called := false
		_, err := executeMCPTool(name, args, func(method, path string, q url.Values, body any) (any, error) {
			called = true
			if !strings.HasPrefix(path, "/qdt_backup/profiles/7/") || method == "GET" {
				t.Fatalf("%s: %s %s", name, method, path)
			}
			return map[string]any{"ok": true}, nil
		})
		if err != nil || !called {
			t.Fatalf("%s: called=%v err=%v", name, called, err)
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

func TestMCPBackupControlTools(t *testing.T) {
	const plan, profile = "1c2d3e4f-0000-4000-8000-000000000001", "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11"
	type request struct {
		method, path, key string
		body              map[string]any
	}
	var seen []request
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, request{r.Method, r.URL.Path, r.Header.Get("Idempotency-Key"), body})
		switch r.URL.Path {
		case "/qdt_backup/control/plans/" + plan + "/members/A4/":
			w.WriteHeader(204)
		case "/qdt_backup/control/plans/" + plan + "/members/A4/apply/":
			raw, _ := json.Marshal(backupControlPlanMember{SiteID: 11, AgentID: "A4", ProfileID: ptr(profile), KeyReady: true, AppliedVersion: 3, LastState: "done"})
			w.Write(raw)
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	})
	call := func(method, path string, query url.Values, body any) (any, error) {
		return mcpAPI(t.Context(), api, "scoped-key", method, path, query, body)
	}
	run := func(name string, args map[string]any) any {
		t.Helper()
		seen = nil
		value, err := executeMCPTool(name, args, call)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return value
	}
	expect := func(i int, method, path string) request {
		t.Helper()
		if len(seen) <= i || seen[i].method != method || seen[i].path != path {
			t.Fatalf("call %d: want %s %s, got %+v", i, method, path, seen)
		}
		if method != "GET" && seen[i].key == "" {
			t.Fatalf("%s %s without Idempotency-Key", method, path)
		}
		return seen[i]
	}
	member := run("add_backup_plan_member", map[string]any{"plan_id": plan, "agent_id": "A4"}).(map[string]any)
	expect(0, "PUT", "/qdt_backup/control/plans/"+plan+"/members/A4/")
	expect(1, "POST", "/qdt_backup/control/plans/"+plan+"/members/A4/apply/")
	if member["profile_id"] != profile || member["last_state"] != "done" || seen[0].key == seen[1].key {
		t.Fatalf("member: %v", member)
	}
	run("add_backup_plan_member", map[string]any{"plan_id": plan, "agent_id": "A4", "apply": false})
	if len(seen) != 1 {
		t.Fatalf("apply=false applied: %+v", seen)
	}
	run("save_backup_plan", map[string]any{"plan_id": plan, "expected_version": float64(3), "name": "Server", "settings": map[string]any{"source_kind": "files"}})
	if body := expect(0, "PUT", "/qdt_backup/control/plans/"+plan+"/").body; body["version"] != float64(3) || body["name"] != "Server" {
		t.Fatalf("plan update: %v", body)
	}
	run("start_backup", map[string]any{"profile_id": profile, "site_id": float64(11)})
	expect(0, "POST", "/qdt_backup/control/sites/11/profiles/"+profile+"/runs/")
	run("restore_backup", map[string]any{"site_id": float64(11), "run_id": float64(41), "target_agent": "R", "paths": []any{"C:/Daten/a.txt"}, "destination": "D:/Restore"})
	if body := expect(0, "POST", "/qdt_backup/control/sites/11/runs/41/recovery/").body; body["kind"] != "restore" || body["agent_id"] != "R" || body["restore_path"] != "D:/Restore" || body["target"] != nil {
		t.Fatalf("restore: %v", body)
	}
	run("restore_backup", map[string]any{"site_id": float64(11), "run_id": float64(41), "target_agent": "A4", "paths": []any{}, "target": "original", "conflict": "rename", "destination": "ignored"})
	if body := expect(0, "POST", "/qdt_backup/control/sites/11/runs/41/recovery/").body; body["target"] != "original" || body["conflict"] != "rename" || body["restore_path"] != nil {
		t.Fatalf("restore original: %v", body)
	}
	run("verify_backup", map[string]any{"site_id": float64(11), "run_id": float64(41), "target_agent": "R", "source_location": "local"})
	if body := expect(0, "POST", "/qdt_backup/control/sites/11/runs/41/recovery/").body; body["kind"] != "verify" || body["paths"] != nil || body["source_location"] != "local" {
		t.Fatalf("verify: %v", body)
	}
	run("copy_backup_key", map[string]any{"site_id": float64(11), "run_id": float64(41), "target_agent": "R", "password": "geheim-genug-123"})
	if body := expect(0, "POST", "/qdt_backup/control/sites/11/runs/41/recovery-key/").body; body["password"] != "geheim-genug-123" || body["agent_id"] != "R" {
		t.Fatalf("key copy: %v", body)
	}
	run("browse_backup_files", map[string]any{"site_id": float64(11), "run_id": float64(41), "target_agent": "R", "query": "rechnung"})
	expect(0, "POST", "/qdt_backup/control/sites/11/runs/41/search/")
	run("cancel_backup", map[string]any{"site_id": float64(11), "run_id": float64(41)})
	expect(0, "POST", "/qdt_backup/control/sites/11/runs/41/cancel/")
	run("get_backup_key_status", map[string]any{"site_id": float64(11), "profile_id": profile})
	expect(0, "GET", "/qdt_backup/control/sites/11/profiles/"+profile+"/key-status/")
	run("list_backup_destinations", map[string]any{"site_id": float64(11)})
	expect(0, "GET", "/qdt_backup/control/sites/11/nodes/")
	// Controller profiles follow their plan; changing one directly would be overwritten.
	if _, err := executeMCPTool("update_backup_profile", map[string]any{"profile_id": profile, "site_id": float64(11), "enabled": false}, call); err == nil {
		t.Fatal("controller profile changed outside its plan")
	}
	if _, err := executeMCPTool("start_backup", map[string]any{"profile_id": profile}, call); err == nil {
		t.Fatal("controller start without site")
	}
}

func TestMCPBackupMergesBothSources(t *testing.T) {
	call := mcpBackupFixture(t, map[string]string{
		"/qdt_backup/control/fleet/": mcpBackupFleetSample(t),
		"/qdt_backup/profiles/":      `[{"id":1,"agent":"A1","enabled":true}]`,
		"/qdt_backup/runs/":          `[{"id":9,"status":"success","profile":1}]`,
	})
	profiles := mcpRows(mustMCP(t, "list_backup_profiles", map[string]any{}, call))
	if len(profiles) != 3 || profiles[0]["source"] != "legacy" || profiles[1]["source"] != "control" || profiles[1]["site_id"] != float64(11) || profiles[1]["repo_id"] != "r1" {
		t.Fatalf("profiles: %v", profiles)
	}
	// The legacy route filters by itself; the fixture ignores the query.
	if only := mcpRows(mustMCP(t, "list_backup_profiles", map[string]any{"agent_id": "A5"}, call)); len(only) != 2 || only[1]["agent_id"] != "A5" {
		t.Fatalf("agent filter: %v", only)
	}
	runs := mcpRows(mustMCP(t, "list_backup_runs", map[string]any{}, call))
	if len(runs) != 2 || runs[0]["source"] != "legacy" || runs[1]["source"] != "control" || runs[1]["profile_snapshot"] != nil {
		t.Fatalf("runs: %v", runs)
	}
	// A controller profile id only matches controller runs.
	if runs := mcpRows(mustMCP(t, "list_backup_runs", map[string]any{"profile_id": "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11"}, call)); len(runs) != 1 || runs[0]["id"] != float64(41) {
		t.Fatalf("profile filter: %v", runs)
	}
}

func TestMCPBackupControlRecoveryPreflight(t *testing.T) {
	const profile = "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11"
	finished := time.Date(2026, 12, 13, 2, 30, 0, 0, time.UTC)
	status, _ := json.Marshal(backupControlRecoveryStatus{ProfileID: profile, LastBackup: &backupControlEvidence{RunID: 41, Status: "uploaded", FinishedAt: finished}})
	runs, _ := json.Marshal([]backupControlRun{{ID: 42, ProfileID: profile, Status: "failed"}, {ID: 41, ProfileID: profile, Status: "uploaded"}})
	call := mcpBackupFixture(t, map[string]string{
		"/qdt_backup/control/sites/11/profiles/" + profile + "/recovery-status/": string(status),
		"/qdt_backup/control/sites/11/runs/":                                     string(runs),
	})
	out := mustMCP(t, "check_backup_recovery", map[string]any{"profile_id": profile, "site_id": float64(11)}, call).(map[string]any)
	if out["run"].(map[string]any)["id"] != float64(41) || len(out["blockers"].([]any)) != 0 || len(out["warnings"].([]any)) != 2 {
		t.Fatalf("%v", out)
	}
	out = mustMCP(t, "check_backup_recovery", map[string]any{"profile_id": profile, "site_id": float64(11), "run_id": float64(42)}, call).(map[string]any)
	if len(out["blockers"].([]any)) != 1 {
		t.Fatalf("failed run accepted: %v", out)
	}
}

func mustMCP(t *testing.T, name string, args map[string]any, call mcpAPICall) any {
	t.Helper()
	value, err := executeMCPTool(name, args, call)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	// As the MCP client receives it.
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
