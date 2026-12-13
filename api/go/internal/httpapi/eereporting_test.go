package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestEEReportingStorageMatchesDjango(t *testing.T) {
	st := eeAssetStore{location: "/tmp/x", baseURL: "https://h/reporting/assets/"}
	// Reference values from Django 4.2 FileSystemStorage.url / get_valid_filename / splitext.
	for name, want := range map[string]string{
		"a b.png":     "https://h/reporting/assets/a%20b.png",
		"ü/ä x.png":   "https://h/reporting/assets/%C3%BC/%C3%A4%20x.png",
		"f!*()'~.css": "https://h/reporting/assets/f!*()'~.css",
		"a/./b.png":   "https://h/reporting/assets/a/b.png",
		"x#?y.png":    "https://h/reporting/assets/x%23%3Fy.png",
	} {
		if got := st.url(name); got != want {
			t.Errorf("url(%q) = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"john's portrait in 2004.jpg": "johns_portrait_in_2004.jpg", "ñame—x.png": "ñamex.png", "...": "...", " a b ": "a_b"} {
		if got, err := eeValidName(name); err != nil || got != want {
			t.Errorf("valid name %q = %q %v", name, got, err)
		}
	}
	for p, want := range map[string][2]string{".bashrc": {".bashrc", ""}, "a.tar.gz": {"a.tar", ".gz"}, "a/b.c/d": {"a/b.c/d", ""}, "..x": {"..x", ""}, "x.": {"x", "."}} {
		if root, ext := eePySplitext(p); root != want[0] || ext != want[1] {
			t.Errorf("splitext(%q) = %q %q", p, root, ext)
		}
	}
	for _, name := range []string{"../etc/passwd", "/etc/passwd", "a/../../b", "a/../../../tmp"} {
		if _, err := st.path(name); err == nil {
			t.Errorf("path(%q) escaped the asset root", name)
		}
	}
	if full, err := st.path("a/../b"); err != nil || full != "/tmp/x/b" {
		t.Errorf("path inside root = %q %v", full, err)
	}
	for _, name := range []string{"../x.png", "/x.png", "a/../../x.png", "a/.."} {
		if _, err := st.saveField(name, nil); err == nil {
			t.Errorf("saveField(%q) accepted a traversal", name)
		}
	}
}

var eeTestPNG = []byte("\x89PNG\r\n\x1a\n")

// Public assets: only inert types, with content matching the extension.
func TestEEReportingAssetAllowlist(t *testing.T) {
	st := eeAssetStore{location: t.TempDir()}
	for name, content := range map[string]string{
		"x.svg": "<svg onload=alert(1)>", "x.html": "<script>", "x.htm": "<script>", "x.xml": "<x/>", "x.js": "alert(1)",
		"x.SVG": "<svg>", "x": "\x89PNG\r\n\x1a\n", "x.png": "<html><script>alert(1)</script>", "x.jpg": "GIF89a", "x.woff2": "<b>",
	} {
		if saved, err := st.saveField(name, []byte(content)); err == nil {
			t.Errorf("saveField(%q) stored %q", name, saved)
		}
	}
	for name, content := range map[string]string{
		"a.png": "\x89PNG\r\n\x1a\n", "a.JPG": "\xff\xd8\xff\xe0", "a.gif": "GIF89a", "a.webp": "RIFF\x00\x00\x00\x00WEBPVP8 ",
		"a.ico": "\x00\x00\x01\x00", "a.woff": "wOFF", "a.woff2": "wOF2", "a.ttf": "\x00\x01\x00\x00", "a.otf": "OTTO", "a.css": "b{}",
	} {
		if _, err := st.saveField(name, []byte(content)); err != nil {
			t.Errorf("saveField(%q): %v", name, err)
		}
	}
}

func TestEEReportingUploadNameTruncation(t *testing.T) {
	st := eeAssetStore{location: t.TempDir()}
	long := strings.Repeat("a", 120) + ".png"
	name, err := st.saveField(long, eeTestPNG)
	if err != nil || len(name) > 100 || !regexp.MustCompile(`^a+_[A-Za-z0-9]{7}\.png$`).MatchString(name) {
		t.Fatalf("truncated name = %q %v", name, err)
	}
	again, err := st.saveField("sub dir/b c.png", eeTestPNG)
	if err != nil || again != "sub dir/b_c.png" {
		t.Fatalf("sanitized name = %q %v", again, err)
	}
	dup, err := st.saveField("sub dir/b c.png", eeTestPNG)
	if err != nil || !regexp.MustCompile(`^sub dir/b_c_[A-Za-z0-9]{7}\.png$`).MatchString(dup) {
		t.Fatalf("duplicate name = %q %v", dup, err)
	}
	info, err := os.Stat(filepath.Join(st.location, dup))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("file mode = %v %v", info, err)
	}
}

func eeTestApp(t *testing.T, s *Server, role *accounts.Role) *fiber.App {
	t.Helper()
	p := &accounts.Principal{User: accounts.User{ID: 1, Username: "ee-tester"}, Role: role}
	s.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError, StrictRouting: true})
	// Replace authentication with a fixed principal; route registration is shared.
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	return app
}

