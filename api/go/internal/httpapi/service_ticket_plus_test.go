package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestTicketPlusUnits(t *testing.T) {
	text := func(v string) *string { return &v }
	for _, ok := range []serviceContactDetailsInput{{}, {Phone: text("")}, {Phone: text("+49 (0)421 / 123-45")}, {Note: text(strings.Repeat("ä", contactNoteMax))}} {
		if _, err := ok.updates(); err != nil {
			t.Fatalf("%+v refused: %v", ok, err)
		}
	}
	for _, bad := range []serviceContactDetailsInput{{Phone: text("abc")}, {Phone: text(strings.Repeat("1", 41))}, {Phone: text("12")}, {Note: text(strings.Repeat("a", contactNoteMax+1))}, {Note: text("a\x00b")}} {
		if _, err := bad.updates(); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
	if u, _ := (serviceContactDetailsInput{Phone: text("  +49 1 23 45  ")}).updates(); u["phone"] != "+49 1 23 45" || len(u) != 1 {
		t.Fatalf("absent note must stay untouched, phone trimmed: %v", u)
	}
	if ids, err := attachmentIDs([]int64{3, 1, 3}); err != nil || fmt.Sprint(ids) != "[1 3]" {
		t.Fatalf("ids: %v %v", ids, err)
	}
	if _, err := attachmentIDs([]int64{0}); err == nil {
		t.Fatal("id 0 accepted")
	}
	if _, err := attachmentIDs(make([]int64, attachmentTicketFiles+1)); err == nil {
		t.Fatal("too many ids accepted")
	}
	if staffDisplayName(" Markus ", "Koch", "mkoch") != "Markus Koch" || staffDisplayName("", "", "mkoch") != "mkoch" || staffDisplayName("", "Koch", "mkoch") != "Koch" {
		t.Fatal("display name")
	}
	for route, want := range map[string]bool{"POST /service_desk/tickets/7/attachments/": true, "POST /service_desk/articles/7/attachments/": false, "GET /service_desk/tickets/7/attachments/": false, "POST /service_desk/tickets/7/attachments/1/": false} {
		parts := strings.SplitN(route, " ", 2)
		if portalAttachmentUpload(parts[0], parts[1]) != want {
			t.Fatalf("%s: want %v", route, want)
		}
	}
}

// testTicketPlusPostgres covers contact phone/note, staff attachments and their visibility,
// device status, "Weitere Tickets" and staff display names. Called from the portal test.
func testTicketPlusPostgres(t *testing.T, db *gorm.DB, s *Server, portal func(string, string, string, string, bool, int) ([]byte, *http.Response), alice, other string) {
	t.Helper()
	migration, err := os.ReadFile("../../migrations/104_service_ticket_plus.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(string(migration))
	exec(string(migration))
	s.Scanner, s.Attachments = nil, nil

	var staffID int64
	if err := db.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
		VALUES ('',true,'pplus','Petra','Plus','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false) RETURNING id`).Scan(&staffID).Error; err != nil {
		t.Fatal(err)
	}
	scoped := accounts.Role{Name: "Ticket plus site 1", CanManageSites: true, CanListSites: true}
	if err := db.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&scoped).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)`, scoped.ID)

	staff := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	staff.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: staffID, Username: "pplus", IsSuperuser: true}}
		switch c.Get("X-Actor") {
		case "other":
			p.User = accounts.User{ID: staffID + 1000, Username: "other-tech", IsSuperuser: true}
		case "scoped":
			p.User = accounts.User{ID: staffID + 1001, Username: "scoped-tech"}
			p.Role = &scoped
		case "readonly":
			p.User = accounts.User{ID: staffID + 1002, Username: "readonly"}
			p.Role = &accounts.Role{CanListSites: true}
		}
		c.Locals("principal", p)
		return c.Next()
	})
	record := "/service_desk/:kind/:pk/"
	staff.Get("/service_desk/contacts/", ticketReadPermission, s.serviceContacts)
	staff.Patch("/service_desk/contacts/:pk/", inventoryWritePermission, s.serviceContactDetails)
	staff.Put("/service_desk/contacts/:pk/", inventoryWritePermission, s.serviceContactSave)
	staff.Get(record, serviceRecordReadPermission, s.serviceDetail)
	staff.Post(record+"comments/", serviceRecordWritePermission, s.serviceAddComment)
	staff.Get(record+"related/", serviceRecordReadPermission, s.serviceRelatedTickets)
	staff.Get(record+"attachments/", serviceRecordReadPermission, s.portalScreenshots)
	staff.Post(record+"attachments/", serviceRecordWritePermission, s.staffAttachmentUpload)
	staff.Delete(record+"attachments/:file/", serviceRecordWritePermission, s.staffAttachmentDelete)
	call := func(method, path, actor, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Actor", actor)
		res, err := staff.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): %d want %d: %s", method, path, actor, res.StatusCode, want, data)
		}
		return data
	}
	upload := func(ticket int64, actor, name, key string, body []byte, want int) portalScreenshotFile {
		t.Helper()
		req := httptest.NewRequest("POST", fmt.Sprintf("/service_desk/tickets/%d/attachments/?name=%s", ticket, url.QueryEscape(name)), strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("X-Actor", actor)
		res, err := staff.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("upload %s: %d want %d: %s", name, res.StatusCode, want, data)
		}
		var file portalScreenshotFile
		_ = json.Unmarshal(data, &file)
		return file
	}
	key := func(n int) string { return fmt.Sprintf("eeeeeeee-5555-4555-8555-%012d", n) }

	var aliceContact serviceContact
	if err := db.Table("go_service_contact").Where("email='alice@example.test'").Take(&aliceContact).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom,last_seen)
		VALUES(7101,'plus-device','EMPFANG-PC',1,'1','windows','workstation',false,false,false,4,30,60,false,false,false,false,'','',now()-interval '1 minute')`)
	newTicket := func(site int64, title string, agent any) int64 {
		t.Helper()
		var id int64
		if err := db.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,body_text,category,author,status,priority,portal_visible,portal_client_id,article_software_name,requester_id,agent_id,assignee_id)
			VALUES('tickets',?,?,'x','x','','pplus','open','normal',true,1,'',?,?,?) RETURNING id`, site, title, aliceContact.ID, agent, staffID).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	ticket := newTicket(1, "Ticket plus", int64(7101))
	ticketPath := fmt.Sprintf("/service_desk/tickets/%d/", ticket)
	portalFiles := fmt.Sprintf("tickets/%d/attachments/", ticket)

	// 3. Staff uploads start internal and need comment permission.
	upload(ticket, "readonly", "nope.txt", key(1), []byte("x"), 403)
	upload(ticket, "", "setup.exe", key(1), []byte("MZ"), 400)
	internalFile := upload(ticket, "", "intern.txt", key(1), []byte("nur intern"), 201)
	if !internalFile.Staff || !internalFile.Internal || internalFile.ScanStatus != avscan.Unscanned || internalFile.CommentID != nil {
		t.Fatalf("staff upload: %+v", internalFile)
	}
	if again := upload(ticket, "", "intern.txt", key(1), []byte("nur intern"), 201); again.ID != internalFile.ID {
		t.Fatal("idempotent retry stored a second file")
	}
	upload(ticket, "other", "intern.txt", key(1), []byte("nur intern"), 409)
	publicFile := upload(ticket, "", "anleitung.txt", key(2), []byte("für den Kunden"), 201)
	var version int64
	db.Table("go_service_record").Select("version").Where("id=?", ticket).Scan(&version)
	if version != 1 {
		t.Fatalf("staff upload must not bump the ticket version: %d", version)
	}
	portalHides := func(name string, id int64) {
		t.Helper()
		if list, _ := portal("GET", portalFiles, "", alice, true, 200); strings.Contains(string(list), name) {
			t.Fatalf("portal lists %s: %s", name, list)
		}
		portal("GET", fmt.Sprintf("%s%d/", portalFiles, id), "", alice, true, 404)
		// The Hilfe app authenticates as a device principal with the same service_contact local.
		device := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		device.Use(func(c fiber.Ctx) error {
			agent := int64(7101)
			c.Locals("service_contact", serviceContact{AgentID: &agent, Name: "EMPFANG-PC", SiteID: 1, ClientID: 1})
			return c.Next()
		})
		device.Get("/service_desk/portal/tickets/:pk/attachments/", s.portalScreenshots)
		device.Get("/service_desk/portal/tickets/:pk/attachments/:file/", s.portalScreenshotDownload)
		for _, path := range []string{"", fmt.Sprintf("%d/", id)} {
			res, err := device.Test(httptest.NewRequest("GET", "/service_desk/portal/"+portalFiles+path, nil))
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if (path == "" && (res.StatusCode != 200 || strings.Contains(string(data), name))) || (path != "" && res.StatusCode != 404) {
				t.Fatalf("Hilfe app sees %s: %d %s", name, res.StatusCode, data)
			}
		}
	}
	portalHides("intern.txt", internalFile.ID)
	portalHides("anleitung.txt", publicFile.ID)
	if list := call("GET", ticketPath+"attachments/", "", "", 200); !strings.Contains(string(list), "intern.txt") || !strings.Contains(string(list), `"internal":true`) {
		t.Fatalf("staff listing: %s", list)
	}

	// Sent with a public reply: visible in the portal; with an internal note: stays internal.
	call("POST", ticketPath+"comments/", "", fmt.Sprintf(`{"body":"Bitte prüfen","public":true,"attachment_ids":[%d]}`, publicFile.ID), 201)
	exec("UPDATE go_service_outbound SET state='cancelled' WHERE record_id=?", ticket) // keep the later mail-count checks independent
	if list, _ := portal("GET", portalFiles, "", alice, true, 200); !strings.Contains(string(list), "anleitung.txt") {
		t.Fatalf("public attachment missing in portal: %s", list)
	}
	call("POST", ticketPath+"comments/", "other", fmt.Sprintf(`{"body":"fremd","attachment_ids":[%d]}`, internalFile.ID), 409)
	call("POST", ticketPath+"comments/", "", fmt.Sprintf(`{"body":"Log intern","attachment_ids":[%d]}`, internalFile.ID), 201)
	portalHides("intern.txt", internalFile.ID)
	var linked portalScreenshotFile
	db.Table(portalScreenshotTable).Where("id=?", internalFile.ID).Take(&linked)
	if linked.CommentID == nil || !linked.Internal {
		t.Fatalf("internal link: %+v", linked)
	}
	var comments int64
	db.Table("go_service_comment").Where("record_id=?", ticket).Count(&comments)
	call("POST", ticketPath+"comments/", "", fmt.Sprintf(`{"body":"nochmal","public":true,"attachment_ids":[%d]}`, internalFile.ID), 409)
	var after int64
	db.Table("go_service_comment").Where("record_id=?", ticket).Count(&after)
	if after != comments {
		t.Fatal("a refused attachment link must not leave the comment")
	}
	portalHides("intern.txt", internalFile.ID)
	// The database refuses an unsent public staff file even if code forgets the flag.
	if err := db.Exec("SAVEPOINT staff_check").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE go_service_portal_screenshot SET internal=false, comment_id=NULL WHERE id=?", linked.ID).Error; err == nil {
		t.Fatal("check constraint missing")
	}
	exec("ROLLBACK TO SAVEPOINT staff_check")

	// Infected staff uploads get an internal virus note and cannot be sent.
	s.Scanner = fakeClamd(t)
	infected := upload(ticket, "", "eicar-staff.txt", key(3), testEICAR(), 201)
	if infected.ScanStatus != avscan.Infected || !infected.Internal {
		t.Fatalf("infected staff upload: %+v", infected)
	}
	if detail, _ := portal("GET", fmt.Sprintf("tickets/%d/", ticket), "", alice, true, 200); strings.Contains(string(detail), "eicar-staff") {
		t.Fatalf("internal virus note leaked: %s", detail)
	}
	call("POST", ticketPath+"comments/", "", fmt.Sprintf(`{"body":"mit Virus","attachment_ids":[%d]}`, infected.ID), 409)
	clean := upload(ticket, "", "sauber.pdf", key(4), []byte("%PDF-1.4"), 201)
	if clean.ScanStatus != avscan.Clean {
		t.Fatalf("clean: %+v", clean)
	}

	// Remove before send: only the uploader's own unsent file.
	call("DELETE", fmt.Sprintf("%sattachments/%d/", ticketPath, clean.ID), "other", "", 404)
	call("DELETE", fmt.Sprintf("%sattachments/%d/", ticketPath, linked.ID), "", "", 404)
	call("DELETE", fmt.Sprintf("%sattachments/%d/", ticketPath, clean.ID), "readonly", "", 403)
	call("DELETE", fmt.Sprintf("%sattachments/%d/", ticketPath, clean.ID), "", "", 204)
	var gone int64
	db.Table(portalScreenshotTable).Where("id=?", clean.ID).Count(&gone)
	if gone != 0 {
		t.Fatal("unsent attachment not removed")
	}
	s.Scanner = nil

	// 1. Contact phone and internal note: staff only, audited without the note text.
	contactPath := fmt.Sprintf("/service_desk/contacts/%d/", aliceContact.ID)
	call("PATCH", contactPath, "readonly", `{"phone":"+49 421 1"}`, 403)
	call("PATCH", contactPath, "", `{"phone":"kein telefon"}`, 400)
	call("PATCH", contactPath, "", `{}`, 400)
	call("PATCH", contactPath, "", `{"phone":"+49 421 123456","note":"Vertraulich: Geheimnotiz-7Q nur vormittags"}`, 200)
	var otherContact serviceContact
	db.Table("go_service_contact").Where("email='other@example.test'").Take(&otherContact)
	call("PATCH", fmt.Sprintf("/service_desk/contacts/%d/", otherContact.ID), "scoped", `{"phone":"+49 1 2 3"}`, 404)
	if list := call("GET", "/service_desk/contacts/", "", "", 200); !strings.Contains(string(list), `"phone":"+49 421 123456"`) || !strings.Contains(string(list), "Geheimnotiz-7Q nur vormittags") || !strings.Contains(string(list), `"can_edit_contacts":true`) {
		t.Fatalf("staff contacts: %s", list)
	}
	// An old client's PUT without the new fields keeps them.
	call("PUT", contactPath, "", `{"email":"alice@example.test","name":"Alice","site_id":1,"enabled":true}`, 200)
	var stored serviceContactStaff
	db.Table("go_service_contact").Where("id=?", aliceContact.ID).Take(&stored)
	if stored.Phone != "+49 421 123456" || stored.Note == "" {
		t.Fatalf("PUT without phone/note cleared them: %+v", stored)
	}
	for _, path := range []string{"me/", "tickets/", fmt.Sprintf("tickets/%d/", ticket), portalFiles} {
		if body, _ := portal("GET", path, "", alice, true, 200); strings.Contains(string(body), "Geheimnotiz-7Q") || strings.Contains(string(body), "421 123456") {
			t.Fatalf("portal %s leaks contact phone or note: %s", path, body)
		}
	}
	var leaked int64
	db.Table("logs_auditlog").Where("after_value::text LIKE '%Geheimnotiz-7Q%' OR before_value::text LIKE '%Geheimnotiz-7Q%'").Count(&leaked)
	if leaked != 0 {
		t.Fatal("note text written to the audit log")
	}

	// 2. Device status and 6. display names in the staff detail.
	var detail struct {
		Record   serviceRecord     `json:"record"`
		Comments []serviceComment  `json:"comments"`
		Device   serviceRMMContext `json:"device"`
	}
	if err := json.Unmarshal(call("GET", ticketPath, "", "", 200), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Device.Status != "online" || detail.Device.LastSeen == nil || time.Since(*detail.Device.LastSeen) > time.Hour {
		t.Fatalf("device status: %+v", detail.Device)
	}
	if detail.Record.AssigneeName != "pplus" || detail.Record.AssigneeDisplayName != "Petra Plus" || len(detail.Comments) < 2 || detail.Comments[1].AuthorDisplayName != "Petra Plus" || detail.Comments[0].AuthorDisplayName != "" {
		t.Fatalf("display names: %+v %+v", detail.Record.AssigneeDisplayName, detail.Comments)
	}
	exec("UPDATE agents_agent SET last_seen=now()-interval '10 minutes' WHERE id=7101")
	json.Unmarshal(call("GET", ticketPath, "", "", 200), &detail)
	if detail.Device.Status != "offline" {
		t.Fatalf("offline device: %+v", detail.Device)
	}
	if body := call("GET", ticketPath, "readonly", "", 200); strings.Contains(string(body), `"last_seen"`) {
		t.Fatalf("device status without agent permission: %s", body)
	}
	if body, _ := portal("GET", fmt.Sprintf("tickets/%d/", ticket), "", alice, true, 200); strings.Contains(string(body), "Petra") || strings.Contains(string(body), "last_seen") {
		t.Fatalf("portal detail changed: %s", body)
	}

	// 5. Weitere Tickets: same requester or device, newest first, 20 per page, scoped.
	hidden := newTicket(2, "Hidden site", nil)
	for i := range 22 {
		newTicket(1, fmt.Sprintf("Older %d", i), nil)
	}
	var page struct {
		Results []serviceRecord `json:"results"`
		HasMore bool            `json:"has_more"`
	}
	json.Unmarshal(call("GET", ticketPath+"related/", "", "", 200), &page)
	if len(page.Results) != relatedTicketsPage || !page.HasMore || page.Results[0].ID < page.Results[1].ID || page.Results[0].ID == ticket {
		t.Fatalf("related page 1: %d %v", len(page.Results), page.HasMore)
	}
	json.Unmarshal(call("GET", fmt.Sprintf("%srelated/?before=%d", ticketPath, page.Results[len(page.Results)-1].ID), "", "", 200), &page)
	var total int64
	db.Table("go_service_record").Where("kind='tickets' AND id<>? AND (requester_id=? OR agent_id=7101)", ticket, aliceContact.ID).Count(&total)
	if want := total - relatedTicketsPage; int64(len(page.Results)) != min(want, relatedTicketsPage) || total < 23 {
		t.Fatalf("related page 2: %d of %d", len(page.Results), total)
	}
	around := fmt.Sprintf("%srelated/?before=%d", ticketPath, hidden+1)
	if body := string(call("GET", around, "", "", 200)); !strings.Contains(body, fmt.Sprintf(`"id":%d,`, hidden)) {
		t.Fatalf("superuser must see the other site's ticket: %s", body)
	}
	if body := string(call("GET", around, "scoped", "", 200)); strings.Contains(body, fmt.Sprintf(`"id":%d,`, hidden)) {
		t.Fatalf("related ignores site scope: %s", body)
	}
	call("GET", ticketPath+"related/?before=x", "", "", 400)
	call("GET", fmt.Sprintf("/service_desk/tickets/%d/related/", hidden), "scoped", "", 404)
	call("GET", ticketPath+"related/", "readonly", "", 200)
	_ = other
}
