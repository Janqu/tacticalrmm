package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestWinUpdateDueClock(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	monthly := func(day int) map[string]any {
		return map[string]any{"run_time_frequency": "monthly", "run_time_hour": 3, "run_time_day": day}
	}
	at := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 5, 0, 0, time.UTC) }
	for _, tc := range []struct {
		name   string
		policy map[string]any
		local  time.Time
		want   bool
	}{
		{"monthly exact", monthly(15), at(2026, 5, 15, 3), true},
		{"monthly wrong hour", monthly(15), at(2026, 5, 15, 4), false},
		{"feb clamps 31 to 28", monthly(31), at(2026, 2, 28, 3), true},
		{"leap feb clamps 29 to 28", monthly(29), at(2028, 2, 28, 3), true},
		{"leap feb 29 never runs", monthly(29), at(2028, 2, 29, 3), false},
		{"march clamps 29 to 30 (quirk)", monthly(29), at(2026, 3, 30, 3), true},
		{"march 29 skipped (quirk)", monthly(29), at(2026, 3, 29, 3), false},
		{"march 31 runs on 30 (quirk)", monthly(31), at(2026, 3, 30, 3), true},
		{"april 31 never runs (quirk)", monthly(31), at(2026, 4, 30, 3), false},
		{"june clamps 31 to 30", monthly(31), at(2026, 6, 30, 3), true},
		{"january 31 unchanged", monthly(31), at(2026, 1, 31, 3), true},
		{"daily monday is python 0", map[string]any{"run_time_frequency": "daily", "run_time_hour": 3, "run_time_days": []any{0}}, at(2026, 10, 5, 3), true},
		{"daily sunday is python 6", map[string]any{"run_time_frequency": "daily", "run_time_hour": 3, "run_time_days": []any{6}}, at(2026, 10, 4, 3), true},
		{"daily other weekday", map[string]any{"run_time_frequency": "daily", "run_time_hour": 3, "run_time_days": []any{1}}, at(2026, 10, 5, 3), false},
		{"inherit never runs", map[string]any{"run_time_frequency": "inherit", "run_time_hour": 3, "run_time_days": []any{0, 1, 2, 3, 4, 5, 6}}, at(2026, 10, 5, 3), false},
		{"null hour never runs", map[string]any{"run_time_frequency": "daily", "run_time_hour": nil, "run_time_days": []any{0}}, at(2026, 10, 5, 0), false},
	} {
		if got := winUpdateDue(tc.policy, tc.local); got != tc.want {
			t.Errorf("%s: got %v", tc.name, got)
		}
	}
	// DST: 2026-03-29 02:xx does not exist in Berlin; 2026-10-25 02:xx occurs twice.
	daily2 := map[string]any{"run_time_frequency": "daily", "run_time_hour": 2, "run_time_days": []any{6}}
	runs := 0
	for hour := 0; hour < 24; hour++ {
		if winUpdateDue(daily2, time.Date(2026, 3, 29, hour, 5, 0, 0, time.UTC).In(berlin)) {
			runs++
		}
	}
	if runs != 0 {
		t.Fatalf("spring-forward gap ran %d times", runs)
	}
	for hour := 0; hour < 24; hour++ {
		if winUpdateDue(daily2, time.Date(2026, 10, 25, hour, 5, 0, 0, time.UTC).In(berlin)) {
			runs++
		}
	}
	if runs != 2 { // both fold hours match; the same-local-date suppression stops the second (DB test)
		t.Fatalf("fall-back fold matched %d times", runs)
	}
}

func TestAgentCheckPickleRoundTrip(t *testing.T) {
	for _, c := range []agentCheckSummary{{}, {Total: 300, Passing: 70000, Failing: 1, Warning: 2, Info: 3}} {
		got, err := unpickleFlatDict(c.pickle())
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"total": c.Total, "passing": c.Passing, "failing": c.Failing, "warning": c.Warning, "info": c.Info, "has_failing_checks": c.hasFailing()}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%v != %v", got, want)
		}
	}
}

