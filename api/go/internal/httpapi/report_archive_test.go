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

func TestReportArchivePostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_ARCHIVE_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_ARCHIVE_TEST_POSTGRES=1 for local DB")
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
	schema := fmt.Sprintf("report_archive_test_%d", time.Now().UnixNano())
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
	app.Post("/runs/", requireReportWrite, s.createReportArchive)
	app.Delete("/runs/:pk/", requireReportWrite, s.deleteReportArchive)
	app.Post("/enroll/", s.enrollAgent)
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
	request := `{"name":"Health archive","configuration":{"template":"health","sections":["summary"],"client_id":1},"snapshot":{"summary":{"total_agents":999}}}`
	var baseline, current reportRunRow
	if err := json.Unmarshal(call("POST", "/runs/", request, 201), &baseline); err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Summary   map[string]int
		SiteScope []struct{ ID int64 }
	}
	if err := json.Unmarshal(baseline.Snapshot, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Summary["total_agents"] != 0 || len(snapshot.SiteScope) != 1 || snapshot.SiteScope[0].ID != 1 {
		t.Fatal("request snapshot injection or hidden site exposed")
	}
	exec(`CREATE TEMP TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int) ON COMMIT DROP`)
	exec(`INSERT INTO core_coresettings(id) VALUES(1)`)
	enrollment := enrollmentInput()
	enrollment["agent_id"] = json.RawMessage(`"archive-agent-abcdefghijklmnopqrstuvwxyz"`)
	rawEnrollment, _ := json.Marshal(enrollment)
	call("POST", "/enroll/", string(rawEnrollment), 200)
	if err := json.Unmarshal(call("POST", "/runs/", request, 201), &current); err != nil {
		t.Fatal(err)
	}
	detail := fmt.Sprintf("/runs/%d/", current.ID)
	call("GET", detail, "", 200)
	var comparison map[string]any
	if err := json.Unmarshal(call("GET", fmt.Sprintf("%scompare/?baseline_id=%d", detail, baseline.ID), "", 200), &comparison); err != nil {
		t.Fatal(err)
	}
	if comparison["devices_added"] != float64(1) || comparison["devices_removed"] != float64(0) {
		t.Fatalf("wrong comparison: %v", comparison)
	}
	call("POST", "/runs/", strings.Replace(request, `"client_id":1`, `"client_id":2`, 1), 403)
	call("POST", "/runs/", strings.Replace(request, `"client_id":1`, `"client_id":1,"site_id":2`, 1), 404)
	call("POST", "/runs/", strings.Replace(request, `"template":"health"`, `"template":"inventory"`, 1), 501)
	call("POST", "/runs/", strings.Replace(request, `"client_id":1`, `"client_id":null`, 1), 400)
	p.User.ID = 999
	call("GET", detail, "", 404)
	call("DELETE", detail, "", 404)
	p.User.ID = 1
	p.Role.CanManageReports = false
	call("POST", "/runs/", request, 403)
	call("DELETE", detail, "", 403)
	p.Role.CanManageReports = true
	exec("DELETE FROM accounts_role_can_view_sites WHERE role_id=7")
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,2)")
	call("GET", detail, "", 404)
	call("DELETE", detail, "", 404)
	exec("DELETE FROM accounts_role_can_view_sites WHERE role_id=7")
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,1)")
	// Archive writes and metadata audit must commit together.
	exec("SET CONSTRAINTS ALL IMMEDIATE")
	exec("ALTER TABLE logs_auditlog ADD CONSTRAINT reject_archive_audit CHECK(object_type <> 'report') NOT VALID")
	call("POST", "/runs/", request, 500)
	call("DELETE", detail, "", 500)
	exec("ALTER TABLE logs_auditlog DROP CONSTRAINT reject_archive_audit")
	var count int64
	if err := tx.Table("qdt_reports_reportrun").Count(&count).Error; err != nil || count != 2 {
		t.Fatal("failed archive audit did not roll back writes", err)
	}
	call("GET", detail, "", 200)
	call("DELETE", detail, "", 204)
	call("GET", detail, "", 404)
	if err := tx.Table("logs_auditlog").Where("object_type='report'").Count(&count).Error; err != nil || count != 3 {
		t.Fatal("archive create/delete audit missing", err)
	}
}

func TestReportSnapshotSizeLimit(t *testing.T) {
	if _, err := encodeReportSnapshot(fiber.Map{"value": strings.Repeat("x", reportSnapshotMaxBytes)}); err == nil {
		t.Fatal("oversized snapshot accepted")
	}
	if _, err := encodeReportSnapshot(fiber.Map{"summary": fiber.Map{"total_agents": 0}}); err != nil {
		t.Fatal(err)
	}
}
