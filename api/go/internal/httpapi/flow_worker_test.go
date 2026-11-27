package httpapi

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
)

func TestFlowWorkerPersistsWaitAndOpensOneInternalTicket(t *testing.T) {
	db := healthReportTestDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"051_service_desk", "072_automation_flows", "073_automation_flow_debug", "078_automation_flow_queue", "079_automation_flow_pause_request"} {
		raw, err := os.ReadFile("../../migrations/" + file + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	exec("ALTER TABLE go_service_record ADD body_text text, ADD body_format text, ADD ticket_type text, ADD tags jsonb, ADD portal_client_id bigint, ADD portal_visible boolean")
	exec("ALTER TABLE agents_agent ADD maintenance_mode boolean DEFAULT false")
	exec("UPDATE agents_agent SET last_seen=now()")
	if err := db.AutoMigrate(&accounts.User{}, &accounts.Role{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&accounts.User{ID: 29, Username: "worker-test", IsActive: true, IsSuperuser: true}).Error; err != nil {
		t.Fatal(err)
	}
	graph := FlowGraph{1, []FlowNode{{"start", "start", map[string]any{"trigger": "manual"}}, {"pause", "wait", map[string]any{"seconds": 100}}, {"create", "ticket", map[string]any{"title": "Datenträger prüfen"}}}, []FlowEdge{{"start", "success", "pause"}, {"pause", "success", "create"}}}
	raw, _ := json.Marshal(graph)
	const targets = `["agent-visible"]`
	exec("INSERT INTO go_automation_flow(id,owner_id,name,graph,version,agent_ids) VALUES(1,29,'Ticket',?::jsonb,1,?::jsonb)", string(raw), targets)
	exec("INSERT INTO go_automation_flow_version(flow_id,version,graph,agent_ids,publisher_id) VALUES(1,1,?::jsonb,?::jsonb,29)", string(raw), targets)
	newRun := func() int64 {
		t.Helper()
		id, err := flowEnqueue(db, 1, 1, 29, "manual", "", "agent-visible", "start", json.RawMessage("{}"))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	process := func(want bool) {
		t.Helper()
		worker := Server{DB: db}
		done, err := worker.processFlowStep(context.Background())
		if err != nil || done != want {
			t.Fatalf("processed=%v want=%v err=%v", done, want, err)
		}
	}
	run := newRun()
	process(true)
	process(true)
	process(false)
	exec("UPDATE go_automation_flow_run SET due_at=now() WHERE id=?", run)
	process(true)
	process(true)
	process(false)
	var count int64
	if err := db.Table("go_service_record").Where("kind='tickets' AND title=? AND NOT portal_visible AND agent_id=21", "Datenträger prüfen").Count(&count).Error; err != nil || count != 1 {
		t.Fatal(count, err)
	}
	checkStatus := func(id int64, want string) {
		t.Helper()
		var state string
		if err := db.Table("go_automation_flow_run").Select("status").Where("id=?", id).Scan(&state).Error; err != nil || state != want {
			t.Fatalf("run %d status %s wanted %s: %v", id, state, want, err)
		}
	}
	checkStatus(run, "succeeded")
	other := newRun()
	exec("UPDATE accounts_user SET is_active=false WHERE id=29")
	process(true)
	checkStatus(other, "suspended")
	process(false)
	exec("UPDATE accounts_user SET is_active=true WHERE id=29")
	uncertain := newRun()
	exec("UPDATE go_automation_flow_run SET status='running',current_node='create' WHERE id=?", uncertain)
	exec("INSERT INTO go_automation_flow_step(run_id,node_id,status) VALUES(?,'create','running')", uncertain)
	process(true)
	checkStatus(uncertain, "unknown")
	process(false)
	debug := newRun()
	exec("UPDATE go_automation_flow_run SET debug_step=true WHERE id=?", debug)
	process(true)
	checkStatus(debug, "paused")
	process(false)
	exec("UPDATE go_automation_flow_run SET status='queued' WHERE id=?", debug)
	process(true)
	checkStatus(debug, "waiting")
	exec("UPDATE go_automation_flow_run SET due_at=now() WHERE id=?", debug)
	process(true)
	checkStatus(debug, "paused")
	process(false)
	exec("UPDATE go_automation_flow_run SET status='aborted' WHERE id=?", debug)
	process(false)
	// An invalid run context fails the step transaction every time; it must not block the next run.
	broken, err := flowEnqueue(db, 1, 1, 29, "manual", "", "agent-visible", "start", json.RawMessage("[]"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Server{DB: db}).processFlowStep(context.Background()); err == nil {
		t.Fatal("broken run processed without error")
	}
	exec(`UPDATE go_automation_flow_version SET agent_ids='["agent-visible","agent-hidden"]'`)
	healthy, err := flowEnqueue(db, 1, 1, 29, "manual", "", "agent-hidden", "start", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	process(true)
	var node string
	if err := db.Table("go_automation_flow_run").Select("current_node").Where("id=?", healthy).Scan(&node).Error; err != nil || node != "pause" {
		t.Fatalf("healthy run at %q: %v", node, err)
	}
	checkStatus(broken, "queued")

	// Queue: a pending run is promoted only after the active run on its device ends, one per pass.
	exec("UPDATE go_automation_flow_run SET status='aborted' WHERE status IN ('queued','waiting')")
	housekeep := func() {
		t.Helper()
		if err := (&Server{DB: db}).flowHousekeeping(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() (id int64) {
		t.Helper()
		if err := db.Raw("INSERT INTO go_automation_flow_run(flow_id,version,actor_id,trigger,agent_id,current_node,status) VALUES(1,1,29,'manual','agent-visible','start','pending') RETURNING id").Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	active := newRun()
	first, second := pending(), pending()
	housekeep()
	checkStatus(first, "pending")
	exec("UPDATE go_automation_flow_run SET status='succeeded' WHERE id=?", active)
	late := newRun()
	checkStatus(late, "pending")
	housekeep()
	checkStatus(first, "queued")
	checkStatus(second, "pending")
	checkStatus(late, "pending")
	exec("UPDATE go_automation_flow_run SET status='paused',updated_at=now()-interval '25 hours' WHERE id=?", first)
	exec("UPDATE go_automation_flow_run SET created_at=now()-interval '25 hours' WHERE id=?", second)
	housekeep()
	checkStatus(first, "aborted")
	checkStatus(second, "suspended")
	checkStatus(late, "queued")
	exec("UPDATE go_automation_flow_run SET status='aborted' WHERE id=?", late)

	// Non-device steps run while the device is offline; an unconfirmed manual task times out via the error port.
	manual, _ := json.Marshal(FlowGraph{1, []FlowNode{{"start", "start", map[string]any{"trigger": "manual"}}, {"task", "manual_task", map[string]any{"task_id": 1}}}, []FlowEdge{{"start", "success", "task"}}})
	exec("INSERT INTO go_automation_flow(id,owner_id,name,graph,version,agent_ids) VALUES(2,29,'Manual',?::jsonb,1,?::jsonb)", string(manual), targets)
	exec(`CREATE TABLE autotasks_automatedtask(id bigint PRIMARY KEY,name text,agent_id bigint,policy_id bigint,actions jsonb DEFAULT '[{"type":"cmd","shell":"cmd","command":"ver","timeout":10}]')`)
	exec("INSERT INTO autotasks_automatedtask(id,name,agent_id) VALUES(1,'Diagnose',21)")
	manualGraph, _ := parseFlowGraph(manual)
	snapshots, err := flowCheckSnapshots(db, []string{"agent-visible"}, manualGraph)
	if err != nil {
		t.Fatal(err)
	}
	pinned, _ := json.Marshal(snapshots)
	exec("INSERT INTO go_automation_flow_version(flow_id,version,graph,agent_ids,publisher_id,check_snapshots) VALUES(2,1,?::jsonb,?::jsonb,29,?::jsonb)", string(manual), targets, string(pinned))
	task, err := flowEnqueue(db, 2, 1, 29, "manual", "", "agent-visible", "start", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE agents_agent SET last_seen=now()-interval '1 hour' WHERE agent_id='agent-visible'")
	process(true)
	process(true)
	checkStatus(task, "waiting")
	var later bool
	if err := db.Raw("SELECT due_at>now()+interval '23 hours' AND due_at<'infinity' FROM go_automation_flow_run WHERE id=?", task).Scan(&later).Error; err != nil || !later {
		t.Fatalf("manual task due_at not bounded: %v", err)
	}
	exec("UPDATE go_automation_flow_run SET due_at=now() WHERE id=?", task)
	process(true)
	checkStatus(task, "failed")
	var message string
	if err := db.Table("go_automation_flow_step").Select("message").Where("run_id=? AND node_id='task' AND status='failed'", task).Scan(&message).Error; err != nil || message != "Technikerschritt wurde nicht innerhalb von 24 Stunden bestätigt." {
		t.Fatalf("manual step message %q: %v", message, err)
	}
	w := flowWork{AgentID: "agent-visible", Trigger: "manual", PublisherID: 29, ActorID: 29, Scope: json.RawMessage(targets), Graph: manual}
	for _, device := range []bool{false, true} {
		reason, err := flowStillAuthorized(db, w, FlowGraph{}, nil, device)
		if err != nil || (reason != "") != device {
			t.Fatalf("device step %v offline: reason %q err %v", device, reason, err)
		}
	}
}
