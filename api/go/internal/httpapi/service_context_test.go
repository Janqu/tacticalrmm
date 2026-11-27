package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func testServiceRMMContextPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(31,'Context customer',false,'{}'),(32,'Other context',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(31,'Visible context',31,false,'{}'),(32,'Hidden context',31,false,'{}'),(33,'Other context',32,false,'{}')`)
	role := accounts.Role{Name: "Context scope", CanManageSites: true, CanListSites: true, CanListAgents: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,31)`, role.ID)
	for _, site := range []int{31, 32} {
		exec(`INSERT INTO agents_agent(agent_id,hostname,site_id,monitoring_type,description,mesh_node_id,goarch,plat,version,last_seen,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
 VALUES(?,?,?,'workstation','','','amd64','linux','1.0.0',now(),false,false,false,4,30,120,false,false,false,false,'use_global','')`, fmt.Sprintf("context-agent-%d", site), fmt.Sprintf("Context PC %d", site), site)
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 1001, Username: "context tester", IsSuperuser: true}}
		if c.Get("Authorization") != "admin" {
			p.User.IsSuperuser = false
			p.Role = &role
		}
		if c.Get("Authorization") == "noagents" {
			r := role
			r.CanListAgents = false
			p.Role = &r
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/context/", serviceReadPermission, s.serviceContext)
	app.Get("/desk/:kind/", serviceReadPermission, s.serviceList)
	app.Get("/desk/:kind/:pk/", serviceReadPermission, s.serviceDetail)
	app.Post("/desk/:kind/", inventoryWritePermission, s.serviceSave)
	call := func(method, path, body, actor string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", actor)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): %d want %d: %s", method, path, actor, res.StatusCode, want, b)
		}
		return b
	}
	var visible serviceRMMContext
	if err := json.Unmarshal(call("GET", "/context/?agent=context-agent-31", "", "limited", 200), &visible); err != nil {
		t.Fatal(err)
	}
	if visible.SiteID != 31 || visible.ClientID != 31 || visible.AgentPK < 1 || visible.Hostname != "Context PC 31" {
		t.Fatalf("context: %+v", visible)
	}
	var client serviceRMMContext
	json.Unmarshal(call("GET", "/context/?client=31", "", "limited", 200), &client)
	if client.SiteID != 0 || client.SiteName != "" || client.AgentPK != 0 || client.ClientID != 31 {
		t.Fatalf("customer preselected arbitrary site: %+v", client)
	}
	for _, query := range []string{"site=32", "client=32", "agent=context-agent-32", "agent=missing", "client=32&agent=context-agent-31", "site=32&agent=context-agent-31"} {
		call("GET", "/context/?"+query, "", "limited", 404)
	}
	for _, query := range []string{"", "site=oops", "client=0", "agent=" + strings.Repeat("a", 256)} {
		call("GET", "/context/?"+query, "", "limited", 400)
	}
	call("GET", "/context/?agent=context-agent-31", "", "noagents", 403)
	var tickets []serviceRecord
	for _, item := range []struct {
		site  int
		agent any
	}{{31, visible.AgentPK}, {31, nil}, {32, nil}, {33, nil}} {
		payload, _ := json.Marshal(map[string]any{"site_id": item.site, "agent_id": item.agent, "title": "rmm-context fixture", "body": "context body", "status": "open", "priority": "normal"})
		var r serviceRecord
		json.Unmarshal(call("POST", "/desk/tickets/", string(payload), "admin", 201), &r)
		tickets = append(tickets, r)
	}
	for _, item := range []struct {
		query, actor string
		count        int
	}{{"client=31", "admin", 3}, {"client=31", "limited", 2}, {"site=31", "limited", 2}, {"agent=context-agent-31", "limited", 1}, {"client=32", "admin", 1}, {"client=32", "limited", 0}} {
		raw := call("GET", "/desk/tickets/?search=rmm-context&"+item.query, "", item.actor, 200)
		var list struct {
			Results []serviceRecord   `json:"results"`
			Counts  serviceViewCounts `json:"counts"`
		}
		json.Unmarshal(raw, &list)
		if len(list.Results) != item.count || list.Counts.Total != int64(item.count) {
			t.Fatalf("scope %s %s: %s", item.query, item.actor, raw)
		}
	}
	call("GET", "/desk/tickets/?agent=context-agent-32", "", "limited", 404)
	call("GET", "/desk/tickets/?client=bad", "", "limited", 400)
	call("GET", "/desk/tickets/?agent=context-agent-31", "", "noagents", 403)
	path := fmt.Sprintf("/desk/tickets/%d/", tickets[0].ID)
	raw := call("GET", path+"?agent=context-agent-31", "", "limited", 200)
	var detail struct {
		Device *serviceRMMContext `json:"device"`
	}
	json.Unmarshal(raw, &detail)
	if detail.Device == nil || detail.Device.AgentRef != "context-agent-31" {
		t.Fatalf("device link: %s", raw)
	}
	json.Unmarshal(call("GET", path, "", "noagents", 200), &detail)
	if detail.Device != nil {
		t.Fatal("agent information exposed without agent read permission")
	}
	call("GET", path+"?client=32", "", "admin", 404)
	call("GET", fmt.Sprintf("/desk/tickets/%d/?agent=context-agent-31", tickets[1].ID), "", "limited", 404)
}
