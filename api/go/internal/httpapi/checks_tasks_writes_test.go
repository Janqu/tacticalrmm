package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestCheckTaskWriteRoutesRequireAuthentication(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerCheckWrites(app)
	s.registerTaskWrites(app)
	for _, route := range []string{"POST /checks/", "POST /automation/policies/1/checks/", "PUT /checks/1/", "DELETE /checks/1/",
		"POST /tasks/", "POST /automation/policies/1/tasks/", "PUT /tasks/1/", "DELETE /tasks/1/"} {
		method, path, _ := strings.Cut(route, " ")
		res, err := app.Test(httptest.NewRequest(method, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("%s: %d", route, res.StatusCode)
		}
	}
}

func TestDRFIntegerField(t *testing.T) {
	spec := drfInt(true, 1, 255)
	for raw, want := range map[string]any{`"5.00 "`: int64(5), `" +7 "`: int64(7), `1e2`: int64(100), `"1_0"`: int64(10), `null`: nil} {
		if got, problem := spec(json.RawMessage(raw)); problem != nil || got != want {
			t.Errorf("%s: %v %v", raw, got, problem)
		}
	}
	for raw, want := range map[string]string{`0`: "Ensure this value is greater than or equal to 1.", `256`: "Ensure this value is less than or equal to 255.",
		`5.5`: "A valid integer is required.", `true`: "A valid integer is required.", `1e16`: "A valid integer is required.",
		`"5.10"`: "A valid integer is required.", `"_1"`: "A valid integer is required."} {
		if _, problem := spec(json.RawMessage(raw)); fmt.Sprint(problem) != "["+want+"]" {
			t.Errorf("%s: %v", raw, problem)
		}
	}
	if got, problem := drfInt(false, math.MinInt64, math.MaxInt64)(json.RawMessage(`"-9223372036854775808"`)); problem != nil || got != int64(math.MinInt64) {
		t.Fatal(got, problem)
	}
}

func TestPingTargetValidation(t *testing.T) {
	for value, want := range map[string]bool{"192.0.2.1": true, "10.0.0.1/8": true, "10.0.0.1/255.0.0.0": true, "10.0.0.1/0.0.0.255": true,
		"10.0.0.1/255.0.255.0": false, "01.2.3.4": false, "999.1.1.1": false, "::1": true, "fe80::1%eth0": true, "2001:db8::/129": false,
		"example.com": true, "sub.example-1.org": true, "localhost": false, "a..com": false, "exa mple.com": false, "bücher.de": true,
		"example.c0": false, "": false, "1.2.3.4/32/1": false} {
		if got := validIPv4(value) || validIPv6(value) || validDomain(value); got != want {
			t.Errorf("%q: %v", value, got)
		}
	}
}

func TestTaskActionValidation(t *testing.T) {
	for raw, want := range map[string]string{
		`[]`: "There must be at least one action configured", `0`: "There must be at least one action configured",
		`"abc"`:                        "Each action must have a type field of either 'script' or 'cmd'",
		`{"abc":1}`:                    "Each action must have a type field of either 'script' or 'cmd'",
		`["ab"]`:                       "Each action must have a type field of either 'script' or 'cmd'",
		`[["x"]]`:                      "Each action must have a type field of either 'script' or 'cmd'",
		`[{"type":"script"}]`:          "A script action type must have a 'script' field with primary key of script",
		`[{"type":"cmd","command":1}]`: "A command action type must have a 'timeout' field",
		`[{"type":"other"}]`:           "",
		`{"type":1}`:                   "500", `5`: "500", `[1]`: "500", `["xtypex"]`: "500", `[["type"]]`: "500", `[null]`: "500",
	} {
		value, _ := anyJSON(json.RawMessage(raw))
		got, err := validateTaskActions(json.RawMessage(raw), value)
		if err != nil {
			got = "500"
		}
		if got != want {
			t.Errorf("%s: %q", raw, got)
		}
	}
}

func TestTaskObjectValidation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		values map[string]any
		update bool
		want   string
	}{
		{map[string]any{"daily_interval": int64(3)}, true, ""},
		{map[string]any{"task_type": "daily", "run_time_date": "2030-01-01T00:00:00Z"}, false, "daily_interval is required for task_type 'daily'"},
		{map[string]any{"task_type": "daily"}, false, "500"},
		{map[string]any{}, false, "500"},
		{map[string]any{"task_type": "manual", "expire_date": "2025-01-01T00:00:00Z"}, false, "Expires date/time is in the past"},
		{map[string]any{"task_type": "checkfailure", "assigned_check": nil}, false, "assigned_check is required for task_type 'checkfailure'"},
		{map[string]any{"task_type": "checkfailure", "assigned_check": int64(0)}, false, ""},
		{map[string]any{"task_type": "monthlydow", "run_time_date": "x", "monthly_months_of_year": int64(1), "monthly_weeks_of_month": int64(1)}, false, "run_time_bit_weekdays is required for task_type 'monthlydow'"},
	}
	for _, tc := range cases {
		err := validateTaskObject(tc.values, tc.update, now)
		got := ""
		if v, ok := err.(validationError); ok {
			got = v["non_field_errors"][0]
		} else if err != nil {
			got = "500"
		}
		if got != tc.want {
			t.Errorf("%v: %q", tc.values, got)
		}
	}
	values := map[string]any{"daily_interval": int64(3), "name": "x"}
	_ = validateTaskObject(values, true, now)
	if _, ok := values["daily_interval"]; ok {
		t.Fatal("schedule fields must be dropped without task_type")
	}
}

