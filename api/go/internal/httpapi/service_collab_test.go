package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestParseMentions(t *testing.T) {
	got := parseMentions("@Anna bitte prüfen, cc @j.mueller. Mail an a@b.de und (@anna) [@max-1]")
	if want := []string{"anna", "j.mueller", "max-1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	if parseMentions("kein@mention und E-Mail x@y.z") != nil {
		t.Fatal("addresses are no mentions")
	}
}

// Runs after testServiceWatchPostgres: client 1 has sites 1 and 2.
func testServiceCollabPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	scan := func(dst any, query string, args ...any) {
		t.Helper()
		if err := tx.Raw(query, args...).Scan(dst).Error; err != nil {
			t.Fatal(err)
		}
	}
	user := func(name string) int64 {
		t.Helper()
		var id int64
		scan(&id, `INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
		VALUES ('',true,?,'Vor','Name',?,false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false) RETURNING id`, name, name+"@example.test")
		return id
	}
	anna, max := user("collab-anna"), user("collab.max")
	var ticket int64
	scan(&ticket, `INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author) VALUES('tickets',2,'Collab','Body','open','normal','test') RETURNING id`)

	s := &Server{DB: tx}
	as := func(id int64, name string) *fiber.App {
		app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		app.Use(func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{User: accounts.User{ID: id, Username: name, IsSuperuser: true}})
			return c.Next()
		})
		app.Post("/w/:kind/:pk/comments/", s.serviceAddComment)
		app.Post("/w/:kind/:pk/presence/", s.servicePresence)
		app.Get("/w/:kind/:pk/", s.serviceDetail)
		app.Get("/mentions/", s.serviceMentions)
		return app
	}
	call := func(app *fiber.App, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, out)
		}
		return string(out)
	}
	annaApp, maxApp := as(anna, "collab-anna"), as(max, "collab.max")
	base := fmt.Sprintf("/w/tickets/%d/", ticket)

	// Mention: Max gets a mention and becomes watcher; self, unknown names ignored.
	call(annaApp, "POST", base+"comments/", `{"body":"@collab.max bitte übernehmen, @collab-anna @niemand"}`, 201)
	var n int64
	scan(&n, "SELECT count(*) FROM go_service_mention WHERE record_id=?", ticket)
	if n != 1 {
		t.Fatalf("mentions: %d", n)
	}
	scan(&n, "SELECT count(*) FROM go_service_watcher WHERE record_id=? AND user_id=?", ticket, max)
	if n != 1 {
		t.Fatal("mentioned user is no watcher")
	}
	if out := call(maxApp, "GET", "/mentions/", "", 200); !strings.Contains(out, `"title":"Collab"`) || !strings.Contains(out, `"actor":"collab-anna"`) {
		t.Fatalf("mentions list: %s", out)
	}

	// Presence: Anna types, Max views and sees her; viewing clears his mention.
	call(annaApp, "POST", base+"presence/", `{"mode":"typing"}`, 200)
	var p servicePresenceResult
	if err := json.Unmarshal([]byte(call(maxApp, "POST", base+"presence/", `{"mode":"viewing"}`, 200)), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Others) != 1 || p.Others[0].Name != "collab-anna" || p.Others[0].Mode != "typing" || p.LastCommentID == 0 {
		t.Fatalf("presence: %+v", p)
	}
	if out := call(maxApp, "GET", "/mentions/", "", 200); strings.Contains(out, "Collab") {
		t.Fatalf("viewing did not mark seen: %s", out)
	}
	call(annaApp, "POST", base+"presence/", `{"mode":"left"}`, 204)
	call(maxApp, "POST", base+"presence/", `{"mode":"bogus"}`, 400)
	if err := json.Unmarshal([]byte(call(maxApp, "POST", base+"presence/", `{"mode":"viewing"}`, 200)), &p); err != nil || len(p.Others) != 0 {
		t.Fatalf("left still present: %+v %v", p, err)
	}

	// Sensor context: a sensor ticket shows its current reading.
	var agent struct{ ID, SiteID int64 }
	scan(&agent, "SELECT id,site_id FROM agents_agent ORDER BY id LIMIT 1")
	if agent.ID == 0 {
		t.Fatal("fixtures have no agent")
	}
	agentPK := agent.ID
	exec("UPDATE go_service_record SET agent_id=?,site_id=? WHERE id=?", agentPK, agent.SiteID, ticket)
	exec(`INSERT INTO go_service_rmm_ticket(alert_id,record_id,sensor,subject,metric) VALUES(990001,?,'certificates','My/rds.example','days_left')`, ticket)
	exec(`INSERT INTO qdt_sensor_latest(agent_id,sensor,subject,metric,value,unit,state,agent_state,message,attrs,updated_at,state_since)
 VALUES(?,'certificates','My/rds.example','days_left',5,'count','critical','critical','noch 5 Tage','{"issuer":"R11"}',now(),now())`, agentPK)
	if out := call(maxApp, "GET", base, "", 200); !strings.Contains(out, `"sensor_context":[{`) || !strings.Contains(out, `"issuer":"R11"`) || !strings.Contains(out, `"state":"critical"`) {
		t.Fatalf("sensor context: %s", out)
	}
}
