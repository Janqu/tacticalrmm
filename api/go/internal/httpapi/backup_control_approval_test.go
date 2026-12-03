package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

const approvalProfile = "00000000-0000-0000-0000-000000000001"

type approvalTest struct {
	*browseTest
	t *testing.T
}

func newApprovalTest(t *testing.T) *approvalTest {
	x := &approvalTest{newBrowseTest(t), t}
	agentID := int64(21)
	x.app.Post("/claim/", func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	}, x.s.backupControlAgentCallback)
	x.app.Post("/sites/:site_id/runs/:run_id/cancel/", x.s.backupControlOperation)
	x.claim = backupControlRun{ID: 9, AgentID: "agent-one", RepoID: keyTestRepo, ProfileID: approvalProfile, Status: "running", ProfileSnapshot: x.run.ProfileSnapshot}
	return x
}

func (x *approvalTest) exec(query string, args ...any) {
	x.t.Helper()
	if err := x.db.Exec(query, args...).Error; err != nil {
		x.t.Fatal(err)
	}
}

func (x *approvalTest) row() (row backupControlConnection) {
	x.t.Helper()
	if err := x.db.Table("qdt_backup_control_connection").Where("site_id=11").Take(&row).Error; err != nil {
		x.t.Fatal(err)
	}
	return
}

// claims answers whether the device got the work; a refusal is reported to the controller.
func (x *approvalTest) claims(lease string, want bool) string {
	x.t.Helper()
	x.set(func() { x.finished = nil })
	status := 200
	if !want {
		status = 409
	}
	out := x.call("POST", "/claim/", `{"lease_token":"`+lease+`","recovery_jobs":true,"control_hooks":true}`, status)
	if !want && (!strings.Contains(out, "order_refused") || x.finished == nil || x.finished["status"] != "failed" || x.finished["lease_token"] != lease) {
		x.t.Fatal(out, x.finished)
	}
	return out
}

var leaseA, leaseB = strings.Repeat("a", 32), strings.Repeat("b", 32)

func TestBackupControlRecoveryOrderPostgres(t *testing.T) {
	x := newApprovalTest(t)
	task := func(change func(*backupControlRun)) {
		x.set(func() {
			x.claim.ProfileSnapshot, x.claim.RepoID = x.run.ProfileSnapshot, keyTestRepo
			x.claim.Task = &backupControlRecoveryTask{Kind: "restore", SourceRunID: 7, SourceAgentID: "agent-one", SourceLocation: "online", RestorePath: "/r", Paths: []string{"/srv/a"}}
			if change != nil {
				change(&x.claim)
			}
		})
	}
	order := func(want int) {
		t.Helper()
		x.call("POST", "/sites/11/runs/7/recovery/", `{"kind":"restore","agent_id":"agent-one","source_location":"online","paths":["/srv/a"],"restore_path":"/r"}`, want)
	}
	// Nobody ordered it, for example the controller itself or before the update.
	task(nil)
	if out := x.claims(leaseA, false); !strings.Contains(out, "nicht im RMM erteilt") {
		t.Fatal(out)
	}
	order(202)
	for name, change := range map[string]func(*backupControlRun){
		"path":     func(r *backupControlRun) { r.Task.RestorePath = "/etc" },
		"target":   func(r *backupControlRun) { r.Task.Target, r.Task.Conflict = "original", "overwrite" },
		"conflict": func(r *backupControlRun) { r.Task.Conflict = "overwrite" },
		"paths":    func(r *backupControlRun) { r.Task.Paths = []string{"/"} },
		"source":   func(r *backupControlRun) { r.Task.SourceRunID = 6 },
		"agent":    func(r *backupControlRun) { r.Task.SourceAgentID = "agent-new" },
		"location": func(r *backupControlRun) { r.Task.SourceLocation = "local" },
		"repo":     func(r *backupControlRun) { r.RepoID = "00000000-0000-0000-0000-00000000000f" },
		"roots":    func(r *backupControlRun) { r.ProfileSnapshot.Paths = []string{"/"} },
		"local":    func(r *backupControlRun) { r.ProfileSnapshot.DestinationPath = "/evil" },
		"verify":   func(r *backupControlRun) { r.Task.Kind = "verify" },
	} {
		task(change)
		if out := x.claims(leaseA, false); strings.Contains(out, "restore_path") {
			t.Fatal(name, out)
		}
	}
	task(nil)
	x.claims(leaseA, true)
	x.claims(leaseA, true)  // a lost answer
	x.claims(leaseB, false) // but nobody else, and not again
	// A crash before the run ID was stored: the claim takes the order, once.
	crashed := func() {
		t.Helper()
		x.exec("DELETE FROM qdt_backup_control_task")
		if _, err := backupControlOrderTask(x.db, x.row(), x.claim, "u"); err != nil {
			t.Fatal(err)
		}
	}
	crashed()
	x.claims(leaseA, true)
	x.claims(leaseB, false)
	crashed()
	x.exec("UPDATE qdt_backup_control_task SET created_at=now()-interval '8 days'")
	x.claims(leaseA, false)
	// Another connection has other orders.
	x.exec("UPDATE qdt_backup_control_task SET created_at=now(),tenant='other'")
	x.claims(leaseA, false)
	// What the controller answers must be what was asked for.
	x.exec("DELETE FROM qdt_backup_control_task")
	x.set(func() { x.recoveredAs = func(task *backupControlRecoveryTask) { task.RestorePath = "/etc" } })
	order(502)
	x.set(func() { x.recoveredAs = nil; x.grant = 409 })
	order(409)
	x.set(func() { x.grant = 200 })
	var n int64
	if x.db.Table("qdt_backup_control_task").Count(&n); n != 0 {
		t.Fatal("order of a refused restore kept")
	}
	// Canceled while waiting: not handed out later.
	order(202)
	task(nil)
	x.p.Role.CanManageSites = true
	x.call("POST", "/sites/11/runs/9/cancel/", "", 200)
	x.claims(leaseA, false)
	// Checks ordered by the controller write nothing.
	task(func(r *backupControlRun) { r.Task.Kind, r.Task.RestorePath, r.Task.Paths = "verify", "", nil })
	x.claims(leaseA, true)
	// Their local source is still the known one.
	if err := backupControlKnow(x.db, x.row(), backupControlProfile{ID: approvalProfile, AgentID: "agent-one", StorageMode: "local_then_online", DestinationPath: "/mnt/other"}); err != nil {
		t.Fatal(err)
	}
	x.claims(leaseA, false)
}

