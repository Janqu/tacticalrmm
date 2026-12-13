package httpapi

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/sensors"
)

// Pause deferral, escalation by delay, one notice per recipient and resolved
// notices only to notified recipients, against the real migrations.
func TestSensorRulesPostgres(t *testing.T) {
	tx, exec := sensorTestTx(t)
	ctx := context.Background()
	now := time.Now().UTC()
	zone, _ := time.LoadLocation("Europe/Berlin")
	local := now.In(zone)
	slot := (int(local.Weekday())+6)%7*48 + local.Hour()*2 + local.Minute()/30
	pause := sensors.Slots{slot}
	if slot > 0 {
		pause = append(sensors.Slots{slot - 1}, pause...)
	}
	if slot < 335 {
		pause = append(pause, slot+1)
	}
	if !sensors.Paused(pause, now, zone) {
		t.Fatal("pause slot math")
	}
	exec(`INSERT INTO accounts_role(id,name,is_superuser) VALUES(5,'Technik',true)`)
	exec(`INSERT INTO accounts_user(id,username,email,role_id) VALUES(10,'tech','tech@example.com',5),(11,'lead','lead@example.com',5)`)
	var rule int64
	if err := tx.Raw(`INSERT INTO qdt_sensor_threshold(scope,scope_id,sensor,metric,subject_pattern,warning,critical,consecutive,pause_slots)
 VALUES('agent',3,'cpu','usage_percent','*',50,90,1,?) RETURNING id`, pause).Scan(&rule).Error; err != nil {
		t.Fatal(err)
	}
	if err := saveSensorNotify(tx, rule, []sensorNotifyInput{
		{TargetType: "user", TargetID: 10, Channel: "digest"},
		{TargetType: "role", TargetID: 5, Channel: "digest", DelayMinutes: 120},
	}); err != nil {
		t.Fatal(err)
	}
	if err := validSensorNotify(tx, []sensorNotifyInput{{TargetType: "user", TargetID: 99, Channel: "email"}}); err == nil {
		t.Fatal("unknown user accepted")
	}
	s := &Server{DB: tx, Logger: slog.Default()}
	ingest := func(v float64, want int) {
		t.Helper()
		rep := sensors.Report{AgentID: "agent-sensors-test-abcdefgh", CollectedAt: time.Now().UTC(), Readings: []sensors.Reading{
			{Sensor: "cpu", Metric: "usage_percent", Value: &v, Unit: "%", State: "ok"}}}
		if n, err := sensors.Ingest(ctx, tx, 3, rep); err != nil || n != want {
			t.Fatalf("ingest %v: %d %v", v, n, err)
		}
		if err := s.dispatchSensorEvents(ctx); err != nil {
			t.Fatal(err)
		}
	}
	latest := func() (alert *int64, deferred bool) {
		t.Helper()
		var row struct {
			AlertID  *int64
			Deferred bool
		}
		tx.Raw("SELECT alert_id,deferred FROM qdt_sensor_latest WHERE agent_id=3 AND sensor='cpu'").Scan(&row)
		return row.AlertID, row.Deferred
	}
	deliver := func(at time.Time) {
		t.Helper()
		if err := s.deliverSensorNotifications(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(user int64) (n int64, state, resolved string) {
		t.Helper()
		var r struct {
			N              int64
			State, Resolve string
		}
		tx.Raw("SELECT count(*) AS n, max(state) AS state, COALESCE(max(resolved_state),'') AS resolve FROM qdt_sensor_notification WHERE user_id=?", user).Scan(&r)
		return r.N, r.State, r.Resolve
	}

	ingest(95, 1)
	if alert, deferred := latest(); alert != nil || !deferred {
		t.Fatalf("paused problem: alert %v deferred %v", alert, deferred)
	}
	deliver(now)
	if alert, _ := latest(); alert != nil {
		t.Fatal("deferred alert opened during the pause")
	}
	exec(`UPDATE qdt_sensor_threshold SET pause_slots='[]' WHERE id=?`, rule)
	deliver(now.Add(time.Minute))
	alert, deferred := latest()
	if alert == nil || deferred {
		t.Fatalf("after the pause: alert %v deferred %v", alert, deferred)
	}
	deliver(now.Add(2 * time.Minute))
	if n, state, _ := rows(10); n != 1 || state != "queued" {
		t.Fatalf("first step: %d %s", n, state)
	}
	if n, _, _ := rows(11); n != 0 {
		t.Fatal("second step escalated before its delay")
	}
	deliver(now.Add(125 * time.Minute))
	deliver(now.Add(126 * time.Minute))
	if n, _, _ := rows(10); n != 1 {
		t.Fatalf("user notified %d times", n)
	}
	if n, _, _ := rows(11); n != 1 {
		t.Fatal("role step not escalated")
	}
	if stats, err := s.SendSensorDigest(ctx, now, true); err != nil || stats.Entries != 2 {
		t.Fatalf("digest dry run %+v %v", stats, err)
	}
	// Only user 10's digest went out; user 11 must get no resolved notice.
	exec(`UPDATE qdt_sensor_notification SET state='sent' WHERE user_id=10`)
	ingest(10, 0) // recovery is debounced too
	ingest(10, 1)
	deliver(now.Add(130 * time.Minute))
	if _, _, resolved := rows(10); resolved != "queued" {
		t.Fatalf("resolved notice for the notified user: %q", resolved)
	}
	if _, _, resolved := rows(11); resolved != "" {
		t.Fatalf("resolved notice for a not notified user: %q", resolved)
	}
	exec(`INSERT INTO qdt_sensor_probe(site_id,type,target,port,interval_s,expect) VALUES(2,'tcp','mail.example.com',25,300,'{}')`)
	exec(`INSERT INTO qdt_sensor_override(scope,sensor,interval_s,enabled) VALUES('global','cpu',600,true)`)
	exec(`INSERT INTO qdt_sensor_override(scope,scope_id,sensor,enabled) VALUES('agent',3,'cpu',false)`)
	config, err := sensors.AgentConfig(tx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(config, `"target":"mail.example.com"`) || !strings.Contains(config, `{"sensor":"cpu","interval_s":600,"enabled":false}`) {
		t.Fatalf("config %s", config)
	}
}
