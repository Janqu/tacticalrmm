package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testServiceReplyPostgres(t *testing.T, db *gorm.DB) {
	tg := &servicemail.Telegram{Token: "123456789:" + strings.Repeat("t", 32), Secret: strings.Repeat("s", 32), WebhookURL: "https://api.example.test/service_desk/channels/telegram/webhook/"}
	primary := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "primary@example.test"}}
	secondary := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "second@example.test"}}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{Telegram: tg, Graph: primary, Inboxes: []*servicemail.Graph{secondary}}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	var restricted int64
	db.Table("accounts_role").Select("id").Where("name=?", "Service desk").Scan(&restricted)
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "reply-tester", IsSuperuser: c.Get("X-Role") == "admin"}, Role: &accounts.Role{ID: restricted, CanListSites: true}})
		return c.Next()
	})
	app.Get("/tickets/:pk/reply-channel/", ticketReadPermission, s.serviceReplyChannel)
	app.Get("/list/:kind/", serviceReadPermission, s.serviceList)
	app.Post("/tickets/:pk/reply/", ticketWritePermission, s.serviceAutomaticReply)
	app.Post("/tickets/:pk/reply-draft/", ticketWritePermission, s.serviceReplyDraft)
	call := func(method, path, body, role string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Role", role)
		res, e := app.Test(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d %s", method, path, res.StatusCode, want, data)
		}
		return data
	}
	now := time.Now().UTC()
	r := serviceRecord{Kind: "tickets", SiteID: 2, Title: "Original channel", Body: "private", Status: "open", Priority: "normal", Version: 1, Author: "tester", CreatedAt: now, UpdatedAt: now}
	if e := db.Table("go_service_record").Create(&r).Error; e != nil {
		t.Fatal(e)
	}
	path := fmt.Sprintf("/tickets/%d/", r.ID)
	call("POST", path+"reply-draft/", `{"notes":""}`, "admin", 400)
	call("POST", path+"reply-draft/", `{"notes":"Test"}`, "reader", 403)
	route := func() serviceReplyRoute {
		t.Helper()
		var result serviceReplyRoute
		json.Unmarshal(call("GET", path+"reply-channel/", "", "admin", 200), &result)
		return result
	}
	if route().Channel != "internal" {
		t.Fatal("internal ticket invented a recipient")
	}
	call("GET", path+"reply-channel/", "", "reader", 404)
	if e := db.Exec("INSERT INTO go_service_mailbox(mailbox) VALUES(?) ON CONFLICT DO NOTHING", secondary.Config.Mailbox).Error; e != nil {
		t.Fatal(e)
	}
	in := serviceInbound{Mailbox: secondary.Config.Mailbox, MessageID: "routing-fixture", Sender: "customer@example.test", Subject: "Question", Body: "Email", State: "imported", RecordID: &r.ID, ReceivedAt: now.Add(-time.Minute)}
	if e := db.Table("go_service_inbound").Create(&in).Error; e != nil {
		t.Fatal(e)
	}
	mailRoute := route()
	if mailRoute.Channel != "email" || mailRoute.Mailbox != secondary.Config.Mailbox || !mailRoute.Ready {
		t.Fatal("wrong email route")
	}
	id := "telegram-in:123456789:987654"
	msg := whatsappMessage{Provider: "telegram", ProviderID: &id, PhoneID: tg.Account(), Sender: "1234567890", Body: "Telegram", Direction: "in", State: "imported", RecordID: &r.ID, SentAt: now}
	if e := db.Table(whatsappTable).Create(&msg).Error; e != nil {
		t.Fatal(e)
	}
	tgRoute := route()
	if tgRoute.Channel != "telegram" || !tgRoute.Ready {
		t.Fatal("last incoming channel not selected")
	}
	payload := func(key, id string) string {
		return fmt.Sprintf(`{"body":"Antwort","expected_route":%q,"request_id":%q}`, key, id)
	}
	workPayload := func(key, id string, minutes int, status string, version int) string {
		return fmt.Sprintf(`{"body":"Antwort","expected_route":%q,"request_id":%q,"minutes":%d,"status":%q,"expected_version":%d}`, key, id, minutes, status, version)
	}
	requestID := "dddddddd-1234-1234-1234-123456789012"
	call("POST", path+"reply/", payload(mailRoute.Key, requestID), "admin", 409)
	sends := 0
	tg.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		sends++
		if req.URL.Host != "api.telegram.org" {
			t.Fatal("crossed provider")
		}
		return serviceTestResponse(200, `{"ok":true,"result":{"message_id":54321}}`), nil
	})}
	for i := 0; i < 2; i++ {
		call("POST", path+"reply/", workPayload(tgRoute.Key, requestID, 12, "progress", 1), "admin", 200)
	}
	if sends != 1 {
		t.Fatal("automatic reply sent twice or to wrong provider")
	}
	call("POST", path+"reply/", workPayload(tgRoute.Key, requestID, 13, "progress", 1), "admin", 409)
	// A new message in the same conversation keeps the route stable; another account never falls back.
	db.Table(whatsappTable).Where("id=?", msg.ID).Update("sent_at", now.Add(time.Second))
	if route().Key != tgRoute.Key {
		t.Fatal("same-channel message invalidated draft")
	}
	s.ServiceDesk.Telegram = nil
	if route().Ready {
		t.Fatal("disabled Telegram fell back to email")
	}
	s.ServiceDesk.Telegram = tg
	db.Table("go_service_inbound").Where("id=?", in.ID).Update("received_at", now.Add(2*time.Second))
	newMail := route()
	if newMail.Channel != "email" {
		t.Fatal("new email did not change channel")
	}
	call("POST", path+"reply/", payload(tgRoute.Key, "eeeeeeee-1234-1234-1234-123456789012"), "admin", 409)
	call("POST", path+"reply/", workPayload(newMail.Key, "abababab-1234-1234-1234-123456789012", 20, "waiting", 1), "admin", 409)
	mailPayload := workPayload(newMail.Key, "ffffffff-1234-1234-1234-123456789012", 20, "waiting", 2)
	for i := 0; i < 2; i++ {
		call("POST", path+"reply/", mailPayload, "admin", 200)
	}
	mailSends := 0
	secondary.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		mailSends++
		if !strings.Contains(req.URL.Path, "second@example.test") {
			t.Fatal("reply used primary mailbox")
		}
		return serviceTestResponse(202, ""), nil
	})}
	if done, e := s.deliverServiceChannelMail(context.Background()); e != nil || !done || mailSends != 1 {
		t.Fatalf("mail route: %v %v %d", done, e, mailSends)
	}
	if done, e := s.deliverServiceChannelMail(context.Background()); e != nil || done {
		t.Fatal("mail replayed")
	}
	// An explicit portal message supersedes email; a portal answer creates no email.
	clientID := int64(1)
	r.PortalClientID = &clientID
	r.PortalVisible = true
	db.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"portal_visible": true, "portal_client_id": 1})
	portal := serviceComment{RecordID: r.ID, Body: "Portal question", Author: "customer@example.test", Public: true, Source: "portal", CreatedAt: now.Add(3 * time.Second)}
	if e := db.Table("go_service_comment").Create(&portal).Error; e != nil {
		t.Fatal(e)
	}
	portalRoute := route()
	if portalRoute.Channel != "portal" {
		t.Fatal("portal source not selected")
	}
	var before, after int64
	db.Table("go_service_outbound").Count(&before)
	for i := 0; i < 2; i++ {
		call("POST", path+"reply/", workPayload(portalRoute.Key, "99999999-1234-1234-1234-123456789012", 8, "closed", 3), "admin", 200)
	}
	var worked serviceRecord
	if err := db.Table("go_service_record").Where("id=?", r.ID).Take(&worked).Error; err != nil || worked.Status != "closed" || worked.Version != 4 {
		t.Fatalf("reply work status/version: %+v %v", worked, err)
	}
	var minutes int
	if err := db.Table("go_service_comment").Where("record_id=?", r.ID).Select("sum(minutes)").Scan(&minutes).Error; err != nil || minutes != 40 {
		t.Fatalf("reply work missing or booked twice: %d %v", minutes, err)
	}
	db.Table("go_service_outbound").Count(&after)
	if before != after || mailSends != 1 {
		t.Fatal("portal reply caused email")
	}
	page := []serviceRecord{{ID: r.ID}}
	if err := serviceIncomingChannels(db, page); err != nil || page[0].IncomingChannel != "portal" {
		t.Fatalf("list channel differs from reply route: %+v %v", page, err)
	}
	richReply := servicemail.RichPrefix + `<p>Antwort <strong>formatiert</strong></p>`
	richPayload := fmt.Sprintf(`{"body":%q,"expected_route":%q,"request_id":"77777777-1234-1234-1234-123456789012","expected_version":4}`, richReply, portalRoute.Key)
	call("POST", path+"reply/", richPayload, "admin", 200)
	var richSaved serviceComment
	if err := db.Table("go_service_comment").Where("record_id=?", r.ID).Order("id DESC").Take(&richSaved).Error; err != nil || richSaved.Body != richReply || !richSaved.Public {
		t.Fatalf("formatted portal answer not preserved: %+v %v", richSaved, err)
	}
	// A portal reply publishes the technician's unsent attachment; e-mail replies refuse files.
	var staffFile int64
	db.Raw(`INSERT INTO go_service_portal_screenshot(record_id,actor,name,mime,data,kind,scan_status,staff,internal) VALUES(?,'reply-tester','a.txt','text/plain','x','file','clean',true,true) RETURNING id`, r.ID).Scan(&staffFile)
	call("POST", path+"reply/", fmt.Sprintf(`{"body":"Mit Anhang","expected_route":%q,"request_id":"78787878-1234-1234-1234-123456789012","attachment_ids":[%d]}`, portalRoute.Key, staffFile), "admin", 200)
	var published portalScreenshotFile
	if err := db.Table(portalScreenshotTable).Where("id=?", staffFile).Take(&published).Error; err != nil || published.Internal || published.CommentID == nil {
		t.Fatalf("portal reply attachment: %+v %v", published, err)
	}
	db.Table("go_service_comment").Where("id=?", portal.ID).Update("source", "staff")
	if err := serviceIncomingChannels(db, page); err != nil || page[0].IncomingChannel != "email" {
		t.Fatalf("staff comment changed incoming channel: %+v %v", page, err)
	}
	if err := serviceIncomingChannels(db, nil); err != nil {
		t.Fatal(err)
	}
	if body := call("POST", path+"reply/", fmt.Sprintf(`{"body":"Mail mit Anhang","expected_route":%q,"request_id":"79797979-1234-1234-1234-123456789012","attachment_ids":[%d]}`, route().Key, staffFile), "admin", 400); !strings.Contains(string(body), "nur mit Antworten im Kundenportal") {
		t.Fatalf("e-mail reply with attachment: %s", body)
	}
	for i, provider := range []string{"meta", "twilio", "internal"} {
		ticket := serviceRecord{Kind: "tickets", SiteID: 2, Title: "channel-filter-fixture", Body: "text", Status: "open", Priority: "normal", Version: 1, Author: "tester", CreatedAt: now, UpdatedAt: now}
		if i == 0 {
			ticket.Status = "closed"
		}
		if err := db.Table("go_service_record").Create(&ticket).Error; err != nil {
			t.Fatal(err)
		}
		if provider != "internal" {
			id := "filter-" + provider
			row := whatsappMessage{Provider: provider, ProviderID: &id, PhoneID: "fixture", Sender: "fixture", RecordID: &ticket.ID, Body: "in", Direction: "in", State: "imported", SentAt: now}
			if err := db.Table(whatsappTable).Create(&row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	var filtered struct {
		Results []serviceRecord
		Counts  struct {
			Total  int64 `json:"all"`
			Active int64 `json:"active"`
			Closed int64 `json:"closed"`
		}
	}
	for _, test := range []struct {
		channel string
		want    int
	}{{"whatsapp", 2}, {"meta", 1}, {"twilio", 1}, {"email", 0}, {"internal", 1}} {
		json.Unmarshal(call("GET", "/list/tickets/?search=channel-filter-fixture&view=all&channel="+test.channel, "", "admin", 200), &filtered)
		if len(filtered.Results) != test.want {
			t.Fatalf("channel filter %s: %d", test.channel, len(filtered.Results))
		}
	}
	json.Unmarshal(call("GET", "/list/tickets/?search=Original%20channel&view=all&channel=email", "", "admin", 200), &filtered)
	if len(filtered.Results) != 1 || filtered.Results[0].ID != r.ID {
		t.Fatal("latest email source not included")
	}
	json.Unmarshal(call("GET", "/list/tickets/?search=Original%20channel&view=all&channel=telegram", "", "admin", 200), &filtered)
	if len(filtered.Results) != 0 {
		t.Fatal("historical Telegram source incorrectly matched")
	}
	data := call("GET", "/list/tickets/?search=channel-filter-fixture&view=all&channel=whatsapp&page=2", "", "admin", 200)
	json.Unmarshal(data, &filtered)
	if len(filtered.Results) != 0 || filtered.Counts.Active != 1 || filtered.Counts.Closed != 1 {
		t.Fatalf("filter counts/pagination: %s", data)
	}
	json.Unmarshal(call("GET", "/list/tickets/?search=channel-filter-fixture&view=all&channel=whatsapp", "", "reader", 200), &filtered)
	if len(filtered.Results) != 0 {
		t.Fatal("channel filter bypassed site access")
	}
	call("GET", "/list/tickets/?channel=invalid", "", "admin", 400)
}
