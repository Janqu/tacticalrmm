package servicemail

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestSenderVerification(t *testing.T) {
	msg := func(from string, headers ...string) Message {
		var m Message
		m.From.EmailAddress.Address = from
		for i := 0; i+1 < len(headers); i += 2 {
			m.Headers = append(m.Headers, struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			}{headers[i], headers[i+1]})
		}
		return m
	}
	ar := "Authentication-Results"
	cases := []struct {
		name     string
		m        Message
		id       string
		exchange bool
		want     string
	}{
		{"not configured", msg("a@example.com", ar, "mx.our.test; dmarc=pass header.from=example.com"), "", false, VerifyUnknown},
		{"no header", msg("a@example.com"), "mx.our.test", false, VerifyUnknown},
		{"foreign authserv-id ignored", msg("a@example.com", ar, "mx.evil.test; dmarc=pass header.from=example.com"), "mx.our.test", false, VerifyUnknown},
		{"dmarc pass", msg("a@example.com", ar, "MX.our.test 1; spf=fail smtp.mailfrom=x.test; dmarc=pass (p=reject dis=none) header.from=example.com"), "mx.our.test", false, VerifyPass},
		{"dmarc for other domain", msg("a@example.com", ar, "mx.our.test; dmarc=pass header.from=evil.test"), "mx.our.test", false, VerifyFail},
		{"aligned dkim subdomain", msg("a@example.co.uk", ar, "mx.our.test; dkim=pass header.d=mail.example.co.uk; dmarc=none"), "mx.our.test", false, VerifyPass},
		{"dkim of public suffix sibling", msg("a@example.co.uk", ar, "mx.our.test; dkim=pass header.d=other.co.uk"), "mx.our.test", false, VerifyFail},
		{"dkim header.i", msg("a@example.com", ar, "mx.our.test; dkim=pass header.i=@example.com"), "mx.our.test", false, VerifyPass},
		{"failures", msg("a@example.com", ar, "mx.our.test; dkim=fail header.d=example.com; dmarc=fail header.from=example.com"), "mx.our.test", false, VerifyFail},
		{"comment cannot fake a result", msg("a@example.com", ar, "mx.our.test; dmarc=fail (dmarc=pass header.from=example.com) header.from=example.com"), "mx.our.test", false, VerifyFail},
		{"only the topmost trusted header counts", msg("a@example.com", ar, "mx.our.test; dmarc=fail header.from=example.com", ar, "mx.our.test; dmarc=pass header.from=example.com"), "mx.our.test", false, VerifyFail},
		{"exchange header without id", msg("a@example.com", ar, "spf=pass (sender IP is 192.0.2.1) smtp.mailfrom=example.com; dkim=pass (signature was verified) header.d=example.com;dmarc=pass action=none header.from=example.com;compauth=pass reason=100"), "contoso.onmicrosoft.com", true, VerifyPass},
		{"id-less header outside exchange", msg("a@example.com", ar, "dmarc=pass header.from=example.com"), "mx.our.test", false, VerifyUnknown},
		{"exchange internal sender", msg("a@contoso.test", "X-MS-Exchange-Organization-AuthAs", "Internal"), "contoso.onmicrosoft.com", true, VerifyPass},
		{"authas not trusted over imap", msg("a@contoso.test", "X-MS-Exchange-Organization-AuthAs", "Internal"), "mx.our.test", false, VerifyUnknown},
	}
	for _, c := range cases {
		if got := c.m.SenderVerification(c.id, c.exchange); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestIMAPKeepsAuthenticationResultsInOrder(t *testing.T) {
	raw := "Authentication-Results: mx.our.test; dmarc=pass header.from=example.com\r\nAuthentication-Results: mx.our.test; dmarc=fail header.from=example.com\r\nFrom: a@example.com\r\nSubject: x\r\nContent-Type: text/plain\r\n\r\nhi\r\n"
	m, err := parseIMAPMessage([]byte(raw), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if m.SenderVerification("mx.our.test", false) != VerifyPass {
		t.Fatalf("headers: %+v", m.Headers)
	}
}

func TestHTMLMailCanYieldRichMarkerAsText(t *testing.T) {
	// Text() is plain text; the ticket import must strip the marker it can contain.
	var m Message
	m.Body.ContentType, m.Body.Content = "html", "<p>&lt;!--qdt-rich--&gt;&lt;img src=x onerror=alert(1)&gt;</p>"
	if got := strings.TrimSpace(m.Text()); !strings.HasPrefix(got, RichPrefix) {
		t.Fatalf("precondition changed: %q", got)
	}
}

func TestGraphNotifyMarksAutoSubmittedAndSendDoesNot(t *testing.T) {
	var contentType, body string
	g := &Graph{Config: Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "support@example.test"}}
	g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return testResponse(200, `{"access_token":"token","expires_in":3600}`), nil
		}
		data, _ := io.ReadAll(r.Body)
		contentType, body = r.Header.Get("Content-Type"), string(data)
		return testResponse(202, ""), nil
	})}
	if err := g.Notify(context.Background(), "customer@example.test", "Ticket", "Erfasst", "watch@example.test"); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if contentType != "text/plain" || err != nil {
		t.Fatalf("not a MIME upload: %s %v", contentType, err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil || parsed.Header.Get("Auto-Submitted") != "auto-generated" || parsed.Header.Get("X-Auto-Response-Suppress") != "All" || parsed.Header.Get("From") != "<support@example.test>" || !strings.Contains(parsed.Header.Get("Cc"), "watch@example.test") {
		t.Fatalf("notification headers: %v %v", parsed, err)
	}
	if err := g.Send(context.Background(), "customer@example.test", "Ticket", "Von Hand"); err != nil {
		t.Fatal(err)
	}
	if contentType != "application/json" || strings.Contains(body, "Auto-Submitted") {
		t.Fatalf("technician reply marked automatic: %s", body)
	}
}
