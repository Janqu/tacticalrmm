package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAutomationFlowInputLimits(t *testing.T) {
	for _, raw := range []string{`[] []`, `{"surprise":1}`, strings.Repeat(" ", 262145)} {
		if err := flowDecode([]byte(raw), &struct{}{}); err == nil {
			t.Fatalf("accepted invalid request")
		}
	}
	for _, raw := range []string{`null`, `["x","x"]`, `[" "]`, `[" x"]`} {
		if _, err := flowTargetIDs(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

// The schema, rows and credentials exist only inside the enclosing, rolled-back transaction.
func TestAutomationFlowAPIPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_FLOW_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_FLOW_TEST_DSN for disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() { tx.Rollback() })
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("flow_api_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE checks_checkresult(id bigint PRIMARY KEY);
 CREATE TABLE clients_site(id int PRIMARY KEY,client_id int);
 CREATE TABLE accounts_role_can_view_clients(role_id int,client_id int);
 CREATE TABLE accounts_role_can_view_sites(role_id int,site_id int);
 CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,site_id int,last_seen timestamptz,offline_time int,plat text DEFAULT 'windows',maintenance_mode bool DEFAULT false);
 CREATE TABLE autotasks_automatedtask(id bigint PRIMARY KEY,name text,agent_id bigint,policy_id bigint,enabled bool DEFAULT true,actions jsonb DEFAULT '[{"type":"cmd","shell":"cmd","command":"ver","timeout":10}]');
 INSERT INTO clients_site VALUES (3,4),(5,6);
 INSERT INTO agents_agent(id,agent_id,site_id,last_seen,offline_time) VALUES
 (6,'my-pc',3,now(),5),(7,'other-pc',5,now(),5),(8,'offline',3,NULL,5);
 INSERT INTO accounts_role_can_view_sites VALUES (2,3);
 INSERT INTO autotasks_automatedtask(id,name,agent_id,policy_id) VALUES(77,'Diagnose',6,NULL),(78,'Other',7,NULL);`)
	migration, err := os.ReadFile("../../migrations/072_automation_flows.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	migration, err = os.ReadFile("../../migrations/073_automation_flow_debug.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	migration, err = os.ReadFile("../../migrations/074_automation_flow_intent.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	migration, err = os.ReadFile("../../migrations/078_automation_flow_queue.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	migration, err = os.ReadFile("../../migrations/079_automation_flow_pause_request.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	if err := tx.AutoMigrate(&accounts.Role{}, &accounts.User{}, &accounts.APIKey{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	role := int64(2)
	for _, row := range []any{
		&accounts.Role{ID: role, CanListAutotasks: true, CanManageAutotasks: true, CanRunAutotasks: true, CanRunBulk: true},
		&accounts.User{ID: 2, Username: "tech", IsActive: true, RoleID: &role},
		&accounts.APIKey{ID: 2, UserID: 2, Key: accounts.HashAPIKey("tech")},
		&accounts.User{ID: 3, Username: "root", IsActive: true, IsSuperuser: true},
		&accounts.APIKey{ID: 3, UserID: 3, Key: accounts.HashAPIKey("root")},
	} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerAutomationFlows(app)
	call := func(method, path, key, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(key, "Bearer ") {
			req.Header.Set("Authorization", key)
			req.Header.Set("Idempotency-Key", "event-1")
		} else {
			req.Header.Set("X-API-KEY", key)
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: status %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return string(data)
	}
	object := func(raw string) map[string]any {
		t.Helper()
		var result map[string]any
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const base = "/automation/flows/"
	const graph = `{"schema_version":1,"nodes":[{"id":"start","type":"start","config":{"trigger":"webhook","inputs":{"value":"string"}}},{"id":"pause","type":"wait","config":{"seconds":10}}],"edges":[{"source":"start","port":"success","target":"pause"}]}`
	draft := `{"name":"Test","purpose":"Warnungen nachvollziehbar bearbeiten","goal":"Nach zehn Sekunden einen erfolgreichen Lauf protokollieren","graph":` + graph + `,"layout":{},"agent_ids":["my-pc","offline"]}`
	call("GET", base, "", "", 401)
	call("POST", base, "tech", strings.Replace(draft, "my-pc", "other-pc", 1), 403)
	f := object(call("POST", base, "tech", draft, 201))
	if f["purpose"] != "Warnungen nachvollziehbar bearbeiten" || f["goal"] != "Nach zehn Sekunden einen erfolgreichen Lauf protokollieren" {
		t.Fatal(f)
	}
	path := fmt.Sprintf("%s%.0f/", base, f["id"].(float64))
	call("POST", path+"validate/", "tech", "{}", 200)
	call("POST", path+"publish/", "tech", `{"draft_revision":9}`, 409)
	pub := object(call("POST", path+"publish/", "tech", `{"draft_revision":1}`, 200))
	token := "Bearer " + pub["webhook_token"].(string)
	if pub["version"] != 1.0 || pub["enabled"] != false {
		t.Fatal(pub)
	}
	var publishedGoal string
	if err := tx.Raw("SELECT goal FROM go_automation_flow_version WHERE flow_id=? AND version=1", f["id"]).Scan(&publishedGoal).Error; err != nil || publishedGoal != f["goal"] {
		t.Fatalf("published goal %q: %v", publishedGoal, err)
	}
	ctx := `{"agent_id":"my-pc","input":{"value":"one"}}`
	call("POST", path+"webhook/", token, ctx, 401)
	call("POST", path+"enable/", "tech", `{"enabled":true,"draft_revision":2}`, 200)
	call("POST", path+"webhook/", token, strings.Replace(ctx, "my-pc", "other-pc", 1), 403)
	a := call("POST", path+"webhook/", token, ctx, 202)
	b := call("POST", path+"webhook/", token, ctx, 202)
	if a != b {
		t.Fatal("Webhook retry changed run")
	}
	call("POST", path+"webhook/", token, strings.Replace(ctx, "one", "changed", 1), 409)
	call("POST", path+"run/", "tech", `{"agent_ids":["other-pc"],"input":{"value":"x"}}`, 403)
	// A busy device queues the run behind the active one; offline is only checked at device steps.
	runs := object(call("POST", path+"run/", "tech", `{"agent_ids":["my-pc","offline"],"input":{"value":"two"}}`, 202))["run_ids"].([]any)
	for i, want := range []string{"pending", "queued"} {
		runPath := fmt.Sprintf("/automation/flow-runs/%.0f/", runs[i].(float64))
		if r := object(call("GET", runPath, "tech", "", 200)); r["status"] != want {
			t.Fatal(want, r)
		}
		call("POST", runPath+"abort/", "tech", "{}", 200)
		if got := object(call("GET", runPath, "tech", "", 200))["status"]; got != "aborted" {
			t.Fatal(got)
		}
	}
	first := object(a)["run_ids"].([]any)[0].(float64)
	runPath := fmt.Sprintf("/automation/flow-runs/%.0f/", first)
	call("POST", runPath+"confirm/", "tech", `{"node_id":"start","outcome":"success"}`, 409)
	call("POST", runPath+"abort/", "tech", "{}", 200)
	if got := object(call("GET", runPath, "tech", "", 200))["status"]; got != "aborted" {
		t.Fatal(got)
	}
	wide := object(call("POST", base, "root", strings.Replace(draft, "my-pc", "other-pc", 1), 201))
	widePath := fmt.Sprintf("%s%.0f/", base, wide["id"].(float64))
	call("GET", widePath, "tech", "", 404)
	call("POST", base+"import-task/", "tech", `{"task_id":78}`, 404)
	taskDraft := object(call("POST", base+"import-task/", "tech", `{"task_id":77}`, 201))
	if taskDraft["version"] != 0.0 || taskDraft["enabled"] != false {
		t.Fatal(taskDraft)
	}
	taskPath := fmt.Sprintf("%s%.0f/", base, taskDraft["id"].(float64))
	call("POST", taskPath+"validate/", "tech", "{}", 200)
	call("POST", taskPath+"publish/", "tech", `{"draft_revision":1}`, 200)
	manual := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"]}`, 202))["run_ids"].([]any)[0].(float64)
	manualPath := fmt.Sprintf("/automation/flow-runs/%.0f/", manual)
	for range 2 {
		done, err := s.processFlowStep(context.Background())
		if !done || err != nil {
			t.Fatal(done, err)
		}
	}
	if got := object(call("GET", manualPath, "tech", "", 200))["status"]; got != "waiting" {
		t.Fatal(got)
	}
	attested := object(call("POST", manualPath+"confirm/", "tech", `{"node_id":"task","outcome":"success"}`, 200))
	if attested["status"] != "succeeded" {
		t.Fatal(attested)
	}
	step := attested["steps"].([]any)[1].(map[string]any)
	if step["output"].(map[string]any)["confirmed_by"] != 2.0 {
		t.Fatal(step)
	}
	call("POST", manualPath+"confirm/", "tech", `{"node_id":"task","outcome":"success"}`, 409)
	held := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"]}`, 202))["run_ids"].([]any)[0].(float64)
	heldPath := fmt.Sprintf("/automation/flow-runs/%.0f/", held)
	if got := object(call("POST", heldPath+"pause/", "tech", "{}", 200))["status"]; got != "paused" {
		t.Fatal(got)
	}
	call("POST", heldPath+"pause/", "tech", "{}", 409)
	queuedBehindPause := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"]}`, 202))["run_ids"].([]any)[0].(float64)
	behindPath := fmt.Sprintf("/automation/flow-runs/%.0f/", queuedBehindPause)
	if got := object(call("GET", behindPath, "tech", "", 200))["status"]; got != "pending" {
		t.Fatal(got)
	}
	call("POST", behindPath+"abort/", "tech", "{}", 200)
	if done, err := s.processFlowStep(context.Background()); done || err != nil {
		t.Fatal(done, err)
	}
	if got := object(call("POST", heldPath+"continue/", "tech", "{}", 200))["status"]; got != "queued" {
		t.Fatal(got)
	}
	if done, err := s.processFlowStep(context.Background()); !done || err != nil {
		t.Fatal(done, err)
	}
	call("POST", heldPath+"abort/", "tech", "{}", 200)
	running := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"]}`, 202))["run_ids"].([]any)[0].(float64)
	runningPath := fmt.Sprintf("/automation/flow-runs/%.0f/", running)
	exec("UPDATE go_automation_flow_run SET status='running' WHERE id=?", running)
	exec("INSERT INTO go_automation_flow_step(run_id,node_id,status) VALUES(?,'start','running')", running)
	requested := object(call("POST", runningPath+"pause/", "tech", "{}", 200))
	if requested["status"] != "running" || requested["pause_requested"] != true {
		t.Fatal(requested)
	}
	if err := flowFinish(tx, flowWork{ID: int64(running), CurrentNode: "start", Status: "running"}, FlowGraph{Edges: []FlowEdge{{Source: "start", Port: "success", Target: "task"}}}, "success", nil, ""); err != nil {
		t.Fatal(err)
	}
	paused := object(call("GET", runningPath, "tech", "", 200))
	if paused["status"] != "paused" || paused["current_node"] != "task" || paused["pause_requested"] != false {
		t.Fatal(paused)
	}
	call("POST", runningPath+"continue/", "tech", "{}", 200)
	call("POST", runningPath+"abort/", "tech", "{}", 200)
	call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc","offline"],"debug_step":true}`, 400)
	debugID := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"],"debug_step":true}`, 202))["run_ids"].([]any)[0].(float64)
	debugPath := fmt.Sprintf("/automation/flow-runs/%.0f/", debugID)
	if done, err := s.processFlowStep(context.Background()); !done || err != nil {
		t.Fatal(done, err)
	}
	debug := object(call("GET", debugPath, "tech", "", 200))
	if debug["status"] != "paused" || debug["debug_step"] != true || debug["current_node"] != "task" {
		t.Fatal(debug)
	}
	call("POST", debugPath+"continue/", "tech", "{}", 200)
	call("POST", debugPath+"continue/", "tech", "{}", 409)
	if done, err := s.processFlowStep(context.Background()); !done || err != nil {
		t.Fatal(done, err)
	}
	if got := object(call("GET", debugPath, "tech", "", 200))["status"]; got != "waiting" {
		t.Fatal(got)
	}
	if got := object(call("POST", debugPath+"confirm/", "tech", `{"node_id":"task","outcome":"success"}`, 200))["status"]; got != "succeeded" {
		t.Fatal(got)
	}
	call("DELETE", taskPath, "tech", `{"draft_revision":2}`, 409)
	// A stop request after an external step was dispatched must keep the device slot until the worker settles it.
	exec("UPDATE go_automation_flow_run SET status='running' WHERE id=?", manual)
	if got := object(call("POST", manualPath+"pause/", "tech", "{}", 200))["pause_requested"]; got != true {
		t.Fatal(got)
	}
	if got := object(call("POST", manualPath+"abort/", "tech", "{}", 200))["status"]; got != "aborting" {
		t.Fatal(got)
	}
	if got := object(call("GET", manualPath, "tech", "", 200))["pause_requested"]; got != false {
		t.Fatal(got)
	}
	competing := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"]}`, 202))["run_ids"].([]any)[0].(float64)
	if got := object(call("GET", fmt.Sprintf("/automation/flow-runs/%.0f/", competing), "tech", "", 200))["status"]; got != "pending" {
		t.Fatal(got)
	}
	exec("UPDATE agents_agent SET maintenance_mode=true WHERE agent_id='my-pc'")
	maintained := object(call("POST", taskPath+"run/", "tech", `{"agent_ids":["my-pc"]}`, 202))["run_ids"].([]any)[0].(float64)
	if got := object(call("GET", fmt.Sprintf("/automation/flow-runs/%.0f/", maintained), "tech", "", 200))["status"]; got != "suspended" {
		t.Fatal(got)
	}
	// Editing the draft cannot change a published version, expand its scope or expose its token.
	edited := strings.Replace(draft, `"name":"Test"`, `"name":"Changed","draft_revision":3`, 1)
	edited = strings.Replace(edited, `"seconds":10`, `"seconds":30`, 1)
	call("PUT", path, "tech", edited, 200)
	detail := object(call("GET", path, "tech", "", 200))
	if detail["webhook_token"] != nil || fmt.Sprint(detail["graph"]) == fmt.Sprint(detail["published_graph"]) {
		t.Fatal("published graph or token leaked into draft")
	}
	exec("UPDATE accounts_user SET is_active=false WHERE id=2")
	call("POST", path+"webhook/", token, ctx, 403)
}
