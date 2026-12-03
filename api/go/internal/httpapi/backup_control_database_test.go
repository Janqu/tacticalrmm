package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

const databaseTestSecret = "SECRET-database-password"

func databaseMigration(t *testing.T, exec func(string)) {
	raw, err := os.ReadFile("../../migrations/099_backup_control_database.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(raw))
	exec(string(raw)) // migrations may run again
}

func TestBackupDatabaseInstruction(t *testing.T) {
	good := backupDatabaseInstruction{Source: "database://mssql/a", Target: "database://mssql/b", Database: "x", TargetName: "neu-1"}
	if err := good.validate(); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	for name, change := range map[string]func(*backupDatabaseInstruction){
		"engine": func(i *backupDatabaseInstruction) { i.Target = "database://mysql/b" }, "source": func(i *backupDatabaseInstruction) { i.Source = "image://x" },
		"name": func(i *backupDatabaseInstruction) { i.TargetName = "a;b" }, "option": func(i *backupDatabaseInstruction) { i.TargetName = "--x" },
		"control": func(i *backupDatabaseInstruction) { i.Database = "a\nb" }, "unconfirmed": func(i *backupDatabaseInstruction) { i.Overwrite, i.Confirm = true, "NEU-1" },
		"safety point": func(i *backupDatabaseInstruction) { i.At, i.SafetyRun = &at, 3 },
		"point": func(i *backupDatabaseInstruction) {
			i.At, i.Source, i.Target = &at, "database://mysql/a", "database://mysql/a"
		},
	} {
		i := good
		change(&i)
		if i.validate() == nil {
			t.Error(name)
		}
	}
	id := "6f5c1a52-8d0e-4c55-9a53-6f0f8e4c7b11"
	for marker, want := range map[string]bool{"/qdt-database-restore/" + id: true, `C:\qdt-database-restore\` + id: true, `C:\\qdt-database-restore\` + id: false, "/srv/qdt-database-restore/" + id: false, "/qdt-database-restore/" + id + "/x": false} {
		if backupDatabaseMarker.MatchString(marker) != want {
			t.Error(marker)
		}
	}
	good.Overwrite, good.TargetName, good.Confirm = true, `Ümläut "x"; --`, `Ümläut "x"; --`
	if err := good.validate(); err != nil {
		t.Fatal("existing names may hold anything", err)
	}
}

func TestBackupDatabaseRequiresAuthentication(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerBackupControlDatabase(app, "/sites/:site_id/")
	for _, route := range []string{"GET /sites/1/agents/a/databases/", "PUT /sites/1/agents/a/databases/", "POST /sites/1/agents/a/databases/test/", "POST /sites/1/agents/a/databases/remove/", "POST /sites/1/runs/1/databases/", "POST /sites/1/runs/1/database-restore/"} {
		method, path, _ := strings.Cut(route, " ")
		res, err := app.Test(httptest.NewRequest(method, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(route, res.StatusCode)
		}
	}
}

func TestBackupDatabasePostgres(t *testing.T) {
	x := newBrowseTest(t)
	databaseMigration(t, func(sql string) {
		if err := x.db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	})
	var sent []map[string]any
	reply := map[string]any{"data": `{"instances":[]}`}
	nc, err := nats.Connect(x.s.NATS.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	// agent-new answers everything itself; newBrowseTest serves agent-one only.
	caps := map[string]any{"secure_transport": true, "protocol": 2, "scoped_repository_key_package": true}
	if _, err = nc.Subscribe("agent-new", func(m *nats.Msg) {
		var v map[string]any
		if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&v) != nil {
			return
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		out := caps
		if v["func"] == "backup_database" {
			sent = append(sent, v)
			out = reply
		}
		var raw []byte
		_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(out)
		_ = m.Respond(raw)
	}); err != nil {
		t.Fatal(err)
	}
	nc.Flush()
	restore, manage := require("can_restore_backups"), require("can_manage_sites")
	const device = "/sites/:site_id/agents/:agent_id/databases/"
	x.app.Get(device, restore, x.s.backupDatabaseDiscover)
	x.app.Put(device, manage, restore, x.s.auditBackupControl("database-save"), x.s.backupDatabaseSetup("save"))
	x.app.Post(device+"test/", manage, restore, x.s.auditBackupControl("database-test"), x.s.backupDatabaseSetup("test"))
	x.app.Post(device+"remove/", manage, restore, x.s.auditBackupControl("database-remove"), x.s.backupDatabaseRemove)
	x.app.Post("/sites/:site_id/runs/:run_id/databases/", restore, x.s.auditBackupControl("database-contents"), x.s.backupDatabaseContents)
	key := "k1"
	x.app.Post("/sites/:site_id/runs/:run_id/database-restore/", func(c fiber.Ctx) error {
		c.Request().Header.Set("Idempotency-Key", key)
		return c.Next()
	}, restore, x.s.auditBackupControl("database-restore"), x.s.backupDatabaseRestore)

	path := "/sites/11/agents/agent-new/databases/"
	body := `{"source":"database://mysql/a","config":{"auth":"password"},"password":"` + databaseTestSecret + `"}`
	x.call("PUT", path, body, 403) // manage sites is missing
	x.p.Role.CanManageSites = true
	if out := x.call("PUT", path, body, 409); !strings.Contains(out, "agent_outdated") {
		t.Fatal(out)
	}
	x.set(func() { caps["database_sources"] = true; caps["secure_transport"] = false })
	x.call("PUT", path, body, 409)
	if len(sent) != 0 {
		t.Fatal("password sent to an agent that cannot protect it")
	}
	x.set(func() { caps["secure_transport"] = true })
	for _, foreign := range []string{"/sites/12/agents/agent-foreign/databases/", "/sites/11/agents/agent-foreign/databases/", "/sites/11/agents/nobody/databases/"} {
		x.call("GET", foreign, "", 404)
		x.call("PUT", foreign, body, 404)
	}
	for _, bad := range []string{strings.Replace(body, "database://mysql/a", "image://windows/system", 1), strings.Replace(body, `{"auth":"password"}`, `{"password":"eA=="}`, 1), strings.Replace(body, `{"auth":"password"}`, `[]`, 1), strings.Replace(body, `"source"`, `"tool"`, 1)} {
		x.call("PUT", path, bad, 400)
	}
	if out := x.call("PUT", path, body, 200); out != `{"instances":[]}` {
		t.Fatal(out)
	}
	payload := sent[0]["payload"].(map[string]any)
	if payload["operation"] != "save" || payload["password"] != databaseTestSecret || payload["config"] != `{"auth":"password"}` {
		t.Fatal(payload)
	}
	x.call("POST", path+"test/", body, 200)
	x.call("POST", path+"remove/", `{"source":"database://mysql/a"}`, 200)
	x.call("GET", path, "", 200)
	x.set(func() { reply = map[string]any{"error": "Anmeldung abgelehnt.", "code": "login"} })
	if out := x.call("POST", path+"test/", body, 409); !strings.Contains(out, `"code":"login"`) || !strings.Contains(out, "Anmeldung abgelehnt.") {
		t.Fatal(out)
	}
	for _, odd := range []map[string]any{{"error": "x\ny", "code": "login"}, {"error": "x", "code": "<b>"}, {"data": "[]"}, {"data": "{"}, {}} {
		x.set(func() { reply = odd })
		x.call("GET", path, "", 502)
	}

	// Contents need a read-only grant of exactly this run.
	x.set(func() { reply = map[string]any{"data": `{"instances":[]}`}; x.caps = caps })
	sent = nil
	if out := x.call("POST", "/sites/11/runs/7/databases/", `{"agent_id":"agent-new","source_location":"online"}`, 200); out != `{"instances":[]}` {
		t.Fatal(out)
	}
	payload = sent[0]["payload"].(map[string]any)
	if payload["data_token"] != x.token || payload["operation"] != "contents" || fmt.Sprint(sent[0]["id"]) != "7" || sent[0]["repo_id"] != keyTestRepo {
		t.Fatal(sent[0])
	}
	x.call("POST", "/sites/11/runs/8/databases/", `{"agent_id":"agent-new","source_location":"online"}`, 404)
	x.call("POST", "/sites/11/runs/7/databases/", `{"agent_id":"agent-foreign","source_location":"online"}`, 404)
	x.set(func() { x.token = browseToken(keyTestRepo, "7", "read", "write") })
	x.call("POST", "/sites/11/runs/7/databases/", `{"agent_id":"agent-new","source_location":"online"}`, 502)

	// Restore: checked here, stored first, and told to the device only.
	var marker, stored string
	claim := ""
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/identity":
			io.WriteString(w, `{"tenant":"t","role":"operator"}`)
		case r.URL.Path == "/v1/runs/7":
			json.NewEncoder(w).Encode(x.run)
		case r.URL.Path == "/v1/runs/7/recovery":
			raw, _ := io.ReadAll(r.Body)
			stored = string(raw)
			var in map[string]any
			json.Unmarshal(raw, &in)
			marker, _ = in["restore_path"].(string)
			var n int64
			x.db.Table("qdt_backup_database_restore").Where("id=?", marker[len(marker)-36:]).Count(&n)
			if n != 1 {
				t.Error("controller asked before the instruction was stored")
			}
			json.NewEncoder(w).Encode(backupControlRun{ID: 9, AgentID: "agent-new", Status: "queued", ProfileSnapshot: backupControlProfile{AgentID: "agent-new"}, Task: &backupControlRecoveryTask{Kind: "restore", SourceRunID: 7, SourceAgentID: "agent-one", SourceLocation: "online", RestorePath: marker}})
		case strings.HasSuffix(r.URL.Path, "/claim"), strings.HasSuffix(r.URL.Path, "/finish"):
			io.WriteString(w, claim)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	setBackupTestUpstream(t, x.s, 11, upstream)
	const restorePath = "/sites/11/runs/7/database-restore/"
	order := `{"agent_id":"agent-new","source_location":"online","source":"database://mssql/a","database":"Shop","target":"database://mssql/a","target_name":"Shop","overwrite":true,"confirm":"Shop","at":"2026-01-02T04:04:05+01:00","safety_run":0}`
	for _, bad := range []string{strings.Replace(order, `"confirm":"Shop"`, `"confirm":"shop"`, 1), strings.Replace(order, `"overwrite":true`, `"overwrite":true,"sql":"x"`, 1), strings.Replace(order, `"target":"database://mssql/a"`, `"target":"database://mysql/a"`, 1)} {
		x.call("POST", restorePath, bad, 400)
	}
	x.p.Role.CanRestoreBackups = false
	x.call("POST", restorePath, order, 403)
	x.p.Role.CanRestoreBackups = true
	x.call("POST", restorePath, order, 202)
	if strings.Contains(stored, "Shop") || strings.Contains(stored, "mssql") || !backupDatabaseMarker.MatchString(marker) {
		t.Fatal(stored, marker)
	}
	first := marker
	x.call("POST", restorePath, order, 202)
	if marker != first {
		t.Fatal("a repeated request got another instruction")
	}
	if out := x.call("POST", restorePath, strings.ReplaceAll(order, "Shop", "Other"), 409); !strings.Contains(out, "key_reused") {
		t.Fatal(out)
	}
	agentID := int64(22)
	callback := func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	}
	x.app.Post("/claim/", callback, x.s.backupControlAgentCallback)
	x.app.Post("/runs/:run_id/finish/", callback, x.s.backupControlAgentCallback)
	run := func(id int, marker, agent string) string {
		return fmt.Sprintf(`{"id":%d,"agent_id":%q,"status":"running","rmm_database_restore":{"source":"EVIL"},"profile_snapshot":{"agent_id":%q},"task":{"kind":"restore","source_run_id":7,"source_agent_id":"agent-one","restore_path":%q}}`, id, agent, agent, marker)
	}
	ask := func() string {
		t.Helper()
		out := x.call("POST", "/claim/", `{"lease_token":"abcdefghijklmnopqrstuvwxyz012345"}`, 200)
		if strings.Contains(out, "EVIL") {
			t.Fatal(out)
		}
		return out
	}
	var got struct {
		Task *backupDatabaseInstruction `json:"rmm_database_restore"`
	}
	claim = run(9, first, "agent-new")
	if err = json.Unmarshal([]byte(ask()), &got); err != nil || got.Task == nil || got.Task.RunID != 9 || got.Task.Database != "Shop" || got.Task.ID != first[len(first)-36:] || !got.Task.At.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("%+v %v", got.Task, err)
	}
	if !strings.Contains(ask(), "rmm_database_restore") {
		t.Fatal("a lost claim answer cannot be repeated")
	}
	// Any other run, device or source with the same marker gets nothing.
	for _, other := range []string{run(10, first, "agent-new"), strings.Replace(run(9, first, "agent-new"), `"source_run_id":7`, `"source_run_id":6`, 1), run(9, strings.Replace(first, first[len(first)-4:], "0000", 1), "agent-new"), strings.Replace(run(9, first, "agent-new"), `"running"`, `"failed"`, 1)} {
		claim = other
		if out := ask(); strings.Contains(out, "rmm_database_restore") {
			t.Fatal(out)
		}
	}
	claim = strings.Replace(run(9, first, "agent-new"), `"running"`, `"restored"`, 1)
	x.call("POST", "/runs/9/finish/", `{"lease_token":"abcdefghijklmnopqrstuvwxyz012345","bytes_uploaded":0,"status":"restored","message":""}`, 200)
	claim = run(9, first, "agent-new")
	if out := ask(); strings.Contains(out, "rmm_database_restore") {
		t.Fatal("a finished restore can be repeated", out)
	}
	// Audited without any content; the database holds no password.
	var audits, leaks int64
	x.db.Table("logs_auditlog").Where("message LIKE '%database-%'").Count(&audits)
	x.db.Raw(`SELECT count(*) FROM logs_auditlog l WHERE l::text LIKE '%SECRET%' OR l::text LIKE '%Shop%'`).Scan(&leaks)
	if audits == 0 || leaks != 0 || strings.Contains(x.all.String(), databaseTestSecret) {
		t.Fatal(audits, leaks)
	}
	x.db.Raw(`SELECT count(*) FROM qdt_backup_database_restore l WHERE l::text LIKE '%SECRET%'`).Scan(&leaks)
	if leaks != 0 {
		t.Fatal("password stored")
	}
}

func TestBackupControlPlanPostgresDatabases(t *testing.T) {
	f := newBackupPlanFixture(t)
	settings := strings.NewReplacer(`"source_kind":"files"`, `"source_kind":"databases"`, `"vss_mode":"required"`, `"vss_mode":"off"`).Replace(backupPlanFiles)
	plan := f.create(settings)
	if raw := f.call("GET", plan, "", 200); strings.Contains(raw, "/srv/daten") || !strings.Contains(raw, `"source_kind":"databases"`) {
		t.Fatal(raw)
	}
	f.call("PUT", plan+"members/agent-1/", "", 204)
	caps := map[string]any{"secure_transport": true, "protocol": 2, "scoped_repository_key_package": true}
	auto := map[string]any{}
	set := func(text string) { auto["data"] = text }
	f.answer("agent-1", map[string]any{"backup_control": map[string]any{"configured": true}, "backup_key_status": caps, "backup_key": map[string]any{"ok": true}, "backup_database": auto})
	f.apply(plan, "agent-1", "agent_outdated")
	caps["database_sources"] = true
	set(`{"instances":[],"configured":[]}`)
	f.apply(plan, "agent-1", "unsupported")
	set(`{"instances":[{"source":"database://mysql/a","label":"MySQL","ok":false,"error":"Anmeldung abgelehnt."}],"configured":[]}`)
	if m := f.apply(plan, "agent-1", "error"); !strings.Contains(m.LastError, "MySQL: Anmeldung abgelehnt.") || f.control.creates != 0 {
		t.Fatalf("%+v", m)
	}
	set(`{"instances":[{"source":"database://mysql/a","label":"MySQL","ok":true},{"source":"database://postgresql/b","label":"PostgreSQL","ok":true}],"configured":["database://mysql/a","database://postgresql/b"]}`)
	m := f.apply(plan, "agent-1", "key_required")
	if got := f.control.profiles[0].Paths; len(got) != 2 || got[0] != "database://mysql/a" {
		t.Fatal(got)
	}
	f.call("POST", "/sites/1/profiles/"+*m.ProfileID+"/key/", `{"operation":"setup","password":"SECRET-recovery-password"}`, 200)
	f.apply(plan, "agent-1", "done")
	// An instance that fails now keeps its place; one that was removed on the device loses it.
	set(`{"instances":[{"source":"database://mysql/a","label":"MySQL","ok":false,"error":"Die Instanz ist nicht erreichbar."}],"configured":["database://mysql/a"]}`)
	if m = f.apply(plan, "agent-1", "incomplete"); !strings.Contains(m.LastError, "nicht erreichbar") {
		t.Fatalf("%+v", m)
	}
	if got := f.control.profiles[0].Paths; len(got) != 1 || got[0] != "database://mysql/a" {
		t.Fatal(got)
	}
	set(`{"instances":[{"source":"/etc","label":"x","ok":true}],"configured":[]}`)
	f.apply(plan, "agent-1", "error")
}