func TestFailingDataQuirks(t *testing.T) {
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	seen := now
	stale := now.Add(-time.Hour)
	ok := &cacheAgent{LastSeen: &seen, OfflineTime: 4, OverdueTime: 30}
	maint := &cacheAgent{MaintenanceMode: true, LastSeen: &seen}
	failing := &cacheAgent{LastSeen: &seen, OfflineTime: 4, OverdueTime: 30, checks: agentCheckSummary{Failing: 1}}
	warn := &cacheAgent{LastSeen: &seen, OfflineTime: 4, OverdueTime: 30, checks: agentCheckSummary{Warning: 1}}
	overdue := &cacheAgent{LastSeen: &stale, OfflineTime: 4, OverdueTime: 30, OverdueTextAlert: true}
	silentOverdue := &cacheAgent{LastSeen: &stale, OfflineTime: 4, OverdueTime: 30}
	tasks := &cacheAgent{LastSeen: &seen, OfflineTime: 4, OverdueTime: 30, taskError: true, taskWarning: true}
	for _, tc := range []struct {
		agents []*cacheAgent
		want   string
	}{
		{nil, "map[error:false warning:false]"},
		{[]*cacheAgent{maint, failing}, "map[error:false warning:false]"}, // break on first maintenance agent
		{[]*cacheAgent{warn, maint, failing}, "map[error:false warning:true]"},
		{[]*cacheAgent{ok, failing}, "map[error:true warning:false]"},
		{[]*cacheAgent{overdue}, "map[error:true warning:false]"},
		{[]*cacheAgent{silentOverdue}, "map[error:false warning:false]"},
		{[]*cacheAgent{tasks}, "map[error:true warning:true]"},
		{[]*cacheAgent{warn, tasks}, "map[error:false warning:true]"}, // tasks only read while both flags are clear
	} {
		if got := fmt.Sprint(failingData(tc.agents, now)); got != tc.want {
			t.Errorf("%d agents: %s want %s", len(tc.agents), got, tc.want)
		}
	}
}

type fakeJobBus struct {
	mu       sync.Mutex
	sent     []map[string]any
	subjects []string
	err      error
	gate     chan struct{}
	entered  chan struct{}
}

func (f *fakeJobBus) Publish(ctx context.Context, subject string, payload map[string]any, timeout time.Duration) error {
	if f.entered != nil {
		f.entered <- struct{}{}
		<-f.gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, payload)
	f.subjects = append(f.subjects, subject)
	return nil
}

// scheduledJobsDB loads the full schema into a committed scratch schema so the
// jobs' own transactions, advisory locks and competing runners are exercised.
func scheduledJobsDB(t *testing.T) *gorm.DB {
	dsn := os.Getenv("TRMM_WOL_TEST_POSTGRES")
	if dsn == "" && os.Getenv("TRMM_SCHEDULED_JOBS_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_SCHEDULED_JOBS_TEST_POSTGRES=1 for isolated local PostgreSQL")
	}
	if dsn == "" {
		dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	}
	schema := fmt.Sprintf("scheduled_jobs_test_%d", time.Now().UnixNano())
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Exec(strings.ReplaceAll(string(sql), "public", schema)).Error; err != nil {
		t.Fatal(err)
	}
	// Fixtures set only the columns the jobs read.
	if err := admin.Exec(`DO $$ DECLARE r record; BEGIN
 FOR r IN SELECT table_name,column_name FROM information_schema.columns c WHERE table_schema='` + schema + `' AND is_nullable='NO' AND column_name<>'id'
  AND EXISTS (SELECT 1 FROM information_schema.tables x WHERE x.table_schema=c.table_schema AND x.table_name=c.table_name AND x.table_type='BASE TABLE')
  AND NOT EXISTS (SELECT 1 FROM information_schema.key_column_usage k JOIN information_schema.table_constraints tc ON tc.constraint_name=k.constraint_name AND tc.table_schema=k.table_schema
   WHERE tc.constraint_type='PRIMARY KEY' AND k.table_schema=c.table_schema AND k.table_name=c.table_name AND k.column_name=c.column_name) LOOP
  EXECUTE format('ALTER TABLE %I.%I ALTER COLUMN %I DROP NOT NULL','` + schema + `',r.table_name,r.column_name);
 END LOOP; END $$`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		if pool, err := admin.DB(); err == nil {
			pool.Close()
		}
	})
	scopedDSN := dsn + " search_path=" + schema
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		scopedDSN = parsed.String()
	}
	db, err := gorm.Open(postgres.Open(scopedDSN), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if pool, err := db.DB(); err == nil {
			pool.Close()
		}
	})
	for _, q := range []string{
		`ALTER TABLE agents_agent ALTER COLUMN operating_system SET DEFAULT 'Windows 11 Pro (build 22631)'`,
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'C',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'S',1,false,'{}')`,
		`INSERT INTO core_coresettings(id,default_time_zone,agent_debug_level,agent_auto_update) VALUES(1,'Europe/Berlin','info',true)`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func addJobAgent(t *testing.T, db *gorm.DB, id int, plat string, goarch any, version string, lastSeen time.Time) {
	t.Helper()
	if err := db.Exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,plat,goarch,version,last_seen,offline_time,overdue_time,monitoring_type,block_policy_inheritance,maintenance_mode,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert)
 VALUES(?,?,?,1,?,?,?,?,4,30,'server',false,false,false,false,false)`, id, fmt.Sprintf("agent-%d", id), fmt.Sprintf("host-%d", id), plat, goarch, version, lastSeen).Error; err != nil {
		t.Fatal(err)
	}
}

func TestInstallScheduledWinUpdatesPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	s := &Server{DB: db}
	first := time.Date(2026, 10, 25, 0, 5, 0, 0, time.UTC) // 02:05 CEST, Sunday
	fold := first.Add(time.Hour)                           // 02:05 CET, same local date
	addJobAgent(t, db, 1, "windows", "amd64", "2.0.0", first)
	addJobAgent(t, db, 2, "linux", "amd64", "2.0.0", first)
	addJobAgent(t, db, 3, "windows", "amd64", "2.0.0", first.Add(-time.Hour))
	addJobAgent(t, db, 4, "windows", "amd64", "2.0.0", first)
	addJobAgent(t, db, 5, "windows", "amd64", "not-a-version", first)
	for _, q := range []string{
		`INSERT INTO winupdate_winupdatepolicy(agent_id,critical,important,moderate,low,other,run_time_hour,run_time_frequency,run_time_days,run_time_day,reboot_after_install,reprocess_failed_inherit) VALUES(1,'inherit','inherit','inherit','inherit','inherit',2,'daily','{6}',1,'inherit',true)`,
		`INSERT INTO winupdate_winupdate(agent_id,guid,kb,title,installed,action) VALUES(1,'g1','KB1','A',false,'approve'),(1,NULL,'KB2','B',false,'approve'),(1,'g3','KB3','C',true,'approve'),(2,'l','KB4','D',false,'approve'),(3,'o','KB5','E',false,'approve')`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	state := func() string {
		var out struct {
			Last     *time.Time
			Policies int64
			Logs     int64
		}
		db.Raw(`SELECT (SELECT patches_last_installed FROM agents_agent WHERE id=1) AS last,(SELECT count(*) FROM winupdate_winupdatepolicy) AS policies,(SELECT count(*) FROM logs_debuglog) AS logs`).Scan(&out)
		return fmt.Sprint(out.Last != nil, out.Policies, out.Logs)
	}

	before := state()
	stats, err := s.InstallScheduledWinUpdates(ctx, nil, first, true, false, 0)
	if err != nil || stats.Due != 1 || stats.Eligible != 2 || stats.Skipped != 1 || state() != before {
		t.Fatalf("dry run: %+v %v %s", stats, err, state())
	}
	if stats, err := s.InstallScheduledWinUpdates(ctx, nil, first, false, true, 0); err != nil || !stats.Disabled || stats.Due != 0 {
		t.Fatalf("disabled: %+v %v", stats, err)
	}

	// Crash before claim: cancelled before any agent is evaluated, nothing committed.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.InstallScheduledWinUpdates(cancelled, &fakeJobBus{}, first, false, false, 0); err == nil || state() != before {
		t.Fatalf("cancelled run: %v %s", err, state())
	}

	// Definite publish failure releases the claim; ambiguous keeps it.
	failing := &fakeJobBus{err: &agentbus.PublishError{Err: errors.New("down")}}
	if stats, err := s.InstallScheduledWinUpdates(ctx, failing, first, false, false, 0); err == nil || stats.Failed != 1 || strings.HasPrefix(state(), "true") {
		t.Fatalf("definite failure: %+v %v %s", stats, err, state())
	}

	// Two competing runners: the second sees the session lock and does nothing.
	blocking := &fakeJobBus{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	done := make(chan PublishJobStats, 1)
	go func() {
		stats, err := s.InstallScheduledWinUpdates(ctx, blocking, first, false, false, 0)
		if err != nil {
			t.Error(err)
		}
		done <- stats
	}()
	<-blocking.entered // claim committed, publish in flight
	if !strings.HasPrefix(state(), "true") {
		t.Fatalf("claim not committed before publish: %s", state())
	}
	if stats, err := s.InstallScheduledWinUpdates(ctx, &fakeJobBus{}, first, false, false, 0); err != nil || !stats.AlreadyRunning {
		t.Fatalf("competing runner: %+v %v", stats, err)
	}
	close(blocking.gate)
	if stats := <-done; stats.Published != 1 || blocking.subjects[0] != "agent-1" {
		t.Fatalf("runner: %+v %v", stats, blocking.subjects)
	}
	if guids := fmt.Sprint(blocking.sent[0]["guids"]); blocking.sent[0]["func"] != "installwinupdates" || guids != "[g1 <nil>]" {
		t.Fatalf("payload %v", blocking.sent[0])
	}
	var logs int64
	db.Table("logs_debuglog").Where("agent_id=1 AND log_type='win_updates' AND message='Installing windows updates on host-1'").Count(&logs)
	if logs != 2 { // the released definite-failure attempt keeps its log row
		t.Fatalf("debug log %d", logs)
	}

	// Rerun in the same hour (crash after claim) and in the DST fold: suppressed.
	for _, at := range []time.Time{first, fold} {
		again := &fakeJobBus{}
		if stats, err := s.InstallScheduledWinUpdates(ctx, again, at, false, false, 0); err != nil || stats.Due != 0 || len(again.sent) != 0 {
			t.Fatalf("rerun %s: %+v %v", at, stats, err)
		}
	}

	// Ambiguous publish keeps the claim: no replay on the next run.
	db.Exec("UPDATE agents_agent SET patches_last_installed=NULL WHERE id=1")
	if stats, err := s.InstallScheduledWinUpdates(ctx, &fakeJobBus{err: &agentbus.PublishError{Err: errors.New("lost"), Ambiguous: true}}, first, false, false, 0); err == nil || stats.Uncertain != 1 {
		t.Fatalf("ambiguous: %+v %v", stats, err)
	}
	again := &fakeJobBus{}
	if stats, err := s.InstallScheduledWinUpdates(ctx, again, first, false, false, 0); err != nil || len(again.sent) != 0 {
		t.Fatalf("replayed ambiguous install: %+v %v", stats, err)
	}
	// Agent 4 had no approved updates: no default policy was created for it.
	var created int64
	db.Table("winupdate_winupdatepolicy").Where("agent_id=4").Count(&created)
	if created != 0 {
		t.Fatalf("policy created without approved updates")
	}
}

func TestAutoUpdateAgentsPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	s := &Server{DB: db}
	now := time.Date(2026, 10, 2, 12, 35, 0, 0, time.UTC)
	addJobAgent(t, db, 1, "windows", "amd64", "2.9.0", now)
	addJobAgent(t, db, 2, "windows", nil, "2.9.0", now)
	addJobAgent(t, db, 3, "linux", "amd64", "1.3.0", now)
	addJobAgent(t, db, 4, "linux", "arm64", "2.10.0-qdt6", now)
	addJobAgent(t, db, 5, "darwin", "amd64", "3.0.0", now)
	addJobAgent(t, db, 6, "linux", "amd64", "2.10.0-qdt5", now)
	addJobAgent(t, db, 7, "linux", "amd64", "2.1.0", now.Add(-time.Hour))
	db.Exec(`INSERT INTO logs_pendingaction(agent_id,entry_time,action_type,status,details) VALUES(1,?,'agentupdate','pending','{"old":1}'),(1,?,'agentupdate','completed','{}'),(6,?,'schedreboot','pending','{}')`, now, now, now)
	ctx := context.Background()
	base := "https://artifacts.example.test/agents/"
	latest := "2.10.0-qdt6"
	hash := strings.Repeat("a", 64)
	manifest := func(_ context.Context, origin, version string) (map[string]string, error) {
		if origin != strings.TrimSuffix(base, "/") || version != latest {
			t.Fatal("incorrect manifest target")
		}
		return map[string]string{"qdt-rmm-agent-linux-amd64": hash}, nil
	}

	if _, err := s.AutoUpdateAgents(ctx, nil, now, "2.10.0", "ftp://bad", false, false, 0); err == nil {
		t.Fatal("accepted invalid artifact URL")
	}
	for _, dry := range []bool{true, false} {
		bus := &fakeJobBus{}
		if _, err := s.autoUpdateAgents(ctx, bus, now, latest, "http://artifacts.example.test", dry, false, 0, manifest); err == nil {
			t.Fatal("insecure update accepted")
		}
		for _, missing := range []bool{false, true} {
			loader := func(context.Context, string, string) (map[string]string, error) {
				if missing {
					return map[string]string{}, nil
				}
				return nil, errors.New("manifest unavailable")
			}
			if _, err := s.autoUpdateAgents(ctx, bus, now, latest, base, dry, false, 0, loader); err == nil {
				t.Fatal("unverified update accepted")
			}
		}
		var count int64
		if err := db.Table("logs_pendingaction").Count(&count).Error; err != nil || count != 3 || len(bus.sent) != 0 {
			t.Fatal("unverified update changed pending work", err, count)
		}
	}
	// Invalid attempts above may write an architecture diagnostic, not an update.
	db.Exec("DELETE FROM logs_debuglog")
	stats, err := s.autoUpdateAgents(ctx, nil, now, latest, base, true, false, 0, manifest)
	var pending int64
	db.Table("logs_pendingaction").Count(&pending)
	if err != nil || stats.Due != 1 || stats.Skipped != 4 || pending != 3 {
		t.Fatalf("dry run: %+v %v %d", stats, err, pending)
	}
	bus := &fakeJobBus{}
	stats, err = s.autoUpdateAgents(ctx, bus, now, latest, base, false, false, 0, manifest)
	if err != nil || stats.Published != 1 || fmt.Sprint(bus.subjects) != "[agent-6]" {
		t.Fatalf("run: %+v %v %v", stats, err, bus.subjects)
	}
	payload := bus.sent[0]["payload"].(map[string]any)
	if payload["sha256"] != hash || payload["signature"] != "" || payload["version"] != latest || payload["url"] != base+"qdt-rmm-agent-linux-amd64" {
		t.Fatal("incorrect verified payload", payload)
	}
	var rows []string
	db.Raw(`SELECT agent_id||':'||status||':'||coalesce(details->>'inno',details::text) FROM logs_pendingaction WHERE action_type='agentupdate' ORDER BY agent_id,status`).Scan(&rows)
	if fmt.Sprint(rows) != `[1:completed:{} 1:pending:{"old": 1} 6:pending:qdt-rmm-agent-linux-amd64]` {
		t.Fatal(rows)
	}
	var warnings int64
	db.Table("logs_debuglog").Where("agent_id=2 AND log_level='info' AND log_type='agent_issues'").Count(&warnings)
	if warnings != 1 {
		t.Fatalf("missing arch log %d", warnings)
	}
	// Only our fixture's new action is removed to exercise an ambiguous first send.
	db.Exec("DELETE FROM logs_pendingaction WHERE agent_id=6 AND action_type='agentupdate'")
	if stats, err := s.autoUpdateAgents(ctx, &fakeJobBus{err: &agentbus.PublishError{Err: errors.New("lost"), Ambiguous: true}}, now, latest, base, false, false, 0, manifest); err != nil || stats.Uncertain != 1 || stats.Published != 0 {
		t.Fatalf("ambiguous: %+v %v", stats, err)
	}
	again := &fakeJobBus{}
	if stats, err := s.autoUpdateAgents(ctx, again, now, latest, base, false, false, 0, manifest); err != nil || stats.Due != 0 || len(again.sent) != 0 {
		t.Fatalf("ambiguous update replayed: %+v %v", stats, err)
	}
	var storedHash string
	if err := db.Raw("SELECT details->>'sha256' FROM logs_pendingaction WHERE agent_id=6 AND action_type='agentupdate'").Scan(&storedHash).Error; err != nil || storedHash != hash {
		t.Fatal("pending checksum missing", err)
	}
	db.Exec("UPDATE core_coresettings SET agent_auto_update=false")
	if stats, err := s.AutoUpdateAgents(ctx, &fakeJobBus{}, now, "2.10.0", base, false, false, 0); err != nil || !stats.Disabled || stats.Due != 0 {
		t.Fatalf("setting disabled: %+v %v", stats, err)
	}
}
