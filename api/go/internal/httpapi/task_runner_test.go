package httpapi

import (
	"encoding/json"
	"fmt"
	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTaskRunnerValidation(t *testing.T) {
	for _, body := range []string{`{}`, `{"stdout":null,"stderr":"","retcode":0,"execution_time":1}`, `{"stdout":"","stderr":"","retcode":0.1,"execution_time":1}`, `{"stdout":"","stderr":"","retcode":0,"execution_time":-1}`, `{"stdout":"","stderr":"","retcode":0,"execution_time":1e100}`, `{"stdout":"","stderr":"","retcode":0,"execution_time":1,"status":"passing"}`} {
		var input map[string]json.RawMessage
		_ = json.Unmarshal([]byte(body), &input)
		if _, err := parseTaskRunnerOutput(input); err == nil {
			t.Fatalf("accepted invalid result %s", body)
		}
	}
}
func TestTaskRunnerPostgres(t *testing.T) {
	if os.Getenv("TRMM_TASKRUNNER_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_TASKRUNNER_TEST_POSTGRES=1 for isolated local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("taskrunner_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.ReplaceAll(string(sql), "public", schema))
	exec("SET LOCAL search_path TO " + schema)
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Task test',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Local',1,false,'{}')`)
	exec(`CREATE TEMP TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int) ON COMMIT DROP`)
	exec(`INSERT INTO core_coresettings(id) VALUES(1)`)
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerTaskRunner(app)
	app.Post("/enroll/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "test", IsSuperuser: true}})
		return c.Next()
	}, s.enrollAgent)
	call := func(method, path, body, token string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Token "+token)
		}
		response, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		if response.StatusCode != want {
			t.Fatalf("%s %s got%d want%d: %s", method, path, response.StatusCode, want, raw)
		}
		return raw
	}
	ids := []string{"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN", "ZYXWVUTSRQPONMLKJIHGFEDCBAabcdefghijklmn"}
	agents := make([]struct {
		PK    int64  `json:"pk"`
		Token string `json:"token"`
	}, 2)
	for i, id := range ids {
		input := enrollmentInput()
		input["agent_id"], _ = json.Marshal(id)
		raw, _ := json.Marshal(input)
		if err := json.Unmarshal(call("POST", "/enroll/", string(raw), "", 200), &agents[i]); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO scripts_script(id,name,shell,script_type,favorite,script_body,script_hash,code_base64,default_timeout,hidden,run_as_user) VALUES(81,'Task Script','sh','userdefined',false,'echo ready','hash','',30,false,false)`)
	actions := `[{"type":"cmd","shell":"sh","command":"echo {{agent.hostname}}","timeout":30},{"type":"script","script":81,"script_args":["{{agent.hostname}}"],"env_vars":["HOST={{agent.hostname}}"],"timeout":30}]`
	insertTask := func(id int, agent, policy any) {
		t.Helper()
		exec(`INSERT INTO autotasks_automatedtask(id,agent_id,policy_id,actions,name,collector_all_output,enabled,continue_on_error,alert_severity,email_alert,text_alert,dashboard_alert,task_type,win_task_name,stop_task_at_duration_end,remove_if_not_scheduled,run_asap_after_missed,task_instance_policy,task_supported_platforms,managed_by_policy) VALUES(?,?,?,?::jsonb,'Test task',false,true,false,'warning',false,false,true,'manual',?,false,false,false,0,ARRAY['linux'],false)`, id, agent, policy, actions, fmt.Sprintf("test-task-%d", id))
	}
	insertTask(91, agents[0].PK, nil)
	insertTask(92, agents[1].PK, nil)
	path := fmt.Sprintf("/api/v3/91/%s/taskrunner/", ids[0])
	success := `{"stdout":"completed","stderr":"","retcode":0,"execution_time":0.25}`
	failure := `{"stdout":"failed","stderr":"error","retcode":1,"execution_time":0.5}`
	for _, method := range []string{"GET", "PATCH"} {
		call(method, path, success, "", 401)
		call(method, path, success, agents[1].Token, 404)
		call(method, fmt.Sprintf("/api/v3/92/%s/taskrunner/", ids[0]), success, agents[0].Token, 404)
	}
	call("GET", fmt.Sprintf("/api/v3/0/%s/taskrunner/", ids[0]), "", agents[0].Token, 404)
	var payload struct {
		ID      int              `json:"id"`
		Actions []map[string]any `json:"task_actions"`
	}
	if err := json.Unmarshal(call("GET", path, "", agents[0].Token, 200), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID != 91 || len(payload.Actions) != 2 || payload.Actions[0]["command"] != "echo 'enrollment-test'" || payload.Actions[1]["code"] != "echo ready" {
		t.Fatalf("actions: %+v", payload)
	}
	call("PATCH", path, failure, agents[0].Token, 200)
	var count int64
	if err := tx.Table("alerts_alert").Where("assigned_task_id=91 AND resolved=false AND hidden=false").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("failed task alert: %d %v", count, err)
	}
	call("PATCH", path, success, agents[0].Token, 200)
	if err := tx.Table("autotasks_taskresult").Where("task_id=91 AND status='passing' AND run_status='completed'").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("upsert: %d %v", count, err)
	}
	if err := tx.Table("alerts_alert").Where("assigned_task_id=91 AND resolved=true").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("resolved task alert: %d %v", count, err)
	}
	if err := tx.Table("agents_agenthistory").Where("type='task_run'").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("task history: %d %v", count, err)
	}
	exec(`UPDATE autotasks_automatedtask SET enabled=false WHERE id=91`)
	call("GET", path, "", agents[0].Token, 409)
	call("PATCH", path, success, agents[0].Token, 200)
	exec(`INSERT INTO automation_policy(id,name,active,enforced) VALUES(81,'Policy',true,false)`)
	insertTask(93, nil, 81)
	policyPath := fmt.Sprintf("/api/v3/93/%s/taskrunner/", ids[0])
	call("GET", policyPath, "", agents[0].Token, 404)
	exec(`UPDATE clients_site SET workstation_policy_id=81 WHERE id=1`)
	call("GET", policyPath, "", agents[0].Token, 200)
	exec(`UPDATE agents_agent SET block_policy_inheritance=true WHERE id=?`, agents[0].PK)
	call("GET", policyPath, "", agents[0].Token, 404)
	call("PATCH", policyPath, success, agents[0].Token, 404)
	exec(`UPDATE agents_agent SET block_policy_inheritance=false WHERE id=?`, agents[0].PK)
	exec(`UPDATE autotasks_automatedtask SET task_supported_platforms=ARRAY['windows'] WHERE id=93`)
	call("GET", policyPath, "", agents[0].Token, 404)
	exec(`INSERT INTO core_customfield(id,"order",model,type,name,required,default_value_bool,hide_in_ui,hide_in_summary) VALUES(81,0,'agent','text','Collector',false,false,false,false)`)
	exec(`UPDATE autotasks_automatedtask SET custom_field_id=81 WHERE id=91`)
	call("PATCH", path, `{"stdout":"one\nlast value\n","stderr":"","retcode":0,"execution_time":1}`, agents[0].Token, 200)
	var value string
	if err := tx.Table("agents_agentcustomfield").Select("string_value").Where("agent_id=? AND field_id=81", agents[0].PK).Scan(&value).Error; err != nil || value != "last value" {
		t.Fatalf("collector=%q %v", value, err)
	}
	// Failure after result/collector writes must roll the entire callback back.
	exec(`SET CONSTRAINTS ALL IMMEDIATE`)
	exec(`ALTER TABLE agents_agenthistory ADD CONSTRAINT reject_task_history CHECK(type <> 'task_run') NOT VALID`)
	call("PATCH", path, failure, agents[0].Token, 500)
	var status string
	if err := tx.Table("autotasks_taskresult").Select("status").Where("task_id=91").Scan(&status).Error; err != nil || status != "passing" {
		t.Fatalf("partial result commit: %s %v", status, err)
	}
	call("PATCH", path, `{"stdout":"overwrite","stderr":"","retcode":0,"execution_time":1}`, agents[0].Token, 500)
	if err := tx.Table("agents_agentcustomfield").Select("string_value").Where("agent_id=? AND field_id=81", agents[0].PK).Scan(&value).Error; err != nil || value != "last value" {
		t.Fatalf("collector partial commit: %q %v", value, err)
	}
	exec(`UPDATE accounts_user SET is_active=false WHERE agent_id=?`, agents[0].PK)
	call("GET", path, "", agents[0].Token, 401)
	call("PATCH", path, success, agents[0].Token, 401)
}
