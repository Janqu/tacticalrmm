package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

func TestFlowScheduleNeverReplaysMissedMinutes(t *testing.T) {
	c := map[string]any{"trigger": "schedule", "frequency": "daily", "run_time": "10:30", "timezone": "UTC"}
	minute := time.Date(2026, 4, 6, 10, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		enabled, now time.Time
		due          bool
		next         time.Time
	}{
		{minute.Add(-time.Hour), minute.Add(20 * time.Second), true, minute.AddDate(0, 0, 1)},
		{minute, minute, true, minute.AddDate(0, 0, 1)},
		{minute.Add(time.Second), minute.Add(20 * time.Second), false, minute.AddDate(0, 0, 1)},
		{minute.Add(-time.Hour), minute.Add(time.Minute), false, minute.AddDate(0, 0, 1)},
		{minute.Add(-time.Hour), minute.Add(-time.Second), false, minute},
	} {
		due, next, err := flowScheduleTick(c, tc.enabled, tc.now)
		if err != nil || due != tc.due || !next.Equal(tc.next) {
			t.Fatalf("%v: got %v %v %v", tc, due, next, err)
		}
	}
}

func TestFlowScheduleTwoTimesAndAlternateWeeks(t *testing.T) {
	daily := map[string]any{"trigger": "schedule", "frequency": "daily", "run_time": "08:00", "second_run_time": "18:00", "timezone": "UTC"}
	morning := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	due, next, err := flowScheduleTick(daily, morning.Add(-time.Hour), morning)
	if err != nil || !due || !next.Equal(morning.Add(10*time.Hour)) {
		t.Fatalf("morning: %v %v %v", due, next, err)
	}
	due, next, err = flowScheduleTick(daily, morning.Add(-time.Hour), morning.Add(10*time.Hour))
	if err != nil || !due || !next.Equal(morning.AddDate(0, 0, 1)) {
		t.Fatalf("evening: %v %v %v", due, next, err)
	}
	biweekly := map[string]any{"trigger": "schedule", "frequency": "biweekly", "weekday": 4, "week_start": "2026-11-20", "run_time": "08:00", "timezone": "UTC"}
	due, next, err = flowScheduleTick(biweekly, morning.Add(-time.Hour), morning)
	if err != nil || !due || !next.Equal(morning.AddDate(0, 0, 14)) {
		t.Fatalf("first Friday: %v %v %v", due, next, err)
	}
	due, next, err = flowScheduleTick(biweekly, morning.Add(-time.Hour), morning.AddDate(0, 0, 7))
	if err != nil || due || !next.Equal(morning.AddDate(0, 0, 14)) {
		t.Fatalf("off week: %v %v %v", due, next, err)
	}
	for _, bad := range []map[string]any{
		{"trigger": "schedule", "frequency": "biweekly", "weekday": 4, "run_time": "08:00", "timezone": "UTC"},
		{"trigger": "schedule", "frequency": "biweekly", "weekday": 4, "week_start": "2026-02-30", "run_time": "08:00", "timezone": "UTC"},
		{"trigger": "schedule", "frequency": "daily", "run_time": "08:00", "second_run_time": "08:00", "timezone": "UTC"},
		{"trigger": "schedule", "frequency": "daily", "run_time": "08:00", "second_run_time": "25:00", "timezone": "UTC"},
	} {
		if _, err := FlowSchedule(bad); err == nil {
			t.Fatalf("accepted invalid schedule: %#v", bad)
		}
	}
}
func TestFlowFailureCrossesThresholdOnce(t *testing.T) {
	for _, tc := range []struct {
		status                  string
		prior, count, threshold int
		want                    bool
	}{
		{"failing", 0, 1, 2, false}, {"failing", 1, 2, 2, true}, {"failing", 2, 3, 2, false},
		{"failing", 0, 1, 0, true}, {"passing", 1, 0, 1, false},
	} {
		got := flowFailureThreshold(map[string]any{"status": tc.status, "fail_count": tc.count}, tc.prior, tc.threshold)
		if got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestFlowTriggerPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if e := db.Exec(sql, args...).Error; e != nil {
			t.Fatal(e)
		}
	}
	schema, e := os.ReadFile("../../migrations/072_automation_flows.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(schema))
	schema, e = os.ReadFile("../../migrations/073_automation_flow_debug.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(schema))
	exec("ALTER TABLE agents_agent ADD COLUMN maintenance_mode boolean DEFAULT false")
	exec("ALTER TABLE alerts_alert ADD COLUMN assigned_check_id bigint, ADD COLUMN snoozed boolean DEFAULT false")
	if e := db.AutoMigrate(&accounts.User{}, &accounts.Role{}); e != nil {
		t.Fatal(e)
	}
	if e := db.Create(&accounts.User{ID: 19, Username: "flow-trigger-test", IsActive: true, IsSuperuser: true}).Error; e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	agentID := "agent-visible"
	add := func(id int, start map[string]any, targets string) {
		t.Helper()
		graph := FlowGraph{1, []FlowNode{{"on", "start", start}, {"delay", "wait", map[string]any{"seconds": 1}}}, []FlowEdge{{"on", "success", "delay"}}}
		g, e := json.Marshal(graph)
		if e != nil {
			t.Fatal(e)
		}
		exec(`INSERT INTO go_automation_flow(id,owner_id,name,graph,agent_ids,enabled,version,activated_at)
   VALUES(?,19,'flow',?::jsonb,?::jsonb,true,1,?)`, id, string(g), targets, now.Add(-time.Hour))
		exec(`INSERT INTO go_automation_flow_version(flow_id,version,graph,agent_ids,publisher_id) VALUES(?,1,?::jsonb,?::jsonb,19)`, id, string(g), targets)
	}
	add(1, map[string]any{"trigger": "alarm", "check_id": 31}, `["agent-visible"]`)
	add(2, map[string]any{"trigger": "alarm", "check_id": 31}, `["agent-hidden"]`)
	add(3, map[string]any{"trigger": "schedule", "frequency": "daily", "run_time": now.Format("15:04"), "timezone": "UTC"}, `["agent-hidden"]`)
	// A published graph that no longer decodes must back off, not fail every tick.
	broken := `{"schema_version":1,"nodes":[{"id":"on","type":"start","config":{"trigger":"schedule"}}],"edges":[],"stale":1}`
	exec(`INSERT INTO go_automation_flow(id,owner_id,name,graph,agent_ids,enabled,version,activated_at)
   VALUES(4,19,'broken',?::jsonb,'[]'::jsonb,true,1,?)`, broken, now.Add(-time.Hour))
	exec(`INSERT INTO go_automation_flow_version(flow_id,version,graph,agent_ids,publisher_id) VALUES(4,1,?::jsonb,'[]'::jsonb,19)`, broken)
	server := Server{DB: db, AutomationFlowsEnabled: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	count := func(table, where string, want int64) {
		t.Helper()
		var got int64
		if e := db.Table(table).Where(where).Count(&got).Error; e != nil || got != want {
			t.Fatalf("%s %s got %d want %d: %v", table, where, got, want, e)
		}
	}
	event := func(first time.Time) {
		t.Helper()
		exec("UPDATE checks_checkresult SET status='failing',flow_episode_started_at=? WHERE id=41", first)
		if e := recordFlowAlarm(db, 21, agentID, 31, now); e != nil {
			t.Fatal(e)
		}
	}
	scan := func(at time.Time) {
		t.Helper()
		if e := server.scanFlowTriggers(context.Background(), at); e != nil {
			t.Fatal(e)
		}
	}
	event(now.Add(-2 * time.Hour))
	count("go_automation_flow_alarm", "true", 0)
	event(now.Add(-time.Minute))
	event(now.Add(-time.Minute))
	count("go_automation_flow_alarm", "true", 1)
	scan(now)
	scan(now.Add(2 * time.Second))
	count("go_automation_flow_run", "trigger='alarm' AND agent_id='agent-visible' AND (context->>'check_id')='31'", 1)
	count("go_automation_flow_run", "trigger='schedule' AND agent_id='agent-hidden'", 1)
	count("go_automation_flow_alarm", "true", 0)
	count("go_automation_flow", "id=4 AND next_schedule_at>'"+now.Add(59*time.Minute).Format(time.RFC3339)+"'", 1)
	exec("UPDATE go_automation_flow_run SET status='succeeded'")
	event(now)
	exec("UPDATE checks_checkresult SET status='passing',flow_episode_started_at=NULL WHERE id=41")
	scan(now)
	count("go_automation_flow_run", "trigger='alarm'", 1)
	event(now)
	exec("UPDATE go_automation_flow SET activated_at=? WHERE id=1", now.Add(time.Second))
	scan(now)
	count("go_automation_flow_run", "trigger='alarm'", 1)
	event(now.Add(2 * time.Second))
	exec("UPDATE accounts_user SET is_active=false WHERE id=19")
	scan(now)
	count("go_automation_flow_run", "trigger='alarm'", 1)
}
