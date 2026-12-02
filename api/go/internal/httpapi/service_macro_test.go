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
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Runs after the portal fixtures: client 1 (sites 1, 2) and client 2 (site 3) exist.
func testServiceMacrosPostgres(t *testing.T, tx *gorm.DB) {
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
	newRole := func(name string, sites ...int) *accounts.Role {
		t.Helper()
		role := accounts.Role{Name: name, CanManageTickets: true, CanManageSites: true, CanListSites: true}
		if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
			t.Fatal(err)
		}
		for _, site := range sites {
			exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,?)`, role.ID, site)
		}
		return &role
	}
	both, siteOne := newRole("Macro sites 1+2", 1, 2), newRole("Macro site 1", 1)
	users := map[string]*accounts.Principal{}
	for _, u := range []struct {
		name  string
		super bool
		role  *accounts.Role
	}{{"macro-admin", true, nil}, {"macro-a", false, both}, {"macro-b", false, both}, {"macro-c", false, siteOne}} {
		var roleID *int64
		if u.role != nil {
			roleID = &u.role.ID
		}
		var id int64
		if err := tx.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
		VALUES ('',?,?,'','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?) RETURNING id`, u.super, u.name, roleID).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		users[u.name] = &accounts.Principal{User: accounts.User{ID: id, Username: u.name, IsSuperuser: u.super, RoleID: roleID}, Role: u.role}
	}

	g := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "macro@example.test"}}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{Graph: g}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", users[c.Get("X-User")])
		return c.Next()
	})
	app.Get("/desk/:kind/:pk/", serviceRecordReadPermission, s.serviceDetail)
	app.Post("/desk/:kind/", serviceRecordWritePermission, s.serviceSave)
	app.Put("/desk/:kind/:pk/", serviceRecordWritePermission, s.serviceSave)
	app.Post("/macros/", ticketWritePermission, s.serviceMacroSave)
	app.Put("/macros/:pk/", ticketWritePermission, s.serviceMacroSave)
	app.Post("/tickets/:pk/macro/", ticketWritePermission, s.serviceMacroApply)
	app.Post("/tickets/:pk/render/", ticketReadPermission, s.serviceRenderSnippet)
	call := func(method, path, body, user string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s as %s: %d want %d %s", method, path, user, res.StatusCode, want, data)
		}
		return data
	}

	// Ticket on site 2 whose customer wrote by mail; the contact name tries HTML and header injection.
	var contact int64
	if err := tx.Raw(`INSERT INTO go_service_contact(email,name,site_id,client_id,enabled) VALUES('macro-customer@example.test',?,2,1,true) RETURNING id`, "<b>Eve</b>\r\nBcc: evil@example.test").Scan(&contact).Error; err != nil {
		t.Fatal(err)
	}
	var ticket int64
	if err := tx.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,version,requester_id,portal_client_id) VALUES('tickets',2,'Drucker','Body','open','normal','test',1,?,1) RETURNING id`, contact).Scan(&ticket).Error; err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO go_service_mailbox(mailbox) VALUES(?) ON CONFLICT DO NOTHING", g.Config.Mailbox)
	in := serviceInbound{Mailbox: g.Config.Mailbox, MessageID: "macro-fixture", Sender: "macro-customer@example.test", Subject: "Drucker", Body: "Hilfe", State: "imported", RecordID: &ticket, ReceivedAt: time.Now().UTC().Add(-time.Minute)}
	if err := tx.Table("go_service_inbound").Create(&in).Error; err != nil {
		t.Fatal(err)
	}
	tp := fmt.Sprintf("/tickets/%d/", ticket)

	// Personal snippets: invisible to other users; shared ones need admin rights to edit.
	var shared, personal serviceRecord
	json.Unmarshal(call("POST", "/desk/templates/", `{"title":"Gruß","body":"Hallo {kunde}","site_id":2,"status":"open","priority":"normal","template_public":true}`, "macro-admin", 201), &shared)
	json.Unmarshal(call("POST", "/desk/templates/", `{"title":"Mein Gruß","body":"Servus {kunde}","site_id":2,"status":"open","priority":"normal","template_public":true,"owner_id":1}`, "macro-a", 201), &personal)
	if shared.OwnerID != nil || personal.OwnerID == nil || *personal.OwnerID != users["macro-a"].User.ID {
		t.Fatal("template ownership not set from the caller")
	}
	call("POST", "/desk/templates/", `{"title":"X","body":"Y","site_id":2,"status":"open","priority":"normal"}`, "macro-a", 403)
	call("GET", fmt.Sprintf("/desk/templates/%d/", personal.ID), "", "macro-b", 404)
	call("PUT", fmt.Sprintf("/desk/templates/%d/", personal.ID), `{"title":"Fremd","body":"Y","site_id":2,"status":"open","priority":"normal","expected_version":1}`, "macro-b", 404)
	call("PUT", fmt.Sprintf("/desk/templates/%d/", shared.ID), `{"title":"Gruß","body":"Y","site_id":2,"status":"open","priority":"normal","expected_version":1}`, "macro-a", 403)
	call("PUT", fmt.Sprintf("/desk/templates/%d/", personal.ID), `{"title":"Mein Gruß","body":"Moin {kunde}","site_id":2,"status":"open","priority":"normal","template_public":true,"expected_version":1}`, "macro-a", 200)

	// Placeholders are plain text without control characters; a value can never produce rich HTML.
	var rendered struct{ Text string }
	json.Unmarshal(call("POST", tp+"render/", `{"text":"{kunde}|{firma}|{standort}|#{ticket}|{titel}|{techniker}"}`, "macro-a", 200), &rendered)
	if want := fmt.Sprintf("<b>Eve</b>  Bcc: evil@example.test|Test|Hidden|#%d|Drucker|macro-a", ticket); rendered.Text != want {
		t.Fatalf("rendered %q want %q", rendered.Text, want)
	}
	exec("UPDATE go_service_contact SET name=? WHERE id=?", servicemail.RichPrefix+"<img src=x onerror=alert(1)>", contact)
	call("POST", tp+"render/", `{"text":"{kunde}"}`, "macro-a", 400)
	exec("UPDATE go_service_contact SET name=? WHERE id=?", "<b>Eve</b>\r\nBcc: evil@example.test", contact)

	macro := func(user, body string) int64 {
		t.Helper()
		var m serviceMacro
		json.Unmarshal(call("POST", "/macros/", body, user, 200), &m)
		return m.ID
	}
	state := func() (version int64, status string, comments, replies int64) {
		t.Helper()
		tx.Raw("SELECT version FROM go_service_record WHERE id=?", ticket).Scan(&version)
		tx.Raw("SELECT status FROM go_service_record WHERE id=?", ticket).Scan(&status)
		return version, status, count("SELECT count(*) FROM go_service_comment WHERE record_id=?", ticket), count("SELECT count(*) FROM go_service_channel_reply WHERE record_id=?", ticket)
	}
	call("POST", "/macros/", `{"name":"Shared","actions":[{"type":"status","value":"closed"}]}`, "macro-a", 403)
	call("POST", "/macros/", `{"name":"Bad","actions":[{"type":"status","value":"gone"}]}`, "macro-admin", 400)

	// Atomic: an assignee without access to site 2 rolls back status, tags, note and reply.
	bad := macro("macro-admin", fmt.Sprintf(`{"name":"Bad assignee","actions":[{"type":"status","value":"closed"},{"type":"add_tag","value":"vip"},{"type":"note","value":"Notiz"},{"type":"reply","value":"Hallo {kunde}"},{"type":"assignee","value":"%d"}]}`, users["macro-c"].User.ID))
	call("POST", tp+"macro/", fmt.Sprintf(`{"macro_id":%d,"expected_version":1}`, bad), "macro-a", 400)
	if v, st, cm, rp := state(); v != 1 || st != "open" || cm != 0 || rp != 0 {
		t.Fatalf("failed macro left changes: version %d status %s comments %d replies %d", v, st, cm, rp)
	}

	good := macro("macro-admin", fmt.Sprintf(`{"name":"Rückfrage","actions":[{"type":"status","value":"waiting"},{"type":"priority","value":"high"},{"type":"add_tag","value":"VIP"},{"type":"add_tag","value":"drucker"},{"type":"remove_tag","value":"drucker"},{"type":"assignee","value":"%d"},{"type":"note","value":"Intern zu {titel}"},{"type":"reply","value":"Hallo {kunde}, zu #{ticket}"}]}`, users["macro-a"].User.ID))
	call("POST", tp+"macro/", fmt.Sprintf(`{"macro_id":%d,"expected_version":9}`, good), "macro-a", 409)
	var applied serviceRecord
	json.Unmarshal(call("POST", tp+"macro/", fmt.Sprintf(`{"macro_id":%d,"expected_version":1}`, good), "macro-a", 200), &applied)
	if applied.Version != 2 || applied.Status != "waiting" || applied.Priority != "high" || string(applied.Tags) != `["vip"]` || applied.AssigneeID == nil || *applied.AssigneeID != users["macro-a"].User.ID || applied.FirstResponseAt == nil {
		t.Fatalf("macro result wrong: %+v", applied)
	}
	var reply serviceChannelReply
	if err := tx.Table(serviceReplyTable).Where("record_id=?", ticket).Take(&reply).Error; err != nil {
		t.Fatal(err)
	}
	if reply.Channel != "email" || reply.State != "pending" || reply.Target != "macro-customer@example.test" || reply.Mailbox != g.Config.Mailbox || reply.Body != fmt.Sprintf("Hallo <b>Eve</b>  Bcc: evil@example.test, zu #%d", ticket) {
		t.Fatalf("reply did not use the reply outbox: %+v", reply)
	}
	if count("SELECT count(*) FROM go_service_comment WHERE record_id=? AND NOT public AND body='Intern zu Drucker'", ticket) != 1 || count("SELECT count(*) FROM go_service_watch_event WHERE record_id=?", ticket) == 0 {
		t.Fatal("note or watcher event missing")
	}
	// Re-applying with the old version is a conflict, not a second reply.
	call("POST", tp+"macro/", fmt.Sprintf(`{"macro_id":%d,"expected_version":1}`, good), "macro-a", 409)

	// Personal macros: other users can neither apply nor edit them.
	mine := macro("macro-a", `{"name":"Meins","personal":true,"actions":[{"type":"priority","value":"low"}]}`)
	call("POST", tp+"macro/", fmt.Sprintf(`{"macro_id":%d,"expected_version":2}`, mine), "macro-b", 404)
	call("PUT", fmt.Sprintf("/macros/%d/", mine), `{"name":"Fremd","actions":[{"type":"priority","value":"low"}]}`, "macro-b", 404)
	call("PUT", fmt.Sprintf("/macros/%d/", good), `{"name":"Fremd","actions":[{"type":"priority","value":"low"}]}`, "macro-a", 403)
	call("POST", tp+"macro/", fmt.Sprintf(`{"macro_id":%d,"expected_version":2}`, mine), "macro-a", 200)
}
