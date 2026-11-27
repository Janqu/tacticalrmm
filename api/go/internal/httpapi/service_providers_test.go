package httpapi

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func testServiceProvidersPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	tg := &servicemail.Telegram{Token: "123456789:" + strings.Repeat("t", 32), Secret: strings.Repeat("s", 32), WebhookURL: "https://api.example.test/service_desk/channels/telegram/webhook/"}
	tw := &servicemail.TwilioWhatsApp{SID: "AC" + strings.Repeat("a", 32), AuthToken: strings.Repeat("b", 32), From: "whatsapp:+49123456789", WebhookURL: "https://api.example.test/service_desk/channels/twilio/webhook/"}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{Telegram: tg, TwilioWhatsApp: tw}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		user := accounts.User{Username: "provider-tester", IsSuperuser: c.Get("X-Role") == "admin" || c.Get("X-Role") == "installer"}
		user.IsInstallerUser = c.Get("X-Role") == "installer"
		c.Locals("principal", &accounts.Principal{User: user, Role: &accounts.Role{CanListSites: true}})
		return c.Next()
	})
	app.Post("/telegram/", s.serviceTelegramWebhook)
	app.Post("/twilio/", s.serviceTwilioWebhook)
	app.Get("/channels/:provider/inbox/", serviceDeskAdminPermission, s.serviceWhatsAppInbox)
	app.Post("/channels/:provider/inbox/:pk/import/", serviceDeskAdminPermission, s.serviceWhatsAppImport)
	app.Get("/channels/:provider/tickets/:pk/", serviceReadPermission, s.serviceWhatsAppThread)
	app.Post("/channels/:provider/tickets/:pk/reply/", inventoryWritePermission, s.serviceWhatsAppReply)
	call := func(method, path, body, role, signature string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Role", role)
		req.Header.Set("Content-Type", "application/json")
		if path == "/telegram/" {
			req.Header.Set("X-Telegram-Bot-Api-Secret-Token", signature)
		}
		if path == "/twilio/" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Twilio-Signature", signature)
		}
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
	payload := fmt.Sprintf(`{"update_id":501,"message":{"message_id":10,"date":%d,"text":"Private Anfrage","from":{"id":1234567890,"is_bot":false},"chat":{"id":1234567890,"type":"private"}}}`, time.Now().Add(-25*time.Hour).Unix())
	call("POST", "/telegram/", payload, "", "wrong", 401)
	call("POST", "/telegram/", strings.Replace(payload, `"private"`, `"group"`, 1), "", tg.Secret, 200)
	for i := 0; i < 2; i++ {
		call("POST", "/telegram/", payload, "", tg.Secret, 200)
	}
	var inbox struct{ Results []whatsappMessage }
	json.Unmarshal(call("GET", "/channels/telegram/inbox/", "", "admin", "", 200), &inbox)
	if len(inbox.Results) != 1 {
		t.Fatal("Telegram group/dedup filtering")
	}
	tgID := inbox.Results[0].ID
	call("GET", "/channels/telegram/inbox/", "", "reader", "", 403)
	call("GET", "/channels/telegram/inbox/", "", "installer", "", 403)
	var ticket struct{ ID int64 }
	json.Unmarshal(call("POST", fmt.Sprintf("/channels/telegram/inbox/%d/import/", tgID), `{"site_id":1}`, "admin", "", 201), &ticket)
	tgSends, twReads, twSends := 0, 0, 0
	tg.Client = &http.Client{Transport: serviceTestTransport(func(*http.Request) (*http.Response, error) {
		tgSends++
		return serviceTestResponse(200, `{"ok":true,"result":{"message_id":22}}`), nil
	})}
	reply := `{"body":"Antwort","request_id":"11111111-1234-1234-1234-123456789012"}`
	for i := 0; i < 2; i++ {
		call("POST", fmt.Sprintf("/channels/telegram/tickets/%d/reply/", ticket.ID), reply, "admin", "", 200)
	}
	if tgSends != 1 {
		t.Fatal("Telegram 24h limit incorrectly applied or duplicate send")
	}
	messageID := "SM" + strings.Repeat("c", 32)
	params := url.Values{"AccountSid": {tw.SID}, "From": {"whatsapp:+49987654321"}, "To": {tw.From}, "MessageSid": {messageID}, "Body": {"Twilio-Anfrage"}, "NumMedia": {"0"}}
	sign := func(values url.Values) string {
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		text := tw.WebhookURL
		for _, key := range keys {
			text += key + values.Get(key)
		}
		hash := hmac.New(sha1.New, []byte(tw.AuthToken))
		hash.Write([]byte(text))
		return base64.StdEncoding.EncodeToString(hash.Sum(nil))
	}
	tw.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == "GET" {
			twReads++
			return serviceTestResponse(200, fmt.Sprintf(`{"sid":%q,"account_sid":%q,"from":%q,"to":%q,"date_created":%q}`, messageID, tw.SID, params.Get("From"), tw.From, time.Now().Add(-25*time.Hour).UTC().Format(time.RFC1123Z))), nil
		}
		twSends++
		req.ParseForm()
		if req.Form.Get("To") != params.Get("From") {
			t.Fatal("Twilio reply crossed contact")
		}
		return serviceTestResponse(201, `{"sid":"SM`+strings.Repeat("d", 32)+`"}`), nil
	})}
	call("POST", "/twilio/", params.Encode(), "", "wrong", 401)
	for i := 0; i < 2; i++ {
		call("POST", "/twilio/", params.Encode(), "", sign(params), 200)
	}
	if twReads != 1 {
		t.Fatal("Twilio retry fetched provider timestamp again")
	}
	json.Unmarshal(call("GET", "/channels/twilio/inbox/", "", "admin", "", 200), &inbox)
	if len(inbox.Results) != 1 {
		t.Fatal("provider inbox crossed channel")
	}
	twID := inbox.Results[0].ID
	call("POST", fmt.Sprintf("/channels/telegram/inbox/%d/import/", twID), `{"site_id":1}`, "admin", "", 404)
	var twTicket struct{ ID int64 }
	json.Unmarshal(call("POST", fmt.Sprintf("/channels/twilio/inbox/%d/import/", twID), `{"site_id":1}`, "admin", "", 201), &twTicket)
	if err := db.Table(whatsappTable).Where("id=?", twID).Update("record_id", ticket.ID).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", fmt.Sprintf("/channels/twilio/tickets/%d/reply/", ticket.ID), reply, "admin", "", 409)
	secondReply := strings.Replace(reply, "11111111", "22222222", 1)
	call("POST", fmt.Sprintf("/channels/twilio/tickets/%d/reply/", ticket.ID), secondReply, "admin", "", 400)
	if twSends != 0 {
		t.Fatal("delayed Twilio webhook extended reply window")
	}
	if err := db.Table(whatsappTable).Where("id=?", twID).Update("sent_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", fmt.Sprintf("/channels/twilio/tickets/%d/reply/", ticket.ID), secondReply, "admin", "", 200)
	if twSends != 1 || tgSends != 1 {
		t.Fatal("reply used wrong provider")
	}
	var thread struct {
		Results  []whatsappMessage
		CanReply bool `json:"can_reply"`
	}
	json.Unmarshal(call("GET", fmt.Sprintf("/channels/telegram/tickets/%d/", ticket.ID), "", "admin", "", 200), &thread)
	if len(thread.Results) != 2 || !thread.CanReply {
		t.Fatal("Telegram thread included Twilio messages")
	}
	for _, row := range thread.Results {
		if row.Provider != "telegram" {
			t.Fatal("thread provider boundary")
		}
	}
	json.Unmarshal(call("GET", fmt.Sprintf("/channels/meta/tickets/%d/", ticket.ID), "", "admin", "", 200), &thread)
	if len(thread.Results) != 0 {
		t.Fatal("legacy Meta thread leaked other channels")
	}
	var count int64
	db.Table("go_service_contact").Where("email=?", "1234567890").Count(&count)
	if count != 0 {
		t.Fatal("messaging triage created portal identity")
	}
}

