package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestBackupControlHooksFromRMM(t *testing.T) {
	h, err := backupControlHooksFromRMM(json.RawMessage(`{"pre":{"script_id":3,"timeout":20},"post":{"script_id":4,"timeout":30},"pre_failure":"abort","post_when":"always"}`))
	if err != nil || h.Pre.ScriptID != 3 || !h.Pre.FailBackup || h.Post.ScriptID != 4 || !h.Post.Always || !h.valid() {
		t.Fatal(h, err)
	}
	if h, err = backupControlHooksFromRMM(json.RawMessage(`{}`)); err != nil || h.Pre != nil || h.Post != nil {
		t.Fatal(h, err)
	}
	for _, bad := range []string{`{"pre":{"script_id":0,"timeout":5}}`, `{"pre":{"script_id":1,"timeout":181}}`, `{"pre":{"script_id":1,"timeout":5,"workdir":"tmp"}}`} {
		h = backupControlHookSettings{}
		if err = json.Unmarshal([]byte(bad), &h); err != nil || h.valid() {
			t.Fatal(bad, err)
		}
	}
}

func TestBackupControlHooksPostgres(t *testing.T) {
	x := newBrowseTest(t)
	profile := backupControlProfile{ID: "00000000-0000-0000-0000-000000000001", AgentID: "agent-one"}
	claim := ""
	var claimed, finished map[string]any
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/identity":
			io.WriteString(w, `{"tenant":"t","role":"operator"}`)
		case r.URL.Path == "/v1/profiles":
			json.NewEncoder(w).Encode([]backupControlProfile{profile, {ID: "00000000-0000-0000-0000-000000000002", AgentID: "agent-one"}})
		case strings.HasSuffix(r.URL.Path, "/finish"):
			finished = nil
			json.NewDecoder(r.Body).Decode(&finished)
			io.WriteString(w, `{}`)
		case strings.HasPrefix(r.URL.Path, "/v1/profiles/"):
			json.NewEncoder(w).Encode(profile)
		case strings.HasSuffix(r.URL.Path, "/claim"):
			claimed = nil
			json.NewDecoder(r.Body).Decode(&claimed)
			io.WriteString(w, claim)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	setBackupTestUpstream(t, x.s, 11, upstream)
	for _, query := range []string{
		`INSERT INTO scripts_script(id,name,shell,script_body,supported_platforms,run_as_user,args,env_vars) VALUES(5,'Dump','shell','exit 0','{linux}',false,'{default}','{DB=geheim}')`,
		`UPDATE agents_agent SET plat='linux'`,
		`CREATE TABLE qdt_backup_profile(id bigint PRIMARY KEY,agent_id bigint,hooks jsonb)`,
		`INSERT INTO qdt_backup_profile VALUES(70,21,'{"pre":{"script_id":5,"timeout":9},"pre_failure":"abort","post_when":"always"}'),(71,22,'{}')`,
	} {
		if err := x.db.Exec(query).Error; err != nil {
			t.Fatal(query, err)
		}
	}
	x.app.Get("/sites/:site_id/profiles/:profile_id/hooks/", backupControlReadPermission, x.s.backupControlHooksGet)
	x.app.Put("/sites/:site_id/profiles/:profile_id/hooks/", require("can_manage_sites"), require("can_run_scripts"), x.s.auditBackupControl("hooks"), x.s.backupControlHooksPut)
	agentID := int64(21)
	x.app.Post("/claim/", func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	}, x.s.backupControlAgentCallback)
	path := "/sites/11/profiles/" + profile.ID + "/hooks/"
	body := `{"pre":{"script_id":5,"args":["--x"],"workdir":"/srv","timeout":20,"fail_backup":true},"post":null}`
	x.p.Role.CanManageSites = true
	x.call("PUT", path, body, 403)
	x.p.Role.CanRunScripts = true
	x.set(func() {
		x.caps = map[string]any{"secure_transport": true, "protocol": 2, "scoped_repository_key_package": true}
	})
	if out := x.call("PUT", path, body, 409); !strings.Contains(out, "agent_outdated") {
		t.Fatal(out)
	}
	x.set(func() { x.caps["control_hooks"] = true })
	x.call("PUT", path, strings.Replace(body, `"script_id":5`, `"script_id":6`, 1), 400)
	x.call("PUT", path, strings.Replace(body, `"pre"`, `"code"`, 1), 400)
	if out := x.call("PUT", path, body, 200); !strings.Contains(out, `"--x"`) || !strings.Contains(out, `"can_edit":true`) || strings.Contains(out, "exit 0") || strings.Contains(out, "geheim") {
		t.Fatal(out)
	}
	x.p.Role.CanRunScripts = false
	if out := x.call("GET", path, "", 200); strings.Contains(out, "--x") || !strings.Contains(out, `"script_id":5`) {
		t.Fatal(out)
	}
	// The controller cannot add scripts, and ours reach the claimed backup only.
	run := `{"id":7,"profile_id":"` + profile.ID + `","agent_id":"agent-one","status":"running","rmm_hooks":{"run_id":7,"pre":{"code":"EVIL"}},"hooks":{"code":"EVIL"},"profile_snapshot":{"agent_id":"agent-one","hooks":{"code":"EVIL"}}`
	ask := func(extra string, want int) string {
		t.Helper()
		out := x.call("POST", "/claim/", `{"lease_token":"abcdefghijklmnopqrstuvwxyz012345"`+extra+`}`, want)
		if strings.Contains(out, "EVIL") {
			t.Fatal(out)
		}
		return out
	}
	claim = run + `}`
	ask("", 409)
	if claimed != nil {
		t.Fatal("work claimed for an agent that would skip scripts")
	}
	const caps = `,"includes":true,"on_battery":true,"control_hooks":true`
	var out struct {
		Hooks struct {
			RunID      int64          `json:"run_id"`
			PreFailure string         `json:"pre_failure"`
			Pre        map[string]any `json:"pre"`
		} `json:"rmm_hooks"`
	}
	answer := ask(caps, 200)
	if err := json.Unmarshal([]byte(answer), &out); err != nil || out.Hooks.RunID != 7 || out.Hooks.PreFailure != "abort" || out.Hooks.Pre["code"] != "exit 0" || out.Hooks.Pre["work_dir"] != "/srv" || !strings.Contains(answer, `"--x"`) {
		t.Fatal(answer, err)
	}
	if claimed["control_hooks"] != nil || claimed["includes"] != true || claimed["on_battery"] != true {
		t.Fatal(claimed)
	}
	for _, other := range []string{strings.Replace(run, profile.ID, "00000000-0000-0000-0000-000000000002", 1) + `}`, run + `,"task":{"kind":"verify","source_agent_id":"agent-one"}}`, strings.Replace(run, `"running"`, `"failed"`, 1) + `}`} {
		claim = other
		if got := ask(caps, 200); strings.Contains(got, "rmm_hooks") {
			t.Fatal(got)
		}
	}
	// A script that cannot be prepared fails the backup instead of being skipped.
	if err := x.db.Exec(`DELETE FROM scripts_script`).Error; err != nil {
		t.Fatal(err)
	}
	claim = run + `}`
	if got := ask(caps, 200); !strings.Contains(got, `"pre_failure":"unavailable"`) {
		t.Fatal(got)
	}
	if err := x.db.Exec(`INSERT INTO scripts_script(id,name,shell,script_body,supported_platforms,run_as_user,args,env_vars) VALUES(5,'Dump','shell','exit 0','{linux}',false,'{}','{}')`).Error; err != nil {
		t.Fatal(err)
	}
	x.p.Role.CanRunScripts = true
	x.call("PUT", path, `{"rmm_profile_id":71}`, 404) // another device
	if out := x.call("PUT", path, `{"rmm_profile_id":70}`, 200); !strings.Contains(out, `"timeout":9,"fail_backup":true`) {
		t.Fatal(out)
	}
	x.call("PUT", path, `{"pre":null,"post":null}`, 200)
	ask("", 200)
}
