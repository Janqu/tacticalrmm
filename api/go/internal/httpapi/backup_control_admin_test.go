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

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

const fakeControlAdmin = "admin-secret-admin-secret-admin-secret"

type fakeControlToken struct {
	id, tenant, token string
	used, expiring    bool
	by                string
}

// fakeControl behaves like the controller's admin API, including the overlap
// that starts with the first use of a newer token.
type fakeControl struct {
	mu      sync.Mutex
	tenants map[string]bool // disabled
	tokens  []*fakeControlToken
	n       int
	fail    func(r *http.Request) bool
	before  func(r *http.Request)
	issued  []string
	server  *httptest.Server
}

func newFakeControl(t *testing.T) *fakeControl {
	f := &fakeControl{tenants: map[string]bool{}}
	f.server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeControl) serve(w http.ResponseWriter, r *http.Request) {
	if f.before != nil {
		f.before(r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil && f.fail(r) {
		http.Error(w, "boom "+r.Header.Get("Authorization"), 500)
		return
	}
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.URL.Path == "/v1/identity" {
		for i, t := range f.tokens {
			if t.token != bearer {
				continue
			}
			if f.tenants[t.tenant] {
				http.Error(w, "forbidden", 403)
				return
			}
			if !t.used {
				t.used = true
				for _, old := range f.tokens[:i] {
					if old.tenant == t.tenant && !old.expiring {
						old.expiring, old.by = true, t.id
					}
				}
			}
			json.NewEncoder(w).Encode(map[string]string{"tenant": t.tenant, "role": "operator"})
			return
		}
		http.Error(w, "unauthorized", 401)
		return
	}
	if bearer != fakeControlAdmin {
		http.Error(w, "unauthorized", 401)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	raw, _ := io.ReadAll(r.Body)
	json.Unmarshal(raw, &body)
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/admin/tenants"), "/")
	if len(parts) == 1 {
		if r.Method == "POST" {
			_, known := f.tenants[body.Name]
			if !known {
				f.tenants[body.Name] = false
			}
			json.NewEncoder(w).Encode(map[string]any{"name": body.Name, "created": !known})
			return
		}
		io.WriteString(w, "[]")
		return
	}
	name := parts[1]
	if _, known := f.tenants[name]; !known {
		http.NotFound(w, r)
		return
	}
	switch {
	case parts[2] == "enable" || parts[2] == "disable":
		f.tenants[name] = parts[2] == "disable"
		w.WriteHeader(204)
	case r.Method == "GET":
		out := []map[string]string{}
		for _, t := range f.tokens {
			if t.tenant == name {
				out = append(out, map[string]string{"id": t.id})
			}
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "POST":
		f.n++
		t := &fakeControlToken{id: fmt.Sprintf("%032x", f.n), tenant: name, token: fmt.Sprintf("SECRET%058d", f.n)}
		f.tokens, f.issued = append(f.tokens, t), append(f.issued, t.token)
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]string{"id": t.id, "tenant": name, "token": t.token})
	case r.Method == "DELETE":
		for i, t := range f.tokens {
			if t.tenant == name && t.id == parts[3] {
				f.tokens = append(f.tokens[:i:i], f.tokens[i+1:]...)
				for _, old := range f.tokens {
					if r.URL.Query().Get("rollback") == "true" && old.by == t.id {
						old.expiring, old.by = false, ""
					}
				}
				w.WriteHeader(204)
				return
			}
		}
		http.NotFound(w, r)
	}
}

type controlAdminTest struct {
	t    *testing.T
	s    *Server
	db   *gorm.DB
	fake *fakeControl
	p    *accounts.Principal
	app  *fiber.App
	log  *bytes.Buffer
	all  strings.Builder
}

// The test runs handlers against a real pool: commits and rollbacks are real.
func newControlAdminTest(t *testing.T) *controlAdminTest {
	t.Helper()
	db := scheduledJobsDB(t)
	for _, name := range []string{"094_backup_control.sql", "097_backup_control_admin.sql", "098_backup_control_notify.sql", "099_backup_control_approval.sql", "097_backup_control_admin.sql"} {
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
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks,created_time) VALUES(11,'Nord',1,false,'{}','2026-01-02T03:04:05Z'),(12,'Hidden',1,false,'{}',now())`,
		`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,1),(7,11)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	x := &controlAdminTest{t: t, db: db, fake: newFakeControl(t), log: &bytes.Buffer{}, p: &accounts.Principal{User: accounts.User{ID: 9, Username: "op"}, Role: &accounts.Role{ID: 7, CanEditCoreSettings: true}}}
	x.s = backupControlTestKey(t)
	x.s.DB, x.s.Logger = db, slog.New(slog.NewTextHandler(x.log, nil))
	x.app = fiber.New(fiber.Config{ErrorHandler: x.s.handleError})
	x.app.Use(func(c fiber.Ctx) error { c.Locals("principal", x.p); return c.Next() })
	edit := require("can_edit_core_settings")
	x.app.Get("/admin/", edit, x.s.backupControlAdminGet)
	x.app.Put("/admin/", edit, x.s.auditBackupControl("admin-connection"), x.s.backupControlAdminPut)
	x.app.Post("/admin/test/", edit, x.s.backupControlAdminTest)
	x.app.Get("/sites/", backupControlReadPermission, x.s.backupControlSites)
	x.app.Put("/sites/:site_id/connection/", edit, x.s.backupControlConnectionPut)
	x.app.Post("/sites/:site_id/test/", edit, x.s.backupControlTest)
	x.app.Post("/sites/:site_id/provision/", edit, x.s.auditBackupControl("provision"), x.s.backupControlProvision)
	x.app.Post("/sites/:site_id/rotate-token/", edit, x.s.auditBackupControl("rotate-token"), x.s.backupControlRotate)
	x.app.Post("/sites/:site_id/enable/", edit, x.s.auditBackupControl("enable"), x.s.backupControlSetEnabled(true))
	x.app.Post("/sites/:site_id/disable/", edit, x.s.auditBackupControl("disable"), x.s.backupControlSetEnabled(false))
	return x
}

func (x *controlAdminTest) call(method, path, body string, want int) string {
	x.t.Helper()
	res, err := x.app.Test(httptest.NewRequest(method, path, strings.NewReader(body)), fiber.TestConfig{Timeout: 0})
	if err != nil {
		x.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	x.all.Write(raw)
	if res.StatusCode != want {
		x.t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	return string(raw)
}

func (x *controlAdminTest) setup() {
	x.t.Helper()
	raw, _ := json.Marshal(map[string]any{"base_url": x.fake.server.URL, "token": fakeControlAdmin, "version": 0,
		"ca_pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: x.fake.server.Certificate().Raw}))})
	x.call("PUT", "/admin/", string(raw), 200)
}

// stored is the decrypted site token, and whether the controller accepts it for good.
func (x *controlAdminTest) stored(site int64) (token string, permanent bool) {
	x.t.Helper()
	var row backupControlConnection
	if err := x.db.Table("qdt_backup_control_connection").Where("site_id=?", site).Take(&row).Error; err != nil {
		x.t.Fatal(err)
	}
	token, err := x.s.backupControlDecrypt(row)
	if err != nil {
		x.t.Fatal(err)
	}
	x.fake.mu.Lock()
	defer x.fake.mu.Unlock()
	for _, t := range x.fake.tokens {
		if t.token == token {
			return token, !t.expiring
		}
	}
	return token, false
}

func (x *controlAdminTest) noLeak() {
	x.t.Helper()
	var audit []map[string]any
	if err := x.db.Table("logs_auditlog").Find(&audit).Error; err != nil {
		x.t.Fatal(err)
	}
	raw, _ := json.Marshal(audit)
	if len(audit) == 0 {
		x.t.Fatal("no audit")
	}
	for _, text := range []string{x.all.String(), x.log.String(), string(raw)} {
		if strings.Contains(text, "SECRET0") || strings.Contains(text, fakeControlAdmin) {
			x.t.Fatal("secret leaked: ", text)
		}
	}
}

func TestBackupControlAdminSettingPostgres(t *testing.T) {
	x := newControlAdminTest(t)
	if body := x.call("GET", "/admin/", "", 200); !strings.Contains(body, `"token_set":false`) {
		t.Fatal(body)
	}
	x.call("POST", "/sites/11/provision/", "", 409)
	for _, url := range []string{"http://x.test", "https://u:p@x.test", "https://x.test/p", "https://x.test?a=b"} {
		x.call("PUT", "/admin/", `{"base_url":"`+url+`","token":"`+fakeControlAdmin+`","version":0}`, 400)
	}
	x.call("PUT", "/admin/", `{"base_url":"https://x.test","token":"short","version":0}`, 400)
	x.call("PUT", "/admin/", `{"base_url":"https://x.test","token":"","version":0}`, 400)
	x.setup()
	x.call("PUT", "/admin/", `{"base_url":"`+x.fake.server.URL+`","token":"","version":0}`, 409)
	x.call("PUT", "/admin/", `{"base_url":"https://other.test","token":"","version":1}`, 400)
	x.call("POST", "/admin/test/", "", 200)
	if body := x.call("GET", "/admin/", "", 200); !strings.Contains(body, `"token_set":true`) || strings.Contains(body, "cipher") {
		t.Fatal(body)
	}
	// The admin secret never works as a site connection.
	var row backupControlAdmin
	x.db.Table("qdt_backup_control_admin").Take(&row)
	conn := row.connection()
	conn.SiteID = 11
	if _, err := x.s.backupControlDecrypt(conn); err == nil {
		t.Fatal("admin secret bound to a site")
	}
	x.p.Role.CanEditCoreSettings, x.p.Role.CanListSites = false, true
	for _, route := range []string{"GET /admin/", "PUT /admin/", "POST /admin/test/", "POST /sites/11/provision/", "POST /sites/11/rotate-token/", "POST /sites/11/enable/", "POST /sites/11/disable/"} {
		method, path, _ := strings.Cut(route, " ")
		x.call(method, path, "{}", 403)
	}
	if body := x.call("GET", "/sites/", "", 200); strings.Contains(body, "Hidden") || !strings.Contains(body, "Nord") {
		t.Fatal(body)
	}
	x.noLeak()
}

func TestBackupControlProvisionPostgres(t *testing.T) {
	x := newControlAdminTest(t)
	x.setup()
	for _, action := range []string{"provision", "rotate-token", "enable", "disable"} {
		x.call("POST", "/sites/12/"+action+"/", "", 404)
	}
	if len(x.fake.tenants) != 0 {
		t.Fatal("hidden site reached the controller")
	}
	body := x.call("POST", "/sites/11/provision/", "", 200)
	if !strings.Contains(body, `"state":"connected"`) || !strings.Contains(body, `"managed":true`) {
		t.Fatal(body)
	}
	first, ok := x.stored(11)
	if !ok {
		t.Fatal("token not valid")
	}
	// Repeating changes nothing while the connection works.
	x.call("POST", "/sites/11/provision/", "", 200)
	if again, _ := x.stored(11); again != first || len(x.fake.issued) != 1 {
		t.Fatal("working connection was rotated")
	}
	// A lost token is replaced within the same tenant.
	x.fake.tokens = nil
	x.call("POST", "/sites/11/test/", "", 502)
	if body = x.call("GET", "/sites/", "", 200); !strings.Contains(body, `"state":"error"`) {
		t.Fatal(body)
	}
	x.call("POST", "/sites/11/provision/", "", 200)
	if again, ok := x.stored(11); !ok || again == first || len(x.fake.tenants) != 1 {
		t.Fatal("not repaired")
	}
	// Disabling closes both sides, enabling opens them.
	if body = x.call("POST", "/sites/11/disable/", "", 200); !strings.Contains(body, `"state":"disabled"`) {
		t.Fatal(body)
	}
	for name, disabled := range x.fake.tenants {
		if !disabled || !strings.HasPrefix(name, "rmm-11-") {
			t.Fatal(name, disabled)
		}
	}
	x.call("POST", "/sites/11/rotate-token/", "", 409)
	if body = x.call("POST", "/sites/11/enable/", "", 200); !strings.Contains(body, `"state":"connected"`) {
		t.Fatal(body)
	}
	x.call("POST", "/sites/11/rotate-token/", "", 200)
	if _, ok = x.stored(11); !ok || len(x.fake.tokens) != 1 {
		t.Fatal("old token kept", len(x.fake.tokens))
	}
	// A manual change ends the management; nothing converts a manual site.
	x.call("PUT", "/sites/11/connection/", `{"name":"n","base_url":"https://manual.test","tenant":"own","enabled":true,"token":"manual-token","version":`+fmt.Sprint(x.version(11))+`}`, 200)
	if body = x.call("GET", "/sites/", "", 200); !strings.Contains(body, `"state":"manual"`) {
		t.Fatal(body)
	}
	for _, action := range []string{"provision", "rotate-token"} {
		x.call("POST", "/sites/11/"+action+"/", "", 409)
	}
	x.noLeak()
}

func (x *controlAdminTest) version(site int64) (v int64) {
	x.db.Table("qdt_backup_control_connection").Where("site_id=?", site).Pluck("version", &v)
	return v
}

func TestBackupControlTenantNamePostgres(t *testing.T) {
	x := newControlAdminTest(t)
	app := fiber.New()
	app.Get("/:instance/", func(c fiber.Ctx) error {
		name, err := x.s.backupControlTenantName(c, c.Params("instance"), 11)
		if err != nil {
			return err
		}
		return c.SendString(name)
	})
	get := func(instance string) string {
		res, err := app.Test(httptest.NewRequest("GET", "/"+instance+"/", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if !backupControlTenant.MatchString(string(raw)) {
			t.Fatal(string(raw))
		}
		return string(raw)
	}
	a := get("a")
	if a != get("a") || a == get("b") {
		t.Fatal("not deterministic or not separated by server")
	}
	// A site ID handed out again after a database restore is another tenant.
	x.db.Exec("UPDATE clients_site SET created_time=created_time+interval '1 microsecond' WHERE id=11")
	if a == get("a") {
		t.Fatal("reused site ID shares a tenant")
	}
}

// Every step fails once; afterwards the stored token must still work for good or
// a repeated provision must repair the site.
func TestBackupControlProvisionFailuresPostgres(t *testing.T) {
	steps := map[string]func(*http.Request) bool{
		"tenant": func(r *http.Request) bool { return r.URL.Path == "/v1/admin/tenants" },
		"enable": func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/enable") },
		"list":   func(r *http.Request) bool { return r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/tokens") },
		"issue":  func(r *http.Request) bool { return r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/tokens") },
		"test":   func(r *http.Request) bool { return r.URL.Path == "/v1/identity" },
	}
	for name, fail := range steps {
		t.Run(name, func(t *testing.T) {
			x := newControlAdminTest(t)
			x.setup()
			x.fake.fail = fail
			x.call("POST", "/sites/11/provision/", "", 502)
			x.fake.fail = nil
			x.call("POST", "/sites/11/provision/", "", 200)
			if _, ok := x.stored(11); !ok || len(x.fake.tenants) != 1 {
				t.Fatal("not recovered")
			}
			x.noLeak()
		})
	}
	t.Run("store", func(t *testing.T) {
		x := newControlAdminTest(t)
		x.setup()
		x.blockStore()
		x.call("POST", "/sites/11/provision/", "", 503)
		if body := x.call("GET", "/sites/", "", 200); !strings.Contains(body, `"state":"not_connected"`) || strings.Contains(body, `"state":"connected"`) {
			t.Fatal("half stored", body)
		}
		x.unblockStore()
		x.call("POST", "/sites/11/provision/", "", 200)
		if _, ok := x.stored(11); !ok || len(x.fake.tokens) != 1 {
			t.Fatal("leftover token", len(x.fake.tokens))
		}
		x.noLeak()
	})
}

func (x *controlAdminTest) blockStore() {
	x.t.Helper()
	for _, q := range []string{`CREATE OR REPLACE FUNCTION test_block() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'disk full'; END $$`,
		`CREATE TRIGGER test_block BEFORE INSERT OR UPDATE ON qdt_backup_control_site FOR EACH ROW EXECUTE FUNCTION test_block()`} {
		if err := x.db.Exec(q).Error; err != nil {
			x.t.Fatal(err)
		}
	}
}

func (x *controlAdminTest) unblockStore() {
	x.t.Helper()
	if err := x.db.Exec("DROP TRIGGER test_block ON qdt_backup_control_site").Error; err != nil {
		x.t.Fatal(err)
	}
}

func TestBackupControlRotateFailuresPostgres(t *testing.T) {
	isTokens := func(r *http.Request, method string) bool {
		return r.Method == method && strings.Contains(r.URL.Path, "/tokens")
	}
	for name, step := range map[string]struct {
		fail func(*http.Request) bool
		code int
		same bool
	}{
		"list":   {func(r *http.Request) bool { return isTokens(r, "GET") }, 502, true},
		"issue":  {func(r *http.Request) bool { return isTokens(r, "POST") }, 502, true},
		"test":   {func(r *http.Request) bool { return r.URL.Path == "/v1/identity" }, 502, true},
		"revoke": {func(r *http.Request) bool { return isTokens(r, "DELETE") }, 200, false},
	} {
		t.Run(name, func(t *testing.T) {
			x := newControlAdminTest(t)
			x.setup()
			x.call("POST", "/sites/11/provision/", "", 200)
			old, _ := x.stored(11)
			x.fake.fail = step.fail
			body := x.call("POST", "/sites/11/rotate-token/", "", step.code)
			x.fake.fail = nil
			token, ok := x.stored(11)
			if !ok || (token == old) != step.same {
				t.Fatal("site broken or wrong token", ok, body)
			}
			if step.code == 200 && !strings.Contains(body, "24 Stunden") {
				t.Fatal("missing warning", body)
			}
			x.call("POST", "/sites/11/rotate-token/", "", 200)
			if _, ok = x.stored(11); !ok || len(x.fake.tokens) != 1 {
				t.Fatal("not cleaned", len(x.fake.tokens))
			}
			x.noLeak()
		})
	}
	t.Run("test answer lost after first use", func(t *testing.T) {
		x := newControlAdminTest(t)
		x.setup()
		x.call("POST", "/sites/11/provision/", "", 200)
		old, _ := x.stored(11)
		used := false
		x.fake.fail = func(r *http.Request) bool {
			if r.URL.Path != "/v1/identity" {
				return false
			}
			// The controller saw the token, so the old one is on overlap already.
			for _, k := range x.fake.tokens {
				k.expiring, k.by = k.token == old, x.fake.tokens[len(x.fake.tokens)-1].id
			}
			used = true
			return true
		}
		x.call("POST", "/sites/11/rotate-token/", "", 502)
		x.fake.fail = nil
		if token, ok := x.stored(11); !used || token != old || !ok {
			t.Fatal("old token not restored for good")
		}
	})
	t.Run("store", func(t *testing.T) {
		x := newControlAdminTest(t)
		x.setup()
		x.call("POST", "/sites/11/provision/", "", 200)
		old, _ := x.stored(11)
		x.blockStore()
		x.call("POST", "/sites/11/rotate-token/", "", 503)
		x.unblockStore()
		if token, ok := x.stored(11); token != old || !ok {
			t.Fatal("failed store broke the site")
		}
		x.call("POST", "/sites/11/rotate-token/", "", 200)
		if _, ok := x.stored(11); !ok || len(x.fake.tokens) != 1 {
			t.Fatal("not cleaned")
		}
	})
	t.Run("changed in between", func(t *testing.T) {
		x := newControlAdminTest(t)
		x.setup()
		x.call("POST", "/sites/11/provision/", "", 200)
		old, _ := x.stored(11)
		x.fake.before = func(r *http.Request) {
			if isTokens(r, "POST") {
				x.db.Exec("UPDATE qdt_backup_control_connection SET version=version+1 WHERE site_id=11")
			}
		}
		x.call("POST", "/sites/11/rotate-token/", "", 409)
		if token, ok := x.stored(11); token != old || !ok || len(x.fake.tokens) != 1 {
			t.Fatal("foreign change overwritten")
		}
	})
	t.Run("disable without controller", func(t *testing.T) {
		x := newControlAdminTest(t)
		x.setup()
		x.call("POST", "/sites/11/provision/", "", 200)
		x.fake.fail = func(*http.Request) bool { return true }
		if body := x.call("POST", "/sites/11/disable/", "", 200); !strings.Contains(body, "noch offen") || !strings.Contains(body, `"enabled":false`) {
			t.Fatal(body)
		}
		x.call("POST", "/sites/11/enable/", "", 502)
		x.noLeak()
	})
}

func TestBackupControlAdminRequiresAuthentication(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerBackupControl(app)
	const site, profile = "/qdt_backup/control/sites/11/", "profiles/00000000-0000-0000-0000-000000000001/"
	for _, target := range []string{"GET /qdt_backup/control/admin/", "PUT /qdt_backup/control/admin/", "POST /qdt_backup/control/admin/test/", "GET /qdt_backup/control/sites/", "POST " + site + "provision/", "POST " + site + "rotate-token/", "POST " + site + "enable/", "POST " + site + "disable/",
		"GET " + site + profile + "key-status/", "GET " + site + profile + "key-package/1/", "POST " + site + profile + "key-password/", "POST " + site + profile + "key-test/", "POST " + site + profile + "key-recover/"} {
		method, path, _ := strings.Cut(target, " ")
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Cookie", "sessionid=untrusted")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(target, res.StatusCode)
		}
	}
}