// TRMM_CHECKS_TASKS_WRITES_TEST_DSN: disposable PostgreSQL;
// TRMM_CHECKS_TASKS_WRITES_TEST_REDIS: disposable Redis (the test flushes it).
// No NATS client is configured: any inline remote call would fail the test.
func TestCheckTaskWritesPostgres(t *testing.T) {
	dsn, redisURL := os.Getenv("TRMM_CHECKS_TASKS_WRITES_TEST_DSN"), os.Getenv("TRMM_CHECKS_TASKS_WRITES_TEST_REDIS")
	if dsn == "" || redisURL == "" {
		t.Skip("set TRMM_CHECKS_TASKS_WRITES_TEST_DSN and TRMM_CHECKS_TASKS_WRITES_TEST_REDIS for disposable PostgreSQL/Redis")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	schema := fmt.Sprintf("ckt_writes_test_%d", time.Now().UnixNano())
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"000_initial.sql", "005_task_dispatch.sql", "009_windows_task_sync_claim.sql", "010_scheduled_task_claim.sql", "011_snmp_alert_context.sql", "028_hardware_checks.sql"} {
		sql, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if file == "000_initial.sql" {
			exec(strings.ReplaceAll(string(sql), "public", schema))
			exec("SET LOCAL search_path TO " + schema)
		} else {
			exec(strings.NewReplacer("BEGIN;", "", "COMMIT;", "").Replace(string(sql)))
		}
	}
	exec(`DO $$ DECLARE r record; BEGIN FOR r IN SELECT table_name, column_name FROM information_schema.columns
 WHERE table_schema=current_schema() AND table_name IN ('agents_agent','automation_policy','clients_client','clients_site','alerts_alert','scripts_script')
 AND is_nullable='NO' AND column_name<>'id' LOOP
 EXECUTE format('ALTER TABLE %I ALTER COLUMN %I DROP NOT NULL', r.table_name, r.column_name); END LOOP; END $$`)
	exec(`INSERT INTO clients_client(id,name) VALUES(1,'C')`)
	exec(`INSERT INTO clients_site(id,name,client_id) VALUES(1,'S',1)`)
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,plat,version) VALUES
 (1,'agent-windows-000000000001','win',1,'windows','2.7.0'),(2,'agent-linux-0000000000002','lnx',1,'linux','2.5.0')`)
	exec(`INSERT INTO automation_policy(id,name) VALUES(7,'Policy')`)
	exec(`INSERT INTO checks_check(id,agent_id,check_type,disk,warning_threshold,error_threshold,overridden_by_policy,email_alert,text_alert,dashboard_alert,
 fails_b4_alert,run_interval,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy) VALUES(10,1,'diskspace','C:',20,10,false,false,false,false,1,0,false,false,false)`)
	exec(`INSERT INTO alerts_alert(id,agent_id,assigned_check_id,alert_type) VALUES(20,1,10,'check')`)
	task := func(id int, agent, policy any, kind string) {
		exec(`INSERT INTO autotasks_automatedtask(id,agent_id,policy_id,assigned_check_id,actions,name,collector_all_output,enabled,continue_on_error,
 alert_severity,email_alert,text_alert,dashboard_alert,task_type,win_task_name,stop_task_at_duration_end,remove_if_not_scheduled,
 run_asap_after_missed,task_instance_policy,task_supported_platforms,managed_by_policy)
 VALUES(?,?,?,10,'[]','T',false,true,true,'info',false,false,false,?,?,false,false,false,1,'{windows}',false)`, id, agent, policy, kind, fmt.Sprintf("fixture-%d", id))
	}
	task(30, 1, nil, "manual")
	task(31, 2, nil, "manual")
	task(32, nil, 7, "manual")
	task(33, nil, 7, "manual")
	result := func(agent, task int, state string) {
		exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status) VALUES(?,?,'0.0000','pending',?)`, agent, task, state)
	}
	result(1, 30, "synced")
	result(1, 32, "synced")
	result(1, 33, "syncuncertain")
	result(2, 32, "synced")

	options, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	cache := redis.NewClient(options)
	defer cache.Close()
	ctx := context.Background()
	if err := cache.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Cache: cache, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "root", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/checks/", s.addCheck)
	app.Put("/checks/:pk/", s.editCheck)
	app.Delete("/checks/:pk/", s.deleteCheck)
	app.Post("/tasks/", s.addTask)
	app.Put("/tasks/:pk/", s.editTask)
	app.Delete("/tasks/:pk/", s.deleteTask)
	call := func(method, path, body string, want int, wantBody string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || (wantBody != "" && string(raw) != wantBody) {
			t.Fatalf("%s %s %s: %d %s", method, path, body, res.StatusCode, raw)
		}
	}
	scalar := func(query string, args ...any) string {
		t.Helper()
		var out []string
		if err := tx.Raw(query, args...).Scan(&out).Error; err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, ",")
	}
	keys := []string{":1:agent_agent-windows-000000000001_checks", ":1:agent_agent-linux-0000000000002_checks", ":1:site_x_1_checks", ":1:agent_x_tasks", ":1:keep"}
	fill := func() {
		for _, key := range keys {
			cache.Set(ctx, key, "x", 0)
		}
	}
	remaining := func(want string) {
		t.Helper()
		var got []string
		for _, key := range keys {
			if cache.Exists(ctx, key).Val() == 1 {
				got = append(got, key)
			}
		}
		if strings.Join(got, " ") != want {
			t.Fatalf("cache keys %v, want %s", got, want)
		}
	}

	// Checks: validation, audit, cache invalidation and Django collector cascade.
	fill()
	call("POST", "/checks/", `{"agent":"agent-windows-000000000001","check_type":"diskspace","disk":"C","warning_threshold":30,"error_threshold":5}`,
		400, `{"non_field_errors":["A disk check for Drive C already exists!"]}`)
	call("POST", "/checks/", `{"agent":"agent-windows-000000000001","check_type":"diskspace","disk":"D:","warning_threshold":null,"error_threshold":5}`, 500, "")
	call("POST", "/checks/", `{"agent":"agent-windows-000000000001","check_type":"ping","ip":"not a host"}`,
		400, `{"non_field_errors":["Please enter a valid IP address or domain name"]}`)
	remaining(strings.Join(keys, " "))
	call("POST", "/checks/", `{"agent":"agent-windows-000000000001","check_type":"diskspace","disk":"D:","warning_threshold":"30","error_threshold":5}`,
		200, `"Disk Space Check: Drive D: -  Warning Threshold: 30% Error Threshold: 5% was added!"`)
	remaining(":1:agent_agent-linux-0000000000002_checks :1:site_x_1_checks :1:agent_x_tasks :1:keep")
	fill()
	call("POST", "/checks/", `{"policy":7,"check_type":"eventlog","event_id_is_wildcard":"no","event_id":4,"name":"Ev"}`, 200, `"Event Log Check: Ev was added!"`)
	remaining(":1:agent_x_tasks :1:keep")
	if got := scalar(`SELECT event_id::text||'/'||created_by||'/'||modified_by FROM checks_check WHERE policy_id=7`); got != "0/root/root" {
		t.Fatal("wildcard event id", got)
	}
	if got := scalar(`SELECT action||':'||object_type||':'||message||':'||COALESCE(after_value->>'id','null') FROM logs_auditlog ORDER BY id`); got !=
		"add:check:root added check Disk Space Check: Drive D: -  Warning Threshold: 30% Error Threshold: 5%:null,add:check:root added check Policy - Event Log Check: Ev:null" {
		t.Fatal("audit", got)
	}
	call("PUT", "/checks/10/", `{"check_type":"ping","warning_threshold":25}`, 200, `"Disk Space Check: Drive C: -  Warning Threshold: 25% Error Threshold: 10% was edited!"`)
	call("PUT", "/checks/10/", `{}`, 200, "")
	if got := scalar(`SELECT count(*)::text FROM logs_auditlog WHERE action='modify'`); got != "1" {
		t.Fatal("unchanged edit must not audit", got)
	}
	call("DELETE", "/checks/10/", ``, 200, `"Disk Space Check: Drive C: -  Warning Threshold: 25% Error Threshold: 10% was deleted!"`)
	if got := scalar(`SELECT (SELECT count(*) FROM alerts_alert)::text||'/'||(SELECT count(*) FROM autotasks_automatedtask WHERE assigned_check_id IS NOT NULL)::text`); got != "0/0" {
		t.Fatal("check cascade", got)
	}

	// Tasks: Windows/POSIX sync state, resync marking and deferred deletion.
	call("POST", "/tasks/", `{"agent":"agent-linux-0000000000002","name":"On","task_type":"onboarding","actions":[{"type":"cmd","command":"id","timeout":5}]}`,
		400, `"Onboarding tasks require agent \u003e= 2.6.0"`)
	call("POST", "/tasks/", `{"agent":"agent-windows-000000000001","name":"Win","task_type":"manual","actions":[{"type":"cmd","command":"whoami","timeout":5}]}`, 200, "")
	call("POST", "/tasks/", `{"agent":"agent-linux-0000000000002","name":"Lnx","task_type":"manual","actions":[{"type":"cmd","command":"id","timeout":5}]}`, 200, "")
	if got := scalar(`SELECT t.name||':'||r.sync_status FROM autotasks_taskresult r JOIN autotasks_automatedtask t ON t.id=r.task_id WHERE t.name IN ('Win','Lnx') ORDER BY t.name`); got != "Lnx:synced,Win:initial" {
		t.Fatal("new task results", got)
	}
	if got := scalar(`SELECT count(*)::text FROM autotasks_automatedtask WHERE win_task_name ~ '^TacticalRMM_[A-Za-z]{35}$'`); got != "2" {
		t.Fatal("generated names", got)
	}
	call("PUT", "/tasks/32/", `{"name":"Renamed"}`, 200, `"The task was updated"`)
	if got := scalar(`SELECT sync_status FROM autotasks_taskresult WHERE task_id IN (32,33) ORDER BY agent_id, task_id`); got != "synced,syncuncertain,synced" {
		t.Fatal("name change must not resync", got)
	}
	exec(`UPDATE autotasks_taskresult SET sync_status='pendingdeletion' WHERE agent_id=1 AND task_id=30`)
	fill()
	call("PUT", "/tasks/32/", `{"enabled":false}`, 200, "")
	remaining(":1:agent_agent-windows-000000000001_checks :1:agent_agent-linux-0000000000002_checks :1:site_x_1_checks :1:keep")
	if got := scalar(`SELECT sync_status FROM autotasks_taskresult WHERE task_id IN (32,33) ORDER BY agent_id, task_id`); got != "notsynced,syncuncertain,synced" {
		t.Fatal("policy resync", got)
	}
	call("PUT", "/tasks/30/", `{"enabled":false}`, 200, "")
	if got := scalar(`SELECT sync_status FROM autotasks_taskresult WHERE task_id=30`); got != "pendingdeletion" {
		t.Fatal("pending deletion must survive an edit", got)
	}
	exec(`DELETE FROM autotasks_taskresult WHERE task_id=30`)
	call("DELETE", "/tasks/30/", ``, 200, `"T will be deleted shortly"`)
	call("DELETE", "/tasks/31/", ``, 200, "")
	if got := scalar(`SELECT id::text||':'||COALESCE((SELECT sync_status FROM autotasks_taskresult WHERE task_id=t.id),'-') FROM autotasks_automatedtask t WHERE id IN (30,31)`); got != "30:pendingdeletion" {
		t.Fatal("agent deletions", got)
	}
	before := scalar(`SELECT count(*)::text FROM logs_auditlog`)
	call("DELETE", "/tasks/32/", ``, 200, `"Renamed will be deleted shortly"`)
	if got := scalar(`SELECT (SELECT count(*) FROM autotasks_automatedtask WHERE id=32)::text||'/'||(SELECT count(*) FROM autotasks_taskresult WHERE task_id=32)::text||'/'||(SELECT action FROM logs_auditlog ORDER BY id DESC LIMIT 1)`); got != "0/0/delete" || before == scalar(`SELECT count(*)::text FROM logs_auditlog`) {
		t.Fatal("policy deletion", got)
	}
	body := `{"agent":"agent-windows-000000000001","check_type":"hardware","hardware_config":{"kind":"smart","recovery_samples":2},"run_interval":300,"fails_b4_alert":2}`
	call("POST", "/checks/", body, 200, "")
	call("POST", "/checks/", body, 400, "")
	id := scalar(`SELECT id::text FROM checks_check WHERE check_type='hardware'`)
	call("PUT", "/checks/"+id+"/", `{"hardware_config":{"kind":"ecc","recovery_samples":2}}`, 400, "")
	call("PUT", "/checks/"+id+"/", `{"hardware_config":{"kind":"smart","recovery_samples":3}}`, 200, "")
	call("PUT", "/checks/"+id+"/", `{"run_interval":0}`, 400, "")
	call("DELETE", "/checks/"+id+"/", "", 200, "")
}
