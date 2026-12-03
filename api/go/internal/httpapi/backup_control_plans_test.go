package httpapi

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
	"gorm.io/gorm"
)

const backupPlanFiles = `{"source_kind":"files","paths":["/srv/daten","C:\\Daten"],"excludes":["*.tmp"],"vss_mode":"required","storage_mode":"online","enabled":true,"schedule":{"calendar":{"kind":"weekly","time":"17:30","timezone":"Europe/Berlin","weekdays":[5,1]}},"retention":{"mode":"versions","versions":30},"verify":{"enabled":true,"interval_seconds":604800},"upload_concurrency":2}`

func TestBackupControlPlanSettings(t *testing.T) {
	parse := func(raw string) (backupControlPlanSettings, error) {
		var p backupControlPlanSettings
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p, p.normalize()
	}
	p, err := parse(backupPlanFiles)
	if err != nil || p.Schedule.Calendar.Weekdays[0] != 1 {
		t.Fatal(err, p)
	}
	for plat, want := range map[string]string{"linux": "/srv/daten", "windows": `C:\Daten`} {
		if paths, err := p.pathsFor(plat); err != nil || len(paths) != 1 || paths[0] != want {
			t.Fatal(plat, paths, err)
		}
	}
	p.Paths = []string{`C:\Daten`}
	if _, err := p.pathsFor("linux"); err == nil {
		t.Fatal("plan without a source for this system accepted")
	}
	p.SourceKind = "machine"
	if err := p.normalize(); err != nil || p.VSSMode != "off" || len(p.Excludes) != 0 {
		t.Fatal("whole machine carries file options", err)
	}
	if paths, err := p.pathsFor("windows"); err != nil || paths[0] != "image://windows/system" {
		t.Fatal(paths, err)
	}
	if paths, err := p.pathsFor("linux"); err != nil || paths[0] != "image://linux/system" {
		t.Fatal(paths, err)
	}
	if _, err := p.pathsFor("darwin"); err == nil || !strings.Contains(err.Error(), "für dieses System noch nicht verfügbar") {
		t.Fatal(err)
	}
	for _, change := range [][2]string{{`"/srv/daten"`, `"relative"`}, {`"/srv/daten"`, `"image://windows/system"`}, {`"/srv/daten"`, `"\\\\nas\\x"`}, {`"online"`, `"local"`}, {`"weekdays":[5,1]`, `"weekdays":[8]`}, {`"17:30"`, `"25:00"`}, {`Europe/Berlin`, `Local`}, {`604800`, `60`}, {`"versions":30`, `"versions":0`}, {`"upload_concurrency":2`, `"upload_concurrency":17`}, {`"*.tmp"`, `"a\nb"`}} {
		if _, err := parse(strings.Replace(backupPlanFiles, change[0], change[1], 1)); err == nil {
			t.Fatal("accepted", change)
		}
	}
}

// A controller without idempotent creation, as deployed.
type backupPlanController struct {
	sync.Mutex
	profiles             []backupControlProfile
	schedules            map[string]backupControlSchedule
	creates, updates     int
	busy, backup, filler bool
	loseCreate           bool
}

