package httpapi

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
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
		t.Skip("run tools/compare_django.py --task-schedule-only")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatal("isolated loopback database required")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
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
