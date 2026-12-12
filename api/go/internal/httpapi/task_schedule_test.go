package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestScheduledTasksRequireNATSBeforeClaim(t *testing.T) {
	if _, err := (&Server{}).RunScheduledTasks(context.Background(), time.Now(), false); !errors.Is(err, agentbus.ErrUnavailable) {
		t.Fatalf("missing transport: %v", err)
	}
}

func TestScheduledTaskClaims(t *testing.T) {
	dsn := os.Getenv("TRMM_TASK_SCHEDULE_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_TASK_SCHEDULE_TEST_DSN to a disposable loopback PostgreSQL database")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatal("isolated loopback database required")
	}
	// The job commits its own transactions, so the fixture lives in a
	// throwaway schema instead of a rolled-back transaction.
	schema := fmt.Sprintf("go_contract_%d", time.Now().UnixNano())
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	adminPool, _ := admin.DB()
	defer adminPool.Close()
	defer admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := os.ReadFile("../../migrations/010_scheduled_task_claim.sql")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/task_schedule_contract.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Transaction(func(tx *gorm.DB) error {
		for _, statement := range []string{"CREATE SCHEMA " + schema, strings.ReplaceAll(string(initial), "public.", schema+"."), "SET LOCAL search_path TO " + schema, string(claims), string(fixture)} {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var current string
	if err := db.Raw("SELECT current_schema()").Scan(&current).Error; err != nil || current != schema {
		t.Fatalf("isolated contract schema required: %q %v", current, err)
	}
	now := time.Date(2026, 9, 25, 10, 15, 0, 0, time.UTC)
	server := &Server{DB: db}
	stats, err := server.RunScheduledTasks(t.Context(), now, true)
	if err != nil || stats.Eligible != 1 {
		t.Fatalf("dry run with nil transport: %+v %v", stats, err)
	}
	stats, err = server.runScheduledTasks(t.Context(), now, false, func(ctx context.Context, subject string, payload map[string]any, _ time.Duration) error {
		if subject != "posix-schedule-contract-agent" || payload["func"] != "runtask" || payload["taskpk"] != int64(31) {
			t.Fatalf("payload %s %#v", subject, payload)
		}
		var status string
		if err := db.Raw("SELECT state FROM qdt_scheduled_task_claim WHERE agent_id=31 AND task_id=31").Scan(&status).Error; err != nil || status != "claimed" {
			t.Fatalf("claim not committed: %s %v", status, err)
		}
		if err := db.Exec("UPDATE autotasks_taskresult SET run_status='completed',locked_at=NULL,last_run=? WHERE agent_id=31 AND task_id=31", now).Error; err != nil {
			t.Fatal(err)
		}
		return &agentbus.PublishError{Err: errors.New("flush failed after publish"), Ambiguous: true}
	})
	if err != nil || stats.Uncertain != 1 {
		t.Fatalf("ambiguous publication: %+v %v", stats, err)
	}
	var status string
	if err := db.Raw("SELECT run_status FROM autotasks_taskresult WHERE agent_id=31 AND task_id=31").Scan(&status).Error; err != nil || status != "completed" {
		t.Fatalf("callback overwritten: %s %v", status, err)
	}
	stats, err = server.runScheduledTasks(t.Context(), now, false, func(context.Context, string, map[string]any, time.Duration) error {
		t.Fatal("replayed ambiguous occurrence")
		return nil
	})
	if err != nil || stats.Blocked != 1 {
		t.Fatalf("replay guard: %+v %v", stats, err)
	}
}
