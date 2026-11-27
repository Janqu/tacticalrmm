package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestServiceWorkflowValidation(t *testing.T) {
	due := time.Date(2030, 1, 2, 12, 30, 0, 0, time.FixedZone("local", 3600))
	r := serviceRecord{Kind: "tickets", Team: " Support ", Tags: json.RawMessage(`[" VPN ","vpn","Störung"]`), DueAt: &due}
	if err := validateServiceWorkflow(&r); err != nil {
		t.Fatal(err)
	}
	if r.Team != "Support" || string(r.Tags) != `["vpn","störung"]` || r.TicketType != "question" || r.DueAt.Location() != time.UTC {
		t.Fatalf("not normalized: %+v", r)
	}
	badID := int64(0)
	badDate := time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, bad := range []serviceRecord{
		{Team: strings.Repeat("ü", 81)}, {Team: "a\nb"}, {AssigneeID: &badID}, {TicketType: "unknown"},
		{Tags: json.RawMessage(`{}`)}, {Tags: json.RawMessage(`[12]`)}, {Tags: json.RawMessage(`["a b"]`)},
		{Tags: json.RawMessage(`["<script>"]`)}, {Tags: json.RawMessage(`["` + strings.Repeat("x", 41) + `"]`)}, {DueAt: &badDate},
		{Tags: json.RawMessage(`["` + strings.Repeat(`a","`, 20) + `a"]`)},
	} {
		if validateServiceWorkflow(&bad) == nil {
			t.Fatalf("accepted invalid workflow: %+v", bad)
		}
	}
	r.Kind = "articles"
	if err := validateServiceWorkflow(&r); err != nil || r.Team != "" || r.DueAt != nil || string(r.Tags) != `["vpn","störung"]` {
		t.Fatalf("article workflow: %+v %v", r, err)
	}
}

func testServiceWorkflowPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	role := accounts.Role{Name: "Workflow limited", CanManageSites: true, CanListSites: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)`, role.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO accounts_user(id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
 SELECT id,'',id=1001,'workflow-'||id,'','','',true,now(),id<>1003,false,false,false,'','',50,'',20,'','','','','',false,id=1004,CASE WHEN id=1002 THEN ?::integer ELSE NULL END FROM generate_series(1001,1004) id`, role.ID).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 1001, Username: "workflow-1001", IsSuperuser: true}}
		if c.Get("Authorization") == "limited" {
			p.User.ID = 1002
			p.User.Username = "workflow-1002"
			p.User.IsSuperuser = false
			p.Role = &role
		}
		if c.Get("Authorization") == "readonly" {
			p.User.IsSuperuser = false
			p.Role = &accounts.Role{CanListSites: true}
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/assignees/", inventoryWritePermission, s.serviceAssignees)
	app.Get("/desk/:kind/", serviceReadPermission, s.serviceList)
	app.Post("/desk/:kind/", inventoryWritePermission, s.serviceSave)
	app.Put("/desk/:kind/:pk/", inventoryWritePermission, s.serviceSave)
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
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, b)
		}
		return b
	}
	choices := string(call("GET", "/assignees/?site=1", "", "limited", 200))
	if !strings.Contains(choices, "workflow-1001") || !strings.Contains(choices, "workflow-1002") || strings.Contains(choices, "workflow-1003") || strings.Contains(choices, "workflow-1004") {
		t.Fatal(choices)
	}
	choices = string(call("GET", "/assignees/?site=2", "", "admin", 200))
	if strings.Contains(choices, "workflow-1002") {
		t.Fatal("assignee site scope leaked: " + choices)
	}
	call("GET", "/assignees/?site=2", "", "limited", 404)
	call("GET", "/assignees/?site=1", "", "readonly", 403)
	call("GET", "/assignees/?site=0", "", "admin", 400)
	create := func(site int, status, priority string, assignee any, due any) serviceRecord {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"site_id": site, "title": "workflow fixture", "body": "workflow details", "status": status, "priority": priority, "assignee_id": assignee, "assignee_name": "spoof", "team": " Support ", "ticket_type": "incident", "tags": []string{" VPN ", "vpn"}, "due_at": due})
		var r serviceRecord
		if err := json.Unmarshal(call("POST", "/desk/tickets/", string(payload), "admin", 201), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	past := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	mine := create(1, "open", "high", 1002, past)
	create(1, "closed", "normal", 1002, past)
	create(1, "waiting", "urgent", nil, nil)
	create(2, "open", "urgent", 1001, past)
	if mine.AssigneeName != "workflow-1002" || mine.Team != "Support" || string(mine.Tags) != `["vpn"]` || mine.DueAt == nil || !mine.DueAt.Equal(past) {
		t.Fatalf("save: %+v", mine)
	}
	for _, query := range []string{"view=mine", "view=overdue", "view=unassigned", "view=closed", "view=active", "view=all&priority=high&team=Support&tag=VPN", "view=all&sort=due", "view=all&sort=priority"} {
		b := call("GET", "/desk/tickets/?search=workflow&"+query, "", "limited", 200)
		var list struct {
			Results []serviceRecord   `json:"results"`
			Counts  serviceViewCounts `json:"counts"`
		}
		if err := json.Unmarshal(b, &list); err != nil {
			t.Fatal(err)
		}
		filtered := strings.Contains(query, "priority=high")
		if (!filtered && (list.Counts.Total != 3 || list.Counts.Active != 2 || list.Counts.Mine != 1 || list.Counts.Unassigned != 1 || list.Counts.Overdue != 1 || list.Counts.Closed != 1)) || (filtered && list.Counts.Total != 1) {
			t.Fatalf("counts %s: %s", query, b)
		}
		for _, r := range list.Results {
			if r.SiteID != 1 {
				t.Fatalf("site leak: %s", b)
			}
		}
		want := 1
		if strings.HasPrefix(query, "view=active") {
			want = 2
		}
		if strings.HasPrefix(query, "view=all&sort=") {
			want = 3
		}
		if len(list.Results) != want {
			t.Fatalf("view %s: %s", query, b)
		}
		if query == "view=mine" && (list.Results[0].ID != mine.ID || list.Results[0].AssigneeName != "workflow-1002") {
			t.Fatalf("mine projection: %s", b)
		}
		if query == "view=all&sort=priority" && list.Results[0].Priority != "urgent" {
			t.Fatalf("sort: %s", b)
		}
	}
	for _, query := range []string{"view=bad", "sort=bad", "priority=bad", "tag=a%20b", "status=bad"} {
		call("GET", "/desk/tickets/?"+query, "", "limited", 400)
	}
	payload, _ := json.Marshal(map[string]any{"site_id": 2, "title": "workflow invalid", "body": "details", "status": "open", "priority": "normal", "assignee_id": 1002})
	call("POST", "/desk/tickets/", string(payload), "admin", 400)
	for _, id := range []int{1003, 1004, 999999} {
		call("POST", "/desk/tickets/", strings.Replace(string(payload), `"assignee_id":1002`, fmt.Sprintf(`"assignee_id":%d`, id), 1), "admin", 400)
	}
	path := fmt.Sprintf("/desk/tickets/%d/", mine.ID)
	mine.AssigneeID = nil
	mine.Team = ""
	mine.Tags = json.RawMessage(`[]`)
	mine.DueAt = nil
	mine.ExpectedVersion = mine.Version
	payload, _ = json.Marshal(mine)
	var cleared serviceRecord
	if err := json.Unmarshal(call("PUT", path, string(payload), "limited", 200), &cleared); err != nil {
		t.Fatal(err)
	}
	call("PUT", path, string(payload), "limited", 409)
	var stored serviceRecord
	if err := tx.Table("go_service_record").First(&stored, mine.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.AssigneeID != nil || stored.DueAt != nil || stored.Team != "" || string(stored.Tags) != "[]" || cleared.Version != 2 {
		t.Fatalf("clear: %+v", stored)
	}
}
