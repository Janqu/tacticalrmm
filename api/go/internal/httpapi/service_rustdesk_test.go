package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestRustDeskSessionHelpers(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 14, 2, 0, 0, time.UTC)
	for secs, want := range map[int]int{0: 1, 1: 1, 60: 1, 61: 2, 35 * 60: 35, 35*60 + 1: 36} {
		if got := rustDeskSessionMinutes(t0, t0.Add(time.Duration(secs)*time.Second)); got != want {
			t.Fatalf("%ds: %d want %d", secs, got, want)
		}
	}
	cfg := rustDeskSettings{API: "https://rd.example.test/"}
	file := "incoming_123456789_20261201_display_0vp9.webm"
	if got := rustDeskRecordingURL(cfg, &file); got != "https://rd.example.test/?record="+file+"&tab=records" {
		t.Fatal(got)
	}
	for _, bad := range []string{"../x.webm", "a b.webm", "x.webm?y", "x.txt", "javascript:alert(1)//.mp4", "x\n.webm", strings.Repeat("a", 196) + ".mp4"} {
		if got := rustDeskRecordingURL(cfg, &bad); got != "" {
			t.Fatalf("%q accepted: %s", bad, got)
		}
	}
	if rustDeskRecordingURL(rustDeskSettings{API: "http://rd.example.test"}, &file) != "" || rustDeskRecordingURL(cfg, nil) != "" {
		t.Fatal("recording link without https base or file")
	}
}

