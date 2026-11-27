package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func patchTestReport() *patchTransactionReport {
	now := time.Now().UTC()
	return &patchTransactionReport{Plan: patchTransactionPlan{ID: strings.Repeat("a", 32), AgentID: "device", Manager: "apt", CreatedAt: now, ExpiresAt: now.Add(15 * time.Minute), Fingerprint: strings.Repeat("b", 64), Targets: []patchTransactionTarget{{ID: "demo:amd64", Name: "demo", Architecture: "amd64", From: "1", Version: "2"}}, Changes: []patchTransactionChange{{Name: "demo", Architecture: "amd64", From: "1", Version: "2", Action: "upgrade"}}}, State: "previewed", Stage: "preview", Sequence: 1}
}
func patchTestWire(report *patchTransactionReport) map[string]any {
	raw, _ := json.Marshal(report)
	var wire map[string]any
	_ = json.Unmarshal(raw, &wire)
	return wire
}
func TestPatchTransactionValidation(t *testing.T) {
	if _, err := decodePatchTransaction("device", patchTestWire(patchTestReport()), nil); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*patchTransactionReport){
		"wrong agent":        func(r *patchTransactionReport) { r.Plan.AgentID = "other" },
		"duplicate":          func(r *patchTransactionReport) { r.Plan.Targets = append(r.Plan.Targets, r.Plan.Targets[0]) },
		"removal":            func(r *patchTransactionReport) { r.Plan.Changes[0].Action = "remove" },
		"missing lifetime":   func(r *patchTransactionReport) { r.Plan.CreatedAt = time.Time{} },
		"unsupported":        func(r *patchTransactionReport) { r.Plan.Manager = "dnf5" },
		"unverified success": func(r *patchTransactionReport) { r.State = "succeeded" },
	} {
		t.Run(name, func(t *testing.T) {
			r := patchTestReport()
			change(r)
			if _, err := decodePatchTransaction("device", patchTestWire(r), nil); err == nil {
				t.Fatal("accepted invalid report")
			}
		})
	}
	wire := patchTestWire(patchTestReport())
	wire["state"] = "succeeded"
	wire["results"] = []any{map[string]any{"name": "demo:amd64", "expected": "2", "actual": "2", "success": true}}
	if _, err := decodePatchTransaction("device", wire, nil); err != nil {
		t.Fatal(err)
	}
	wire["results"] = []any{map[string]any{"name": "other:amd64", "expected": "2", "actual": "2", "success": true}}
	if _, err := decodePatchTransaction("device", wire, nil); err == nil {
		t.Fatal("accepted verification of another package")
	}
	if _, err := decodePatchTransaction("device", nil, errors.New("timeout")); err == nil {
		t.Fatal("lost transport accepted")
	}
}
func TestPatchTransactionsRequireAuthentication(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	for _, route := range []struct{ method, path string }{{"GET", ""}, {"POST", ""}, {"GET", strings.Repeat("a", 32) + "/"}, {"POST", strings.Repeat("a", 32) + "/approve/"}, {"POST", strings.Repeat("a", 32) + "/reconcile/"}} {
		res, err := app.Test(httptest.NewRequest(route.method, "/agents/123456789012345678901/patch-runs/"+route.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%s %s: %d", route.method, route.path, res.StatusCode)
		}
	}
}

func TestPatchTransactionTimeouts(t *testing.T) {
	base := "/agents/123456789012345678901/patch-runs/"
	for _, tc := range []struct {
		method, path string
		want         time.Duration
	}{
		{"POST", base, 190 * time.Second},
		{"POST", base + strings.Repeat("a", 32) + "/reconcile/", 130 * time.Second},
		{"POST", base + strings.Repeat("a", 32) + "/approve/", 30 * time.Second},
		{"GET", base, 30 * time.Second},
	} {
		if got := timeoutForRequest(tc.method, tc.path); got != tc.want {
			t.Fatalf("%s %s: %v", tc.method, tc.path, got)
		}
	}
}
func TestPatchTransactionPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_PATCH_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_PATCH_TEST_DSN to a disposable PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	schema := fmt.Sprintf("patch_test_%d", time.Now().UnixNano())
	if err = tx.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	if err = tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	if err = tx.Exec("CREATE TABLE agents_agent(id bigint PRIMARY KEY); INSERT INTO agents_agent VALUES(1),(2)").Error; err != nil {
		t.Fatal(err)
	}
	if err = tx.AutoMigrate(&audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/053_patch_transactions.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	report := patchTestReport()
	report.Plan.Targets[0].License = "Terms"
	plan, _ := json.Marshal(report.Plan)
	raw, _ := json.Marshal(report)
	row := patchTransactionRow{ID: report.Plan.ID, AgentID: 1, State: "previewed", Fingerprint: report.Plan.Fingerprint, Plan: plan, Report: raw, AgentSequence: 1, ExpiresAt: report.Plan.ExpiresAt}
	if err = tx.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []struct {
		pk      int64
		hash    string
		license bool
		when    time.Time
		code    int
	}{{2, row.Fingerprint, true, time.Now(), 404}, {1, strings.Repeat("c", 64), true, time.Now(), 409}, {1, row.Fingerprint, false, time.Now(), 400}, {1, row.Fingerprint, true, time.Now().Add(time.Hour), 410}} {
		_, err = claimPatchTransaction(tx, attempt.pk, row.ID, attempt.hash, "operator", attempt.license, attempt.when)
		var e *fiber.Error
		if !errors.As(err, &e) || e.Code != attempt.code {
			t.Fatalf("claim %+v: %v", attempt, err)
		}
	}
	approved, err := claimPatchTransaction(tx, 1, row.ID, row.Fingerprint, "operator", true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if approved.State != "dispatching" || approved.ApprovedBy != "operator" || !approved.LicenseAccepted || approved.ApprovedAt == nil {
		t.Fatalf("approval not durable: %+v", approved)
	}
	if _, err = claimPatchTransaction(tx, 1, row.ID, row.Fingerprint, "operator", true, time.Now()); err == nil {
		t.Fatal("replayed approval accepted")
	}
	second := row
	second.ID = strings.Repeat("d", 32)
	if err = tx.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = claimPatchTransaction(tx, 1, second.ID, second.Fingerprint, "operator", true, time.Now()); err == nil {
		t.Fatal("parallel run accepted")
	}
	s := &Server{DB: tx}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/report", func(c fiber.Ctx) error { return s.persistPatchTransaction(c, "device", approved, report) })
	persist := func() {
		t.Helper()
		res, e := app.Test(httptest.NewRequest("POST", "/report", nil))
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("persist %d: %s", res.StatusCode, body)
		}
	}
	persist()
	var pending patchTransactionRow
	if err = tx.Where("id=?", row.ID).Take(&pending).Error; err != nil || pending.State != "uncertain" {
		t.Fatalf("unacknowledged preview must require reconciliation: %+v %v", pending, err)
	}
	report.State = "running"
	report.Sequence = 2
	persist()
	report.State = "uncertain"
	report.Sequence = 1
	persist()
	var saved patchTransactionRow
	if err = tx.Where("id=?", row.ID).Take(&saved).Error; err != nil || saved.State != "running" {
		t.Fatalf("stale report overwrote running: %+v %v", saved, err)
	}
	report.State = "succeeded"
	report.Sequence = 3
	persist()
	persist()
	report.State = "running"
	report.Sequence = 4
	persist()
	if err = tx.Where("id=?", row.ID).Take(&saved).Error; err != nil || saved.State != "succeeded" {
		t.Fatalf("terminal state regressed: %+v %v", saved, err)
	}
	var count int64
	tx.Model(&audit.Entry{}).Where("object_type='patch_run'").Count(&count)
	if count != 1 {
		t.Fatalf("completion audit count %d", count)
	}
}