func eeDo(t *testing.T, app *fiber.App, method, target string, body any, contentType string) (int, http.Header, []byte) {
	t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		reader, contentType = bytes.NewReader(raw), "application/json"
	}
	req := httptest.NewRequest(method, target, reader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, data
}

// eeAuthBypass registers the routes with authentication replaced by a no-op.
func eeAuthBypass(s *Server, app *fiber.App) {
	next := func(c fiber.Ctx) error { return c.Next() }
	s.eeRoutes(app, next, next)
}

func TestEEReportingAssetsAndBoundaries(t *testing.T) {
	root := t.TempDir()
	t.Setenv("REPORTING_ASSETS_BASE_PATH", root)
	t.Setenv("REPORTING_BASE_URL", "https://rmm.example")
	schema := filepath.Join(root, "..", "schema.json")
	os.WriteFile(schema, []byte(`{"b": 1, "a": [1, 2]}`), 0o644)
	t.Setenv("REPORTING_QUERY_SCHEMA_FILE", schema)
	s := &Server{}
	viewer := &accounts.Role{ID: 1, CanViewReports: true}
	app := eeTestApp(t, s, viewer)
	eeAuthBypass(s, app)

	if status, _, body := eeDo(t, app, "POST", "/reporting/assets/newfolder/", map[string]any{"path": "x"}, ""); status != 403 {
		t.Fatalf("viewer created folder: %d %s", status, body)
	}
	if status, _, _ := eeDo(t, app, "HEAD", "/reporting/assets/", nil, ""); status != 403 {
		t.Fatalf("HEAD needs manage like Django ReportingPerms: %d", status)
	}
	viewer.CanManageReports = true

	status, _, body := eeDo(t, app, "POST", "/reporting/assets/newfolder/", map[string]any{"path": "/imgs"}, "")
	if status != 200 || string(body) != `"imgs"` {
		t.Fatalf("newfolder: %d %s", status, body)
	}
	status, _, body = eeDo(t, app, "POST", "/reporting/assets/newfolder/", map[string]any{"path": "imgs"}, "")
	if status != 200 || !regexp.MustCompile(`^"imgs_[A-Za-z0-9]{7}"$`).Match(body) {
		t.Fatalf("existing folder must get alternative name: %d %s", status, body)
	}
	for _, p := range []string{"../escape", "a/../../escape"} {
		if status, _, body := eeDo(t, app, "POST", "/reporting/assets/newfolder/", map[string]any{"path": p}, ""); status != 400 || !strings.Contains(string(body), "Detected path traversal") {
			t.Fatalf("newfolder traversal %q: %d %s", p, status, body)
		}
	}
	if status, _, body := eeDo(t, app, "POST", "/reporting/assets/newfolder/", map[string]any{}, ""); status != 400 || string(body) != `"'path' in required."` {
		t.Fatalf("newfolder missing path: %d %s", status, body)
	}
	os.WriteFile(filepath.Join(root, "imgs", "logo one.png"), []byte("png"), 0o644)

	status, _, body = eeDo(t, app, "GET", "/reporting/assets/?path=/imgs", nil, "")
	var listing []map[string]any
	json.Unmarshal(body, &listing)
	if status != 200 || len(listing) != 1 || listing[0]["path"] != "imgs/logo one.png" || listing[0]["size"] != "3" ||
		listing[0]["url"] != "https://rmm.example/reporting/assets/imgs/logo%20one.png" {
		t.Fatalf("listing: %d %s", status, body)
	}
	if status, _, body := eeDo(t, app, "GET", "/reporting/assets/?path=missing", nil, ""); status != 400 || string(body) != `"The path is invalid"` {
		t.Fatalf("missing listing: %d %s", status, body)
	}
	if status, _, _ := eeDo(t, app, "GET", "/reporting/assets/?path=../..", nil, ""); status != 500 {
		t.Fatalf("listing traversal must fail like Django's uncaught SuspiciousFileOperation: %d", status)
	}

	status, header, body := eeDo(t, app, "GET", "/reporting/assets/download/?path=imgs/logo%20one.png", nil, "")
	if status != 200 || string(body) != "png" || header.Get("Content-Type") != "image/png" || header.Get("Content-Disposition") != `attachment; filename="logo one.png"` {
		t.Fatalf("download: %d %v %s", status, header, body)
	}
	status, header, body = eeDo(t, app, "GET", "/reporting/assets/download/?path=imgs", nil, "")
	if status != 200 || header.Get("Content-Disposition") != `attachment; filename="imgs.zip.zip"` || header.Get("Content-Type") != "application/zip" {
		t.Fatalf("zip download: %d %v", status, header)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "logo one.png" {
		t.Fatalf("zip entries: %v %v", err, zr)
	}
	if status, _, body := eeDo(t, app, "GET", "/reporting/assets/download/?path=../../etc/passwd", nil, ""); status != 400 || !strings.Contains(string(body), "outside of the base path") {
		t.Fatalf("download traversal: %d %s", status, body)
	}

	status, _, body = eeDo(t, app, "PUT", "/reporting/assets/rename/", map[string]any{"path": "imgs", "newName": "pictures"}, "")
	if status != 200 || string(body) != `"pictures"` {
		t.Fatalf("rename folder: %d %s", status, body)
	}
	os.WriteFile(filepath.Join(root, "pictures", "real.png"), eeTestPNG, 0o644)
	if status, _, body := eeDo(t, app, "PUT", "/reporting/assets/rename/", map[string]any{"path": "pictures/real.png", "newName": "real.html"}, ""); status != 400 || !strings.Contains(string(body), "not allowed") {
		t.Fatalf("rename to html: %d %s", status, body)
	}
	status, _, body = eeDo(t, app, "PUT", "/reporting/assets/rename/", map[string]any{"path": "nope"}, "")
	if status != 400 || string(body) != `{"newName":["This field is required."],"path":["Path does not exist on the file system"]}` {
		t.Fatalf("rename validation: %d %s", status, body)
	}
	if status, _, body := eeDo(t, app, "PUT", "/reporting/assets/rename/", map[string]any{"path": "pictures", "newName": "../out"}, ""); status != 400 || !strings.Contains(string(body), "traversal") {
		t.Fatalf("rename traversal: %d %s", status, body)
	}
	if status, _, body := eeDo(t, app, "POST", "/reporting/assets/delete/", map[string]any{"paths": []string{""}}, ""); status != 400 {
		t.Fatalf("root delete must be refused: %d %s", status, body)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal("asset root removed")
	}

	status, header, body = eeDo(t, app, "GET", "/reporting/queryschema/", nil, "")
	if status != 200 || string(body) != `{"b":1,"a":[1,2]}` || !strings.HasPrefix(header.Get("Content-Type"), "application/json") {
		t.Fatalf("queryschema: %d %s", status, body)
	}
	// Preview renders natively (eereport_render_test.go); only PDF output is still unavailable.
	if status, _, body := eeDo(t, app, "POST", "/reporting/templates/preview/", map[string]any{"variables": ""}, ""); status != 400 || !strings.Contains(string(body), `"template_md":["This field is required."]`) {
		t.Fatalf("preview validation: %d %s", status, body)
	}
	pdf := map[string]any{"template_md": "x", "type": "html", "template_variables": "", "dependencies": map[string]any{}, "format": "pdf"}
	if status, _, body := eeDo(t, app, "POST", "/reporting/templates/preview/", pdf, ""); status != 501 || !strings.Contains(string(body), "not available") {
		t.Fatalf("preview pdf: %d %s", status, body)
	}
	if status, _, body := eeDo(t, app, "POST", "/reporting/templates/preview/analysis/", map[string]any{}, ""); status != 400 || string(body) != `"'variables' is required"` {
		t.Fatalf("analysis validation: %d %s", status, body)
	}
	if status, _, body := eeDo(t, app, "GET", "/reporting/assets/logo.png?id=nope", nil, ""); status != 400 || string(body) != `"There was a error processing the request"` {
		t.Fatalf("asset serve invalid id: %d %s", status, body)
	}
}

// eeReportingTestDB is a throwaway schema with the baseline and the legacy report tables.
func eeReportingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("TRMM_EE_REPORTING_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_EE_REPORTING_TEST_POSTGRES=1 for local DB")
	}
	db, err := gorm.Open(postgres.Open(eeTestDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	schema := fmt.Sprintf("ee_reporting_test_%d", time.Now().UnixNano())
	raw, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(raw))).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + schema + " CASCADE") })
	conn.SetMaxOpenConns(1)
	db.Exec("SET search_path TO " + schema)
	legacy, err := os.ReadFile("../../migrations/031_legacy_report_delivery.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(legacy)).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

// History and schedules are client data: scoped roles see only their clients.
func TestEEReportingHistoryScopePostgres(t *testing.T) {
	db := eeReportingTestDB(t)
	db.Exec("SET session_replication_role = replica") // skip FKs to roles and users
	for _, statement := range []string{
		`INSERT INTO clients_client (id, name, block_policy_inheritance, failing_checks) VALUES (1, 'Alpha', false, '{}'), (2, 'Beta', false, '{}')`,
		`INSERT INTO clients_site (id, client_id, name, block_policy_inheritance, failing_checks) VALUES (11, 1, 'HQ', false, '{}'), (12, 2, 'B1', false, '{}'), (13, 2, 'B2', false, '{}')`,
		`INSERT INTO accounts_role_can_view_sites (id, role_id, site_id) VALUES (1, 7, 11), (2, 8, 12)`,
		`INSERT INTO accounts_role_can_view_clients (id, role_id, client_id) VALUES (1, 9, 2)`,
		`INSERT INTO core_schedule (id, name, run_time, schedule_type, monthly_type) VALUES (1, 'Monthly', '08:00', 'monthly', 'days')`,
		`INSERT INTO reporting_reporttemplate (id, name, template_md, type, template_variables, depends_on) VALUES (1, 'R', 'x', 'markdown', '', '{client}')`,
		`INSERT INTO reporting_reportschedule (id, name, enabled, report_template_id, format, schedule_id, dependencies, email_recipients, send_report_email, email_settings) VALUES
			(1, 'Alpha', true, 1, 'pdf', 1, '{"client": 1}', '{a@example.com}', true, '{}'),
			(2, 'Beta', true, 1, 'pdf', 1, '{"client": 2}', '{b@example.com}', true, '{}'),
			(3, 'None', true, 1, 'pdf', 1, '{}', '{}', true, '{}')`,
		`INSERT INTO reporting_reporthistory (id, report_template_id, run_by, report_data, date_created) VALUES
			(1, 1, 'system', 'alpha', now()), (2, 1, 'system', 'beta', now()), (3, 1, 'system', 'beta failed', now()), (4, 1, 'admin', 'unknown', now())`,
		`INSERT INTO qdt_legacy_report_artifact (history_id, client_id, site_ids, pdf) VALUES (1, 1, '[11]', ''), (2, 2, '[12,13]', '')`,
		`INSERT INTO qdt_legacy_report_delivery (schedule_id, occurrence, state, history_id) VALUES (2, now(), 'failed', 3)`,
		`SELECT setval(pg_get_serial_sequence('reporting_reportschedule', 'id'), 100)`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(statement, err)
		}
	}
	s := &Server{DB: db}
	ids := func(app *fiber.App, path string) string {
		t.Helper()
		status, _, body := eeDo(t, app, "GET", path, nil, "")
		var rows []map[string]any
		if status != 200 || json.Unmarshal(body, &rows) != nil {
			t.Fatalf("%s: %d %s", path, status, body)
		}
		out := []string{}
		for _, row := range rows {
			out = append(out, fmt.Sprint(row["id"]))
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		name               string
		role               *accounts.Role
		history, schedules string
	}{
		{"unscoped", &accounts.Role{ID: 6}, "1,2,3,4", "1,2,3"},
		{"all sites of Alpha", &accounts.Role{ID: 7}, "1", "1"},
		{"one of two Beta sites", &accounts.Role{ID: 8}, "", ""},
		{"client Beta", &accounts.Role{ID: 9}, "2,3", "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.role.CanManageReports = true
			app := eeTestApp(t, s, tc.role)
			eeAuthBypass(s, app)
			if got := ids(app, "/reporting/history/"); got != tc.history {
				t.Fatalf("history %q, want %q", got, tc.history)
			}
			if got := ids(app, "/reporting/schedules/"); got != tc.schedules {
				t.Fatalf("schedules %q, want %q", got, tc.schedules)
			}
		})
	}
	app := eeTestApp(t, s, &accounts.Role{ID: 7, CanManageReports: true})
	eeAuthBypass(s, app)
	for _, call := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/reporting/history/2/run/", map[string]any{"format": "html"}},
		{"POST", "/reporting/history/4/run/", map[string]any{"format": "pdf"}},
		{"DELETE", "/reporting/history/2/", nil},
		{"GET", "/reporting/schedules/2/", nil},
		{"PUT", "/reporting/schedules/2/", map[string]any{"name": "mine"}},
		{"DELETE", "/reporting/schedules/2/", nil},
		{"POST", "/reporting/schedules/2/run/", map[string]any{}},
		// Re-pointing an own schedule to a foreign client is rolled back.
		{"PUT", "/reporting/schedules/1/", map[string]any{"dependencies": map[string]any{"client": 2}}},
		{"POST", "/reporting/schedules/", map[string]any{"name": "x", "report_template": 1, "schedule": 1, "dependencies": map[string]any{"client": 2}}},
	} {
		if status, _, body := eeDo(t, app, call.method, call.path, call.body, ""); status != 404 {
			t.Errorf("%s %s: %d %s", call.method, call.path, status, body)
		}
	}
	var remaining, alphaClient int64
	db.Raw("SELECT count(*) FROM reporting_reporthistory").Scan(&remaining)
	db.Raw("SELECT (dependencies->>'client')::bigint FROM reporting_reportschedule WHERE id = 1").Scan(&alphaClient)
	if remaining != 4 || alphaClient != 1 {
		t.Fatalf("scoped writes changed rows: history %d, schedule 1 client %d", remaining, alphaClient)
	}
	if status, _, body := eeDo(t, app, "POST", "/reporting/history/1/run/", map[string]any{"format": "html"}, ""); status != 200 || string(body) != `"alpha"` {
		t.Fatalf("own history: %d %s", status, body)
	}
}

