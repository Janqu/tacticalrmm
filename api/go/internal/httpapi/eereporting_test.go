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

func TestEEReportingUploadNameTruncation(t *testing.T) {
	st := eeAssetStore{location: t.TempDir()}
	long := strings.Repeat("a", 120) + ".png"
	name, err := st.saveField(long, []byte("x"))
	if err != nil || len(name) > 100 || !regexp.MustCompile(`^a+_[A-Za-z0-9]{7}\.png$`).MatchString(name) {
		t.Fatalf("truncated name = %q %v", name, err)
	}
	again, err := st.saveField("sub dir/b c.png", []byte("1"))
	if err != nil || again != "sub dir/b_c.png" {
		t.Fatalf("sanitized name = %q %v", again, err)
	}
	dup, err := st.saveField("sub dir/b c.png", []byte("2"))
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

func TestEEReportingPostgres(t *testing.T) {
	if os.Getenv("TRMM_EE_REPORTING_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_EE_REPORTING_TEST_POSTGRES=1 for local DB")
	}
	db, err := gorm.Open(postgres.Open(eeTestDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	schema := fmt.Sprintf("ee_reporting_test_%d", time.Now().UnixNano())
	raw, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(raw))).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP SCHEMA " + schema + " CASCADE")
	conn.SetMaxOpenConns(1)
	db.Exec("SET search_path TO " + schema)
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
	fw.Write([]byte("PNG"))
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
	if status != 200 || header.Get("X-Accel-Redirect") != "/assets/"+names[1] {
		t.Fatalf("serve: %d %v", status, header)
	}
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
