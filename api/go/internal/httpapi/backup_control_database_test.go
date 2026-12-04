package httpapi

import (
	"encoding/json"
	"fmt"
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
	raw, err := os.ReadFile("../../migrations/100_backup_control_database.sql")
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
	x.app.Get(device, restore, x.s.auditBackupControl("database-discover"), x.s.backupDatabaseDiscover)
	x.app.Put(device, manage, restore, x.s.auditBackupControl("database-save"), x.s.backupDatabaseSetup("save"))
	x.app.Post(device+"test/", manage, restore, x.s.auditBackupControl("database-test"), x.s.backupDatabaseSetup("test"))
	x.app.Post(device+"remove/", manage, restore, x.s.auditBackupControl("database-remove"), x.s.backupDatabaseRemove)
	x.app.Post("/sites/:site_id/runs/:run_id/databases/", restore, x.s.auditBackupControl("database-contents"), x.s.backupDatabaseContents)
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

	// Scripts run around the backups of this device.
	x.set(func() { reply = map[string]any{"data": `{"configured":[]}`} })
	if err := x.db.Exec(`INSERT INTO qdt_backup_control_hook(site_id,profile_id,agent_id,settings,updated_by) VALUES(11,'00000000-0000-0000-0000-000000000001','agent-new','{}','u')`).Error; err != nil {
		t.Fatal(err)
	}
	if out := x.call("PUT", path, body, 403); !strings.Contains(out, "scripts_permission") {
		t.Fatal(out)
	}
	x.call("POST", path+"remove/", `{"source":"database://mysql/a"}`, 403)
	x.call("POST", path+"test/", body, 200)
	x.p.Role.CanRunScripts = true
	x.call("PUT", path, body, 200)
	x.call("POST", path+"remove/", `{"source":"database://mysql/a"}`, 200)
	var discovered int64
	if x.db.Table("logs_auditlog").Where("message LIKE '%control database-discover' AND username='op' AND after_value->>'agent_id'='agent-new'").Count(&discovered); discovered == 0 {
		t.Fatal("discovery not audited")
	}
	// Audited without any content; the database holds no password.
	var audits, leaks int64
	x.db.Table("logs_auditlog").Where("message LIKE '%database-%'").Count(&audits)
	x.db.Raw(`SELECT count(*) FROM logs_auditlog l WHERE l::text LIKE '%SECRET%' OR l::text LIKE '%Shop%'`).Scan(&leaks)
	if audits == 0 || leaks != 0 || strings.Contains(x.all.String(), databaseTestSecret) {
		t.Fatal(audits, leaks)
	}
}

