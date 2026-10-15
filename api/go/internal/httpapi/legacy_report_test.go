package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func legacyReportFixture() legacyReport {
	seen := time.Date(2026, 9, 28, 8, 12, 3, 0, time.UTC)
	return legacyReport{ID: 1, ReportTemplateID: 3, ScheduleID: 1, ClientID: 1, ClientName: "Müller & Söhne - Test", TemplateName: "Agent inventory", Timezone: "Europe/Berlin", RunTime: "10:00:00", Enabled: true, SendReportEmail: true,
		Recipients: json.RawMessage(`["test@example.com"]`), EmailSettings: json.RawMessage(`{"subject":"Preserved subject","body":"Preserved body","attachment_name":"Preserved attachment","attachment_extension":"pdf","include_report_link":true}`),
		Agents: []legacyReportAgent{{Hostname: "MÜNCHEN-01", OperatingSystem: "Windows 11 Pro", Site: "Düsseldorf", SiteID: 1, LastSeen: &seen}}}
}

func TestLegacyReportPDF(t *testing.T) {
	report := legacyReportFixture()
	for i := 0; i < 120; i++ {
		row := report.Agents[0]
		row.Hostname = fmt.Sprintf("TEST-%03d-Überprüfung", i)
		row.OperatingSystem = strings.Repeat("Long operating system name / ", 3)
		report.Agents = append(report.Agents, row)
	}
	report.Agents[0].Hostname = "<script>alert(1)</script>"
	pdf, html, err := renderLegacyReport(report)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("invalid PDF %v", err)
	}
	if strings.Contains(html, "<script>") || !strings.Contains(html, "&lt;script&gt;") {
		t.Fatal("unescaped HTML")
	}
	if path := os.Getenv("QDT_REPORT_PDF_TEST_OUTPUT"); path != "" {
		if err := os.WriteFile(path, pdf, 0600); err != nil {
			t.Fatal(err)
		}
	}
	historical, err := legacyHistoryPDF(`<html><style>private_css</style><script>private_script</script><body><h1>History</h1><p>Grüße</p><img src="http://127.0.0.1:1/private"></body></html>`)
	if err != nil || !bytes.HasPrefix(historical, []byte("%PDF-")) {
		t.Fatalf("history PDF %v", err)
	}
	if validateLegacyReport(&report) == nil {
		t.Fatal("unknown fingerprint accepted")
	}
}

func TestLegacyReportCalendarAndMail(t *testing.T) {
	report := legacyReportFixture()
	for _, tc := range []struct {
		at  string
		due bool
	}{{"2026-09-28T08:00:00Z", false}, {"2026-10-01T08:00:45Z", true}, {"2026-10-01T08:01:00Z", false}, {"2026-11-01T09:00:00Z", true}} {
		at, _ := time.Parse(time.RFC3339, tc.at)
		if legacyReportDue(report, at) != tc.due {
			t.Fatal(tc)
		}
	}
	message, err := legacyReportMail(report, []byte("pdf"))
	if err != nil || message.Subject != "Preserved subject" || message.Body != "Preserved body" || message.AttachmentName != "Preserved attachment" || message.AttachmentExtension != "pdf" || message.AttachmentType != "pdf" || len(message.Recipients) != 1 {
		t.Fatalf("email settings changed: %+v %v", message, err)
	}
}

func TestLegacyReportClaimPostgres(t *testing.T) {
	if os.Getenv("TRMM_LEGACY_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_LEGACY_REPORT_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	schema := fmt.Sprintf("legacy_report_test_%d", time.Now().UnixNano())
	for _, ddl := range []string{
		"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema,
		`CREATE TABLE reporting_reportschedule(id bigint PRIMARY KEY,enabled bool,last_run timestamptz,locked_at timestamptz)`,
		`CREATE TABLE reporting_reporthistory(id bigserial PRIMARY KEY,report_template_id bigint,run_by text,report_data text,error_data text,date_created timestamptz)`,
		`INSERT INTO reporting_reportschedule VALUES(1,true,'2026-07-01T08:00:04Z','2026-07-01T08:00:00Z')`,
		`CREATE TABLE core_coresettings(id bigint PRIMARY KEY)`,
		`INSERT INTO core_coresettings VALUES(1)`,
		`ALTER TABLE core_coresettings ADD COLUMN smtp_host text,ADD COLUMN smtp_port int,ADD COLUMN smtp_from_email text,ADD COLUMN email_alert_recipients jsonb`,
		`UPDATE core_coresettings SET smtp_host='smtp.example.com',smtp_port=587,smtp_from_email='from@example.com',email_alert_recipients='[]'`,
	} {
		if err := tx.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("../../migrations/031_legacy_report_delivery.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	report := legacyReportFixture()
	server := &Server{DB: tx}
	now := time.Date(2026, 10, 1, 8, 0, 30, 0, time.UTC)
	calls := 0
	send := func(_ context.Context, _ mailer.Settings, message mailer.Message) error {
		calls++
		var state string
		tx.Table("qdt_legacy_report_delivery").Select("state").Scan(&state)
		if state != "sending" {
			t.Fatal("SMTP before durable claim")
		}
		if message.Subject != "Preserved subject" {
			t.Fatal("subject lost")
		}
		return errors.New("ambiguous")
	}
	state, err := server.processLegacyReport(context.Background(), report, now, send)
	if err != nil || state != "failed" {
		t.Fatalf("state %s: %v", state, err)
	}
	state, err = server.processLegacyReport(context.Background(), report, now.Add(60*time.Second), send)
	if err != nil || state != "" || calls != 1 {
		t.Fatalf("out-of-minute report sent: %s %v calls=%d", state, err, calls)
	}
	before := calls
	_, err = server.processLegacyReport(context.Background(), report, now, send)
	if err != nil || calls != before {
		t.Fatal("duplicate occurrence resent")
	}
	var artifacts int64
	tx.Table("qdt_legacy_report_artifact").Count(&artifacts)
	if artifacts != int64(calls) || calls < 1 {
		t.Fatalf("artifacts=%d sends=%d", artifacts, calls)
	}
	var stored struct {
		SiteIDs json.RawMessage
		PDF     []byte
	}
	tx.Table("qdt_legacy_report_artifact").Order("history_id").Take(&stored)
	if string(stored.SiteIDs) != "[1]" || !bytes.HasPrefix(stored.PDF, []byte("%PDF-")) {
		t.Fatal("archive lost scope or PDF")
	}
}
