package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func testServiceChannelsPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	w := &servicemail.WhatsApp{PhoneID: "123456789", Version: "v23.0", Token: strings.Repeat("t", 32), AppSecret: strings.Repeat("s", 32), VerifyToken: strings.Repeat("v", 32)}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{WhatsApp: w}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		user := accounts.User{Username: "channel-admin", IsSuperuser: c.Get("X-Role") == "admin" || c.Get("X-Role") == "installer"}
		if c.Get("X-Role") == "installer" {
			user.IsInstallerUser = true
		}
		c.Locals("principal", &accounts.Principal{User: user, Role: &accounts.Role{CanListSites: true}})
		return c.Next()
	})
	app.Get("/mail/", serviceDeskAdminPermission, s.serviceMailStatus)
	app.Post("/mail/:pk/import/", serviceDeskAdminPermission, s.serviceMailImport)
	app.All("/webhook/", s.serviceWhatsAppWebhook)
	app.Get("/wa/inbox/", serviceDeskAdminPermission, s.serviceWhatsAppInbox)
	app.Post("/wa/inbox/:pk/import/", serviceDeskAdminPermission, s.serviceWhatsAppImport)
	app.Get("/wa/tickets/:pk/", serviceReadPermission, s.serviceWhatsAppThread)
	app.Post("/wa/tickets/:pk/reply/", inventoryWritePermission, s.serviceWhatsAppReply)
	call := func(method, path, body, role, signature string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Role", role)
		req.Header.Set("X-Hub-Signature-256", signature)
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d %s", method, path, res.StatusCode, want, data)
		}
		return data
	}
	if err := db.Exec("INSERT INTO go_service_mailbox(mailbox) VALUES(?)", "triage@example.test").Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		row := serviceInbound{Mailbox: "triage@example.test", MessageID: fmt.Sprint(i), Sender: "new@example.test", Subject: fmt.Sprintf("Anfrage %d", i), Body: "Original <script>plain text</script>", ReceivedAt: time.Now().UTC(), State: "pending"}
		if err := db.Table("go_service_inbound").Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	var status struct {
		Pending []serviceInbound
		Total   int64 `json:"pending_total"`
		More    bool  `json:"has_more"`
	}
	json.Unmarshal(call("GET", "/mail/?mailbox=triage@example.test", "", "admin", "", 200), &status)
	if len(status.Pending) != 25 || status.Total != 30 || !status.More {
		t.Fatal("inbox pagination")
	}
	call("GET", "/mail/?page=0", "", "admin", "", 400)
	call("GET", "/mail/?mailbox=invalid", "", "admin", "", 400)
	call("GET", "/mail/", "", "reader", "", 403)
	id := status.Pending[0].ID
	for _, role := range []string{"reader", "installer"} {
		call("POST", fmt.Sprintf("/mail/%d/import/", id), `{"site_id":1}`, role, "", 403)
	}
	call("POST", fmt.Sprintf("/mail/%d/import/", id), `{"site_id":999999}`, "admin", "", 404)
	var before int64
	db.Table("go_service_outbound").Count(&before)
	var record struct{ ID, SiteID int64 }
	json.Unmarshal(call("POST", fmt.Sprintf("/mail/%d/import/", id), `{"site_id":1}`, "admin", "", 201), &record)
	call("POST", fmt.Sprintf("/mail/%d/import/", id), `{"site_id":1}`, "admin", "", 409)
	var saved serviceRecord
	db.Table("go_service_record").Where("id=?", record.ID).Take(&saved)
	var after int64
	db.Table("go_service_outbound").Count(&after)
	if saved.PortalVisible || saved.RequesterID != nil || saved.SiteID != 1 || after != before || !strings.Contains(saved.Body, "Original <script>") {
		t.Fatal("manual triage leaked access or sent mail")
	}
	json.Unmarshal(call("GET", "/mail/?mailbox=triage@example.test&search=Anfrage%2012", "", "admin", "", 200), &status)
	if len(status.Pending) != 1 || status.Total != 1 {
		t.Fatal("mail search ignored")
	}
	call("GET", "/webhook/?hub.mode=subscribe&hub.verify_token=wrong&hub.challenge=123", "", "", "", 403)
	if string(call("GET", "/webhook/?hub.mode=subscribe&hub.verify_token="+w.VerifyToken+"&hub.challenge=123", "", "", "", 200)) != "123" {
		t.Fatal("verification challenge")
	}
	payload := func(id, phone string) string {
		return fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":%q},"messages":[{"id":%q,"from":"491234567890","timestamp":%q,"type":"text","text":{"body":"WhatsApp-Anfrage"}}]}}]}]}`, phone, id, fmt.Sprint(time.Now().Unix()))
	}
	sign := func(body string) string {
		h := hmac.New(sha256.New, []byte(w.AppSecret))
		h.Write([]byte(body))
		return "sha256=" + hex.EncodeToString(h.Sum(nil))
	}
	body := payload("wamid.first", w.PhoneID)
	call("POST", "/webhook/", body, "", "sha256=bad", 401)
	wrong := payload("wamid.wrong", "999999999")
	call("POST", "/webhook/", wrong, "", sign(wrong), 200)
	for i := 0; i < 2; i++ {
		call("POST", "/webhook/", body, "", sign(body), 200)
	}
	var inbox struct{ Results []whatsappMessage }
	json.Unmarshal(call("GET", "/wa/inbox/", "", "admin", "", 200), &inbox)
	if len(inbox.Results) != 1 {
		t.Fatal("WhatsApp dedup or phone scope failed")
	}
	waID := inbox.Results[0].ID
	call("POST", fmt.Sprintf("/wa/inbox/%d/import/", waID), `{"site_id":1}`, "reader", "", 403)
	json.Unmarshal(call("POST", fmt.Sprintf("/wa/inbox/%d/import/", waID), `{"site_id":1}`, "admin", "", 201), &record)
	call("POST", fmt.Sprintf("/wa/inbox/%d/import/", waID), `{"site_id":1}`, "admin", "", 409)
	var count int64
	db.Table(whatsappTable).Count(&count)
	if count != 1 {
		t.Fatal("unexpected WhatsApp rows")
	}
	next := payload("wamid.next", w.PhoneID)
	call("POST", "/webhook/", next, "", sign(next), 200)
	var linked whatsappMessage
	db.Table(whatsappTable).Where("provider_id=?", "wamid.next").Take(&linked)
	if linked.RecordID == nil || *linked.RecordID != record.ID || linked.State != "imported" {
		t.Fatal("subsequent message lost ticket assignment")
	}
	var thread struct {
		Results  []whatsappMessage
		CanReply bool `json:"can_reply"`
	}
	json.Unmarshal(call("GET", fmt.Sprintf("/wa/tickets/%d/", record.ID), "", "admin", "", 200), &thread)
	if !thread.CanReply || len(thread.Results) != 2 {
		t.Fatal("WhatsApp thread or reply window")
	}
	// A customer message cannot smuggle in the staff rich-text marker.
	richText, _ := json.Marshal("<!--qdt-rich--><img src=x onerror=alert(1)>")
	rich := strings.Replace(strings.Replace(payload("wamid.rich", w.PhoneID), `"WhatsApp-Anfrage"`, string(richText), 1), `"wamid.next"`, `"wamid.rich"`, 1)
	call("POST", "/webhook/", rich, "", sign(rich), 200)
	var richComment serviceComment
	if err := db.Table("go_service_comment").Where("record_id=? AND body LIKE '%onerror%'", record.ID).Take(&richComment).Error; err != nil || strings.HasPrefix(richComment.Body, servicemail.RichPrefix) || richComment.Body != "<img src=x onerror=alert(1)>" {
		t.Fatalf("WhatsApp rich marker stored: %q %v", richComment.Body, err)
	}
	db.Exec("DELETE FROM go_service_comment WHERE id=?", richComment.ID)
	db.Exec("DELETE FROM " + whatsappTable + " WHERE provider_id='wamid.rich'")
	sends := 0
	w.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		sends++
		return serviceTestResponse(200, `{"messages":[{"id":"wamid.sent"}]}`), nil
	})}
	reply := `{"body":"Unsere Antwort","request_id":"12345678-1234-1234-1234-123456789012"}`
	for i := 0; i < 2; i++ {
		call("POST", fmt.Sprintf("/wa/tickets/%d/reply/", record.ID), reply, "admin", "", 200)
	}
	if sends != 1 {
		t.Fatal("reply sent more than once")
	}
	call("POST", fmt.Sprintf("/wa/tickets/%d/reply/", record.ID), reply, "reader", "", 403)
	if err := db.Table(whatsappTable).Where("direction='in'").Update("sent_at", time.Now().Add(-25*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", fmt.Sprintf("/wa/tickets/%d/reply/", record.ID), strings.Replace(reply, "123456789012", "123456789013", 1), "admin", "", 400)
	if sends != 1 {
		t.Fatal("closed reply window reached provider")
	}
	if err := db.Table(whatsappTable).Where("direction='in'").Update("sent_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	w.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		sends++
		return serviceTestResponse(503, `{"error":"private-provider-body"}`), nil
	})}
	failed := strings.Replace(reply, "123456789012", "123456789014", 1)
	for i := 0; i < 2; i++ {
		response := call("POST", fmt.Sprintf("/wa/tickets/%d/reply/", record.ID), failed, "admin", "", 409)
		if strings.Contains(string(response), "private-provider-body") {
			t.Fatal("provider details disclosed")
		}
	}
	if sends != 2 {
		t.Fatal("unconfirmed reply was sent again")
	}
	s.ServiceDesk.WhatsApp = nil
	call("GET", "/webhook/?hub.mode=subscribe&hub.verify_token="+w.VerifyToken+"&hub.challenge=123", "", "", "", 404)
	call("POST", fmt.Sprintf("/wa/tickets/%d/reply/", record.ID), reply, "admin", "", 503)
	var waSaved serviceRecord
	db.Table("go_service_record").Where("id=?", record.ID).Take(&waSaved)
	db.Table("go_service_outbound").Count(&after)
	if waSaved.PortalVisible || waSaved.RequesterID != nil || after != before {
		t.Fatal("WhatsApp granted portal access or queued email")
	}
}
