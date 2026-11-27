package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestRemediationExecutionPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"../../migrations/005_task_dispatch.sql", "../../migrations/054_remediation_confirmation.sql", "../../migrations/056_remediation_outbox.sql"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	addJobAgent(t, db, 1, "linux", "amd64", "1", time.Now())
	addJobAgent(t, db, 2, "linux", "amd64", "1", time.Now())
	exec(`INSERT INTO checks_check(id,agent_id,check_type,disk,error_threshold,warning_threshold,run_interval,fails_b4_alert) VALUES(1,1,'diskspace','/',10,20,120,1),(2,1,'diskspace','X',10,20,120,1);
 INSERT INTO checks_checkresult(agent_id,assigned_check_id,status,fail_count) VALUES(1,1,'failing',1);
 INSERT INTO autotasks_automatedtask(id,agent_id,assigned_check_id,enabled,continue_on_error,name,actions) VALUES(1,1,1,true,false,'Repair','[{"type":"cmd","shell":"sh","command":"echo repair","timeout":30}]');`)
	s := &Server{DB: db, TaskDispatchEnabled: true, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var who int64 = 1
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &who})
		return c.Next()
	})
	app.Post("/api/v3/:agentid/remediation/:pk/start/", s.startRemediation)
	app.Post("/api/v3/:agentid/remediation/:pk/check/", s.remediationCheck)
	app.Patch("/api/v3/:pk/:agentid/taskrunner/", s.taskRunnerResult)
	app.Patch("/api/v3/checkrunner/", s.checkRunnerResult)
	call := func(method, path, body, run string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(remediationHeader, run)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, raw)
		}
		return raw
	}
	newRun := func(id int) string {
		t.Helper()
		exec(`UPDATE checks_checkresult SET status='failing',fail_count=1 WHERE agent_id=1 AND assigned_check_id=1`)
		exec(`INSERT INTO qdt_task_dispatch(id,agent_id,check_id,task_id,episode_key,state,execution_protocol,claimed_at) VALUES(?,1,1,1,?,'published',1,now())`, id, fmt.Sprint(id))
		return fmt.Sprintf("/api/v3/agent-1/remediation/%d/", id)
	}
	state := func(id int, want string) {
		t.Helper()
		var got string
		if err := db.Table("qdt_task_dispatch").Select("state").Where("id=?", id).Scan(&got).Error; err != nil || got != want {
			t.Fatalf("run %d: %s want %s %v", id, got, want, err)
		}
	}
	output := `{"stdout":"done","stderr":"","retcode":0,"execution_time":0.1}`
	check := func(id int, percent int) string {
		return fmt.Sprintf(`{"id":%d,"agent_id":"agent-1","exists":true,"percent_used":%d,"more_info":"disk"}`, id, percent)
	}
	base := newRun(1)
	who = 2
	call("POST", base+"start/", "", "", 404)
	who = 1
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "1", 409)
	call("POST", base+"check/", "", "", 409)
	call("POST", base+"start/", "", "", 200)
	state(1, "executing")
	call("POST", base+"start/", "", "", 409)
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "1", 409)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "1", 200)
	state(1, "verifying")
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "1", 200)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", strings.Replace(output, "done", "different", 1), "1", 409)
	var histories int64
	if err := db.Table("agents_agenthistory").Where("type='task_run'").Count(&histories).Error; err != nil || histories != 1 {
		t.Fatalf("duplicate task history: %d %v", histories, err)
	}
	// An ordinary passing result cannot verify this task, even after completion.
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "", 200)
	state(1, "verifying")
	call("POST", base+"check/", "", "", 200)
	call("PATCH", "/api/v3/checkrunner/", check(2, 10), "1", 404)
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "1", 200)
	state(1, "succeeded")
	call("PATCH", "/api/v3/checkrunner/", check(1, 99), "1", 409)
	state(1, "succeeded")
	// A later outage never rewrites this run's verification evidence.
	s.TaskDispatchEnabled = false
	call("PATCH", "/api/v3/checkrunner/", check(1, 99), "", 200)
	state(1, "succeeded")
	var historyBefore, historyAfter int64
	if err := db.Table("checks_checkhistory").Count(&historyBefore).Error; err != nil {
		t.Fatal(err)
	}
	// A lost acknowledgement may be retried after a later outage: acknowledge without changing live health.
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "1", 200)
	if err := db.Table("checks_checkhistory").Count(&historyAfter).Error; err != nil || historyBefore != historyAfter {
		t.Fatal("duplicate verification changed history", err)
	}
	var live string
	if err := db.Table("checks_checkresult").Select("status").Where("agent_id=1 AND assigned_check_id=1").Scan(&live).Error; err != nil || live != "failing" {
		t.Fatal("duplicate verification overwrote current health", live, err)
	}
	s.TaskDispatchEnabled = true
	base = newRun(2)
	call("POST", base+"start/", "", "", 200)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "2", 200)
	call("POST", base+"check/", "", "", 200)
	call("PATCH", "/api/v3/checkrunner/", check(1, 99), "2", 200)
	state(2, "not_recovered")
	base = newRun(3)
	call("POST", base+"start/", "", "", 200)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", strings.Replace(output, `"retcode":0`, `"retcode":1`, 1), "3", 200)
	call("POST", base+"check/", "", "", 200)
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "3", 200)
	state(3, "failed")
	base = newRun(4)
	call("POST", base+"start/", "", "", 200)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "4", 200)
	call("POST", base+"check/", "", "", 200)
	exec("UPDATE checks_check SET error_threshold=95 WHERE id=1")
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "4", 409)
	state(4, "verifying")
	exec("UPDATE qdt_task_dispatch SET execution_deadline=now()-interval '1 second' WHERE id=4")
	if _, err := s.claimTaskDispatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	state(4, "uncertain")
	base = newRun(5)
	call("POST", base+"start/", "", "", 409)
	// Recovery before start revokes a delayed command, including one already published.
	exec("UPDATE checks_check SET error_threshold=10 WHERE id=1")
	s.TaskDispatchEnabled = false
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "", 200)
	state(5, "cancelled")
	s.TaskDispatchEnabled = true
	call("POST", base+"start/", "", "", 409)
	// Competing starts may obtain the action payload only once.
	exec("UPDATE qdt_task_dispatch SET state='failed' WHERE id=4")
	base = newRun(6)
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := app.Test(httptest.NewRequest("POST", base+"start/", nil))
			if err != nil {
				t.Error(err)
				return
			}
			res.Body.Close()
			statuses <- res.StatusCode
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for code := range statuses {
		counts[code]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	var saved struct {
		TaskFinishedAt, VerifiedAt *time.Time
		VerificationStatus         string
		TaskRetcode                *int64
	}
	if err := db.Table("qdt_task_dispatch").Where("id=1").Take(&saved).Error; err != nil || saved.TaskFinishedAt == nil || saved.VerifiedAt == nil || saved.VerificationStatus != "passing" || saved.TaskRetcode == nil || *saved.TaskRetcode != 0 {
		t.Fatalf("missing immutable evidence: %+v %v", saved, err)
	}
	app.Get("/operations/:kind/:pk/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: true}})
		return s.readOperations(c)
	})
	for _, tc := range []struct {
		id     int
		status string
	}{{1, "success"}, {2, "not_recovered"}, {3, "failed"}, {6, "running"}} {
		var o operation
		if err := json.Unmarshal(call("GET", fmt.Sprintf("/operations/remediation/%d/", tc.id), "", "", 200), &o); err != nil || o.Status != tc.status || o.StartedAt == nil {
			t.Fatalf("execution evidence missing from overview: %+v %v", o, err)
		}
		if tc.id == 1 && (o.VerifiedAt == nil || o.VerificationStatus != "passing" || o.TaskRetcode == nil || *o.TaskRetcode != 0) {
			t.Fatalf("overview lost immutable check proof: %+v", o)
		}
	}
	base = newRun(7)
	exec("UPDATE qdt_task_dispatch SET expires_at=now()-interval '1 second' WHERE id=7")
	call("POST", base+"start/", "", "", 409)
	base = newRun(8)
	exec("UPDATE agents_agent SET maintenance_mode=true WHERE id=1")
	call("POST", base+"start/", "", "", 409)
	exec("UPDATE agents_agent SET maintenance_mode=false WHERE id=1")
	// A failed legacy history write rolls back the execution confirmation too.
	exec("UPDATE qdt_task_dispatch SET state='failed' WHERE id=6")
	base = newRun(9)
	call("POST", base+"start/", "", "", 200)
	exec(`ALTER TABLE agents_agenthistory ADD CONSTRAINT reject_remediation_evidence CHECK(script_results->>'stdout'<>'reject-evidence') NOT VALID`)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", strings.Replace(output, "done", "reject-evidence", 1), "9", 500)
	state(9, "executing")
	exec("ALTER TABLE agents_agenthistory DROP CONSTRAINT reject_remediation_evidence")
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "9", 200)
	state(9, "verifying")
	exec("UPDATE qdt_task_dispatch SET state='failed' WHERE id=9")
	base = newRun(10)
	call("POST", base+"start/", "", "", 200)
	exec("UPDATE qdt_task_dispatch SET state='uncertain',execution_deadline=now()-interval '1 day' WHERE id=10")
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "10", 200)
	state(10, "verifying")
	// Even an acknowledged completion can wait through a restart before its first check.
	exec("UPDATE qdt_task_dispatch SET state='uncertain',execution_deadline=now()-interval '1 day' WHERE id=10")
	call("POST", base+"check/", "", "", 200)
	call("PATCH", "/api/v3/checkrunner/", check(1, 10), "10", 200)
	state(10, "succeeded")
	base = newRun(11)
	call("POST", base+"start/", "", "", 200)
	newer := strings.Replace(output, "done", "newer untracked result", 1)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", newer, "", 200)
	call("PATCH", "/api/v3/1/agent-1/taskrunner/", output, "11", 200)
	var latest string
	if err := db.Table("autotasks_taskresult").Select("stdout").Where("agent_id=1 AND task_id=1").Scan(&latest).Error; err != nil || latest != "newer untracked result" {
		t.Fatal("buffered completion overwrote newer task result", latest, err)
	}
	state(11, "verifying")
	// No credential-free callback reaches a claim handler.
	guarded := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerTaskRunner(guarded)
	for _, action := range []string{"start/", "check/"} {
		res, err := guarded.Test(httptest.NewRequest("POST", base+action, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(res.StatusCode)
		}
	}
}
