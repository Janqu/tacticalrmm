package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Runs after the portal fixtures: client 1 (sites 1, 2) and client 2 (site 3) exist.
func testServiceWatchPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := tx.Raw(query, args...).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	user := func(name string, superuser bool, role *int64) int64 {
		t.Helper()
		var id int64
		if err := tx.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
		VALUES ('',?,?,'','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?) RETURNING id`, superuser, name, role).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	role := accounts.Role{Name: "Watch site 1", CanManageTickets: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)`, role.ID)
	admin, siteOne := user("watch-admin", true, nil), user("watch-site-one", false, &role.ID)
	contacts := []serviceContact{{Email: "watch-requester@example.test", SiteID: 1, ClientID: 1, Enabled: true}, {Email: "watch-cc@example.test", SiteID: 1, ClientID: 1, Enabled: true}, {Email: "watch-foreign@example.test", SiteID: 3, ClientID: 2, Enabled: true}}
	for i := range contacts {
		if err := tx.Table("go_service_contact").Create(&contacts[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	requester, cc, foreign := contacts[0], contacts[1], contacts[2]
	ticket := func(title string) int64 {
		t.Helper()
		var id int64
		if err := tx.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,portal_visible,requester_id,portal_client_id) VALUES('tickets',2,?,'Body','open','normal','test',true,?,1) RETURNING id`, title, requester.ID).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}

	var sent []string
	g := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "test-secret", Mailbox: "support@example.test"}}
	g.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		body, _ := io.ReadAll(req.Body)
		_, text := serviceTestMIME(string(body))
		sent = append(sent, text)
		return serviceTestResponse(202, ""), nil
	})}
	s := &Server{DB: tx, ServiceDesk: ServiceDeskConfig{Graph: g, PortalURL: "https://portal.example.test"}}
	deliver := func() {
		t.Helper()
		sent = nil
		for range 10 {
			processed, err := s.deliverServiceMail(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !processed {
				return
			}
		}
	}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: admin, Username: "watch-admin", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/w/:kind/:pk/watchers/", s.serviceWatcherAdd)
	app.Post("/w/:kind/:pk/comments/", s.serviceAddComment)
	app.Post("/w/tickets/:pk/merge/", s.serviceMerge)
	app.Post("/survey/", s.portalSurvey)
	call := func(method, path, body string, want int) string {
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
	exec("UPDATE go_service_outbound SET state='cancelled' WHERE state='pending'")

	// Watchers: staff need ticket access at the ticket's site (2); contacts must belong to client 1.
	id := ticket("Watched")
	watchers := fmt.Sprintf("/w/tickets/%d/watchers/", id)
	call("POST", watchers, fmt.Sprintf(`{"user_id":%d}`, siteOne), 400)
	call("POST", watchers, fmt.Sprintf(`{"contact_id":%d}`, foreign.ID), 400)
	call("POST", watchers, fmt.Sprintf(`{"user_id":%d,"contact_id":%d}`, admin, cc.ID), 400)
	call("POST", watchers, fmt.Sprintf(`{"user_id":%d}`, admin), 200)
	if list := call("POST", watchers, fmt.Sprintf(`{"contact_id":%d}`, cc.ID), 200); !strings.Contains(list, "watch-admin") || !strings.Contains(list, cc.Email) {
		t.Fatalf("watchers: %s", list)
	}

	// Cc only on the public reply mail; an internal comment produces no customer mail.
	comments := fmt.Sprintf("/w/tickets/%d/comments/", id)
	call("POST", comments, `{"body":"Internal note","public":false}`, 201)
	if n := count("SELECT count(*) FROM go_service_outbound WHERE record_id=? AND state='pending'", id); n != 0 {
		t.Fatalf("internal comment queued customer mail: %d", n)
	}
	call("POST", comments, `{"body":"Public answer","public":true}`, 201)
	deliver()
	if len(sent) != 1 || !strings.Contains(sent[0], `"ccRecipients":[{"emailAddress":{"address":"`+cc.Email+`"}}]`) || !strings.Contains(sent[0], requester.Email) || strings.Contains(sent[0], "Auto-Submitted") {
		t.Fatalf("reply mail: %v", sent)
	}
	// The actor's own public reply queues an event, but the actor is skipped when mailing.
	if n := count("SELECT count(*) FROM go_service_watch_event WHERE record_id=? AND actor='watch-admin'", id); n != 1 {
		t.Fatalf("watch events: %d", n)
	}

	// Survey: disabled by default, then one token per closed ticket, single use, no Cc.
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", id)
	if n := count("SELECT count(*) FROM go_service_csat WHERE record_id=?", id); n != 0 {
		t.Fatal("survey created while disabled")
	}
	exec("UPDATE go_service_record SET status='open' WHERE id=?", id)
	exec("UPDATE go_service_csat_config SET enabled=true")
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", id)
	deliver()
	match := regexp.MustCompile(`survey=([A-Za-z0-9_-]{43})`).FindStringSubmatch(strings.Join(sent, ""))
	if len(sent) != 1 || match == nil || strings.Contains(sent[0], cc.Email) || !strings.Contains(sent[0], "Auto-Submitted: auto-generated") {
		t.Fatalf("survey mail: %v", sent)
	}
	token := match[1]
	if n := count("SELECT count(*) FROM go_service_csat WHERE record_id=? AND token_hash=?", id, serviceSurveyHash(token)); n != 1 {
		t.Fatal("token hash not stored")
	}
	if info := call("POST", "/survey/", `{"token":"`+token+`"}`, 200); !strings.Contains(info, `"title":"Watched"`) || strings.Contains(info, "Public answer") {
		t.Fatalf("survey info: %s", info)
	}
	call("POST", "/survey/", `{"token":"`+token+`","rating":6}`, 400)
	call("POST", "/survey/", `{"token":"`+token+`","rating":4,"comment":"Danke"}`, 200)
	call("POST", "/survey/", `{"token":"`+token+`","rating":1}`, 404)
	if rating, err := serviceRatingFor(tx, id); err != nil || rating == nil || rating.Rating != 4 || rating.Comment != "Danke" {
		t.Fatalf("rating: %+v %v", rating, err)
	}
	// Reopen and close again: still one survey and one rating per ticket.
	exec("UPDATE go_service_record SET status='open' WHERE id=?", id)
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", id)
	if n := count("SELECT count(*) FROM go_service_outbound WHERE record_id=? AND survey", id); n != 1 {
		t.Fatalf("survey queued again: %d", n)
	}

	// Expired tokens are rejected.
	expired := ticket("Expired")
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", expired)
	deliver()
	match = regexp.MustCompile(`survey=([A-Za-z0-9_-]{43})`).FindStringSubmatch(strings.Join(sent, ""))
	if match == nil {
		t.Fatalf("survey mail: %v", sent)
	}
	exec("UPDATE go_service_csat SET expires_at=now()-interval '1 second' WHERE record_id=?", expired)
	call("POST", "/survey/", `{"token":"`+match[1]+`","rating":5}`, 404)

	// A merged ticket is closed as a stub but never surveyed; its watchers follow the target.
	source, target := ticket("Merge source"), ticket("Merge target")
	call("POST", fmt.Sprintf("/w/tickets/%d/watchers/", source), fmt.Sprintf(`{"user_id":%d}`, admin), 200)
	call("POST", fmt.Sprintf("/w/tickets/%d/merge/", source), fmt.Sprintf(`{"target_id":%d,"expected_version":1}`, target), 200)
	if n := count("SELECT count(*) FROM go_service_csat WHERE record_id=?", source); n != 0 {
		t.Fatal("merged ticket surveyed")
	}
	if n := count("SELECT count(*) FROM go_service_watcher WHERE record_id=? AND user_id=?", target, admin); n != 1 {
		t.Fatal("watcher did not follow merge")
	}
	exec("UPDATE go_service_csat_config SET enabled=false")
}
