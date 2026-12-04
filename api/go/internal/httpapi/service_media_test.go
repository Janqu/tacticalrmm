package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestServiceMediaHEAD(t *testing.T) {
	app := fiber.New()
	handler := func(c fiber.Ctx) error {
		return sendServiceFile(c, serviceChannelFile{Name: "report.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4\nfixture")})
	}
	app.Get("/file", handler)
	app.Head("/file", handler)
	req := httptest.NewRequest("HEAD", "/file", nil)
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || res.ContentLength != 16 || len(body) != 0 || res.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("invalid media HEAD: %d length=%d body=%d", res.StatusCode, res.ContentLength, len(body))
	}
}

func testServiceMediaPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	tw := &servicemail.TwilioWhatsApp{SID: "AC" + strings.Repeat("e", 32), AuthToken: strings.Repeat("t", 32), From: "whatsapp:+49123456789", WebhookURL: "https://api.example.test/service_desk/channels/twilio/webhook/"}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{TwilioWhatsApp: tw}}
	var restrictedID int64
	db.Table("accounts_role").Where("name=?", "Service desk").Select("id").Scan(&restrictedID)
	app := fiber.New(fiber.Config{BodyLimit: 11 * 1024 * 1024, ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		role := &accounts.Role{ID: restrictedID, CanListSites: true}
		if c.Get("X-Role") == "writer" {
			role.CanManageSites = true
		}
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "media-tester", IsSuperuser: c.Get("X-Role") == "admin"}, Role: role})
		return c.Next()
	})
	app.Post("/channels/:provider/tickets/:pk/files/", inventoryWritePermission, s.serviceMediaUpload)
	app.Post("/channels/:provider/tickets/:pk/reply/", inventoryWritePermission, s.serviceWhatsAppReply)
	app.Get("/channels/:provider/messages/:pk/media/:index/", serviceReadPermission, s.serviceMediaDownload)
	app.Get("/public/:pk/", s.serviceTwilioMedia)
	app.Get("/channels/:provider/templates/", inventoryWritePermission, s.serviceMessageTemplates)
	app.Post("/telegram-webhook/", s.serviceTelegramWebhook)
	app.Get("/channels/:provider/inbox/", serviceDeskAdminPermission, s.serviceWhatsAppInbox)
	request := func(req *http.Request, want int) []byte {
		t.Helper()
		res, e := app.Test(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s = %d want %d %s", req.Method, req.URL.Path, res.StatusCode, want, data)
		}
		return data
	}
	call := func(method, path, body, role string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Role", role)
		req.Header.Set("Content-Type", "application/json")
		return request(req, want)
	}
	ticket := serviceRecord{Kind: "tickets", SiteID: 2, Title: "Media isolation", Body: "private", Status: "open", Priority: "normal", Version: 1, Author: "tester", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if e := db.Table("go_service_record").Create(&ticket).Error; e != nil {
		t.Fatal(e)
	}
	inID := "twilio:SM" + strings.Repeat("e", 32)
	message := whatsappMessage{Provider: "twilio", ProviderID: &inID, PhoneID: tw.Account(), Sender: "whatsapp:+49987654321", Body: "customer", Direction: "in", State: "imported", RecordID: &ticket.ID, SentAt: time.Now().UTC()}
	if e := db.Table(whatsappTable).Create(&message).Error; e != nil {
		t.Fatal(e)
	}
	upload := func(name, data, role string, want int) []byte {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		f, _ := w.CreateFormFile("file", name)
		f.Write([]byte(data))
		w.Close()
		req := httptest.NewRequest("POST", fmt.Sprintf("/channels/twilio/tickets/%d/files/", ticket.ID), &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("X-Role", role)
		return request(req, want)
	}
	upload("bad.png", "<svg onload='x'>", "admin", 400)
	upload("report.pdf", "%PDF-1.4\nprivate report", "reader", 403)
	var file serviceChannelFile
	json.Unmarshal(upload("report.pdf", "%PDF-1.4\nprivate report", "admin", 201), &file)
	if file.ID == 0 {
		t.Fatal("file not saved")
	}
	sends := 0
	catalog := 0
	sid := "HX" + strings.Repeat("f", 32)
	mediaURL := ""
	tw.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "content.twilio.com" {
			catalog++
			if strings.HasSuffix(req.URL.Path, "/ApprovalRequests") {
				return serviceTestResponse(200, fmt.Sprintf(`{"sid":%q,"account_sid":%q,"whatsapp":{"status":"approved"}}`, sid, tw.SID)), nil
			}
			return serviceTestResponse(200, fmt.Sprintf(`{"sid":%q,"account_sid":%q,"friendly_name":"Update","language":"de","types":{"twilio/text":{"body":"Hallo {{1}}"}}}`, sid, tw.SID)), nil
		}
		sends++
		req.ParseForm()
		if req.Form.Get("MediaUrl") != "" {
			mediaURL = req.Form.Get("MediaUrl")
			u, e := url.Parse(mediaURL)
			if e != nil || u.Host != "api.example.test" {
				t.Fatal("bad public media origin")
			}
			capPath := fmt.Sprintf("/public/%d/?%s", file.ID, u.RawQuery)
			call("GET", capPath, "", "", 200)
		}
		return serviceTestResponse(201, fmt.Sprintf(`{"sid":"SM%032x"}`, sends)), nil
	})}
	replyPath := fmt.Sprintf("/channels/twilio/tickets/%d/reply/", ticket.ID)
	reply := fmt.Sprintf(`{"body":"","file_id":%d,"request_id":"aaaaaaaa-1234-1234-1234-123456789012"}`, file.ID)
	for i := 0; i < 2; i++ {
		call("POST", replyPath, reply, "admin", 200)
	}
	if sends != 1 {
		t.Fatal("media resent")
	}
	call("POST", replyPath, strings.Replace(reply, `"body":""`, `"body":"changed"`, 1), "admin", 400)
	call("GET", fmt.Sprintf("/public/%d/?media_token=%s", file.ID, strings.Repeat("0", 64)), "", "", 404)
	var out whatsappMessage
	db.Table(whatsappTable).Where("request_id=?", "aaaaaaaa-1234-1234-1234-123456789012").Take(&out)
	download := fmt.Sprintf("/channels/twilio/messages/%d/media/0/", out.ID)
	call("GET", download, "", "reader", 404)
	call("GET", download, "", "admin", 409) // no scanner: unscanned needs confirmation
	data := call("GET", download+"?unscanned=1", "", "admin", 200)
	if string(data) != "%PDF-1.4\nprivate report" {
		t.Fatal("attachment lost")
	}
	call("GET", fmt.Sprintf("/channels/telegram/messages/%d/media/0/", out.ID), "", "admin", 404)
	db.Table(serviceFileTable).Where("id=?", file.ID).Update("token_until", time.Now().Add(-time.Minute))
	u, _ := url.Parse(mediaURL)
	call("GET", fmt.Sprintf("/public/%d/?%s", file.ID, u.RawQuery), "", "", 404)
	// Old inbound messages forbid arbitrary text/media but allow an approved template with explicit consent.
	db.Table(whatsappTable).Where("id=?", message.ID).Update("sent_at", time.Now().Add(-25*time.Hour))
	plain := `{"body":"outside window","request_id":"bbbbbbbb-1234-1234-1234-123456789012"}`
	call("POST", replyPath, plain, "admin", 400)
	tpl := fmt.Sprintf(`{"body":"","template_id":%q,"variables":{"1":"Kunde"},"consent":true,"request_id":"cccccccc-1234-1234-1234-123456789012"}`, sid)
	call("POST", replyPath, strings.Replace(tpl, `"consent":true`, `"consent":false`, 1), "admin", 400)
	for i := 0; i < 2; i++ {
		call("POST", replyPath, tpl, "admin", 200)
	}
	if sends != 2 || catalog < 2 {
		t.Fatal("template did not use approval checks and dedup")
	}
	call("POST", replyPath, strings.Replace(tpl, "Kunde", "Changed", 1), "admin", 409)
	if e := db.Table(serviceFileTable).Where("id=?", file.ID).Delete(&serviceChannelFile{}).Error; e != nil {
		t.Fatal(e)
	}
	// Authenticated inbound media retains only private provider references, then caches verified bytes.
	tg := &servicemail.Telegram{Token: "987654321:" + strings.Repeat("t", 32), Secret: strings.Repeat("s", 32), WebhookURL: "https://api.example.test/service_desk/channels/telegram/webhook/"}
	s.ServiceDesk.Telegram = tg
	payload := fmt.Sprintf(`{"update_id":9999,"message":{"message_id":99,"date":%d,"from":{"id":1234567890},"chat":{"id":1234567890,"type":"private"},"document":{"file_id":"private_file_reference","file_name":"report.pdf","mime_type":"application/pdf"}}}`, time.Now().Unix())
	req := httptest.NewRequest("POST", "/telegram-webhook/", strings.NewReader(payload))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", tg.Secret)
	request(req, 200)
	var pending struct {
		Results []struct {
			ID          int64              `json:"id"`
			Attachments []serviceMediaView `json:"attachments"`
		}
	}
	data = call("GET", "/channels/telegram/inbox/", "", "admin", 200)
	json.Unmarshal(data, &pending)
	if strings.Contains(string(data), "private_file_reference") {
		t.Fatal("provider media reference disclosed")
	}
	var incoming int64
	for _, row := range pending.Results {
		if len(row.Attachments) > 0 && row.Attachments[0].Name == "report.pdf" {
			incoming = row.ID
		}
	}
	if incoming == 0 {
		t.Fatal("incoming attachment not retained")
	}
	mediaPath := fmt.Sprintf("/channels/telegram/messages/%d/media/0/", incoming)
	call("GET", mediaPath, "", "reader", 403)
	reads := 0
	tg.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		reads++
		if req.Method == "POST" {
			return serviceTestResponse(200, `{"ok":true,"result":{"file_path":"documents/report.pdf","file_size":20}}`), nil
		}
		return serviceTestResponse(200, "%PDF-1.4\ncached inbound"), nil
	})}
	s.Scanner = fakeClamd(t)
	for i := 0; i < 2; i++ {
		if string(call("GET", mediaPath, "", "admin", 200)) != "%PDF-1.4\ncached inbound" {
			t.Fatal("inbound media lost")
		}
	}
	if reads != 2 {
		t.Fatal("cached file fetched again")
	}
	// Infected customer media is never served, not even after confirmation.
	db.Table(serviceFileTable).Where("message_id=?", incoming).Update("data", append([]byte("%PDF-1.4\n"), testEICAR()...))
	call("GET", mediaPath+"?unscanned=1", "", "admin", 403)
	var blocked int64
	db.Table("logs_auditlog").Where("action='virus_found' AND message='Infected channel file blocked'").Count(&blocked)
	if blocked != 1 {
		t.Fatal("infected media not audited")
	}
}
