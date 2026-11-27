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
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestOperationPermissions(t *testing.T) {
	installer := &accounts.Principal{User: accounts.User{IsSuperuser: true, IsInstallerUser: true}}
	if operationAllowed(installer, "restore") {
		t.Fatal("installer allowed")
	}
	id := int64(1)
	machine := &accounts.Principal{User: accounts.User{IsSuperuser: true, AgentID: &id}}
	if operationAllowed(machine, "update") {
		t.Fatal("agent identity allowed")
	}
	for _, tc := range []struct {
		role accounts.Role
		kind string
		want bool
	}{
		{accounts.Role{}, "restore", false},
		{accounts.Role{CanRestoreBackups: true}, "restore", true},
		{accounts.Role{CanUpdateAgents: true}, "update", false},
		{accounts.Role{CanListPendingactions: true}, "update", false},
		{accounts.Role{CanListPendingactions: true, CanUpdateAgents: true}, "update", true},
		{accounts.Role{CanManagePendingactions: true, CanManageSoftware: true}, "software", true},
		{accounts.Role{CanManageSoftware: true}, "software", false},
		{accounts.Role{}, "remediation", false},
		{accounts.Role{CanListPendingactions: true}, "remediation", false},
		{accounts.Role{CanListAutotasks: true}, "remediation", true},
		{accounts.Role{CanManageAutotasks: true}, "remediation", true},
	} {
		if got := operationAllowed(&accounts.Principal{Role: &tc.role}, tc.kind); got != tc.want {
			t.Fatalf("%s: %v", tc.kind, got)
		}
	}
	o := operation{Kind: "restore", SourceID: 42, Status: "running", Deadline: time.Now().Add(-time.Second)}
	finishOperation(&o, time.Now())
	if !o.Overdue || o.ID != "restore-42" {
		t.Fatal(o)
	}
	o.Status = "success"
	finishOperation(&o, time.Now())
	if o.Overdue {
		t.Fatal(o)
	}
}

func TestOperationsSecurityPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	addJobAgent(t, db, 1, "windows", "amd64", "1", time.Now())
	addJobAgent(t, db, 2, "windows", "amd64", "1", time.Now())
	exec(`INSERT INTO clients_client(id,name) VALUES(2,'Foreign'); INSERT INTO clients_site(id,name,client_id) VALUES(2,'Foreign',2); UPDATE agents_agent SET site_id=2 WHERE id=2;
 CREATE TABLE qdt_backup_profile(id bigint PRIMARY KEY,site_id bigint); INSERT INTO qdt_backup_profile VALUES(1,1),(2,2);
 CREATE TABLE qdt_backup_run(id bigint PRIMARY KEY,profile_id bigint); INSERT INTO qdt_backup_run VALUES(1,1),(2,2);
 INSERT INTO accounts_role(id,name) VALUES(1,'restricted'); INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(1,1);`)
	for _, path := range []string{"../../migrations/017_backup_restores.sql", "../../migrations/026_backup_verification.sql", "../../deploy/central-operations.sql"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	exec(`INSERT INTO qdt_backup_restore(id,run_id,agent_id) VALUES(10,1,1),(11,1,2),(12,2,1);
 INSERT INTO logs_pendingaction(id,agent_id,action_type,status,entry_time,details) VALUES(20,1,'agentupdate','pending',now(),'{"version":"2","secret":"DO_NOT_EXPOSE"}'),(21,2,'agentupdate','pending',now(),'{}');`)
	s := &Server{DB: db, Auth: accounts.Authenticator{DB: db}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	// Exercise registered authentication before testing scoped handlers.
	guarded := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerOperations(guarded)
	for _, pair := range [][2]string{{"GET", "/operations/"}, {"GET", "/operations/restore/10/"}, {"POST", "/operations/restore/10/cancel/"}} {
		res, err := guarded.Test(httptest.NewRequest(pair[0], pair[1], nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("anonymous %v: %d", pair, res.StatusCode)
		}
	}
	role := &accounts.Role{ID: 1, CanRestoreBackups: true, CanListPendingactions: true, CanUpdateAgents: true, CanManagePendingactions: true}
	var who int64 = 1
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{Role: role})
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &who})
		return c.Next()
	})
	app.Get("/operations/", s.readOperations)
	app.Get("/operations/:kind/:pk/", s.readOperations)
	app.Post("/cancel/:pk/", require("can_restore_backups"), s.backupRestoreCancel)
	app.Post("/callback/:pk/", s.backupRestoreUpdate)
	app.Delete("/pending/:pk/", s.deletePendingAction)
	call := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return string(data)
	}
	data := call("GET", "/operations/", "", 200)
	if strings.Contains(data, "DO_NOT_EXPOSE") || strings.Contains(data, "restore-11") || strings.Contains(data, "restore-12") || strings.Contains(data, "update-21") {
		t.Fatal(data)
	}
	for _, path := range []string{"/operations/restore/11/", "/operations/restore/12/", "/operations/update/21/", "/operations/restore/0/"} {
		call("GET", path, "", 404)
	}
	for _, path := range []string{"/operations/?kind=invalid", "/operations/?limit=201", "/operations/?limit=-1"} {
		call("GET", path, "", 400)
	}
	role.CanRestoreBackups = false
	call("GET", "/operations/?kind=restore", "", 403)
	call("POST", "/cancel/10/", "", 403)
	role.CanRestoreBackups = true
	call("POST", "/cancel/11/", "", 404)
	call("POST", "/cancel/12/", "", 404)
	call("DELETE", "/pending/20/", "", 409)
	who = 2
	call("POST", "/callback/10/", `{"status":"running","start":true}`, 404)
	who = 1
	call("POST", "/callback/10/", `{"status":"running","start":true}`, 200)
	call("POST", "/callback/10/", `{"status":"running","start":true}`, 409)
	call("POST", "/callback/10/", `{"status":"running","files":2,"bytes_restored":10}`, 200)
	call("POST", "/callback/10/", `{"status":"running","files":1,"bytes_restored":10}`, 409)
	call("POST", "/callback/10/", `{"status":"running","files":-1}`, 400)
	url, published := taskDispatchPeer(t, false)
	s.NATS = &agentbus.Client{URL: url}
	call("POST", "/cancel/10/", "", 202)
	select {
	case <-published:
	case <-time.After(time.Second):
		t.Fatal("cancel not published")
	}
	call("POST", "/cancel/10/", "", 202)
	select {
	case <-published:
		t.Fatal("duplicate cancel published")
	case <-time.After(30 * time.Millisecond):
	}
	control := call("POST", "/callback/10/", `{"status":"running","files":2,"bytes_restored":10}`, 200)
	if !strings.Contains(control, `"cancel_requested":true`) {
		t.Fatal(control)
	}
	call("POST", "/callback/10/", `{"status":"canceled","files":2,"bytes_restored":10}`, 200)
	call("POST", "/callback/10/", `{"status":"canceled","files":2,"bytes_restored":10}`, 200)
	call("POST", "/callback/10/", `{"status":"success","files":2,"bytes_restored":10}`, 409)
	call("POST", "/cancel/10/", "", 202)
	// Concurrent identical claims serialize on the target row across connections.
	exec("UPDATE qdt_backup_restore SET status='failed' WHERE status IN ('queued','running')")
	var wg sync.WaitGroup
	ids := make(chan int64, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var id int64
			err := db.Transaction(func(tx *gorm.DB) error {
				var err error
				id, _, err = claimRestoreOperation(tx, 1, 1, "restore", backupRestoreRequest{Destination: "/restore"})
				return err
			})
			ids <- id
			errs <- err
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var first int64
	for id := range ids {
		if first == 0 {
			first = id
		}
		if id != first {
			t.Fatalf("duplicate claims: %d %d", first, id)
		}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		_, _, err := claimRestoreOperation(tx, 1, 1, "restore", backupRestoreRequest{Destination: "/different"})
		return err
	})
	if e, ok := err.(*fiber.Error); !ok || e.Code != 409 {
		t.Fatalf("conflicting claim: %v", err)
	}
	var result operation
	if err := json.Unmarshal([]byte(call("GET", fmt.Sprintf("/operations/restore/%d/", first), "", 200)), &result); err != nil {
		t.Fatal(err)
	}
	if result.ID != fmt.Sprintf("restore-%d", first) || !result.CanCancel {
		t.Fatal(result)
	}
}
