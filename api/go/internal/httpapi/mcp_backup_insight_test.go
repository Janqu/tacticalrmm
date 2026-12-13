package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func mcpBackupFixture(t *testing.T, replies map[string]string) mcpAPICall {
	return func(method, path string, q url.Values, body any) (any, error) {
		raw, ok := replies[path]
		if !ok || method != "GET" {
			t.Fatalf("unexpected call %s %s", method, path)
		}
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		return v, nil
	}
}

// mcpBackupFleetSample is the fleet answer of the RMM bridge, built from its own types so
// the fixture cannot drift from the handler.
func mcpBackupFleetSample(t *testing.T) string {
	t.Helper()
	created := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	raw, err := json.Marshal([]backupControlFleetSite{{SiteID: 11, State: "ok",
		Profiles: []backupControlProfile{{ID: "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11", Name: "Server [Plan 1c2d3e4f]", AgentID: "A4", RepoID: "r1", Paths: []string{"C:/Daten"}, CreatedAt: created},
			{ID: "5d0c8a9b-1111-4c55-9a7e-2f8f8f1d0a22", Name: "Laptop", AgentID: "A5", RepoID: "r2", Paths: []string{"/home"}, CreatedAt: created}},
		Runs:   []backupControlRun{{ID: 41, ProfileID: "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11", AgentID: "A4", Status: "uploaded", CreatedAt: created}},
		Alerts: []backupControlAlert{{Kind: "overdue", ProfileID: "5d0c8a9b-1111-4c55-9a7e-2f8f8f1d0a22", AgentID: "A5", Since: created}}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestMCPBackupOverview(t *testing.T) {
	call := mcpBackupFixture(t, map[string]string{
		"/qdt_backup/control/fleet/": mcpBackupFleetSample(t),
		"/qdt_backup/overview/": `{"profiles":[
			{"id":1,"name":"a","client":"X","agent":"h1","enabled":true,"recovery_ready":true,"latest":{"id":5,"health":"success"}},
			{"id":2,"name":"b","client":"X","agent":"h2","enabled":true,"recovery_ready":true,"latest":{"id":6,"health":"failed","error":"boom","log_tail":"raw-log"}},
			{"id":3,"name":"c","client":"Y","agent":"h3","enabled":true,"recovery_ready":false,"latest":{"id":7,"health":"success"}}]}`,
		"/qdt_backup/profiles/": `[{"id":1,"agent":"A1","enabled":true},{"id":2,"agent":"A2","enabled":true},{"id":3,"agent":"A3","enabled":false}]`,
		"/agents/":              `[{"agent_id":"A1","hostname":"h1","client_name":"X"},{"agent_id":"A3","hostname":"h3","client_name":"Y"},{"agent_id":"A4","hostname":"h4","client_name":"X"}]`,
	})
	v, err := executeMCPTool("get_backup_overview", map[string]any{"attention_only": true}, call)
	if err != nil {
		t.Fatal(err)
	}
	out := v.(map[string]any)
	rows := out["profiles"].([]map[string]any)
	// A4 is protected by its controller profile; A5 (client unknown here) only shows unfiltered.
	if len(rows) != 3 || rows[0]["state"] != "failed" || rows[1]["reasons"].([]string)[0] != "recovery_key_not_secured" || out["unprotected_total"] != 1 {
		t.Fatalf("%v", out)
	}
	if rows[2]["source"] != "control" || rows[2]["state"] != "never_run" || rows[2]["site_id"] != float64(11) || rows[0]["source"] != "legacy" {
		t.Fatalf("controller rows: %v", rows)
	}
	if raw, _ := json.Marshal(out); strings.Contains(string(raw), "raw-log") {
		t.Fatal("log leaked")
	}
	v, _ = executeMCPTool("get_backup_overview", map[string]any{"attention_only": false, "client": "x"}, call)
	out = v.(map[string]any)
	if len(out["profiles"].([]map[string]any)) != 3 || out["unprotected_total"] != 0 || out["counts"].(map[string]int)["ok"] != 2 {
		t.Fatalf("client filter: %v", out)
	}
}

func TestMCPBackupRecoveryPreflight(t *testing.T) {
	replies := map[string]string{
		"/qdt_backup/profiles/":        `[{"id":1,"source_agent":"GONE","recovery_ready":false}]`,
		"/qdt_backup/runs/":            `[{"id":9,"status":"failed"},{"id":8,"status":"success","replica_status":"running"}]`,
		"/qdt_backup/recovery-agents/": `[{"agent_id":"R"}]`,
		"/qdt_backup/runs/8/restores/": `[{"id":3,"status":"failed"}]`,
	}
	check := func(args map[string]any, blockers, warnings int) {
		t.Helper()
		args["profile_id"] = float64(1)
		v, err := executeMCPTool("check_backup_recovery", args, mcpBackupFixture(t, replies))
		if err != nil {
			t.Fatal(err)
		}
		out := v.(map[string]any)
		if len(out["blockers"].([]string)) != blockers || len(out["warnings"].([]string)) != warnings {
			t.Fatalf("%v", out)
		}
	}
	check(map[string]any{}, 0, 2)
	check(map[string]any{"source": "replica"}, 1, 2)
	check(map[string]any{"run_id": float64(9)}, 1, 1)
	check(map[string]any{"run_id": float64(77)}, 1, 1)
	replies["/qdt_backup/profiles/"] = `[{"id":1,"source_agent":"R","recovery_ready":true}]`
	replies["/qdt_backup/runs/8/restores/"] = `[{"id":3,"status":"success"}]`
	check(map[string]any{}, 0, 0)
}

func TestMCPBackupErrorDetailIsAllowlisted(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := 400
		if r.URL.Query().Get("fail") != "" {
			code = 500
		}
		w.WriteHeader(code)
		w.Write([]byte(`{"paths":["detail-text"]}`))
	})
	for _, tc := range []struct {
		method, path, fail string
		want               bool
	}{
		{"POST", "/qdt_backup/profiles/", "", true}, {"PATCH", "/qdt_backup/profiles/7/", "", true},
		{"POST", "/qdt_backup/runs/7/restore/", "", true}, {"POST", "/qdt_backup/profiles/7/key/", "", false},
		{"POST", "/qdt_backup/runs/7/inspect/", "", false}, {"POST", "/qdt_backup/storages/", "", false},
		{"POST", "/agents/x/cmd/", "", false}, {"POST", "/qdt_backup/profiles/", "1", false},
	} {
		_, err := mcpAPI(t.Context(), api, "k", tc.method, tc.path, url.Values{"fail": {tc.fail}}, nil)
		if err == nil || strings.Contains(err.Error(), "detail-text") != tc.want {
			t.Errorf("%s %s: %v", tc.method, tc.path, err)
		}
	}
}