func TestBackupControlBackupOrderPostgres(t *testing.T) {
	x := newApprovalTest(t)
	x.set(func() { x.claim.ProfileSnapshot.Excludes = []string{"*.tmp"} })
	x.claims(leaseA, true) // not known yet
	saved := x.claim.ProfileSnapshot
	saved.ID = approvalProfile
	if err := backupControlKnow(x.db, x.row(), saved); err != nil {
		t.Fatal(err)
	}
	x.claims(leaseA, true)
	for _, change := range []func(*backupControlProfile){
		func(p *backupControlProfile) { p.Paths = []string{"/"} },
		func(p *backupControlProfile) { p.Excludes = nil },
		func(p *backupControlProfile) { p.Options = &backupControlOptions{Includes: []string{"x"}} },
		func(p *backupControlProfile) { p.DestinationPath = "/evil" },
		func(p *backupControlProfile) { p.StorageMode = "online" },
	} {
		x.set(func() { x.claim.ProfileSnapshot = saved; change(&x.claim.ProfileSnapshot) })
		x.claims(leaseA, false)
	}
	// A change whose answer was lost: both are what the RMM asked for.
	x.set(func() { x.claim.ProfileSnapshot = saved; x.claim.ProfileSnapshot.Paths = []string{"/new"} })
	if err := backupControlExpect(x.db, x.row(), approvalProfile, backupControlSettingsOf(x.claim.ProfileSnapshot)); err != nil {
		t.Fatal(err)
	}
	x.claims(leaseA, true)
	x.set(func() { x.claim.ProfileSnapshot = saved })
	x.claims(leaseA, true)
	// Refused: only the old one. Confirmed: only the new one.
	if err := backupControlSettle(x.db, x.row(), approvalProfile, fiber.NewError(409)); err != nil {
		t.Fatal(err)
	}
	x.set(func() { x.claim.ProfileSnapshot.Paths = []string{"/new"} })
	x.claims(leaseA, false)
	_ = backupControlExpect(x.db, x.row(), approvalProfile, backupControlSettingsOf(x.claim.ProfileSnapshot))
	if err := backupControlSettle(x.db, x.row(), approvalProfile, nil); err != nil {
		t.Fatal(err)
	}
	x.claims(leaseA, true)
	x.set(func() { x.claim.ProfileSnapshot = saved })
	x.claims(leaseA, false)
}