// Runs inside TestServiceDeskPostgres: client 1 (sites 1, 2) and client 2 (site 3) exist.
func testServiceRustDeskPostgres(t *testing.T, tx *gorm.DB) {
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
	roleFor := func(name string, site int64) accounts.Role {
		t.Helper()
		role := accounts.Role{Name: name, CanManageTickets: true, CanListAgents: true, CanUseMesh: true}
		if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,?)`, role.ID, site)
		return role
	}
	user := func(name string, role int64) int64 {
		t.Helper()
		var id int64
		if err := tx.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
		VALUES ('',false,?,'','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?) RETURNING id`, name, role).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	siteOne, siteThree := roleFor("RustDesk site 1", 1), roleFor("RustDesk site 3", 3)
	tech, foreign := user("rd-tech", siteOne.ID), user("rd-foreign", siteThree.ID)
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
		VALUES(61,'rd-agent-61','RD',1,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'',''),(62,'rd-agent-62','RD2',2,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'','')`)
	exec(`INSERT INTO qdt_rustdesk_device(agent_id,rustdesk_id,status) VALUES('rd-agent-61','123456789','{}'),('rd-agent-62','223456789','{}')`)
	ticket := func(site int64, agent any) int64 {
		t.Helper()
		var id int64
		if err := tx.Raw(`INSERT INTO go_service_record(kind,site_id,agent_id,title,body,status,priority,author,assignee_id) VALUES('tickets',?,?,'RustDesk','Body','open','normal','test',?) RETURNING id`, site, agent, tech).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	withDevice, noDevice, hidden := ticket(1, 61), ticket(1, nil), ticket(2, 62)

	srvSessions := []map[string]any{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/integration/sessions" || r.Header.Get("Authorization") != "Bearer rd-token" || r.URL.Query().Get("since") == "" {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(srvSessions)
	}))
	defer srv.Close()
	previous := rustDeskHTTPClient
	rustDeskHTTPClient = srv.Client()
	defer func() { rustDeskHTTPClient = previous }()
	cfg := rustDeskSettings{Host: "rd.example.test", Key: "pubkey", API: srv.URL, APIToken: "rd-token"}
	raw, _ := json.Marshal(cfg)
	exec(`INSERT INTO qdt_rustdesk_settings(id,config) VALUES(1,?::jsonb) ON CONFLICT(id) DO UPDATE SET config=excluded.config`, string(raw))

	s := &Server{DB: tx}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		role := siteOne
		p := &accounts.Principal{User: accounts.User{ID: tech, Username: "rd-tech"}, Role: &role}
		switch c.Get("Authorization") {
		case "foreign":
			role = siteThree
			p.User = accounts.User{ID: foreign, Username: "rd-foreign"}
		case "no-remote":
			role.CanUseMesh = false
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Post("/rd/:kind/:pk/rustdesk/", serviceRecordWritePermission, require("can_list_agents"), s.serviceRustDeskStart)
	start := func(id int64, actor string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", fmt.Sprintf("/rd/tickets/%d/rustdesk/", id), nil)
		req.Header.Set("Authorization", actor)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("start %d (%s): %d want %d: %s", id, actor, res.StatusCode, want, body)
		}
		return string(body)
	}
	if body := start(withDevice, "tech", 200); !strings.Contains(body, `rustdesk://123456789/r@rd.example.test?key=pubkey`) || strings.Contains(body, "rd-token") {
		t.Fatal(body)
	}
	exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES('client',1,'ask','test')`)
	if body := start(withDevice, "tech", 409); strings.Contains(body, "123456789") || !strings.Contains(body, "Einwilligung") {
		t.Fatal(body)
	}
	exec(`DELETE FROM qdt_remote_consent`)
	start(noDevice, "tech", 409)
	start(withDevice, "no-remote", 403)
	start(hidden, "tech", 404)
	start(withDevice, "foreign", 404)
	if count(`SELECT count(*) FROM go_service_rustdesk_session WHERE record_id=? AND user_id=? AND rustdesk_id='123456789' AND session_id IS NULL`, withDevice, tech) != 1 {
		t.Fatal("pending link not stored")
	}

	clicked := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	exec(`UPDATE go_service_rustdesk_session SET started_at=?`, clicked)
	// A link by a user without access to the ticket's site never books.
	exec(`INSERT INTO go_service_rustdesk_session(record_id,agent_id,rustdesk_id,user_id,started_at) VALUES(?,'rd-agent-61','123456789',?,?)`, withDevice, foreign, clicked)
	// An old pending link expires.
	exec(`INSERT INTO go_service_rustdesk_session(record_id,agent_id,rustdesk_id,user_id,started_at) VALUES(?,'rd-agent-61','123456789',?,?)`, withDevice, tech, clicked.Add(-30*time.Hour))
	session := func(id int64, device string, user int64, from, to time.Duration, recording any) map[string]any {
		return map[string]any{"id": id, "device_id": device, "peer_id": "987654321", "started_at": clicked.Add(from), "ended_at": clicked.Add(to),
			"user": "tech", "rmm_user_id": fmt.Sprint(user), "recording": recording}
	}
	minute := time.Minute
	srvSessions = []map[string]any{
		session(201, "999999999", tech, 2*minute, 10*minute, nil),      // other device
		session(202, "123456789", tech, 2*time.Hour, 3*time.Hour, nil), // outside the window
		session(203, "123456789", foreign, minute, 20*minute, nil),     // unscoped user
		session(204, "123456789", tech, 2*minute, 37*minute+time.Second, "incoming_123456789_1_display_0vp9.webm"),
	}
	now := clicked.Add(time.Hour)
	stats := map[string]any{}
	if err := s.bookRustDeskSessions(context.Background(), cfg, now, stats); err != nil {
		t.Fatal(err)
	}
	if stats["sessions_booked"] != 1 || stats["sessions_expired"] != int64(1) {
		t.Fatalf("%#v", stats)
	}
	var entry serviceTimeEntry
	if err := tx.Table("go_service_time_entry").Select(serviceTimeColumns).Where("record_id=?", withDevice).Take(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if entry.Minutes != 36 || entry.Author != "rd-tech" || entry.WorkDate != "2026-12-01" || entry.Description != "RustDesk-Sitzung 13:02–13:37 (36 Min.)" {
		t.Fatalf("%+v", entry)
	}
	var comment serviceComment
	if err := tx.Table("go_service_comment").Where("record_id=? AND author='system:rustdesk'", withDevice).Take(&comment).Error; err != nil {
		t.Fatal(err)
	}
	if comment.Public || comment.Source != "system" || !strings.HasPrefix(comment.Body, entry.Description+"\nAufzeichnung: "+srv.URL+"/?record=incoming_123456789_1_display_0vp9.webm&tab=records") {
		t.Fatalf("%+v", comment)
	}
	if count(`SELECT count(*) FROM go_service_watch_event WHERE record_id=? AND summary=?`, withDevice, entry.Description) != 1 {
		t.Fatal("watch event missing")
	}
	if count(`SELECT count(*) FROM go_service_rustdesk_session WHERE session_id=204 AND user_id=? AND minutes=36`, tech) != 1 ||
		count(`SELECT count(*) FROM go_service_rustdesk_session WHERE user_id=? AND session_id IS NULL`, foreign) != 1 {
		t.Fatal("link state")
	}

	// The same session again, and a second click: still booked exactly once.
	exec(`INSERT INTO go_service_rustdesk_session(record_id,agent_id,rustdesk_id,user_id,started_at) VALUES(?,'rd-agent-61','123456789',?,?)`, withDevice, tech, clicked.Add(minute))
	if err := s.bookRustDeskSessions(context.Background(), cfg, now, stats); err != nil || stats["sessions_booked"] != 0 {
		t.Fatalf("%#v %v", stats, err)
	}
	if count(`SELECT count(*) FROM go_service_time_entry WHERE record_id=?`, withDevice) != 1 {
		t.Fatal("session booked twice")
	}
	// Pending links expire after 24 hours, booked ones stay.
	if err := s.bookRustDeskSessions(context.Background(), cfg, now.Add(25*time.Hour), stats); err != nil || stats["sessions_expired"] != int64(2) {
		t.Fatalf("%#v %v", stats, err)
	}
	if count(`SELECT count(*) FROM go_service_rustdesk_session WHERE record_id=?`, withDevice) != 1 {
		t.Fatal("booked link removed")
	}
}
