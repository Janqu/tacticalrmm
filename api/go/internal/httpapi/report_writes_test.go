package httpapi

import (
	"encoding/json"
	"fmt"
	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReportConfigurationValidation(t *testing.T) {
	for _, raw := range []string{`{}`, `{"template":"wrong","sections":["summary"]}`, `{"template":"health","sections":[]}`, `{"template":"health","sections":["summary"],"ram_below_gb":4097}`, `{"template":"health","sections":["summary"],"client_id":true}`} {
		if _, err := validateReportConfiguration(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	got, err := validateReportConfiguration(json.RawMessage(`{"template":"health","sections":["summary"],"site_id":null}`))
	if err != nil || got["patch_days"] != int64(30) {
		t.Fatalf("defaults %v %v", got, err)
	}
}
func TestReportComparison(t *testing.T) {
	old := reportRunRow{ClientID: 1, SiteIDs: json.RawMessage(`[1,2]`), Configuration: json.RawMessage(`{"template":"health"}`), CreatedAt: time.Now(), Snapshot: json.RawMessage(`{"summary":{"online":2},"agents":[{"agent_id":"a"}]}`)}
	now := old
	now.SiteIDs = json.RawMessage(`[2,1]`)
	now.CreatedAt = now.CreatedAt.Add(time.Hour)
	now.Snapshot = json.RawMessage(`{"summary":{"online":3},"agents":[{"agent_id":"b"},{"agent_id":"c"}]}`)
	out, err := compareReportRunRows(now, old)
	if err != nil {
		t.Fatal(err)
	}
	if out["devices_added"] != 2 || out["devices_removed"] != 1 || out["metrics"].([]fiber.Map)[0]["delta"] != float64(1) {
		t.Fatalf("comparison %v", out)
	}
	now.SiteIDs = json.RawMessage(`[1]`)
	if _, err := compareReportRunRows(now, old); err == nil {
		t.Fatal("mixed scope accepted")
	}
	now = old
	if _, err := compareReportRunRows(now, old); err == nil {
		t.Fatal("equal date accepted")
	}
}
func TestReportWritesPostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_WRITES_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_WRITES_TEST_POSTGRES=1 for local DB")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("report_writes_test_%d", time.Now().UnixNano())
	raw, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(raw)))
	exec("SET LOCAL search_path TO " + schema)
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Reports',false,'{}'),(2,'Hidden client',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Visible',1,false,'{}'),(2,'Hidden',1,false,'{}'),(3,'Other',2,false,'{}')`)
	user := map[string]any{"id": 1, "username": "report-tester", "password": "!", "date_joined": time.Now(), "agents_per_page": 50, "client_tree_splitter": 11}
	for _, field := range strings.Fields("is_superuser is_staff is_active block_dashboard_login dark_mode show_community_scripts clear_search_when_switching is_installer_user") {
		user[field] = false
	}
	for _, field := range strings.Fields("first_name last_name email agent_dblclick_action default_agent_tbl_tab client_tree_sort loading_bar_color dash_info_color dash_positive_color dash_negative_color dash_warning_color") {
		user[field] = ""
	}
	if err := tx.Table("accounts_user").Create(user).Error; err != nil {
		t.Fatal(err)
	}
	role := accounts.Role{ID: 7, Name: "Report scope", CanViewReports: true, CanManageReports: true}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,1)")
	p := &accounts.Principal{User: accounts.User{ID: 1, Username: "report-tester"}, Role: &role}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	app.Post("/configs/", requireReportWrite, s.saveReportConfiguration)
	app.Patch("/configs/:pk/", requireReportWrite, s.saveReportConfiguration)
	app.Get("/configs/:pk/", requireReportRead, s.getReportConfiguration)
	app.Delete("/configs/:pk/", requireReportWrite, s.deleteReportConfiguration)
	app.Get("/runs/", requireReportRead, s.listReportRuns)
	app.Get("/runs/:pk/", requireReportRead, s.getReportRun)
	app.Get("/runs/:pk/compare/", requireReportRead, s.compareReportRuns)
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, res.StatusCode, want, out)
		}
		return out
	}
	data := call("POST", "/configs/", `{"name":"Health","configuration":{"template":"health","sections":["summary"],"client_id":1,"site_id":1}}`, 201)
	var result struct{ ID int64 }
	json.Unmarshal(data, &result)
	if result.ID == 0 {
		t.Fatal("no config ID")
	}
	path := fmt.Sprintf("/configs/%d/", result.ID)
	call("PATCH", path, `{"configuration":{"patch_days":7}}`, 200)
	call("PATCH", path, `{"configuration":{"site_id":2}}`, 404)
	call("PATCH", path, `{"configuration":{"client_id":2}}`, 403)
	p.User.ID = 999
	call("GET", path, "", 404)
	call("DELETE", path, "", 404)
	p.User.ID = 1
	p.Role.CanManageReports = false
	call("PATCH", path, `{"name":"bad"}`, 403)
	p.Role.CanManageReports = true
	for _, row := range []struct {
		id    int
		sites string
	}{{1, "[1]"}, {2, "[1]"}, {3, "[1,2]"}} {
		exec(`INSERT INTO qdt_reports_reportrun(id,owner_id,client_id,name,client_name,configuration,site_ids,snapshot,created_at) VALUES(?,1,1,'Archived','Reports','{"template":"health"}',?::jsonb,'{"summary":{"online":1},"agents":[]}',?)`, row.id, row.sites, time.Now().Add(time.Duration(row.id)*time.Hour))
	}
	data = call("GET", "/runs/", "", 200)
	var list struct{ Count int }
	json.Unmarshal(data, &list)
	if list.Count != 2 {
		t.Fatalf("snapshot scope count %d", list.Count)
	}
	call("GET", "/runs/3/", "", 404)
	call("GET", "/runs/2/compare/?baseline_id=1", "", 200)
	call("GET", "/runs/1/compare/?baseline_id=2", "", 400)
	p.User.ID = 999
	call("GET", "/runs/1/", "", 404)
	p.User.ID = 1
	exec("DELETE FROM accounts_role_can_view_sites WHERE role_id=7")
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,2)")
	call("GET", "/runs/1/", "", 404)
	call("DELETE", path, "", 204)
	call("GET", path, "", 404)
	var audits int64
	tx.Table("logs_auditlog").Where("object_type='reportconfiguration'").Count(&audits)
	if audits != 3 {
		t.Fatalf("audit count %d", audits)
	}
	exec("SET CONSTRAINTS ALL IMMEDIATE")
}
