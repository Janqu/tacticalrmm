// Package servicemail connects one explicitly configured Exchange Online mailbox.
package servicemail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"golang.org/x/net/html"
)

type Config struct{ TenantID, ClientID, ClientSecret, Mailbox, RefreshToken string }

const RichPrefix = "<!--qdt-rich-->"

func (c Config) Enabled() bool { return c.Mailbox != "" }
func (c Config) Validate() error {
	if c == (Config{}) {
		return nil
	}
	a, err := mail.ParseAddress(c.Mailbox)
	if err != nil || a.Address != c.Mailbox || c.ClientID == "" || c.ClientSecret == "" || c.TenantID == "" || strings.ContainsAny(c.TenantID, "/?#\\ \r\n") {
		return errors.New("incomplete service-desk Microsoft 365 configuration")
	}
	return nil
}

type Graph struct {
	Config Config
	IMAP   *IMAPConfig
	// Authserv-id of our own receiving server; empty disables SenderVerification.
	TrustedAuthServID string
	Client            *http.Client
	SaveRefreshToken  func(previous, next string) error
	mu                sync.Mutex
	token             string
	expires           time.Time
}

type Message struct {
	ID             string          `json:"id"`
	RFCMessageID   string          `json:"-"`
	ConversationID string          `json:"conversationId"`
	Subject        string          `json:"subject"`
	ReceivedAt     time.Time       `json:"receivedDateTime"`
	HasAttachments bool            `json:"hasAttachments"`
	IsDraft        bool            `json:"isDraft"`
	Removed        json.RawMessage `json:"@removed"`
	Headers        []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"internetMessageHeaders"`
	From struct {
		EmailAddress struct {
			Address string `json:"address"`
		} `json:"emailAddress"`
	} `json:"from"`
	Body struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}
type Page struct {
	Messages []Message `json:"value"`
	Next     string    `json:"@odata.nextLink"`
	Delta    string    `json:"@odata.deltaLink"`
}

func (g *Graph) client() *http.Client {
	base := g.Client
	if base == nil {
		base = http.DefaultClient
	}
	c := *base
	c.Timeout = 25 * time.Second
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
func (g *Graph) accessToken(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().Add(time.Minute).Before(g.expires) {
		return g.token, nil
	}
	if err := g.Config.Validate(); err != nil || !g.Config.Enabled() {
		return "", errors.New("Microsoft 365 is not configured")
	}
	values := url.Values{"client_id": {g.Config.ClientID}, "client_secret": {g.Config.ClientSecret}}
	if g.Config.RefreshToken == "" {
		values.Set("scope", "https://graph.microsoft.com/.default")
		values.Set("grant_type", "client_credentials")
	} else {
		values.Set("grant_type", "refresh_token")
		values.Set("refresh_token", g.Config.RefreshToken)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://login.microsoftonline.com/"+url.PathEscape(g.Config.TenantID)+"/oauth2/v2.0/token", strings.NewReader(values.Encode()))
	if err != nil {
		return "", errors.New("cannot prepare Microsoft authentication")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := g.client().Do(req)
	if err != nil {
		return "", errors.New("Microsoft authentication failed")
	}
	defer res.Body.Close()
	var result struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&result) != nil || result.AccessToken == "" || result.ExpiresIn < 1 {
		return "", errors.New("Microsoft authentication rejected")
	}
	if result.RefreshToken != "" && result.RefreshToken != g.Config.RefreshToken {
		if g.SaveRefreshToken == nil || g.SaveRefreshToken(g.Config.RefreshToken, result.RefreshToken) != nil {
			return "", errors.New("Microsoft refresh token could not be saved")
		}
		g.Config.RefreshToken = result.RefreshToken
	}
	g.token, g.expires = result.AccessToken, time.Now().Add(time.Duration(result.ExpiresIn)*time.Second)
	return g.token, nil
}
func (g *Graph) mailboxPath() string { return "/v1.0/users/" + url.PathEscape(g.Config.Mailbox) }
func (g *Graph) validCursor(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "graph.microsoft.com" && u.User == nil && u.Fragment == "" && u.Path == "/v1.0/users/"+g.Config.Mailbox+"/mailFolders/inbox/messages/delta"
}
func (g *Graph) request(ctx context.Context, method, target string, body []byte) (*http.Response, error) {
	return g.requestType(ctx, method, target, "application/json", body)
}
func (g *Graph) requestType(ctx context.Context, method, target, contentType string, body []byte) (*http.Response, error) {
	token, err := g.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid Microsoft request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Prefer", `outlook.body-content-type="text", IdType="ImmutableId", odata.maxpagesize=50`)
	res, err := g.client().Do(req)
	if err != nil {
		return nil, errors.New("Microsoft mailbox request failed")
	}
	if res.StatusCode == 401 {
		g.mu.Lock()
		g.expires = time.Time{}
		g.mu.Unlock()
	}
	return res, nil
}
func (g *Graph) Fetch(ctx context.Context, cursor string) (Page, error) {
	if g.IMAP != nil {
		return g.fetchIMAP(ctx, cursor)
	}
	var p Page
	if cursor == "" {
		query := url.Values{"$select": {"id,conversationId,subject,receivedDateTime,from,body,hasAttachments,isDraft,internetMessageHeaders"}, "changeType": {"created"}}
		cursor = "https://graph.microsoft.com" + g.mailboxPath() + "/mailFolders/inbox/messages/delta?" + query.Encode()
	}
	if !g.validCursor(cursor) {
		return p, errors.New("invalid Microsoft mailbox cursor")
	}
	res, err := g.request(ctx, http.MethodGet, cursor, nil)
	if err != nil {
		return p, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return p, errors.New("Microsoft mailbox sync rejected; cursor retained for review")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16*1024*1024+1))
	if err != nil || len(raw) > 16*1024*1024 || json.Unmarshal(raw, &p) != nil {
		return p, errors.New("invalid Microsoft mailbox response")
	}
	if (p.Next == "") == (p.Delta == "") || (p.Next != "" && !g.validCursor(p.Next)) || (p.Delta != "" && !g.validCursor(p.Delta)) {
		return Page{}, errors.New("invalid Microsoft mailbox continuation")
	}
	return p, nil
}

type Inbox struct {
	Name   string `json:"displayName"`
	Total  int64  `json:"totalItemCount"`
	Unread int64  `json:"unreadItemCount"`
}

// CheckInbox reads folder metadata only; it never changes messages or the sync cursor.
func (g *Graph) CheckInbox(ctx context.Context) (Inbox, error) {
	if g.IMAP != nil {
		return g.checkIMAP(ctx)
	}
	var inbox Inbox
	res, err := g.request(ctx, http.MethodGet, "https://graph.microsoft.com"+g.mailboxPath()+"/mailFolders/inbox?$select=displayName,totalItemCount,unreadItemCount", nil)
	if err != nil {
		return inbox, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&inbox) != nil || inbox.Name == "" || inbox.Total < 0 || inbox.Unread < 0 || inbox.Unread > inbox.Total {
		return Inbox{}, errors.New("Microsoft inbox access rejected")
	}
	return inbox, nil
}

// Send mails one recipient; cc are extra visible recipients (ticket watchers).
// Use it for text a person wrote; generated mail goes through Notify.
func (g *Graph) Send(ctx context.Context, recipient, subject, body string, cc ...string) error {
	return g.send(ctx, false, recipient, subject, body, cc)
}

// Notify sends generated mail (acknowledgements, links, surveys) marked
// Auto-Submitted: auto-generated (RFC 3834), so auto-responders stay quiet.
func (g *Graph) Notify(ctx context.Context, recipient, subject, body string, cc ...string) error {
	return g.send(ctx, true, recipient, subject, body, cc)
}

func (g *Graph) send(ctx context.Context, auto bool, recipient, subject, body string, cc []string) error {
	if g.IMAP != nil {
		return g.sendSMTP(ctx, auto, recipient, subject, body, cc)
	}
	copies := []any{}
	for _, value := range append([]string{recipient}, cc...) {
		address, err := mail.ParseAddress(value)
		if err != nil || address.Address != value {
			return errors.New("invalid service mail")
		}
		if value != recipient {
			copies = append(copies, map[string]any{"emailAddress": map[string]string{"address": value}})
		}
	}
	if strings.ContainsAny(subject, "\r\n\x00") {
		return errors.New("invalid service mail")
	}
	contentType := "Text"
	rich := strings.HasPrefix(body, RichPrefix)
	if rich {
		body = strings.TrimPrefix(body, RichPrefix)
		contentType = "HTML"
	}
	var payload []byte
	var err error
	mimeType := "application/json"
	if auto {
		// Graph only accepts X- custom headers in JSON; Auto-Submitted needs a MIME upload.
		var raw []byte
		raw, err = mailer.Encode(mailer.Settings{From: g.Config.Mailbox}, mailer.Message{Subject: subject, Body: body, HTML: rich, Recipients: []string{recipient}, Cc: cc, AutoSubmitted: true})
		payload, mimeType = []byte(base64.StdEncoding.EncodeToString(raw)), "text/plain"
	} else {
		payload, err = json.Marshal(map[string]any{"message": map[string]any{"subject": subject, "body": map[string]string{"contentType": contentType, "content": body}, "toRecipients": []any{map[string]any{"emailAddress": map[string]string{"address": recipient}}}, "ccRecipients": copies, "internetMessageHeaders": []map[string]string{{"name": "X-Auto-Response-Suppress", "value": "All"}}}, "saveToSentItems": true})
	}
	if err != nil {
		return err
	}
	res, err := g.requestType(ctx, http.MethodPost, "https://graph.microsoft.com"+g.mailboxPath()+"/sendMail", mimeType, payload)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 202 {
		return errors.New("Microsoft mail delivery not accepted")
	}
	return nil
}

// Text never exposes provider HTML to a browser, including an HTML-only sender.
func (m Message) Text() string {
	if !strings.EqualFold(m.Body.ContentType, "html") {
		return m.Body.Content
	}
	doc, err := html.Parse(strings.NewReader(m.Body.Content))
	if err != nil {
		return ""
	}
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "head") {
			return
		}
		if n.Type == html.TextNode {
			out.WriteString(n.Data)
		}
		if n.Type == html.ElementNode && (n.Data == "br" || n.Data == "p" || n.Data == "div" || n.Data == "li") {
			out.WriteByte('\n')
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if n.Type == html.ElementNode && (n.Data == "p" || n.Data == "div" || n.Data == "li") {
			out.WriteByte('\n')
		}
	}
	walk(doc)
	return strings.TrimSpace(out.String())
}
