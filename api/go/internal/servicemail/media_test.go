package servicemail

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestServiceMediaValidation(t *testing.T) {
	var data bytes.Buffer
	png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	good := []Media{{Name: "../../screenshot.png", Data: data.Bytes()}, {Name: "test.pdf", Data: []byte("%PDF-1.4\nfixture")}, {Name: "notes.txt", Data: []byte("diagnostic text")}}
	for _, m := range good {
		out, e := ValidateMedia(m)
		if e != nil || strings.Contains(out.Name, "/") {
			t.Fatalf("valid file rejected %q %v", m.Name, e)
		}
	}
	for _, m := range []Media{{Name: "x.png", Data: []byte("<svg onload='alert(1)'>")}, {Name: "x.html", Data: []byte("<html>unsafe</html>")}, {Name: "x.docx", Data: []byte("not an office file")}, {Name: "x.pdf", Data: bytes.Repeat([]byte("x"), MaxMediaBytes+1)}} {
		if _, e := ValidateMedia(m); e == nil {
			t.Fatal("unsafe or oversized file accepted")
		}
	}
	if ValidateMediaFor("twilio", Media{MIME: "application/pdf"}, "caption") == nil || ValidateMediaFor("meta", Media{MIME: "image/png", Data: make([]byte, 6*1024*1024)}, "") == nil {
		t.Fatal("channel constraints ignored")
	}
}
func TestTelegramMediaCredentialsAndMultipart(t *testing.T) {
	bot := &Telegram{Token: "123456:" + strings.Repeat("t", 32), Secret: strings.Repeat("s", 32), WebhookURL: "https://api.example.test/service_desk/channels/telegram/webhook/"}
	bot.Client = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.telegram.org" || !strings.HasSuffix(req.URL.Path, "/sendDocument") {
			t.Fatal("wrong upload host")
		}
		if req.ParseMultipartForm(1024*1024) != nil || req.FormValue("caption") != "Report" || req.FormValue("chat_id") != "123456789" {
			t.Fatal("invalid multipart")
		}
		f, _, e := req.FormFile("document")
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		data, _ := io.ReadAll(f)
		if string(data) != "%PDF-1.4\nfixture" {
			t.Fatal("file changed")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":8}}`))}, nil
	})}
	id, e := bot.SendMedia(context.Background(), "123456789", "Report", Media{Name: "report.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4\nfixture")}, "")
	if e != nil || !strings.HasSuffix(id, ":8") {
		t.Fatal(id, e)
	}
	calls := 0
	bot.Client = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"file_path":"../private"}}`))}, nil
	})}
	if _, e := bot.DownloadMedia(context.Background(), MediaRef{RemoteID: "test", Name: "file.pdf"}); e == nil || calls != 1 {
		t.Fatal("unsafe file path followed")
	}
}
func TestTwilioTemplateApprovalAndPayload(t *testing.T) {
	tw := &TwilioWhatsApp{SID: "AC" + strings.Repeat("a", 32), AuthToken: strings.Repeat("t", 32), From: "whatsapp:+49123456789", WebhookURL: "https://api.example.test/service_desk/channels/twilio/webhook/"}
	sid := "HX" + strings.Repeat("b", 32)
	approved := true
	sends := 0
	tw.Client = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		var data any
		switch {
		case strings.HasSuffix(req.URL.Path, "/ApprovalRequests"):
			status := "rejected"
			if approved {
				status = "approved"
			}
			data = map[string]any{"sid": sid, "account_sid": tw.SID, "whatsapp": map[string]string{"status": status}}
		case req.URL.Host == "content.twilio.com":
			data = map[string]any{"sid": sid, "account_sid": tw.SID, "friendly_name": "Ticket aktualisiert", "language": "de", "types": map[string]any{"twilio/text": map[string]string{"body": "Hallo {{1}}, Ticket {{2}} ist bereit."}}}
		default:
			sends++
			req.ParseForm()
			if req.Form.Get("ContentSid") != sid || req.Form.Get("Body") != "" || req.Form.Get("To") != "whatsapp:+49987654321" {
				t.Fatal("template sent as plain text or wrong recipient")
			}
			return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"sid":"SM` + strings.Repeat("c", 32) + `"}`))}, nil
		}
		b, _ := json.Marshal(data)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}
	tpl, e := tw.ApprovedTemplate(context.Background(), sid)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := RenderTemplate(tpl, map[string]string{"1": "Kunde"}); e == nil {
		t.Fatal("missing placeholder accepted")
	}
	if _, e := tw.SendTemplate(context.Background(), "whatsapp:+49987654321", tpl, map[string]string{"1": "Kunde", "2": "42"}); e != nil || sends != 1 {
		t.Fatal(e)
	}
	approved = false
	if _, e := tw.ApprovedTemplate(context.Background(), sid); e == nil {
		t.Fatal("rejected template accepted")
	}
}

func TestWhatsAppMediaUploadAndTemplate(t *testing.T) {
	w := &WhatsApp{PhoneID: "123456789", BusinessID: "987654321", Version: "v23.0", Token: strings.Repeat("t", 32), AppSecret: strings.Repeat("s", 32), VerifyToken: strings.Repeat("v", 32)}
	uploads, sends := 0, 0
	w.Client = &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "graph.facebook.com" || req.Header.Get("Authorization") != "Bearer "+w.Token {
			t.Fatal("credentials went to wrong host")
		}
		if strings.HasSuffix(req.URL.Path, "/phone_numbers") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"123456789"}]}`))}, nil
		}
		if strings.HasSuffix(req.URL.Path, "/message_templates") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"name":"ticket_update","language":"de","status":"APPROVED","components":[{"type":"BODY","text":"Hallo {{1}}"}]},{"name":"rejected","language":"de","status":"REJECTED","components":[{"type":"BODY","text":"No"}]}]}`))}, nil
		}
		if strings.HasSuffix(req.URL.Path, "/media") {
			uploads++
			if req.ParseMultipartForm(1024*1024) != nil {
				t.Fatal("bad upload")
			}
			f, _, e := req.FormFile("file")
			if e != nil {
				t.Fatal(e)
			}
			f.Close()
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"12345678900"}`))}, nil
		}
		sends++
		var payload map[string]any
		json.NewDecoder(req.Body).Decode(&payload)
		if sends == 1 {
			doc := payload["document"].(map[string]any)
			if payload["type"] != "document" || doc["id"] != "12345678900" || doc["filename"] != "report.pdf" {
				t.Fatal("bad media send")
			}
		} else if payload["type"] != "template" {
			t.Fatal("template sent as plain text")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"messages":[{"id":"wamid.test"}]}`))}, nil
	})}
	if _, e := w.SendMedia(context.Background(), "49123456789", "Report", Media{Name: "report.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4\nfixture")}, ""); e != nil {
		t.Fatal(e)
	}
	tpl, e := w.ApprovedTemplate(context.Background(), "ticket_update:de")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := w.SendTemplate(context.Background(), "49123456789", tpl, map[string]string{"1": "Kunde"}); e != nil {
		t.Fatal(e)
	}
	if uploads != 1 || sends != 2 {
		t.Fatal("wrong media/template request sequence")
	}
	if _, e := w.ApprovedTemplate(context.Background(), "rejected:de"); e == nil {
		t.Fatal("rejected Meta template accepted")
	}
}