func TestEEReportingPostgres(t *testing.T) {
	db := eeReportingTestDB(t)
	db.Exec(`INSERT INTO core_schedule(id,name,run_time,schedule_type,monthly_type) VALUES(1,'Daily','08:00','daily','days')`)

	root := t.TempDir()
	t.Setenv("REPORTING_ASSETS_BASE_PATH", root)
	t.Setenv("REPORTING_BASE_URL", "https://rmm.example")
	s := &Server{DB: db}
	app := eeTestApp(t, s, &accounts.Role{ID: 1, CanManageReports: true})
	eeAuthBypass(s, app)
	check := func(method, target string, body any, want int) map[string]any {
		t.Helper()
		status, _, data := eeDo(t, app, method, target, body, "")
		if status != want {
			t.Fatalf("%s %s: %d %s", method, target, status, data)
		}
		var out map[string]any
		json.Unmarshal(data, &out)
		return out
	}

	html := check("POST", "/reporting/htmltemplates/", map[string]any{"name": "Base", "html": "<html>{% block content %}{% endblock %}</html>"}, 200)
	created := check("POST", "/reporting/templates/", map[string]any{"name": " Report ", "template_md": "# x", "template_html": html["id"], "depends_on": []string{"agent"}}, 200)
	if created["name"] != "Report" || created["type"] != "markdown" || created["template_variables"] != "" || created["created_by"] != "ee-tester" {
		t.Fatalf("created template: %v", created)
	}
	dup := check("POST", "/reporting/templates/", map[string]any{"name": "Report", "template_html": 999, "depends_on": []string{strings.Repeat("x", 21)}}, 400)
	if fmt.Sprint(dup) != "map[depends_on:map[0:[Ensure this field has no more than 20 characters.]] name:[report template with this name already exists.] template_html:[Invalid pk \"999\" - object does not exist.] template_md:[This field is required.]]" {
		t.Fatalf("validation: %v", dup)
	}
	id := fmt.Sprint(created["id"])
	check("PUT", "/reporting/templates/"+id+"/", map[string]any{"name": "Report"}, 200)
	status, _, list := eeDo(t, app, "GET", "/reporting/templates/?dependsOn[]=client&dependsOn[]=agent", nil, "")
	if status != 200 || !strings.Contains(string(list), `"name":"Report"`) {
		t.Fatalf("dependsOn filter: %s", list)
	}
	if _, _, list := eeDo(t, app, "GET", "/reporting/templates/?dependsOn[]=site", nil, ""); string(list) != "[]" {
		t.Fatalf("dependsOn exclusion: %s", list)
	}

	sched := check("POST", "/reporting/schedules/", map[string]any{"name": "Weekly", "report_template": created["id"], "schedule": 1, "email_recipients": []string{"a@example.com"}}, 200)
	if sched["report_template_name"] != "Report" || sched["schedule_name"] != "Daily" || sched["format"] != "html" || sched["enabled"] != true {
		t.Fatalf("schedule: %v", sched)
	}
	bad := check("POST", "/reporting/schedules/", map[string]any{"name": "x", "report_template": created["id"], "schedule": 1, "email_recipients": []string{"bad", ""}}, 400)
	if fmt.Sprint(bad) != "map[email_recipients:map[0:[Enter a valid email address.] 1:[This field may not be blank.]]]" {
		t.Fatalf("email validation: %v", bad)
	}
	check("PUT", fmt.Sprintf("/reporting/schedules/%v/", sched["id"]), map[string]any{"enabled": false}, 200)
	check("POST", fmt.Sprintf("/reporting/schedules/%v/run/", sched["id"]), map[string]any{}, 501)
	var audits []struct {
		Action, ObjectType, Message string
		AfterValue                  []byte
	}
	db.Raw("SELECT action, object_type, message, after_value FROM logs_auditlog ORDER BY id").Scan(&audits)
	got := []string{}
	for _, a := range audits {
		got = append(got, a.Action+" "+a.ObjectType)
	}
	if strings.Join(got, ",") != "add reporthtmltemplate,add reporttemplate,add reportschedule,modify reportschedule" {
		t.Fatalf("audits: %v", got)
	}

	// Upload, export, import and history replay.
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	fw, _ := w.CreateFormFile("logo.png", "client-name.png")
	fw.Write(eeTestPNG)
	w.WriteField("parentPath", "")
	w.Close()
	status, _, data := eeDo(t, app, "POST", "/reporting/assets/upload/", form.Bytes(), w.FormDataContentType())
	var uploaded map[string]map[string]string
	json.Unmarshal(data, &uploaded)
	assetID := uploaded["logo.png"]["id"]
	if status != 200 || uploaded["logo.png"]["filename"] != "logo.png" || assetID == "" {
		t.Fatalf("upload: %d %s", status, data)
	}
	check("PUT", "/reporting/templates/"+id+"/", map[string]any{"template_md": "![l](asset://" + assetID + ")"}, 200)
	status, _, data = eeDo(t, app, "POST", "/reporting/templates/"+id+"/export/", map[string]any{}, "")
	var export map[string]any
	json.Unmarshal(data, &export)
	if status != 200 || len(export["assets"].([]any)) != 1 || export["base_template"].(map[string]any)["name"] != "Base" {
		t.Fatalf("export: %d %s", status, data)
	}
	check("POST", "/reporting/templates/import/", map[string]any{"template": string(data)}, 400) // asset id already exists
	db.Exec("DELETE FROM reporting_reportasset")
	imported := check("POST", "/reporting/templates/import/", map[string]any{"template": string(data)}, 200)
	if !regexp.MustCompile(`^Report_[a-z]{6}$`).MatchString(fmt.Sprint(imported["name"])) || imported["template_html"] == html["id"] {
		t.Fatalf("import: %v", imported)
	}
	// The failed import already wrote its file; Django rolls back only the database.
	entries, _ := os.ReadDir(root)
	var stored []string
	db.Raw("SELECT file FROM reporting_reportasset").Scan(&stored)
	if len(entries) != 3 || len(stored) != 1 || !regexp.MustCompile(`^logo_[A-Za-z0-9]{7}\.png$`).MatchString(stored[0]) {
		t.Fatalf("imported asset files: %d %v", len(entries), stored)
	}
	names := []string{"logo.png", stored[0]}
	status, header, _ := eeDo(t, app, "GET", "/reporting/assets/"+names[1]+"?id="+assetID, nil, "")
	if status != 200 || header.Get("X-Accel-Redirect") != "/assets/"+names[1] || header.Get("Content-Type") != "image/png" ||
		header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || header.Get("Content-Disposition") != "" {
		t.Fatalf("serve: %d %v", status, header)
	}
	// Files stored before the allowlist are never served as a document.
	var legacyID string
	db.Raw("INSERT INTO reporting_reportasset (id, file) VALUES (gen_random_uuid(), 'old.svg') RETURNING id::text").Scan(&legacyID)
	status, header, _ = eeDo(t, app, "GET", "/reporting/assets/old.svg?id="+legacyID, nil, "")
	if status != 200 || header.Get("Content-Type") != "application/octet-stream" || header.Get("Content-Disposition") != "attachment" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("legacy svg serve: %d %v", status, header)
	}
	db.Exec("DELETE FROM reporting_reportasset WHERE id = ?", legacyID)
	if status, _, _ := eeDo(t, app, "GET", "/reporting/assets/logo.png?id="+assetID, nil, ""); status != 403 {
		t.Fatalf("serve mismatch: %d", status)
	}

	var historyID int64
	db.Raw(`INSERT INTO reporting_reporthistory(report_template_id,run_by,report_data,date_created) VALUES(?,?,?,now()) RETURNING id`,
		created["id"], "admin", `<img src="asset://`+assetID+`">`).Scan(&historyID)
	status, _, data = eeDo(t, app, "POST", fmt.Sprintf("/reporting/history/%d/run/", historyID), map[string]any{"format": "html"}, "")
	var replay string
	json.Unmarshal(data, &replay)
	if status != 200 || replay != `<img src="https://rmm.example/reporting/assets/`+names[1]+`?id=`+assetID+`">` {
		t.Fatalf("history html: %d %s", status, data)
	}
	status, header, data = eeDo(t, app, "POST", fmt.Sprintf("/reporting/history/%d/run/", historyID), map[string]any{"format": "pdf"}, "")
	if status != 200 || !bytes.HasPrefix(data, []byte("%PDF-")) || header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("history pdf: %d %s %v", status, data[:min(64, len(data))], header)
	}
	if status, _, data := eeDo(t, app, "POST", fmt.Sprintf("/reporting/history/%d/run/", historyID), map[string]any{"format": "docx"}, ""); status != 400 || string(data) != `"Report format is incorrect."` {
		t.Fatalf("history format: %d %s", status, data)
	}

	check("DELETE", "/reporting/templates/"+id+"/", nil, 200)
	var remaining int64
	db.Raw("SELECT count(*) FROM reporting_reportschedule").Scan(&remaining)
	if remaining != 0 {
		t.Fatal("template delete must cascade to schedules")
	}
	check("GET", "/reporting/templates/"+id+"/", nil, 404)
	check("POST", "/reporting/assets/delete/", map[string]any{"paths": []string{"logo.png"}}, 200)
	if _, err := os.Stat(filepath.Join(root, "logo.png")); !os.IsNotExist(err) {
		t.Fatal("asset file not deleted")
	}
}

func eeTestDSN() string {
	if dsn := os.Getenv("TRMM_EE_REPORTING_TEST_DSN"); dsn != "" {
		return dsn
	}
	return "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
}