// The same approval as any recovery: only what was ordered here, only as ordered.
func TestBackupDatabaseRestoreApprovalPostgres(t *testing.T) {
	x := newApprovalTest(t)
	databaseMigration(t, func(sql string) { x.exec(sql) })
	key := "k1"
	x.app.Post("/sites/:site_id/runs/:run_id/database-restore/", func(c fiber.Ctx) error {
		c.Request().Header.Set("Idempotency-Key", key)
		return c.Next()
	}, require("can_restore_backups"), x.s.auditBackupControl("database-restore"), x.s.backupDatabaseRestore)
	x.app.Post("/runs/:run_id/finish/", func(c fiber.Ctx) error {
		agentID := int64(21)
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	}, x.s.backupControlAgentCallback)
	const path = "/sites/11/runs/7/database-restore/"
	const body = `{"agent_id":"agent-one","source_location":"online","source":"database://mssql/a","database":"Shop","target":"database://mssql/a","target_name":"Shop","overwrite":true,"confirm":"Shop","at":"2026-01-02T04:04:05+01:00","safety_run":0}`
	if out := x.call("POST", path, body, 409); !strings.Contains(out, "agent_outdated") {
		t.Fatal(out)
	}
	x.set(func() {
		for _, name := range []string{"database_sources", "scoped_repository_key_package"} {
			x.caps[name] = true
		}
		x.caps["protocol"] = 2
		x.recoveredAs = func(task *backupControlRecoveryTask) {
			var n int64
			x.db.Raw("SELECT count(*) FROM qdt_backup_database_restore d, qdt_backup_control_task k WHERE d.id::text=? AND k.run_id IS NULL", task.RestorePath[len(task.RestorePath)-36:]).Scan(&n)
			if n != 1 {
				t.Error("controller asked before the order was stored")
			}
		}
	})
	for _, bad := range []string{strings.Replace(body, `"confirm":"Shop"`, `"confirm":"shop"`, 1), strings.Replace(body, `"overwrite":true`, `"overwrite":true,"sql":"x"`, 1), strings.Replace(body, `"target":"database://mssql/a"`, `"target":"database://mysql/a"`, 1)} {
		x.call("POST", path, bad, 400)
	}
	x.p.Role.CanRestoreBackups = false
	x.call("POST", path, body, 403)
	x.p.Role.CanRestoreBackups = true
	x.call("POST", path, body, 202)
	sent, _ := json.Marshal(x.recovered)
	marker, _ := x.recovered[0]["restore_path"].(string)
	if strings.Contains(string(sent), "Shop") || strings.Contains(string(sent), "mssql") || !backupDatabaseMarker.MatchString(marker) {
		t.Fatal(string(sent))
	}
	if out := x.call("POST", path, strings.ReplaceAll(body, "Shop", "Other"), 409); !strings.Contains(out, "key_reused") {
		t.Fatal(out)
	}
	// The ordinary restore cannot name a marker.
	for _, p := range []string{marker, `C:\\qdt-database-restore\\` + marker[len(marker)-36:]} {
		x.call("POST", "/sites/11/runs/7/recovery/", `{"kind":"restore","agent_id":"agent-one","source_location":"online","paths":[],"restore_path":"`+p+`"}`, 400)
	}
	task := func(change func(*backupControlRun)) {
		x.set(func() {
			x.claim.ID, x.claim.ProfileSnapshot, x.claim.RepoID, x.claim.Status = 9, x.run.ProfileSnapshot, keyTestRepo, "running"
			x.claim.Task = &backupControlRecoveryTask{Kind: "restore", SourceRunID: 7, SourceAgentID: "agent-one", SourceLocation: "online", RestorePath: marker}
			if change != nil {
				change(&x.claim)
			}
		})
	}
	for name, change := range map[string]func(*backupControlRun){
		"marker":  func(r *backupControlRun) { r.Task.RestorePath = marker[:len(marker)-4] + "0000" },
		"windows": func(r *backupControlRun) { r.Task.RestorePath = `C:\qdt-database-restore\` + marker[len(marker)-36:] },
		"files":   func(r *backupControlRun) { r.Task.RestorePath = "/etc" },
		"paths":   func(r *backupControlRun) { r.Task.Paths = []string{"/native"} },
		"source":  func(r *backupControlRun) { r.Task.SourceRunID = 6 },
		"repo":    func(r *backupControlRun) { r.RepoID = "00000000-0000-0000-0000-00000000000f" },
		"target":  func(r *backupControlRun) { r.Task.Target, r.Task.Conflict = "original", "overwrite" },
	} {
		task(change)
		if out := x.claims(leaseA, false); strings.Contains(out, "rmm_database_restore") {
			t.Fatal(name, out)
		}
	}
	// A device without the capability takes the marker for a folder.
	task(nil)
	for _, name := range []string{"database_sources", "secure_transport"} {
		x.set(func() { x.caps[name] = false })
		if out := x.claims(leaseA, false); strings.Contains(out, "rmm_database_restore") || strings.Contains(out, "restore_path") || !strings.Contains(out, "kann Datenbanken nicht") {
			t.Fatal(out)
		}
		x.set(func() { delete(x.caps, name) })
		x.claims(leaseA, false)
		x.set(func() { x.caps[name] = true })
	}
	// Unknown: the claim is repeated, the run neither handed out nor ended.
	bus := x.s.NATS
	x.s.NATS = nil
	x.set(func() { x.finished = nil })
	if out := x.call("POST", "/claim/", `{"lease_token":"`+leaseA+`","recovery_jobs":true}`, 503); strings.Contains(out, "restore_path") || x.finished != nil {
		t.Fatal(out)
	}
	x.s.NATS = bus
	// Approved by digest, but without an instruction, and the other way round.
	task(nil)
	x.exec("UPDATE qdt_backup_database_restore SET agent_id='agent-new'")
	x.claims(leaseA, false)
	x.exec("UPDATE qdt_backup_database_restore SET agent_id='agent-one',run_id=10")
	x.claims(leaseA, false)
	x.exec("UPDATE qdt_backup_database_restore SET run_id=9,created_at=now()-interval '8 days'")
	x.claims(leaseA, false)
	x.exec("UPDATE qdt_backup_database_restore SET created_at=now()")
	x.exec("UPDATE qdt_backup_control_task SET tenant='other'")
	x.claims(leaseA, false)
	x.exec("UPDATE qdt_backup_control_task SET tenant='t',lease_hash=''")
	var got struct {
		Task *backupDatabaseInstruction `json:"rmm_database_restore"`
	}
	if err := json.Unmarshal([]byte(x.claims(leaseA, true)), &got); err != nil || got.Task == nil || got.Task.RunID != 9 || got.Task.Database != "Shop" || got.Task.ID != marker[len(marker)-36:] || !got.Task.At.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("%+v %v", got.Task, err)
	}
	x.claims(leaseA, true) // a lost answer
	x.claims(leaseB, false)
	x.set(func() { x.finishReply = x.claim })
	x.call("POST", "/runs/9/finish/", `{"lease_token":"`+leaseA+`","bytes_uploaded":0,"status":"restored","message":""}`, 200)
	x.claims(leaseA, false)
	// Who restored what over what; bound to the device, so that others do not read it.
	var audited []struct{ Username, AgentID, Raw string }
	x.db.Raw(`SELECT username,agent_id,after_value->>'details' AS raw FROM logs_auditlog WHERE message LIKE '%control database-restore' AND after_value->>'http_status'='202'`).Scan(&audited)
	if len(audited) != 1 || audited[0].Username != "op" || audited[0].AgentID != "agent-one" {
		t.Fatal(audited)
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(audited[0].Raw), &details); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]any{"source_run_id": 7.0, "run_id": 9.0, "engine": "mssql", "source": "database://mssql/a", "database": "Shop", "target": "database://mssql/a", "target_name": "Shop", "mode": "overwrite", "agent_id": "agent-one"} {
		if details[name] != want {
			t.Fatal(name, details)
		}
	}
	var leaks int64
	x.db.Raw(`SELECT count(*) FROM logs_auditlog l WHERE l::text LIKE '%Shop%' AND agent_id IS NULL`).Scan(&leaks)
	if leaks != 0 {
		t.Fatal("database named for everybody")
	}
	// A crash before the run ID was stored: the claim takes order and instruction, once.
	x.exec("UPDATE qdt_backup_database_restore SET run_id=NULL,finished_at=NULL")
	x.exec("UPDATE qdt_backup_control_task SET run_id=NULL,lease_hash=''")
	x.claims(leaseA, true)
	x.set(func() { x.claim.ID = 10 })
	if out := x.call("POST", "/claim/", `{"lease_token":"`+leaseB+`","recovery_jobs":true}`, 409); strings.Contains(out, "rmm_database_restore") {
		t.Fatal(out)
	}
}

func TestBackupDatabaseProfileApprovalPostgres(t *testing.T) {
	x := newApprovalTest(t)
	profile := func(paths ...string) backupControlProfile {
		p := x.run.ProfileSnapshot
		p.ID, p.Paths = approvalProfile, paths
		return p
	}
	if err := backupControlKnow(x.db, x.row(), profile("database://mssql/a")); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{{"database://mssql/b"}, {"database://mssql/a", "database://mysql/a"}, {"/etc"}} {
		x.set(func() { x.claim.ProfileSnapshot = profile(paths...) })
		x.claims(leaseA, false)
	}
	x.set(func() { x.claim.ProfileSnapshot = profile("database://mssql/a") })
	x.claims(leaseA, true)
}

// Files of a directory service come back through the ordinary restore.
func TestBackupADFilesApprovalPostgres(t *testing.T) {
	x := newApprovalTest(t)
	x.call("POST", "/sites/11/runs/7/recovery/", `{"kind":"restore","agent_id":"agent-one","source_location":"online","paths":["/native/image/windows/systemstate/ntds"],"restore_path":"C:\\ntds"}`, 202)
	task := func(change func(*backupControlRecoveryTask)) {
		x.set(func() {
			x.claim.ProfileSnapshot = x.run.ProfileSnapshot
			x.claim.Task = &backupControlRecoveryTask{Kind: "restore", SourceRunID: 7, SourceAgentID: "agent-one", SourceLocation: "online", RestorePath: `C:\ntds`, Paths: []string{"/native/image/windows/systemstate/ntds"}}
			if change != nil {
				change(x.claim.Task)
			}
		})
	}
	for _, change := range []func(*backupControlRecoveryTask){
		func(t *backupControlRecoveryTask) { t.RestorePath = `C:\Windows\NTDS` },
		func(t *backupControlRecoveryTask) { t.Paths = []string{"/native/image/windows/systemstate"} },
		func(t *backupControlRecoveryTask) { t.Target = "original" },
	} {
		task(change)
		x.claims(leaseA, false)
	}
	task(nil)
	x.claims(leaseA, true)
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
	var audits int64
	if f.db.Table("logs_auditlog").Where("message LIKE '%control plan-apply' AND agent_id='agent-1' AND after_value->'details'->'database_auto_setup'->>0='database://mysql/a'").Count(&audits); audits == 0 {
		t.Fatal("auto setup not audited")
	}
	// Managing sites alone sets up no access to databases.
	seen := f.answer("agent-2", nil)
	files := f.create(backupPlanFiles)
	f.call("PUT", files+"members/agent-1/", "", 204)
	f.call("PUT", plan+"members/agent-2/", "", 204)
	f.p.Role.CanRestoreBackups = false
	body := `{"name":"x","version":1,"settings":` + settings + `}`
	for _, route := range [][3]string{{"POST", "/plans/", `{"name":"x","settings":` + settings + `}`}, {"PUT", files, body}, {"PUT", plan, body}, {"POST", plan + "members/agent-2/apply/", ""}, {"POST", plan + "members/agent-1/apply/", ""}} {
		if out := f.call(route[0], route[1], route[2], 403); !strings.Contains(out, "restore_permission") {
			t.Fatal(route, out)
		}
	}
	if len(seen()) != 0 {
		t.Fatal("device asked", seen())
	}
	f.call("PUT", plan, `{"name":"x","version":1,"settings":`+backupPlanFiles+`}`, 200) // away from it
}

func TestBackupDatabaseOwnName(t *testing.T) {
	for name, ok := range map[string]bool{"Kunden Daten.2024": true, "neu": true, "Kunden Daten.2025": false, "a;b": false} {
		i := backupDatabaseInstruction{Source: "database://mssql/a", Target: "database://mssql/a", Database: "Kunden Daten.2024", TargetName: name}
		if (i.validate() == nil) != ok {
			t.Error(name)
		}
	}
}
