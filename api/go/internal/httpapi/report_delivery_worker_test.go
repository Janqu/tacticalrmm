package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
)

// The Python contract harness provisions the real Django schema and fixtures.
func TestReportWorkerCommitAndMatrix(t *testing.T) {
	dsn := os.Getenv("TRMM_REPORT_WORKER_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated report worker fixture required")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var schema string
	if err := db.Raw("SELECT current_schema()").Scan(&schema).Error; err != nil || !strings.HasPrefix(schema, "go_contract_") {
		t.Fatal("isolated contract schema required")
	}
	s := &Server{DB: db}
	now := time.Date(2026, 9, 25, 12, 0, 0, 123400000, time.UTC)
	load := func() reportDeliveryRow {
		t.Helper()
		var row reportDeliveryRow
		if err := db.Table(reportDeliveryTable).Where("id=51").Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	reset := func() {
		t.Helper()
		if err := db.Table(reportDeliveryTable).Where("id=51").Updates(map[string]any{"next_run_at": now.Add(-time.Hour), "last_status": "", "last_attempt_at": nil}).Error; err != nil {
			t.Fatal(err)
		}
	}
	send := func(context.Context, mailer.Settings, mailer.Message) error {
		row := load() // A separate connection must observe the committed claim.
		if row.LastStatus != "sending" || row.LastAttemptAt == nil || !row.LastAttemptAt.Equal(now) || !row.NextRunAt.After(now) {
			t.Fatalf("SMTP preceded claim commit: %+v", row)
		}
		return nil
	}
	notified := 0
	notify := func(_ context.Context, _ reportDeliveryRow, status, problem string) {
		if row := load(); row.LastStatus != status || row.LastError != problem {
			t.Fatal("notification preceded status commit")
		}
		notified++
	}
	stats, err := s.sendDueReports(ctx, now, false, send, notify)
	if err != nil || stats.Sent != 1 || notified != 1 {
		t.Fatalf("%+v %v", stats, err)
	}
	sent := load().LastSentAt
	reset()
	stats, err = s.sendDueReports(ctx, now, false, func(ctx context.Context, settings mailer.Settings, message mailer.Message) error {
		if err := send(ctx, settings, message); err != nil {
			return err
		}
		return errors.New("ambiguous SMTP result")
	}, notify)
	if err != nil || stats.Failed != 1 || !load().LastSentAt.Equal(*sent) {
		t.Fatalf("failed send lost prior sent timestamp: %+v %v", stats, err)
	}
	reset()
	notified = 0
	stats, err = s.sendDueReports(ctx, now, false, func(context.Context, mailer.Settings, mailer.Message) error {
		return db.Table(reportDeliveryTable).Where("id=51").Updates(map[string]any{"last_attempt_at": now.Add(time.Second), "last_status": "sending"}).Error
	}, notify)
	if err != nil || load().LastStatus != "sending" || notified != 0 {
		t.Fatalf("stale completion overwrote newer attempt: %+v %v", stats, err)
	}

	// Real HTTPS Matrix transport; test CA is scoped to this client only.
	var notices []string
	var noticesMu sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("wrong Matrix token")
		}
		if r.Method == http.MethodGet {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"errcode":"M_NOT_FOUND"}`))
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		noticesMu.Lock()
		notices = append(notices, body["body"])
		noticesMu.Unlock()
		_, _ = w.Write([]byte(`{"event_id":"$test"}`))
	}))
	defer server.Close()
	if err := db.Table("alerts_matrixchannel").Where("id=51").Update("homeserver", server.URL).Error; err != nil {
		t.Fatal(err)
	}
	row := load()
	s.notifyReportChannelsWithClient(ctx, row, "sent", "", server.Client())
	s.notifyReportChannelsWithClient(ctx, row, "failed", "SMTP failure", server.Client())
	noticesMu.Lock()
	if len(notices) != 2 || notices[0] != "QDT Reports: „<Weekly & report>“ wurde per E-Mail versendet." || notices[1] != "QDT Reports: „<Weekly & report>“ konnte nicht versendet werden. SMTP failure" {
		t.Fatalf("unexpected notices: %v", notices)
	}
	noticesMu.Unlock()
	if err := db.Table("alerts_matrixchannel").Where("id=51").Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	s.notifyReportChannelsWithClient(ctx, row, "sent", "", server.Client())
	noticesMu.Lock()
	defer noticesMu.Unlock()
	if len(notices) != 2 {
		t.Fatal("disabled channel received a report notification")
	}
}
