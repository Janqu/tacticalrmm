package httpapi

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSNMPDailyRepetitions(t *testing.T) {
	task := map[string]any{"task_type": "daily", "run_time_date": "2026-09-26T23:58:00Z", "task_repetition_interval": "5M", "task_repetition_duration": "1D"}
	for _, tc := range []struct {
		at   string
		want bool
	}{{"2026-09-26T23:58:00Z", true}, {"2026-09-27T00:03:00Z", true}, {"2026-09-27T00:02:00Z", false}, {"2026-09-27T23:53:00Z", true}} {
		at, _ := time.Parse(time.RFC3339, tc.at)
		got, err := scheduledTaskDue(task, nil, "UTC", at)
		if err != nil || got != tc.want {
			t.Errorf("%s=%v %v", tc.at, got, err)
		}
	}
	task["run_time_date"] = "2026-10-25T02:00:00Z"
	for _, at := range []string{"2026-10-25T00:05:00Z", "2026-10-25T01:05:00Z"} {
		now, _ := time.Parse(time.RFC3339, at)
		if got, err := scheduledTaskDue(task, nil, "Europe/Berlin", now); err != nil || !got {
			t.Errorf("DST fold %s=%v %v", at, got, err)
		}
	}
	task["task_repetition_duration"] = "15M"
	now, _ := time.Parse(time.RFC3339, "2026-10-25T02:15:00Z")
	if got, err := scheduledTaskDue(task, nil, "UTC", now); err != nil || got {
		t.Fatalf("duration end=%v %v", got, err)
	}
	task["task_repetition_interval"] = "0M"
	if _, err := scheduledTaskDue(task, nil, "UTC", now); err == nil {
		t.Fatal("zero interval accepted")
	}
}

func TestSNMPProvisionTaskPostgres(t *testing.T) {
	if os.Getenv("TRMM_SNMP_PROVISION_TASK_TEST") != "1" {
		t.Skip("isolated local PostgreSQL opt-in")
	}
	const dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminPool, _ := admin.DB()
	defer adminPool.Close()
	schema := fmt.Sprintf("snmp_provision_task_test_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	db, err := gorm.Open(postgres.Open(dsn+"?search_path="+schema), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`CREATE TABLE clients_site(id bigint PRIMARY KEY)`,
		`CREATE TABLE agents_agent(id bigint PRIMARY KEY,site_id bigint,plat text,last_seen timestamptz,offline_time int,overdue_time int)`,
		`CREATE TABLE scripts_script(id bigint PRIMARY KEY,name text)`,
		`CREATE TABLE autotasks_automatedtask(id bigserial PRIMARY KEY,agent_id bigint,policy_id bigint,name text,actions jsonb,enabled bool,collector_all_output bool,continue_on_error bool,alert_severity text,email_alert bool,text_alert bool,dashboard_alert bool,task_type text,win_task_name text UNIQUE,run_time_date timestamptz,daily_interval int,task_repetition_interval text,task_repetition_duration text,stop_task_at_duration_end bool,remove_if_not_scheduled bool,run_asap_after_missed bool,task_instance_policy int,task_supported_platforms text[],managed_by_policy bool,created_time timestamptz,modified_time timestamptz)`,
		`CREATE TABLE autotasks_taskresult(id bigserial PRIMARY KEY,agent_id bigint,task_id bigint,execution_time text,status text,sync_status text,run_status text,last_run timestamptz,UNIQUE(agent_id,task_id))`,
		`CREATE TABLE qdt_windows_task_sync_claim(agent_id bigint,task_id bigint)`,
		`CREATE TABLE qdt_scheduled_task_claim(agent_id bigint,task_id bigint,claimed_at timestamptz,state text)`,
		`CREATE TABLE qdt_task_dispatch(agent_id bigint,task_id bigint,state text)`,
		`INSERT INTO clients_site VALUES(1),(2)`,
		`INSERT INTO agents_agent VALUES(1,1,'windows',now(),5,10),(2,1,'linux',now(),5,10),(3,1,'darwin',now(),5,10),(4,2,'linux',now(),5,10)`,
		`INSERT INTO scripts_script VALUES(1,'QDT SNMP Poller')`,
	} {
		exec(q)
	}
	ensure := func(agent int64, name, url string) (int64, error) {
		var id int64
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			id, err = ensureSNMPTask(tx, 1, 1, agent, url, name, time.Now())
			return err
		})
		return id, err
	}
	count := func(q string, want int64) {
		t.Helper()
		var got int64
		if err := db.Raw(q).Scan(&got).Error; err != nil || got != want {
			t.Fatalf("%s got=%d want=%d err=%v", q, got, want, err)
		}
	}
	id, err := ensure(1, "QDT SNMP Poller", "https://api.example.test/")
	if err != nil {
		t.Fatal(err)
	}
	again, err := ensure(1, "QDT SNMP Poller", "https://api.example.test")
	if err != nil || again != id {
		t.Fatalf("idempotence %d %v", again, err)
	}
	count(`SELECT count(*) FROM autotasks_taskresult WHERE sync_status='initial'`, 1)
	exec(`UPDATE autotasks_taskresult SET sync_status='synced'`)
	if _, err := ensure(1, "QDT SNMP Poller", "https://changed.example.test"); err != nil {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM autotasks_taskresult WHERE sync_status='notsynced'`, 1)
	before, _ := readRow(db, "autotasks_automatedtask", id, false)
	if _, err := ensure(2, "QDT SNMP Poller", "https://moved.example.test"); !errors.Is(err, errSNMPTaskUnsafeRepair) {
		t.Fatalf("unsafe Windows rehome accepted: %v", err)
	}
	after, _ := readRow(db, "autotasks_automatedtask", id, false)
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatal("unsafe rehome mutated task")
	}
	exec(`INSERT INTO qdt_windows_task_sync_claim VALUES(1,?)`, id)
	exec(`UPDATE autotasks_taskresult SET sync_status='notsynced'`)
	if _, err := ensure(1, "QDT SNMP Poller", "https://claim.example.test"); !errors.Is(err, errSNMPTaskUnsafeRepair) {
		t.Fatalf("retained claim accepted: %v", err)
	}
	if _, err := ensure(4, "Foreign", "https://api.example.test"); err == nil {
		t.Fatal("foreign site accepted")
	}
	posix, err := ensure(2, "POSIX", "https://api.example.test")
	if err != nil {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM autotasks_taskresult WHERE sync_status='synced'`, 1)
	exec(`DROP TABLE qdt_task_dispatch`)
	if moved, err := ensure(3, "POSIX", "https://api.example.test"); err != nil || moved != posix {
		t.Fatalf("safe POSIX rehome %d %v", moved, err)
	}
	count(`SELECT count(*) FROM autotasks_taskresult WHERE agent_id=2`, 0)
	exec(`INSERT INTO qdt_scheduled_task_claim VALUES(3,?,now(),'uncertain')`, posix)
	if _, err := ensure(2, "POSIX", "https://api.example.test"); !errors.Is(err, errSNMPTaskUnsafeRepair) {
		t.Fatalf("uncertain POSIX rehome: %v", err)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := ensure(2, "Concurrent", "https://api.example.test")
			failures <- err
		}()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	count(`SELECT count(*) FROM autotasks_automatedtask WHERE name='Concurrent'`, 1)
	sentinel := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		if _, err := ensureSNMPTask(tx, 1, 1, 2, "https://api.example.test", "Rollback", time.Now()); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM autotasks_automatedtask WHERE name='Rollback'`, 0)
}
