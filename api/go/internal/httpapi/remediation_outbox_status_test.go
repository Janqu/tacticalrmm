package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func TestRemediationOutboxMetadataValidation(t *testing.T) {
	base := remediationOutboxSnapshot{AgentID: "agent", Entries: []remediationOutboxSummary{{DispatchID: 1, TaskID: 2, Phase: "blocked", Revision: 3, RetryKind: "completion"}}}
	if err := validateRemediationOutbox(&base, "agent"); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*remediationOutboxSnapshot){
		func(s *remediationOutboxSnapshot) { s.AgentID = "foreign" },
		func(s *remediationOutboxSnapshot) { s.Entries[0].Phase = "bogus" },
		func(s *remediationOutboxSnapshot) { s.Entries[0].Revision = -1 },
		func(s *remediationOutboxSnapshot) { s.Entries[0].RetryKind = "runtask" },
		func(s *remediationOutboxSnapshot) { s.Entries[0].Phase = "checking" },
		func(s *remediationOutboxSnapshot) { s.Entries = append(s.Entries, s.Entries[0]) },
		func(s *remediationOutboxSnapshot) { s.Entries[0].LastError = strings.Repeat("x", 513) },
	} {
		bad := base
		bad.Entries = append([]remediationOutboxSummary{}, base.Entries...)
		change(&bad)
		if validateRemediationOutbox(&bad, "agent") == nil {
			t.Fatal("invalid outbox metadata accepted", bad)
		}
	}
}

func TestRemediationOutboxOverviewPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"005_task_dispatch.sql", "054_remediation_confirmation.sql", "056_remediation_outbox.sql", "057_remediation_outbox_status.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	addJobAgent(t, db, 1, "linux", "amd64", "1", time.Now())
	addJobAgent(t, db, 2, "linux", "amd64", "1", time.Now())
	exec(`INSERT INTO clients_client(id,name) VALUES(2,'Foreign');INSERT INTO clients_site(id,name,client_id) VALUES(2,'Foreign',2);UPDATE agents_agent SET site_id=2 WHERE id=2;
 INSERT INTO accounts_role(id,name) VALUES(1,'Scoped');INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(1,1);
 INSERT INTO checks_check(id,agent_id,check_type) VALUES(1,1,'ping'),(2,2,'ping');
 INSERT INTO autotasks_automatedtask(id,agent_id,name) VALUES(1,1,'Repair local'),(2,2,'Foreign repair');
 INSERT INTO qdt_task_dispatch(id,agent_id,task_id,check_id,episode_key,execution_protocol) VALUES(1,1,1,1,'one',1),(2,2,2,2,'two',1);`)
	exec("UPDATE agents_agent SET agent_id=? WHERE id=1", "outbox-visible-agent-0000001")
	exec("UPDATE agents_agent SET agent_id=? WHERE id=2", "outbox-foreign-agent-0000002")
	role := &accounts.Role{ID: 1, CanListAutotasks: true}
	user := accounts.User{Username: "operator"}
	who := int64(1)
	s := &Server{DB: db, Auth: accounts.Authenticator{DB: db}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{Role: role, User: user})
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &who})
		return c.Next()
	})
	app.Get("/operations/remediation-outbox/", s.listRemediationOutbox)
	app.Post("/agents/:agent_id/remediation-outbox/:pk/refresh/", s.refreshRemediationOutbox)
	app.Post("/agents/:agent_id/remediation-outbox/:pk/retry/", s.retryRemediationOutbox)
	app.Patch("/api/v3/:agentid/remediation-outbox/", s.receiveRemediationOutbox)
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return data
	}
	meta := remediationOutboxSummary{DispatchID: 1, TaskID: 1, Phase: "blocked", Revision: 4, RetryKind: "completion", LastError: "HTTP 409; report retained."}
	snapshot := remediationOutboxSnapshot{AgentID: "outbox-visible-agent-0000001", Entries: []remediationOutboxSummary{meta}}
	raw, _ := json.Marshal(snapshot)
	// Unknown payload fields are projected away and never stored or exposed.
	poison := strings.Replace(string(raw), `"phase":"blocked"`, `"phase":"blocked","stdout":"DO_NOT_EXPOSE","token":"DO_NOT_EXPOSE"`, 1)
	call("PATCH", "/api/v3/outbox-visible-agent-0000001/remediation-outbox/", poison, 200)
	call("PATCH", "/api/v3/outbox-foreign-agent-0000002/remediation-outbox/", string(raw), 404)
	foreign := snapshot
	foreign.AgentID = "outbox-foreign-agent-0000002"
	foreign.Entries = []remediationOutboxSummary{{DispatchID: 2, TaskID: 2, Phase: "blocked", Revision: 1, RetryKind: "verification"}}
	if err := storeRemediationOutbox(db, 2, foreign); err != nil {
		t.Fatal(err)
	}
	data := call("GET", "/operations/remediation-outbox/", "", 200)
	if strings.Contains(string(data), "DO_NOT_EXPOSE") || strings.Contains(string(data), "Foreign repair") || strings.Contains(string(data), "outbox-foreign-agent-0000002") {
		t.Fatal("outbox overview leaked data", string(data))
	}
	if !strings.Contains(string(data), `"can_retry":false`) || !strings.Contains(string(data), "Repair local") {
		t.Fatal(string(data))
	}
	call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/retry/", `{"revision":4}`, 403)
	call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/999/refresh/", `{}`, 404)
	role.CanManageAutotasks = true
	call("POST", "/agents/outbox-foreign-agent-0000002/remediation-outbox/2/retry/", `{"revision":1}`, 403)
	call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/retry/", `{"revision":3}`, 409)
	exec("UPDATE go_remediation_outbox_status SET seen_at=now()-interval '5 minutes' WHERE agent_id=1")
	call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/retry/", `{"revision":4}`, 409)
	if !strings.Contains(string(call("GET", "/operations/remediation-outbox/", "", 200)), `"stale":true`) {
		t.Fatal("old snapshot presented as fresh")
	}
	// A real local NATS request/reply verifies that only the dedicated replay command is sent.
	broker := fakeBroker(t)
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	messages := make(chan map[string]any, 8)
	if _, err := nc.Subscribe("outbox-visible-agent-0000001", func(msg *nats.Msg) {
		var payload map[string]any
		if codec.NewDecoderBytes(msg.Data, msgpackHandle()).Decode(&payload) != nil {
			return
		}
		messages <- payload
		returned := meta
		if payload["func"] == "remediation_outbox_retry" {
			returned.Phase = "check"
			returned.Revision = 5
			returned.RetryKind = ""
		}
		var reply []byte
		_ = codec.NewEncoderBytes(&reply, msgpackHandle()).Encode(map[string]any{"status": 200, "snapshot": remediationOutboxSnapshot{AgentID: "outbox-visible-agent-0000001", Entries: []remediationOutboxSummary{returned}}})
		_ = msg.Respond(reply)
	}); err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	s.NATS = &agentbus.Client{URL: broker}
	call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/refresh/", `{}`, 200)
	first := <-messages
	if first["func"] != "remediation_outbox_status" {
		t.Fatal(first)
	}
	call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/retry/", `{"revision":4}`, 200)
	second := <-messages
	if second["func"] != "remediation_outbox_retry" || checkResultInt(second["taskpk"]) != 1 {
		t.Fatal("wrong native command", second)
	}
	inner, _ := second["payload"].(map[string]any)
	if inner["dispatch_id"] != "1" || inner["revision"] != "4" {
		t.Fatal("missing immutable replay selection", second)
	}
	var audits int64
	if err := db.Table("logs_auditlog").Where("object_type='remediation_outbox'").Count(&audits).Error; err != nil || audits != 1 {
		t.Fatal("missing replay audit", audits, err)
	}
	// Older periodic reports must not reset the observed journal revision.
	call("PATCH", "/api/v3/outbox-visible-agent-0000001/remediation-outbox/", string(raw), 200)
	if !strings.Contains(string(call("GET", "/operations/remediation-outbox/", "", 200)), `"revision":5`) {
		t.Fatal("stale metadata overwrote a newer replay result")
	}
	call("GET", "/operations/remediation-outbox/?phase=bad", "", 400)
	if !strings.Contains(string(call("GET", "/operations/remediation-outbox/?q=remediation-1", "", 200)), "Repair local") {
		t.Fatal("dispatch search failed")
	}
	for _, u := range []accounts.User{{IsSuperuser: true, IsInstallerUser: true}, {IsSuperuser: true, AgentID: new(int64)}} {
		user = u
		call("GET", "/operations/remediation-outbox/", "", 403)
		call("POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/retry/", `{"revision":5}`, 403)
	}
	guarded := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerRemediationOutbox(guarded)
	for _, pair := range [][2]string{{"GET", "/operations/remediation-outbox/"}, {"POST", "/agents/outbox-visible-agent-0000001/remediation-outbox/1/retry/"}, {"PATCH", "/api/v3/outbox-visible-agent-0000001/remediation-outbox/"}} {
		res, err := guarded.Test(httptest.NewRequest(pair[0], pair[1], nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(pair, res.StatusCode)
		}
	}
}
