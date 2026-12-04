package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func browseToken(repo, run string, permissions ...string) string {
	raw, _ := json.Marshal(map[string]any{"repo": repo, "run": run, "permissions": permissions})
	return "e30." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func TestBackupControlReadOnlyGrant(t *testing.T) {
	run := backupControlRun{ID: 7, RepoID: keyTestRepo}
	if !backupControlReadOnly(browseToken(keyTestRepo, "7", "read"), run) {
		t.Fatal("rejected")
	}
	for _, token := range []string{"", "a.b.c", browseToken(keyTestRepo, "8", "read"), browseToken("x", "7", "read"), browseToken(keyTestRepo, "7", "read", "write"), browseToken(keyTestRepo, "7")} {
		if backupControlReadOnly(token, run) {
			t.Fatal("accepted", token)
		}
	}
}

// Old controllers and agents know none of the new fields.
func TestBackupControlProgressProjection(t *testing.T) {
	var run backupControlRun
	old := `{"id":1,"agent_id":"a","profile_snapshot":{"agent_id":"a"}}`
	if err := json.Unmarshal([]byte(old), &run); err != nil || run.Progress != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(run)
	for _, field := range []string{"progress", "pruned_at", "target", "conflict"} {
		if strings.Contains(string(raw), field) {
			t.Fatal(field, string(raw))
		}
	}
	progress := `"progress":{"phase":"upload","bytes_processed":1,"bytes_estimated":2,"files":3,"current":"/x","updated_at":"2026-01-02T03:04:05Z"}`
	if err := json.Unmarshal([]byte(`{"id":1,`+progress+`,"task":{"kind":"restore","target":"original","conflict":"rename"}}`), &run); err != nil {
		t.Fatal(err)
	}
	if raw, _ = json.Marshal(run); !strings.Contains(string(raw), progress) || !strings.Contains(string(raw), `"target":"original","conflict":"rename"`) {
		t.Fatal(string(raw))
	}
}

func TestBackupControlOriginalRules(t *testing.T) {
	source := backupControlRun{AgentID: "a", ProfileSnapshot: backupControlProfile{Paths: []string{"image://windows/system", "/srv"}}}
	for conflict, want := range map[string]string{"": "skip", "skip": "skip", "overwrite": "overwrite", "rename": "rename"} {
		if err := backupControlOriginal(source, "a", "", &conflict); err != nil || conflict != want {
			t.Fatal(conflict, err)
		}
	}
	skip, bad := "skip", "delete"
	if backupControlOriginal(source, "b", "", &skip) == nil || backupControlOriginal(source, "a", "/x", &skip) == nil || backupControlOriginal(source, "a", "", &bad) == nil {
		t.Fatal("accepted")
	}
	source.ProfileSnapshot.Paths = []string{"image://windows/system", "database://mssql/app"}
	if backupControlOriginal(source, "a", "", &skip) == nil {
		t.Fatal("system image accepted")
	}
}

type browseTest struct {
	*controlAdminTest
	mu        sync.Mutex
	caps      map[string]any
	reply     map[string]any
	sent      []map[string]any
	grant     int // status of the grant, 200 by default
	token     string
	run       backupControlRun
	recovered []map[string]any
	granted   int
	claim     backupControlRun
	finished  map[string]any
	// What a controller answers to the end of run 9.
	finishReply backupControlRun
	// What a controller makes of an order.
	recoveredAs func(*backupControlRecoveryTask)
}

func (x *browseTest) set(change func()) { x.mu.Lock(); defer x.mu.Unlock(); change() }

func newBrowseTest(t *testing.T) *browseTest {
	t.Helper()
	db := scheduledJobsDB(t)
	for _, name := range []string{"094_backup_control.sql", "097_backup_control_admin.sql", "098_backup_control_notify.sql", "099_backup_control_approval.sql"} {
		sql, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Exec(string(sql)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{
		`INSERT INTO accounts_role(id,name) VALUES(7,'Scoped')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(11,'Nord',1,false,'{}'),(12,'Hidden',1,false,'{}')`,
		`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,11)`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id) VALUES(21,'agent-one','one',11),(22,'agent-new','new',11),(23,'agent-foreign','foreign',12)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	x := &browseTest{grant: 200, token: browseToken(keyTestRepo, "7", "read"), caps: map[string]any{"control_recovery_jobs": true, "control_browse": true, "control_restore_original": true, "secure_transport": true}}
	x.run = backupControlRun{ID: 7, AgentID: "agent-one", RepoID: keyTestRepo, Status: "uploaded", ProfileSnapshot: backupControlProfile{AgentID: "agent-one", Paths: []string{"/srv"}, StorageMode: "local_then_online", DestinationPath: "/mnt/backup"}, LocalManifestSHA256: strings.Repeat("a", 64)}
	var upstream *httptest.Server
	upstream = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		switch r.URL.Path {
		case "/v1/identity":
			io.WriteString(w, `{"tenant":"t","role":"operator"}`)
		case "/v1/operator/agents/agent-one/claim":
			json.NewEncoder(w).Encode(x.claim)
		case "/v1/operator/agents/agent-one/runs/9/finish":
			x.finished = map[string]any{}
			json.NewDecoder(r.Body).Decode(&x.finished)
			json.NewEncoder(w).Encode(x.finishReply)
		case "/v1/runs/9":
			json.NewEncoder(w).Encode(x.claim)
		case "/v1/runs/9/cancel":
			run := x.claim
			run.Status = "canceled"
			json.NewEncoder(w).Encode(run)
		case "/v1/runs/7":
			json.NewEncoder(w).Encode(x.run)
		case "/v1/runs/8":
			json.NewEncoder(w).Encode(backupControlRun{ID: 8, AgentID: "agent-foreign", Status: "uploaded", ProfileSnapshot: backupControlProfile{AgentID: "agent-foreign"}})
		case "/v1/runs/7/browse-grant":
			x.granted++
			if x.grant != 200 {
				http.Error(w, "x", x.grant)
				return
			}
			var in map[string]string
			json.NewDecoder(r.Body).Decode(&in)
			out := map[string]any{"repo_id": keyTestRepo, "data_token": "", "data_url": "", "expires_at": time.Time{}}
			if in["source_location"] == "online" {
				out["data_token"], out["data_url"], out["expires_at"] = x.token, upstream.URL, time.Now().Add(time.Minute)
			}
			json.NewEncoder(w).Encode(out)
		case "/v1/runs/7/recovery":
			if x.grant != 200 {
				http.Error(w, "x", x.grant)
				return
			}
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			x.recovered = append(x.recovered, in)
			task := backupControlRecoveryTask{Kind: "restore", SourceRunID: 7, SourceAgentID: "agent-one", SourceLocation: "online"}
			raw, _ := json.Marshal(in)
			json.Unmarshal(raw, &task)
			if x.recoveredAs != nil {
				x.recoveredAs(&task)
			}
			task.Target, _ = in["target"].(string)
			task.Conflict, _ = in["conflict"].(string)
			json.NewEncoder(w).Encode(backupControlRun{ID: 9, AgentID: "agent-one", RepoID: x.run.RepoID, Status: "running", ProfileSnapshot: x.run.ProfileSnapshot, Task: &task})
		case "/v1/runs/7/log":
			if x.grant != 200 {
				http.Error(w, "x", x.grant)
				return
			}
			io.WriteString(w, `{"events":[{"at":"2026-01-01T00:00:00Z","level":"info","code":"claimed","message":"m","source":"controller"},{"at":"2026-01-01T00:00:00Z","level":"warning","code":"skipped_path","message":"/srv/SECRET","source":"agent"},{"at":"2026-01-01T00:00:00Z","level":"info","code":"database","message":"SECRET","source":"agent"},{"at":"2026-01-01T00:00:00Z","level":"info","code":"database_restore","message":"SECRET","source":"agent"},{"at":"2026-01-01T00:00:00Z","level":"info","code":"hook_output","message":"SECRET","source":"agent"}],"truncated":true}`)
		case "/v1/storage":
			if x.grant != 200 {
				http.Error(w, "x", x.grant)
				return
			}
			io.WriteString(w, `[{"profile_id":"p1","agent_id":"agent-one","points":2,"oldest":"2026-01-01T00:00:00Z","newest":"2026-01-02T00:00:00Z","newest_verified":null,"bytes_source":5,"bytes_uploaded_total":3},{"profile_id":"p2","agent_id":"agent-foreign","points":9}]`)
		case "/v1/agents/agent-one/points":
			io.WriteString(w, `{"points":[{"run_id":7,"profile_id":"p1","profile_name":"Daten","finished_at":"2026-01-02T00:00:00Z","status":"uploaded","verified":true,"bytes_source":5,"files":1,"locations":["online"],"system_image":false}],"has_more":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	x.controlAdminTest = &controlAdminTest{t: t, db: db, p: &accounts.Principal{User: accounts.User{ID: 9, Username: "op"}, Role: &accounts.Role{ID: 7, CanRestoreBackups: true, CanListSites: true}}}
	x.s = backupControlTestKey(t)
	x.s.DB = db
	broker := fakeBroker(t)
	x.s.NATS = &agentbus.Client{URL: broker}
	row := backupControlConnection{SiteID: 11, Name: "n", BaseURL: upstream.URL, Tenant: "t", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	var err error
	if row.TokenCipher, err = x.s.backupControlEncrypt(row, "site-token"); err != nil {
		t.Fatal(err)
	}
	if err = db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	if _, err = nc.Subscribe("agent-one", func(m *nats.Msg) {
		var v map[string]any
		if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&v) != nil {
			return
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		reply := x.caps
		if v["func"] == "backup_control_browse" {
			x.sent = append(x.sent, v)
			reply = x.reply
		}
		var raw []byte
		_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(reply)
		_ = m.Respond(raw)
	}); err != nil {
		t.Fatal(err)
	}
	nc.Flush()
	x.app = fiber.New(fiber.Config{ErrorHandler: x.s.handleError})
	x.app.Use(func(c fiber.Ctx) error { c.Locals("principal", x.p); return c.Next() })
	const base = "/sites/:site_id/"
	x.app.Get(base+"runs/:run_id/log/", backupControlReadPermission, x.s.backupControlRunLog)
	x.app.Get(base+"storage/", backupControlReadPermission, x.s.backupControlStorageSummary)
	x.app.Get(base+"agents/:agent_id/points/", backupControlReadPermission, x.s.backupControlPoints)
	x.app.Post(base+"runs/:run_id/browse/", require("can_restore_backups"), x.s.auditBackupControl("browse"), x.s.backupControlBrowse)
	x.app.Post(base+"runs/:run_id/search/", require("can_restore_backups"), x.s.auditBackupControl("browse-search"), x.s.backupControlBrowse)
	x.app.Post(base+"runs/:run_id/recovery/", func(c fiber.Ctx) error { c.Request().Header.Set("Idempotency-Key", "k"); return c.Next() }, x.s.backupControlRecovery)
	return x
}

func TestBackupControlStorageAndPointsPostgres(t *testing.T) {
	x := newBrowseTest(t)
	x.call("GET", "/sites/12/storage/", "", 404)
	if body := x.call("GET", "/sites/11/storage/", "", 200); body != `[{"profile_id":"p1","agent_id":"agent-one","points":2,"oldest":"2026-01-01T00:00:00Z","newest":"2026-01-02T00:00:00Z","newest_verified":null,"bytes_source":5,"bytes_uploaded_total":3}]` {
		t.Fatal(body)
	}
	if body := x.call("GET", "/sites/11/agents/agent-one/points/", "", 200); !strings.Contains(body, `"locations":["online"],"system_image":false}],"has_more":true}`) {
		t.Fatal(body)
	}
	x.call("GET", "/sites/11/agents/agent-foreign/points/", "", 404)
	x.call("GET", "/sites/12/agents/agent-foreign/points/", "", 404)
	if body := x.call("GET", "/sites/11/agents/agent-new/points/", "", 409); !strings.Contains(body, "unterstützt") {
		t.Fatal(body)
	}
	x.set(func() { x.grant = 404 })
	x.call("GET", "/sites/11/storage/", "", 409)
	x.p.Role.CanListSites = false
	x.call("GET", "/sites/11/storage/", "", 403)
}

func TestBackupControlBrowsePostgres(t *testing.T) {
	x := newBrowseTest(t)
	x.reply = map[string]any{"entries": []map[string]any{{"name": "Ordner", "path": "/srv/Ordner", "dir": true, "size": 0}, {"name": "a", "path": "/srv/a", "dir": false, "size": int64(5) << 40, "mod_time": "2026-01-02T03:04:05Z"}}, "next_cursor": "500", "truncated": true}
	body := func(agent, location string) string {
		return fmt.Sprintf(`{"agent_id":%q,"path":"/srv/SECRET","source_location":%q,"cursor":"0"}`, agent, location)
	}
	const path = "/sites/11/runs/7/browse/"
	if got := x.call("POST", path, body("agent-one", "online"), 200); got != `{"entries":[{"name":"Ordner","path":"/srv/Ordner","dir":true,"size":0,"mod_time":null},{"name":"a","path":"/srv/a","dir":false,"size":5497558138880,"mod_time":"2026-01-02T03:04:05Z"}],"next_cursor":"500"}` {
		t.Fatal(got)
	}
	payload := x.sent[0]["payload"].(map[string]any)
	if fmt.Sprint(x.sent[0]["id"]) != "7" || x.sent[0]["repo_id"] != keyTestRepo || payload["data_token"] != x.token || payload["operation"] != "list" || payload["destination_path"] != nil || payload["path"] != "/srv/SECRET" {
		t.Fatal(x.sent[0])
	}
	if got := x.call("POST", "/sites/11/runs/7/search/", `{"agent_id":"agent-one","query":"SECRET","source_location":"local"}`, 200); !strings.Contains(got, `"truncated":true`) || strings.Contains(got, "next_cursor") {
		t.Fatal(got)
	}
	if payload = x.sent[1]["payload"].(map[string]any); payload["data_token"] != nil || payload["destination_path"] != "/mnt/backup" || payload["manifest_sha256"] != x.run.LocalManifestSHA256 || payload["operation"] != "search" {
		t.Fatal(payload)
	}
	// Other sites, devices and runs are not reachable; nothing is asked.
	before := len(x.sent)
	x.call("POST", "/sites/12/runs/7/browse/", body("agent-foreign", "online"), 404)
	x.call("POST", path, body("agent-foreign", "online"), 404)
	x.call("POST", "/sites/11/runs/8/browse/", body("agent-one", "online"), 404)
	x.call("POST", path, body("agent-new", "local"), 400)
	x.call("POST", path, body("agent-one", "tape"), 400)
	x.call("POST", path, `{"agent_id":"agent-one","source_location":"online","cursor":"-1"}`, 400)
	x.call("POST", path, `{"agent_id":"agent-one","source_location":"online","offset":1}`, 400)
	x.call("POST", "/sites/11/runs/7/search/", `{"agent_id":"agent-one","query":" ","source_location":"online"}`, 400)
	if got := x.call("POST", path, body("agent-new", "online"), 503); !strings.Contains(got, `"code":"agent_offline"`) {
		t.Fatal(got)
	}
	fails := func(code string, status int, change, undo func()) {
		t.Helper()
		x.set(change)
		got := x.call("POST", path, body("agent-one", "online"), status)
		if !strings.Contains(got, `"code":"`+code+`"`) || !strings.Contains(got, backupControlBrowseErrors[code].text) {
			t.Fatal(got)
		}
		x.set(undo)
	}
	fails("agent_outdated", 409, func() { delete(x.caps, "control_browse") }, func() { x.caps["control_browse"] = true })
	fails("insecure", 409, func() { x.caps["secure_transport"] = false }, func() { x.caps["secure_transport"] = true })
	fails("controller_outdated", 409, func() { x.grant = 404 }, func() { x.grant = 200 })
	fails("unavailable", 409, func() { x.grant = 409 }, func() { x.grant = 200 })
	now := time.Now()
	fails("removed", 409, func() { x.run.PrunedAt = &now }, func() { x.run.PrunedAt = nil })
	x.set(func() { x.token = browseToken(keyTestRepo, "7", "read", "write") })
	x.call("POST", path, body("agent-one", "online"), 502)
	x.set(func() { x.token = browseToken(keyTestRepo, "7", "read") })
	if len(x.sent) != before {
		t.Fatal("agent asked")
	}
	for _, code := range []string{"key_missing", "unreadable", "loading", "busy", "not_found", "too_large"} {
		fails(code, backupControlBrowseErrors[code].status, func() { x.reply = map[string]any{"error": "agent SECRET text", "code": code} }, func() {})
	}
	x.set(func() { x.reply = map[string]any{"error": "x", "code": "other"} })
	x.call("POST", path, body("agent-one", "online"), 502)
	x.p.Role.CanRestoreBackups = false
	x.call("POST", path, body("agent-one", "online"), 403)
	var audit []map[string]any
	if err := x.db.Table("logs_auditlog").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(audit)
	for _, text := range []string{string(raw), strings.ReplaceAll(x.all.String(), "/srv/SECRET", "")} {
		if strings.Contains(text, "SECRET") || strings.Contains(text, "e30.") || strings.Contains(text, "site-token") {
			t.Fatal("leaked", text)
		}
	}
	if !strings.Contains(string(raw), "control browse") || !strings.Contains(string(raw), "control browse-search") {
		t.Fatal("not audited", string(raw))
	}
}

func TestBackupControlRestoreOriginalPostgres(t *testing.T) {
	x := newBrowseTest(t)
	body := func(extra string) string {
		return `{"kind":"restore","agent_id":"agent-one","source_location":"online","paths":["/srv/a"]` + extra + `}`
	}
	const path = "/sites/11/runs/7/recovery/"
	// Older controllers must not see the new fields for a new folder.
	for _, extra := range []string{`,"restore_path":"/r"`, `,"restore_path":"/r","target":"new_folder","conflict":"skip"`} {
		x.call("POST", path, body(extra), 202)
		if in := x.recovered[len(x.recovered)-1]; in["target"] != nil || in["conflict"] != nil || in["restore_path"] != "/r" {
			t.Fatal(in)
		}
	}
	if got := x.call("POST", path, body(`,"target":"original"`), 202); !strings.Contains(got, `"target":"original","conflict":"skip"`) {
		t.Fatal(got)
	}
	x.call("POST", path, body(`,"target":"original","restore_path":"/r"`), 400)
	x.call("POST", path, body(`,"target":"elsewhere"`), 400)
	x.call("POST", path, body(`,"target":"original","conflict":"delete"`), 400)
	x.call("POST", path, strings.Replace(body(`,"target":"original"`), "agent-one", "agent-new", 1), 400)
	count := len(x.recovered)
	x.set(func() { delete(x.caps, "control_restore_original") })
	x.call("POST", path, body(`,"target":"original"`), 409)
	if len(x.recovered) != count {
		t.Fatal("queued for an old agent")
	}
	x.set(func() { x.caps["control_restore_original"] = true; x.grant = 400 })
	if got := x.call("POST", path, body(`,"target":"original"`), 409); !strings.Contains(got, "Controller") {
		t.Fatal(got)
	}
}

func TestBackupControlProgressBridgePostgres(t *testing.T) {
	db := healthReportTestDB(t)
	migration, err := backupControlSchema()
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	s := backupControlTestKey(t)
	s.DB = db
	last, status := "", 200
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/identity" {
			io.WriteString(w, `{"tenant":"customer","role":"operator"}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		last = string(raw)
		if status != 200 {
			http.Error(w, "unknown field", status)
			return
		}
		io.WriteString(w, `{"id":1,"agent_id":"agent-visible","profile_snapshot":{"agent_id":"agent-visible"}}`)
	}))
	defer upstream.Close()
	row := backupControlConnection{SiteID: 11, Name: "Test", BaseURL: upstream.URL, Tenant: "customer", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	if row.TokenCipher, err = s.backupControlEncrypt(row, "secret"); err != nil {
		t.Fatal(err)
	}
	if err = db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	agentID := int64(21)
	app := fiber.New()
	for _, action := range []string{"renew", "finish"} {
		app.Post("/runs/:run_id/"+action+"/", func(c fiber.Ctx) error {
			c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
			return c.Next()
		}, s.backupControlAgentCallback)
	}
	send := func(action, body string) int {
		res, err := app.Test(httptest.NewRequest("POST", "/runs/1/"+action+"/", strings.NewReader(body)), fiber.TestConfig{Timeout: 0})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, tc := range []struct{ action, body, sent string }{
		{"renew", `{"lease_token":"x","bytes_uploaded":1}`, `{"lease_token":"x","bytes_uploaded":1}`},
		{"renew", `{"lease_token":"x","bytes_uploaded":1,"progress":{"phase":"scan","bytes_processed":1,"files":2,"current":"/a"}}`, `{"lease_token":"x","bytes_uploaded":1,"progress":{"phase":"scan","bytes_processed":1,"files":2,"current":"/a"}}`},
		{"finish", `{"lease_token":"x","bytes_uploaded":1,"status":"uploaded","message":""}`, `{"lease_token":"x","bytes_uploaded":1,"status":"uploaded","message":""}`},
		{"finish", `{"lease_token":"x","bytes_uploaded":1,"status":"uploaded","message":"","bytes_total":0,"files":3}`, `{"lease_token":"x","bytes_uploaded":1,"status":"uploaded","message":"","bytes_total":0,"files":3}`},
	} {
		if code := send(tc.action, tc.body); code != 200 || last != tc.sent {
			t.Fatal(code, last)
		}
	}
	last = ""
	if code := send("renew", `{"lease_token":"x","bytes_uploaded":1,"progress":{"phase":"scan","bytes_estimated":1}}`); code != 400 || last != "" {
		t.Fatal("unknown field forwarded", code)
	}
	// The agent needs the plain 400 of an older controller for its fallback.
	status = 400
	if code := send("renew", `{"lease_token":"x","bytes_uploaded":1,"progress":{"phase":"scan"}}`); code != 400 || last == "" {
		t.Fatal(code)
	}
}