func TestBackupControlHookReplayPostgres(t *testing.T) {
	x := newApprovalTest(t)
	row := x.row()
	x.exec(`UPDATE agents_agent SET plat='linux'`)
	x.exec(`INSERT INTO scripts_script(id,name,shell,script_body,supported_platforms,run_as_user,args,env_vars) VALUES(5,'Dump','shell','exit 0','{linux}',false,'{}','{}'),(6,'Bat','cmd','exit 0','{linux}',false,'{}','{}')`)
	x.exec(`INSERT INTO qdt_backup_control_hook(site_id,profile_id,agent_id,settings,updated_by,base_url,tenant) VALUES(11,?,'agent-one','{"pre":{"script_id":5,"timeout":5}}','u',?,?)`, approvalProfile, row.BaseURL, row.Tenant)
	// The device has scripts, so nothing unknown runs on it.
	if out := x.claims(leaseA, false); !strings.Contains(out, "nicht bekannt") {
		t.Fatal(out)
	}
	saved := x.claim.ProfileSnapshot
	saved.ID = approvalProfile
	if err := backupControlKnow(x.db, row, saved); err != nil {
		t.Fatal(err)
	}
	hooks := func(id int64, lease string, want bool) string {
		t.Helper()
		x.set(func() { x.claim.ID = id })
		out := ""
		if want || id == 9 {
			out = x.claims(lease, want)
		} else {
			out = x.call("POST", "/claim/", `{"lease_token":"`+lease+`","recovery_jobs":true,"control_hooks":true}`, 409)
		}
		if strings.Contains(out, "rmm_hooks") != want {
			t.Fatal(out)
		}
		return out
	}
	hooks(9, leaseA, true)
	hooks(9, leaseA, true)
	if out := hooks(9, leaseB, false); !strings.Contains(out, "bereits ausgegeben") {
		t.Fatal(out)
	}
	if out := hooks(10, leaseB, false); !strings.Contains(out, "weniger als einer Minute") {
		t.Fatal(out)
	}
	x.exec(`UPDATE qdt_backup_control_hook_run SET delivered_at=now()-interval '2 minutes'`)
	hooks(10, leaseB, true)
	x.exec(`UPDATE qdt_backup_control_hook_run SET delivered_at=now()-interval '2 minutes'`)
	x.set(func() { x.claim.ProfileID = "00000000-0000-0000-0000-00000000000e" })
	hooks(9, leaseB, false)
	x.set(func() { x.claim.ProfileID = approvalProfile })
	// Scripts of another controller or tenant.
	x.exec(`DELETE FROM qdt_backup_control_hook_run`)
	for _, column := range []string{"base_url", "tenant"} {
		x.exec(`UPDATE qdt_backup_control_hook SET ` + column + `='https://other.example'`)
		if out := hooks(9, leaseA, false); !strings.Contains(out, "anderen Controller-Verbindung") {
			t.Fatal(out)
		}
		x.exec(`UPDATE qdt_backup_control_hook SET base_url=?,tenant=?`, row.BaseURL, row.Tenant)
	}
	// cmd.exe would parse these arguments again.
	for arg, want := range map[string]string{"a&calc": "unavailable", "%PATH%": "unavailable", `a\"b`: "unavailable", "plain": "continue"} {
		x.exec(`DELETE FROM qdt_backup_control_hook_run`)
		x.exec(`UPDATE qdt_backup_control_hook SET settings=?::jsonb`, `{"pre":{"script_id":6,"timeout":5,"args":["`+arg+`"]}}`)
		if out := x.claims(leaseA, true); !strings.Contains(out, `"pre_failure":"`+want+`"`) {
			t.Fatal(arg, out)
		}
	}
}

func TestBackupControlHookVersionPostgres(t *testing.T) {
	x := newApprovalTest(t)
	profile := backupControlProfile{ID: approvalProfile, AgentID: "agent-one", Paths: []string{"/srv"}}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/identity":
			w.Write([]byte(`{"tenant":"t","role":"operator"}`))
		case "/v1/profiles":
			json.NewEncoder(w).Encode([]backupControlProfile{profile})
		default:
			json.NewEncoder(w).Encode(profile)
		}
	}))
	defer upstream.Close()
	setBackupTestUpstream(t, x.s, 11, upstream)
	x.exec(`UPDATE agents_agent SET plat='linux'`)
	x.exec(`INSERT INTO scripts_script(id,name,shell,script_body,supported_platforms,run_as_user,args,env_vars) VALUES(5,'Dump','shell','exit 0','{linux}',false,'{}','{}')`)
	x.app.Put("/sites/:site_id/profiles/:profile_id/hooks/", x.s.auditBackupControl("hooks"), x.s.backupControlHooksPut)
	x.p.Role.CanManageSites, x.p.Role.CanRunScripts = true, true
	x.set(func() {
		x.caps = map[string]any{"secure_transport": true, "protocol": 2, "scoped_repository_key_package": true, "control_hooks": true}
	})
	put := func(more string, want int) {
		t.Helper()
		out := x.call("PUT", "/sites/11/profiles/"+approvalProfile+"/hooks/", `{"pre":{"script_id":5,"args":["--password","SECRET-ARG"],"timeout":20}`+more+`}`, want)
		if want == 409 && !strings.Contains(out, "version_conflict") {
			t.Fatal(out)
		}
	}
	put(`,"version":3`, 409)
	put(`,"version":0`, 200)
	put(`,"version":0`, 409)
	put(`,"version":1`, 200)
	put(`,"version":1`, 409)
	put(``, 200) // older interfaces
	order, err := backupControlOrderOf(x.db, x.row(), approvalProfile)
	if err != nil || order == nil || order.Settings == nil || order.Settings.Paths[0] != "/srv" {
		t.Fatal(order, err)
	}
	var audit []map[string]any
	if err := x.db.Table("logs_auditlog").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(audit)
	if strings.Contains(string(raw), "SECRET-ARG") || !strings.Contains(string(raw), "args_sha256") || !strings.Contains(string(raw), "script_id") {
		t.Fatal(string(raw))
	}
}

