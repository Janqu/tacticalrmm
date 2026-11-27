package servicemail

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestWhatsAppSignatureAndReply(t *testing.T) {
	w := &WhatsApp{PhoneID: "123456789", Version: "v23.0", Token: strings.Repeat("t", 32), AppSecret: strings.Repeat("s", 32), VerifyToken: strings.Repeat("v", 32)}
	body := []byte(`{"object":"whatsapp_business_account"}`)
	h := hmac.New(sha256.New, []byte(w.AppSecret))
	h.Write(body)
	signature := "sha256=" + hex.EncodeToString(h.Sum(nil))
	if !w.Verify(body, signature) || w.Verify(append(body, ' '), signature) || w.Verify(body, "sha256=bad") || w.Verify(body, "") {
		t.Fatal("webhook signature verification")
	}
	calls := 0
	w.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "graph.facebook.com" || r.URL.Path != "/v23.0/123456789/messages" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer "+w.Token {
			t.Fatal("unsafe provider request")
		}
		var data map[string]any
		if json.NewDecoder(r.Body).Decode(&data) != nil || data["to"] != "491234567890" || data["type"] != "text" {
			t.Fatal("recipient/payload mismatch")
		}
		return testResponse(200, `{"messages":[{"id":"wamid.reply"}]}`), nil
	})}
	if id, err := w.Send(context.Background(), "491234567890", "Serviceantwort"); err != nil || id != "wamid.reply" {
		t.Fatal("reply failed")
	}
	if _, err := w.Send(context.Background(), "https://evil.test", "no"); err == nil || calls != 1 {
		t.Fatal("unsafe recipient reached provider")
	}
	w.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		return testResponse(401, `{"error":"private-provider-body"}`), nil
	})}
	if _, err := w.Send(context.Background(), "491234567890", "Reply"); err == nil || strings.Contains(err.Error(), "private-provider-body") {
		t.Fatal("provider response leaked")
	}
}
