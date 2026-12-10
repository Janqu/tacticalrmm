package httpapi

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Migration 125's trigger records online/offline transitions only when a
// check-in follows a gap longer than offline_time. Set QDT_PRESENCE_TEST_DSN
// to a disposable local PostgreSQL; everything runs in a rolled-back schema.
func TestAgentPresenceTrigger(t *testing.T) {
	dsn := os.Getenv("QDT_PRESENCE_TEST_DSN")
	if dsn == "" {
		t.Skip("set QDT_PRESENCE_TEST_DSN for disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	schema := fmt.Sprintf("presence_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec("CREATE TABLE agents_agent (id integer PRIMARY KEY, last_seen timestamptz, offline_time integer NOT NULL, version text)")
	exec("CREATE TABLE qdt_reports_reportdelivery (id integer PRIMARY KEY)")
	migration, err := os.ReadFile("../../migrations/125_report_mails_presence.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(string(migration)) // idempotent
	exec("INSERT INTO agents_agent VALUES (1, NULL, 4, '1'), (2, NULL, 0, '1')")
	base := time.Date(2026, 12, 10, 5, 0, 0, 0, time.UTC)
	seen := func(id int, at time.Time) { exec("UPDATE agents_agent SET last_seen=? WHERE id=?", at, id) }
	seen(1, base)                                          // first check-in: online
	seen(1, base.Add(time.Minute))                         // regular check-ins: nothing
	seen(1, base.Add(4*time.Minute))                       // exactly offline_time later: still online
	exec("UPDATE agents_agent SET version='2' WHERE id=1") // other columns: nothing
	seen(1, base.Add(20*time.Hour))                        // after a gap: off at last check-in, on now
	seen(2, base)                                          // offline_time 0 never records
	seen(2, base.Add(time.Hour))
	var events []agentPresenceEvent
	if err := tx.Table("qdt_agent_presence_event").Order("id").Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	want := []agentPresenceEvent{{1, true, base}, {1, false, base.Add(4 * time.Minute)}, {1, true, base.Add(20 * time.Hour)}}
	if len(events) != len(want) {
		t.Fatalf("events %+v", events)
	}
	for i := range want {
		if events[i].AgentID != want[i].AgentID || events[i].Online != want[i].Online || !events[i].At.Equal(want[i].At) {
			t.Fatalf("event %d: %+v, want %+v", i, events[i], want[i])
		}
	}
	exec("DELETE FROM agents_agent WHERE id=1")
	var left int64
	tx.Table("qdt_agent_presence_event").Count(&left)
	if left != 0 {
		t.Fatal("events survive agent deletion")
	}
}