func TestBackupControlHooksNeedScriptRightPostgres(t *testing.T) {
	f := newBackupPlanFixture(t)
	for _, route := range []string{"/sites/:site_id/profiles/", "/sites/:site_id/profiles/:profile_id/", "/sites/:site_id/profiles/:profile_id/schedule/", "/sites/:site_id/profiles/:profile_id/local-plan/", "/sites/:site_id/profiles/:profile_id/runs/"} {
		f.app.Add([]string{"POST", "PUT"}, route, f.s.backupControlOperation)
	}
	plan := f.create(backupPlanFiles)
	f.call("PUT", plan+"members/agent-1/", "", 204)
	f.control.Lock()
	f.control.profiles = []backupControlProfile{{ID: approvalProfile, RepoID: keyTestRepo, AgentID: "agent-1", Name: "x", Paths: []string{"/srv"}}}
	f.control.creates = 1
	f.control.Unlock()
	body := `{"name":"x","agent_id":"agent-1","paths":["/srv"],"destination_path":""}`
	profile := "/sites/1/profiles/" + approvalProfile + "/"
	f.call("PUT", profile, body, 200) // no scripts yet
	f.exec(`UPDATE qdt_backup_control_plan_member SET profile_id=?`, approvalProfile)
	f.exec(`INSERT INTO qdt_backup_control_hook(site_id,profile_id,agent_id,settings,updated_by) VALUES(1,?,'agent-1','{}','u')`, approvalProfile)
	refused := func(method, path, body string) {
		t.Helper()
		if out := f.call(method, path, body, 403); !strings.Contains(out, "scripts_permission") {
			t.Fatal(out)
		}
	}
	refused("PUT", profile, body)
	refused("PUT", profile+"schedule/", `{"enabled":true,"interval_seconds":600,"next_run_at":"2030-01-01T00:00:00Z"}`)
	refused("PUT", profile+"local-plan/", `{}`)
	refused("POST", profile+"runs/", "")
	refused("PUT", plan, `{"name":"Standard","version":1,"settings":`+backupPlanFiles+`}`)
	f.p.Role.CanRunScripts = true
	f.call("PUT", profile, body, 200)
	f.call("PUT", plan, `{"name":"Standard","version":1,"settings":`+backupPlanFiles+`}`, 200)
	// The device of scripts stays, whoever asks.
	addJobAgent(t, f.db, 4, "linux", "amd64", "2.0.0", time.Now())
	if out := f.call("PUT", profile, strings.Replace(body, "agent-1", "agent-4", 1), 409); !strings.Contains(out, "scripts_bound") {
		t.Fatal(out)
	}
	// Only administrators name a new data server.
	set := func(origin string) string { return strings.Replace(body, `{`, `{"data_url":"`+origin+`",`, 1) }
	if out := f.call("PUT", profile, set("https://10.0.0.1"), 403); !strings.Contains(out, "data_url_permission") {
		t.Fatal(out)
	}
	f.call("POST", "/sites/1/profiles/", set("https://10.0.0.1"), 403)
	f.p.Role.CanEditCoreSettings = true
	f.call("POST", "/sites/1/profiles/", set("https://10.0.0.1"), 200)
	f.p.Role.CanEditCoreSettings = false
	f.call("PUT", profile, set("https://10.0.0.1"), 200) // approved meanwhile
	f.call("PUT", profile, set("https://10.0.0.2"), 403)
}
