package servicemail

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTwilioPublishedSignatureAndWhatsAppTransport(t *testing.T) {
	client := &TwilioWhatsApp{AuthToken: "12345", WebhookURL: "https://example.com/myapp.php?foo=1&bar=2"}
	params := url.Values{"CallSid": {"CA1234567890ABCDE"}, "Caller": {"+14158675310"}, "Digits": {"1234"}, "From": {"+14158675310"}, "To": {"+18005551212"}}
	if !client.Verify(params, "L/OH5YylLD5NRKLltdqwSvS0BnU=") {
		t.Fatal("Twilio published signature mismatch")
	}
	params.Set("Digits", "changed")
	if client.Verify(params, "L/OH5YylLD5NRKLltdqwSvS0BnU=") {
		t.Fatal("tampered body accepted")
	}
	client = &TwilioWhatsApp{SID: "AC" + strings.Repeat("a", 32), AuthToken: strings.Repeat("t", 32), From: "whatsapp:+49123456789", WebhookURL: "https://api.example.test/service_desk/channels/twilio/webhook/"}
	calls := 0
	id := "SM" + strings.Repeat("b", 32)
	client.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		user, password, ok := r.BasicAuth()
		if !ok || user != client.SID || password != client.AuthToken || r.URL.Host != "api.twilio.com" {
			t.Fatal("unsafe Twilio target/auth")
		}
		if r.Method == "GET" {
			return testResponse(200, `{"sid":"`+id+`","account_sid":"`+client.SID+`","from":"whatsapp:+49987654321","to":"`+client.From+`","date_created":"Thu, 29 Oct 2026 10:00:00 +0000"}`), nil
		}
		r.ParseForm()
		if r.Form.Get("To") != "whatsapp:+49987654321" || r.Form.Get("From") != client.From || r.Form.Get("Body") != "Antwort" {
			t.Fatal("Twilio routing mismatch")
		}
		return testResponse(201, `{"sid":"`+id+`"}`), nil
	})}
	if id, err := client.Send(context.Background(), "whatsapp:+49987654321", "Antwort"); err != nil || !strings.HasPrefix(id, "twilio:SM") {
		t.Fatal("Twilio send failed")
	}
	if _, err := client.Send(context.Background(), "+49987654321", "Antwort"); err == nil {
		t.Fatal("SMS destination accepted")
	}
	if _, err := client.Send(context.Background(), "whatsapp:+49987654321", strings.Repeat("x", 1601)); err == nil {
		t.Fatal("oversized Twilio reply accepted")
	}
	created, err := client.ReceivedAt(context.Background(), id, "whatsapp:+49987654321")
	if err != nil || created.Hour() != 10 || created.Location() != time.UTC || calls != 2 {
		t.Fatal("provider timestamp missing")
	}
}

func TestTelegramTransportAndWebhookRegistration(t *testing.T) {
	client := &Telegram{Token: "123456789:" + strings.Repeat("a", 32), Secret: strings.Repeat("s", 32), WebhookURL: "https://api.example.test/service_desk/channels/telegram/webhook/"}
	calls := 0
	client.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.telegram.org" || !strings.HasPrefix(r.URL.Path, "/bot"+client.Token+"/") || r.Method != "POST" {
			t.Fatal("unsafe Telegram target")
		}
		var payload map[string]any
		json.NewDecoder(r.Body).Decode(&payload)
		if strings.HasSuffix(r.URL.Path, "/setWebhook") {
			if payload["secret_token"] != client.Secret || payload["drop_pending_updates"] != false || payload["url"] != client.WebhookURL {
				t.Fatal("webhook registration dropped updates or lost secret")
			}
			return testResponse(200, `{"ok":true,"result":true}`), nil
		}
		if payload["chat_id"] != "1234567890" || payload["text"] != "<b>Antwort</b>" || payload["parse_mode"] != nil {
			t.Fatal("Telegram reply mismatch or unsafe formatting")
		}
		return testResponse(200, `{"ok":true,"result":{"message_id":42}}`), nil
	})}
	if err := client.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
	if id, err := client.Send(context.Background(), "1234567890", "<b>Antwort</b>"); err != nil || id != "telegram-out:123456789:1234567890:42" {
		t.Fatal("Telegram reply failed")
	}
	if _, err := client.Send(context.Background(), "-123456789", "no"); err == nil || calls != 2 {
		t.Fatal("group target accepted")
	}
	client.Client = &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		return testResponse(400, `{"ok":false,"description":"private-provider-body"}`), nil
	})}
	if err := client.Register(context.Background()); err == nil || strings.Contains(err.Error(), "private-provider-body") {
		t.Fatal("provider error disclosed")
	}
}
