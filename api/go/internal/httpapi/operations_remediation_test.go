package httpapi

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestRemediationOperationsPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	addJobAgent(t, db, 1, "linux", "amd64", "1", time.Now())
	addJobAgent(t, db, 2, "linux", "amd64", "1", time.Now())
	exec(`INSERT INTO clients_client(id,name) VALUES(2,'Foreign');
 INSERT INTO clients_site(id,name,client_id) VALUES(2,'Foreign',2);
 UPDATE agents_agent SET site_id=2 WHERE id=2;
 INSERT INTO accounts_role(id,name) VALUES(1,'restricted');
 INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(1,1);
 INSERT INTO checks_check(id,name,check_type) VALUES(1,'Service health','ping');
 INSERT INTO autotasks_automatedtask(id,name,actions) VALUES(1,'Restart service','[{"secret":"DO_NOT_EXPOSE"}]');
 INSERT INTO checks_checkresult(agent_id,assigned_check_id,status,last_run,stdout) VALUES(1,1,'passing',now(),'DO_NOT_EXPOSE'),(2,1,'failing',now(),'FOREIGN_SECRET');`)
	role := &accounts.Role{ID: 1, CanListAutotasks: true}
	user := accounts.User{}
	s := &Server{DB: db, Auth: accounts.Authenticator{DB: db}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{Role: role, User: user})
		return c.Next()
	})
	app.Get("/operations/", s.readOperations)
	app.Get("/operations/:kind/:pk/", s.readOperations)
	call := func(path string, want int) []byte {
		t.Helper()
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s %v", path, res.StatusCode, data, err)
		}
		return data
	}
	// Older deployments without the optional dispatch table still serve operations.
	call("/operations/?kind=remediation", 200)
	call("/operations/remediation/1/", 404)
	migration, err := os.ReadFile("../../migrations/005_task_dispatch.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	confirmation, err := os.ReadFile("../../migrations/054_remediation_confirmation.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(confirmation))
	exec(`INSERT INTO qdt_task_dispatch(id,agent_id,check_id,task_id,episode_key,state,created_at,claimed_at,last_error) VALUES
 (1,1,1,1,'published','published',now()-interval '1 hour',now()-interval '1 hour','Broker accepted; execution unknown.'),
 (2,2,1,1,'foreign','published',now(),now(),'FOREIGN_SECRET'),
 (3,1,1,1,'pending','pending',now()-interval '2 minutes',NULL,''),
 (4,1,1,1,'uncertain','uncertain',now()-interval '1 minute',now()-interval '1 minute','Publication may have occurred.'),
 (5,1,1,1,'cancelled','cancelled',now()-interval '3 minutes',NULL,'Remediation cooldown is active.'),
 (6,1,1,1,'claimed','claimed',now()-interval '4 minutes',now()-interval '4 minutes',''),
 (7,1,1,1,'failed','failed',now()-interval '5 minutes',NULL,'Command was not published.');`)
	data := call("/operations/?kind=remediation", 200)
	if strings.Contains(string(data), "DO_NOT_EXPOSE") || strings.Contains(string(data), "FOREIGN_SECRET") || strings.Contains(string(data), "remediation-2") {
		t.Fatal(string(data))
	}
	var list struct {
		Operations   []operation `json:"operations"`
		PossiblyMore bool        `json:"possibly_more"`
	}
	if err := json.Unmarshal(data, &list); err != nil || len(list.Operations) != 6 {
		t.Fatalf("%s %v", data, err)
	}
	if list.Operations[0].SourceID != 4 {
		t.Fatalf("not sorted newest first: %+v", list.Operations)
	}
	for _, tc := range []struct {
		id, status string
		overdue    bool
	}{
		{"1", "unverified", true}, {"4", "uncertain", false}, {"5", "canceled", false}, {"6", "queued", false}, {"7", "failed", false},
	} {
		var o operation
		if err := json.Unmarshal(call("/operations/remediation/"+tc.id+"/", 200), &o); err != nil {
			t.Fatal(err)
		}
		if o.Status != tc.status || o.Overdue != tc.overdue || o.CanCancel || o.CheckID != 1 || o.TaskID != 1 || o.CheckStatus != "passing" || o.CheckLastRun == nil || !strings.Contains(o.Message, "Restart service") {
			t.Fatalf("%s: %+v", tc.id, o)
		}
	}
	// A currently passing check never proves that the queued command executed.
	limited := call("/operations/?kind=remediation&limit=1", 200)
	if err := json.Unmarshal(limited, &list); err != nil || len(list.Operations) != 1 || !list.PossiblyMore {
		t.Fatalf("limit: %s %v", limited, err)
	}
	call("/operations/remediation/2/", 404)
	call("/operations/remediation/999/", 404)
	user.IsSuperuser = true
	var foreign operation
	if err := json.Unmarshal(call("/operations/remediation/2/", 200), &foreign); err != nil || foreign.CheckStatus != "failing" {
		t.Fatalf("check result must belong to the operation's agent: %+v %v", foreign, err)
	}
	user.IsSuperuser = false
	exec("DELETE FROM checks_checkresult WHERE agent_id=1")
	var unknown operation
	if err := json.Unmarshal(call("/operations/remediation/1/", 200), &unknown); err != nil || unknown.CheckStatus != "" || unknown.CheckLastRun != nil {
		t.Fatalf("missing check result must stay unknown: %+v %v", unknown, err)
	}
	role.CanListAutotasks = false
	call("/operations/?kind=remediation", 403)
	role.CanManageAutotasks = true
	call("/operations/?kind=remediation", 200)
	for _, machine := range []accounts.User{{IsSuperuser: true, IsInstallerUser: true}, {IsSuperuser: true, AgentID: new(int64)}} {
		user = machine
		call("/operations/?kind=remediation", 403)
	}
	guarded := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerOperations(guarded)
	res, err := guarded.Test(httptest.NewRequest("GET", "/operations/?kind=remediation", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("anonymous: %d", res.StatusCode)
	}
}