func TestServiceProviderSettingsSecretsAndChannelPreservation(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{PortalURL: "https://portal.example.test", Provider: &messengerSettingsInput{Provider: "telegram", Enabled: true, Token: "123456789:" + strings.Repeat("t", 32), Secret: strings.Repeat("s", 32), WebhookURL: "https://api.example.test/service_desk/channels/telegram/webhook/"}}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	input.ExpectedVersion = 1
	input.Provider = &messengerSettingsInput{Provider: "twilio", Enabled: true, SID: "AC" + strings.Repeat("a", 32), Token: strings.Repeat("x", 32), From: "whatsapp:+49123456789", WebhookURL: "https://api.example.test/service_desk/channels/twilio/webhook/"}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ := store.current()
	if cfg.Telegram == nil || cfg.TwilioWhatsApp == nil || doc.PortalURL != input.PortalURL {
		t.Fatal("settings overwrote another service")
	}
	input.ExpectedVersion = 2
	input.Provider = nil
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	_, cfg, _ = store.current()
	if cfg.Telegram == nil || cfg.TwilioWhatsApp == nil {
		t.Fatal("mail update removed providers")
	}
	input.ExpectedVersion = 3
	input.Provider = &messengerSettingsInput{Provider: "telegram", Enabled: true, Token: "999999999:" + strings.Repeat("t", 32), WebhookURL: doc.Telegram.WebhookURL}
	if store.save(input) == nil {
		t.Fatal("bot change retained webhook secret")
	}
	input.Provider = &messengerSettingsInput{Provider: "twilio", Enabled: false, SID: doc.Twilio.SID, From: doc.Twilio.From, WebhookURL: doc.Twilio.WebhookURL, ClearSecrets: true}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ = store.current()
	if cfg.TwilioWhatsApp != nil || cfg.Telegram == nil || doc.Telegram.Token == "" || doc.Twilio.AuthToken != "" {
		t.Fatal("secret removal affected other provider")
	}
}

func TestServiceProviderSettingsAPISecretRedaction(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ServiceDesk: ServiceDeskConfig{Settings: store}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: c.Get("X-Role") == "admin"}})
		return c.Next()
	})
	app.Get("/:provider/settings/", serviceDeskAdminPermission, s.serviceProviderSettings)
	app.Put("/:provider/settings/", serviceDeskAdminPermission, s.serviceProviderSettings)
	secret := strings.Repeat("private_secret", 2)
	token := "123456789:" + strings.Repeat("t", 32)
	body := fmt.Sprintf(`{"enabled":true,"token":%q,"secret":%q,"webhook_url":"https://api.example.test/service_desk/channels/telegram/webhook/","expected_version":0}`, token, secret)
	for _, tc := range []struct {
		method, role, path, body string
		want                     int
	}{{"GET", "reader", "/telegram/settings/", "", 403}, {"PUT", "admin", "/telegram/settings/", body, 200}, {"GET", "admin", "/telegram/settings/", "", 200}, {"PUT", "admin", "/telegram/settings/", body, 409}, {"GET", "admin", "/unknown/settings/", "", 404}} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("X-Role", tc.role)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.want || strings.Contains(string(data), secret) || strings.Contains(string(data), token) {
			t.Fatalf("settings response: %d %s", res.StatusCode, data)
		}
	}
}