func (b *backupPlanController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.Lock()
	defer b.Unlock()
	if r.URL.Path == "/v1/identity" {
		io.WriteString(w, `{"tenant":"customer","role":"operator"}`)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/profiles"), "/")
	if len(parts) == 1 {
		if r.Method == "GET" {
			rows := append([]backupControlProfile{}, b.profiles...)
			if b.filler { // pushed out of the list by newer profiles
				rows = rows[:0]
			}
			for b.filler && len(rows) < 100 {
				rows = append(rows, backupControlProfile{AgentID: "other"})
			}
			json.NewEncoder(w).Encode(rows)
			return
		}
		b.creates++
		var p backupControlProfile
		json.NewDecoder(r.Body).Decode(&p)
		p.ID, p.RepoID = fmt.Sprintf("00000000-0000-0000-0000-%012d", b.creates), fmt.Sprintf("10000000-0000-0000-0000-%012d", b.creates)
		b.profiles = append([]backupControlProfile{p}, b.profiles...)
		if b.loseCreate {
			b.loseCreate = false
			http.Error(w, "gateway", 502)
			return
		}
		json.NewEncoder(w).Encode(p)
		return
	}
	for i, p := range b.profiles {
		if p.ID != parts[1] {
			continue
		}
		action := ""
		if len(parts) > 2 {
			action = parts[2]
		}
		switch r.Method + " " + action {
		case "GET ":
			json.NewEncoder(w).Encode(p)
		case "PUT ":
			if b.busy {
				http.Error(w, "busy", 409)
				return
			}
			b.updates++
			json.NewDecoder(r.Body).Decode(&b.profiles[i])
			json.NewEncoder(w).Encode(b.profiles[i])
		case "GET schedule":
			if s, ok := b.schedules[p.ID]; ok {
				json.NewEncoder(w).Encode(s)
				return
			}
			http.NotFound(w, r)
		case "PUT schedule":
			var s backupControlSchedule
			json.NewDecoder(r.Body).Decode(&s)
			s.ProfileID = p.ID
			b.schedules[p.ID] = s
			json.NewEncoder(w).Encode(s)
		case "GET recovery-status":
			status := backupControlRecoveryStatus{ProfileID: p.ID}
			if b.backup {
				status.LastBackup = &backupControlEvidence{RunID: 1}
			}
			json.NewEncoder(w).Encode(status)
		case "POST key-token":
			origin := "https://" + r.Host
			json.NewEncoder(w).Encode(map[string]any{"data_token": "grant", "data_url": origin, "key_package_url": origin + "/v1/repos/" + p.RepoID + "/keys/recovery", "expires_at": time.Now().Add(time.Hour)})
		default:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			body["profile_id"] = p.ID
			json.NewEncoder(w).Encode(body)
		}
		return
	}
	http.NotFound(w, r)
}

type backupPlanFixture struct {
	t       *testing.T
	db      *gorm.DB
	s       *Server
	p       *accounts.Principal
	control *backupPlanController
	app     *fiber.App
	log     *bytes.Buffer
	nats    *nats.Conn
}

func newBackupPlanFixture(t *testing.T) *backupPlanFixture {
	f := &backupPlanFixture{t: t, db: scheduledJobsDB(t), s: backupControlTestKey(t), log: &bytes.Buffer{}, control: &backupPlanController{schedules: map[string]backupControlSchedule{}}}
	for i := 0; i < 2; i++ { // migrations may run again
		for _, file := range []string{"094_backup_control.sql", "096_backup_control_plan.sql", "098_backup_control_notify.sql", "099_backup_control_approval.sql"} {
			raw, err := os.ReadFile("../../migrations/" + file)
			if err != nil {
				t.Fatal(err)
			}
			f.exec(string(raw))
		}
	}
	now := time.Now()
	f.exec(`INSERT INTO clients_client(id,name) VALUES(2,'Geheimkunde')`)
	f.exec(`INSERT INTO clients_site(id,name,client_id) VALUES(2,'Geheimort',2)`)
	f.exec(`INSERT INTO accounts_role(id,name) VALUES(7,'Scoped'),(8,'All')`)
	f.exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,1)`)
	addJobAgent(t, f.db, 1, "linux", "amd64", "2.0.0", now)
	addJobAgent(t, f.db, 2, "windows", "amd64", "2.0.0", now)
	addJobAgent(t, f.db, 3, "linux", "amd64", "2.0.0", now)
	f.exec(`UPDATE agents_agent SET site_id=2 WHERE id=3`)
	upstream := httptest.NewTLSServer(f.control)
	t.Cleanup(upstream.Close)
	broker := fakeBroker(t)
	f.s.DB, f.s.NATS, f.s.AgentAPIURL = f.db, testServer(broker).NATS, "https://rmm.example.test"
	f.s.Logger = slog.New(slog.NewTextHandler(f.log, nil))
	row := backupControlConnection{SiteID: 1, Name: "Test", BaseURL: upstream.URL, Tenant: "customer", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	var err error
	if row.TokenCipher, err = f.s.backupControlEncrypt(row, "operator-secret"); err != nil {
		t.Fatal(err)
	}
	if err = f.db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if f.nats, err = nats.Connect(broker); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.nats.Close)
	f.p = &accounts.Principal{User: accounts.User{ID: 9, Username: "operator-x"}, Role: &accounts.Role{ID: 7, CanListSites: true, CanManageSites: true, CanRestoreBackups: true}}
	f.app = fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	f.app.Use(func(c fiber.Ctx) error { c.Locals("principal", f.p); return c.Next() })
	write := require("can_manage_sites")
	f.app.Get("/plans/", backupControlReadPermission, f.s.backupControlPlanList)
	f.app.Post("/plans/", write, f.s.auditBackupControl("plan-create"), f.s.backupControlPlanCreate)
	f.app.Get("/plans/:plan_id/", backupControlReadPermission, f.s.backupControlPlanGet)
	f.app.Put("/plans/:plan_id/", write, f.s.auditBackupControl("plan-update"), f.s.backupControlPlanUpdate)
	f.app.Delete("/plans/:plan_id/", write, f.s.auditBackupControl("plan-delete"), f.s.backupControlPlanDelete)
	f.app.Put("/plans/:plan_id/members/:agent_id/", write, f.s.auditBackupControl("plan-member-add"), f.s.backupControlPlanMemberAdd)
	f.app.Delete("/plans/:plan_id/members/:agent_id/", write, f.s.auditBackupControl("plan-member-remove"), f.s.backupControlPlanMemberRemove)
	f.app.Post("/plans/:plan_id/members/:agent_id/apply/", write, f.s.auditBackupControl("plan-apply"), f.s.backupControlPlanApply)
	f.app.Post("/sites/:site_id/profiles/:profile_id/key/", require("can_restore_backups"), f.s.auditBackupControl("profile-key"), f.s.backupControlProfileKey)
	return f
}

func (f *backupPlanFixture) exec(query string, args ...any) {
	f.t.Helper()
	if err := f.db.Exec(query, args...).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f *backupPlanFixture) call(method, path, body string, want int) string {
	f.t.Helper()
	res, err := f.app.Test(httptest.NewRequest(method, path, strings.NewReader(body)), fiber.TestConfig{Timeout: time.Minute})
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		f.t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	return string(raw)
}

func (f *backupPlanFixture) create(settings string) string {
	f.t.Helper()
	var plan backupControlPlan
	if err := json.Unmarshal([]byte(f.call("POST", "/plans/", `{"name":"Standard","settings":`+settings+`}`, 201)), &plan); err != nil {
		f.t.Fatal(err)
	}
	return "/plans/" + plan.ID + "/"
}

func (f *backupPlanFixture) apply(plan, agent, want string) backupControlPlanMember {
	f.t.Helper()
	var m backupControlPlanMember
	raw := f.call("POST", plan+"members/"+agent+"/apply/", "", 200)
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m.LastState != want {
		f.t.Fatal(raw, err)
	}
	return m
}

// answer replies to every message of an agent by function name.
func (f *backupPlanFixture) answer(agent string, replies map[string]any) func() []string {
	f.t.Helper()
	var mu sync.Mutex
	var seen []string
	if _, err := f.nats.Subscribe(agent, func(message *nats.Msg) {
		var request map[string]any
		h := new(codec.MsgpackHandle)
		h.RawToString = true
		if err := codec.NewDecoderBytes(message.Data, h).Decode(&request); err != nil {
			f.t.Error(err)
		}
		name := fmt.Sprint(request["func"])
		mu.Lock()
		seen = append(seen, name)
		mu.Unlock()
		var raw []byte
		if err := codec.NewEncoderBytes(&raw, new(codec.MsgpackHandle)).Encode(replies[name]); err != nil {
			f.t.Error(err)
		}
		message.Respond(raw)
	}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.nats.Flush(); err != nil {
		f.t.Fatal(err)
	}
	return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, seen...) }
}

func TestBackupControlPlansPostgresScope(t *testing.T) {
	f := newBackupPlanFixture(t)
	scoped, all := f.p, &accounts.Principal{User: accounts.User{ID: 10}, Role: &accounts.Role{ID: 8, CanListSites: true, CanManageSites: true}}
	mixed := f.create(backupPlanFiles)
	f.call("PUT", mixed+"members/agent-1/", "", 204)
	f.call("PUT", mixed+"members/agent-1/", "", 204) // double click
	f.call("PUT", mixed+"members/agent-3/", "", 404)
	f.call("PUT", mixed+"members/unknown/", "", 404)
	f.p = all
	foreign, empty := f.create(backupPlanFiles), f.create(backupPlanFiles)
	f.call("PUT", foreign+"members/agent-3/", "", 204)
	f.call("PUT", mixed+"members/agent-3/", "", 204)
	if raw := f.call("GET", mixed, "", 200); !strings.Contains(raw, "Geheimort") || strings.Contains(raw, `"limited":true`) {
		t.Fatal(raw)
	}
	f.p = scoped
	for _, path := range []string{"/plans/", mixed} {
		raw := f.call("GET", path, "", 200)
		if strings.Contains(raw, "Geheim") || strings.Contains(raw, "agent-3") || strings.Contains(raw, "host-3") || strings.Contains(raw, foreign[7:15]) || strings.Contains(raw, empty[7:15]) || !strings.Contains(raw, `"limited":true`) || !strings.Contains(raw, "host-1") {
			t.Fatal("cross-site leak", raw)
		}
	}
	for _, plan := range []string{foreign, empty} {
		f.call("GET", plan, "", 404)
		f.call("PUT", plan, `{"name":"x","version":1,"settings":`+backupPlanFiles+`}`, 404)
		f.call("DELETE", plan, "", 404)
		f.call("PUT", plan+"members/agent-1/", "", 404)
	}
	f.call("POST", mixed+"members/agent-3/apply/", "", 404)
	f.call("DELETE", mixed+"members/agent-3/", "", 404)
	if raw := f.call("PUT", mixed, `{"name":"x","version":1,"settings":`+backupPlanFiles+`}`, 403); !strings.Contains(raw, "Standorten ohne Ihre Freigabe") {
		t.Fatal(raw)
	}
	f.call("DELETE", mixed, "", 403)
	if f.control.creates != 0 {
		t.Fatal("refused request reached the controller")
	}
	// A member that moved to a hidden site disappears together with its name.
	f.exec(`UPDATE agents_agent SET site_id=2 WHERE id=1`)
	f.call("GET", mixed, "", 404)
	f.exec(`UPDATE agents_agent SET site_id=1 WHERE id=1`)
	f.p.Role.CanManageSites = false
	f.call("GET", mixed, "", 200)
	f.call("POST", mixed+"members/agent-1/apply/", "", 403)
	f.call("DELETE", mixed+"members/agent-1/", "", 403)
	f.p.Role.CanListSites = false
	f.call("GET", "/plans/", "", 403)
	var members int64
	f.db.Table("qdt_backup_control_plan_member").Count(&members)
	if members != 3 {
		t.Fatal("members changed", members)
	}
}

func TestBackupControlPlansRequireAuthentication(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerBackupControlPlans(app)
	const plan = "/qdt_backup/control/plans/00000000-0000-0000-0000-000000000001/"
	for _, route := range []string{"GET /qdt_backup/control/plans/", "POST /qdt_backup/control/plans/", "GET " + plan, "PUT " + plan, "DELETE " + plan, "PUT " + plan + "members/a/", "DELETE " + plan + "members/a/", "POST " + plan + "members/a/apply/"} {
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

func TestBackupControlPlanPostgresApply(t *testing.T) {
	f := newBackupPlanFixture(t)
	plan := f.create(backupPlanFiles)
	f.call("PUT", plan+"members/agent-1/", "", 204)
	seen := f.answer("agent-1", map[string]any{
		"backup_control":    map[string]any{"configured": true},
		"backup_key_status": map[string]any{"secure_transport": true, "protocol": 2, "scoped_repository_key_package": true},
		"backup_key":        map[string]any{"ok": true},
	})
	m := f.apply(plan, "agent-1", "key_required")
	if m.ProfileID == nil || m.KeyReady || m.AppliedVersion != 0 {
		t.Fatalf("%+v", m)
	}
	id := *m.ProfileID
	profile := f.control.profiles[0]
	if f.control.schedules[id].Enabled || profile.Paths[0] != "/srv/daten" || len(profile.Paths) != 1 || profile.VSSMode != "off" || !strings.HasPrefix(profile.Name, "Standard [Plan ") {
		t.Fatalf("%+v", profile)
	}
	const password = "SECRET-recovery-password"
	f.call("POST", "/sites/1/profiles/"+id+"/key/", `{"operation":"setup","password":"`+password+`"}`, 200)
	if m = f.apply(plan, "agent-1", "done"); m.AppliedVersion != 1 || !m.KeyReady || !f.control.schedules[id].Enabled {
		t.Fatalf("%+v", m)
	}
	messages := len(seen())
	f.control.busy = true // an unchanged profile needs no write while a backup runs
	f.apply(plan, "agent-1", "done")
	if f.control.creates != 1 || f.control.updates != 0 || len(seen()) != messages {
		t.Fatal("apply is not idempotent", f.control.creates, f.control.updates)
	}
	f.call("PUT", plan, `{"name":"Neu","version":2,"settings":`+backupPlanFiles+`}`, 409)
	f.call("PUT", plan, `{"name":"Neu","version":1,"settings":`+strings.Replace(backupPlanFiles, `"enabled":true,"schedule":{"calendar":{"kind":"weekly","time":"17:30","timezone":"Europe/Berlin","weekdays":[5,1]}}`, `"enabled":true,"schedule":{"interval_seconds":3600}`, 1)+`}`, 200)
	f.call("PUT", plan, `{"name":"Alt","version":1,"settings":`+backupPlanFiles+`}`, 409)
	if m = f.apply(plan, "agent-1", "busy"); m.AppliedVersion != 1 {
		t.Fatalf("%+v", m)
	}
	f.control.busy = false
	if m = f.apply(plan, "agent-1", "done"); m.AppliedVersion != 2 || f.control.creates != 1 {
		t.Fatalf("%+v", m)
	}
	next := f.control.schedules[id].NextRunAt.Add(-time.Minute)
	f.control.schedules[id] = backupControlSchedule{IntervalSeconds: 3600, Enabled: true, NextRunAt: next}
	f.apply(plan, "agent-1", "done")
	if !f.control.schedules[id].NextRunAt.Equal(next) {
		t.Fatal("repeating an interval postponed its next run")
	}
	// Around scripts, a plan needs the right to run them.
	f.exec(`INSERT INTO qdt_backup_control_hook(site_id,profile_id,agent_id,settings,updated_by) VALUES(1,?,'agent-1','{}','u')`, id)
	writes := f.control.updates
	if f.apply(plan, "agent-1", "error"); f.control.updates != writes || !strings.Contains(f.call("GET", plan, "", 200), "Ausführen von Skripten") {
		t.Fatal("plan touched a profile with scripts")
	}
	f.p.Role.CanRunScripts = true
	f.apply(plan, "agent-1", "done")
	f.p.Role.CanRunScripts = false
	f.exec(`DELETE FROM qdt_backup_control_hook`)
	// Detaching keeps profile and schedule; adding again adopts them.
	f.call("DELETE", plan+"members/agent-1/", "", 204)
	if len(f.control.profiles) != 1 || !f.control.schedules[id].Enabled {
		t.Fatal("detaching changed the controller")
	}
	f.call("PUT", plan+"members/agent-1/", "", 204)
	f.control.backup = true
	if m = f.apply(plan, "agent-1", "done"); *m.ProfileID != id || f.control.creates != 1 || !m.KeyReady {
		t.Fatalf("%+v", m)
	}
	f.exec(`UPDATE qdt_backup_control_connection SET enabled=false WHERE site_id=1`)
	f.apply(plan, "agent-1", "not_connected")
	f.exec(`DELETE FROM qdt_backup_control_connection WHERE site_id=1`)
	f.apply(plan, "agent-1", "not_connected")
	f.call("DELETE", plan, "", 204)
	if len(f.control.profiles) != 1 {
		t.Fatal("deleting a plan removed a profile")
	}
	var rows []map[string]any
	for _, table := range []string{"logs_auditlog", "qdt_backup_control_plan", "qdt_backup_control_plan_member"} {
		var part []map[string]any
		if err := f.db.Table(table).Find(&part).Error; err != nil {
			t.Fatal(err)
		}
		rows = append(rows, part...)
	}
	raw := fmt.Sprint(rows) + f.log.String()
	if strings.Contains(raw, password) || strings.Contains(raw, "operator-secret") || !strings.Contains(raw, "plan-apply") || !strings.Contains(raw, "key_required") {
		t.Fatal("unsafe or missing audit", raw)
	}
}

func TestBackupControlPlanPostgresLostCreate(t *testing.T) {
	f := newBackupPlanFixture(t)
	f.control.backup = true
	plan := f.create(backupPlanFiles)
	f.call("PUT", plan+"members/agent-1/", "", 204)
	f.exec(`CREATE FUNCTION plan_test_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'disk full'; END $$`)
	f.exec(`CREATE TRIGGER plan_test_fail BEFORE UPDATE OF profile_id ON qdt_backup_control_plan_member FOR EACH ROW EXECUTE FUNCTION plan_test_fail()`)
	f.call("POST", plan+"members/agent-1/apply/", "", 500)
	f.exec(`DROP TRIGGER plan_test_fail ON qdt_backup_control_plan_member`)
	// The plan may be renamed and changed before the next attempt.
	f.call("PUT", plan, `{"name":"Umbenannt","version":1,"settings":`+strings.Replace(backupPlanFiles, "/srv/daten", "/srv/neu", 1)+`}`, 200)
	if m := f.apply(plan, "agent-1", "done"); f.control.creates != 1 || *m.ProfileID != f.control.profiles[0].ID || f.control.profiles[0].Paths[0] != "/srv/neu" {
		t.Fatal("profile duplicated", f.control.creates)
	}
	// A lost answer of the controller.
	f.call("PUT", plan+"members/agent-2/", "", 204)
	f.control.loseCreate = true
	f.apply(plan, "agent-2", "error")
	f.apply(plan, "agent-2", "done")
	if f.control.creates != 2 {
		t.Fatal("profile duplicated", f.control.creates)
	}
	// An incomplete list proves nothing after an unconfirmed attempt.
	other := f.create(backupPlanFiles)
	f.call("PUT", other+"members/agent-1/", "", 204)
	f.control.filler, f.control.loseCreate = true, true
	f.apply(other, "agent-1", "error")
	if m := f.apply(other, "agent-1", "error"); f.control.creates != 3 || !strings.Contains(m.LastError, "nicht bestätigt") {
		t.Fatal(m, f.control.creates)
	}
}

func TestBackupControlPlanPostgresDoubleSubmission(t *testing.T) {
	f := newBackupPlanFixture(t)
	f.control.backup = true
	plan := f.create(backupPlanFiles)
	f.call("PUT", plan+"members/agent-1/", "", 204)
	var work sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		work.Add(1)
		go func() {
			defer work.Done()
			res, err := f.app.Test(httptest.NewRequest("POST", plan+"members/agent-1/apply/", nil), fiber.TestConfig{Timeout: time.Minute})
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			codes[i] = res.StatusCode
		}()
	}
	work.Wait()
	for _, code := range codes {
		if code != 200 && code != 409 {
			t.Fatal(codes)
		}
	}
	if f.control.creates != 1 {
		t.Fatal("profile duplicated", f.control.creates, codes)
	}
}

func TestBackupControlPlanPostgresMachine(t *testing.T) {
	f := newBackupPlanFixture(t)
	plan := f.create(strings.Replace(backupPlanFiles, `"files"`, `"machine"`, 1))
	for _, agent := range []string{"agent-1", "agent-2"} {
		f.call("PUT", plan+"members/"+agent+"/", "", 204)
	}
	f.exec(`UPDATE agents_agent SET plat='darwin' WHERE id=1`)
	if m := f.apply(plan, "agent-1", "unsupported"); !strings.Contains(m.LastError, "noch nicht verfügbar") {
		t.Fatal(m)
	}
	caps := map[string]any{}
	seen := f.answer("agent-2", map[string]any{"backup_key_status": caps, "backup_control": map[string]any{"configured": true}, "backup_control_image_config": map[string]any{"configured": true, "source": "image://windows/system"}})
	f.apply(plan, "agent-2", "agent_outdated")
	if f.control.creates != 0 {
		t.Fatal("profile created for an unable device")
	}
	caps["windows_system_image"] = true
	f.control.filler = true // a full list must not block a device that never created anything
	f.apply(plan, "agent-2", "key_required")
	if f.control.creates != 1 || strings.Join(seen(), ",") != "backup_key_status,backup_key_status,backup_control_image_config,backup_control" {
		t.Fatal(f.control.creates, seen())
	}
	f.exec(`UPDATE agents_agent SET site_id=2 WHERE id=2`)
	f.p = &accounts.Principal{User: accounts.User{ID: 10}, Role: &accounts.Role{ID: 8, CanManageSites: true}}
	f.apply(plan, "agent-2", "moved")
}
