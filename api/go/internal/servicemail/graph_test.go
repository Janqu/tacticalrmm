package servicemail

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func testResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestGraphCredentialsCursorsAndDelivery(t *testing.T) {
	g := &Graph{Config: Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "support@example.test"}}
	tokens, reads, sends := 0, 0, 0
	g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			tokens++
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("client_secret") != "secret" || r.Form.Get("scope") != "https://graph.microsoft.com/.default" {
				t.Fatal("invalid credential request")
			}
			return testResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		if r.URL.Host != "graph.microsoft.com" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Fatal("credential sent to wrong target")
		}
		if strings.HasSuffix(r.URL.Path, "/sendMail") {
			sends++
			return testResponse(202, ""), nil
		}
		reads++
		if !strings.Contains(r.Header.Get("Prefer"), `IdType="ImmutableId"`) || !strings.Contains(r.URL.Query().Get("$select"), "body") {
			t.Fatal("missing stable IDs or body selection")
		}
		return testResponse(200, `{"value":[],"@odata.deltaLink":"https://graph.microsoft.com/v1.0/users/support@example.test/mailFolders/inbox/messages/delta?$deltatoken=next"}`), nil
	})}
	p, err := g.Fetch(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Delta == "" {
		t.Fatal("missing cursor")
	}
	if err := g.Send(context.Background(), "customer@example.test", "Ticket #1", "Body"); err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []string{"http://graph.microsoft.com/v1.0/users/support@example.test/mailFolders/inbox/messages/delta", "https://evil.test/cursor", "https://graph.microsoft.com.evil.test/cursor", "https://graph.microsoft.com/v1.0/users/other@example.test/mailFolders/inbox/messages/delta", "https://graph.microsoft.com/v1.0/users/support@example.test/mailFolders/inbox/messages/delta#fragment", "https://user@graph.microsoft.com/v1.0/users/support@example.test/mailFolders/inbox/messages/delta"} {
		if _, err := g.Fetch(context.Background(), cursor); err == nil {
			t.Fatalf("accepted cursor %s", cursor)
		}
	}
	if tokens != 1 || reads != 1 || sends != 1 {
		t.Fatalf("unexpected requests: %d/%d/%d", tokens, reads, sends)
	}
}
func TestGraphRejectsInvalidContinuationAndKeepsErrorsPrivate(t *testing.T) {
	g := &Graph{Config: Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "support@example.test"}}
	g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return testResponse(401, `{"error_description":"secret"}`), nil
		}
		t.Fatal("unauthenticated request")
		return nil, nil
	})}
	if _, err := g.Fetch(context.Background(), ""); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("authentication error leaked provider response")
	}
	g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return testResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		return testResponse(200, `{"value":[],"@odata.nextLink":"https://evil.test/steal"}`), nil
	})}
	if _, err := g.Fetch(context.Background(), ""); err == nil {
		t.Fatal("unsafe continuation accepted")
	}
}
func TestGraphHTMLIsPlainText(t *testing.T) {
	var m Message
	m.Body.ContentType = "html"
	m.Body.Content = `<html><head><title>hidden</title></head><body><p>Änderung &amp; Test</p><script>secret()</script><div>Zweite<br>Zeile</div></body></html>`
	got := m.Text()
	if strings.Contains(got, "hidden") || strings.Contains(got, "secret") || strings.Contains(got, "<") || !strings.Contains(got, "Änderung & Test") || !strings.Contains(got, "Zweite\nZeile") {
		t.Fatalf("unexpected body %q", got)
	}
}

func TestGraphSendsFormattedTicketReplyAsHTML(t *testing.T) {
	g := &Graph{Config: Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "support@example.test"}}
	g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return testResponse(200, `{"access_token":"token","expires_in":3600}`), nil
		}
		var body struct {
			Message struct {
				Body struct{ ContentType, Content string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Message.Body.ContentType != "HTML" || body.Message.Body.Content != "<p>Hallo <strong>Team</strong></p>" {
			t.Fatalf("formatted mail lost: %+v %v", body, err)
		}
		return testResponse(202, ""), nil
	})}
	if err := g.Send(context.Background(), "customer@example.test", "Ticket", RichPrefix+"<p>Hallo <strong>Team</strong></p>"); err != nil {
		t.Fatal(err)
	}
}

func TestGraphInboxCheckIsReadOnlyAndRejectsProviderErrors(t *testing.T) {
	for _, body := range []string{`{"displayName":"Inbox","totalItemCount":12,"unreadItemCount":3}`, `{}`, `{"displayName":"Inbox","totalItemCount":1,"unreadItemCount":3}`, `secret-provider-error`} {
		g := &Graph{Config: Config{TenantID: "tenant", ClientID: "app", ClientSecret: "secret", Mailbox: "shared@example.test"}}
		reads := 0
		g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "login.microsoftonline.com" {
				return testResponse(200, `{"access_token":"token","expires_in":3600}`), nil
			}
			reads++
			if r.Method != "GET" || r.URL.Path != "/v1.0/users/shared@example.test/mailFolders/inbox" {
				t.Fatal("check changed messages or used wrong inbox")
			}
			return testResponse(200, body), nil
		})}
		inbox, err := g.CheckInbox(context.Background())
		if reads != 1 {
			t.Fatal("unexpected request count")
		}
		if strings.Contains(body, `"totalItemCount":12`) {
			if err != nil || inbox.Total != 12 || inbox.Unread != 3 {
				t.Fatal("folder counts missing")
			}
		} else if err == nil || strings.Contains(err.Error(), "secret-provider-error") {
			t.Fatal("invalid response accepted or exposed")
		}
	}
}

func TestGraphDelegatedTokenRotation(t *testing.T) {
	g := &Graph{Config: Config{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", Mailbox: "support@example.test", RefreshToken: "old"}}
	saved := false
	g.SaveRefreshToken = func(previous, next string) error {
		if previous != "old" || next != "new" {
			t.Fatal("wrong token rotation")
		}
		saved = true
		return nil
	}
	g.Client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "login.microsoftonline.com" {
			t.Fatal("unexpected graph request")
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "old" || r.Form.Get("scope") != "" {
			t.Fatal("incorrect delegated grant")
		}
		return testResponse(200, `{"access_token":"access","refresh_token":"new","expires_in":3600}`), nil
	})}
	if token, err := g.accessToken(context.Background()); err != nil || token != "access" || !saved || g.Config.RefreshToken != "new" {
		t.Fatalf("rotation failed: %q, %v", token, err)
	}
}
