package servicemail

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/emersion/go-imap"
	imapclient "github.com/emersion/go-imap/client"
	"golang.org/x/net/html/charset"
)

type IMAPConfig struct {
	Host, Username, Password             string
	Port                                 int
	SMTPHost, SMTPUsername, SMTPPassword string
	SMTPPort                             int
	Folders                              []string `json:"folders,omitempty"`
}

func (c IMAPConfig) folders() []string {
	if len(c.Folders) == 0 {
		return []string{"INBOX"}
	}
	return c.Folders
}

func (c IMAPConfig) Validate() error {
	validHost := func(host string) bool {
		return host != "" && len(host) <= 253 && !strings.ContainsAny(host, ":/\\@ \t\r\n\x00")
	}
	if !validHost(c.Host) || !validHost(c.SMTPHost) || c.Port != 993 || c.SMTPPort != 465 && c.SMTPPort != 587 || c.Username == "" || c.Password == "" || c.SMTPUsername == "" || c.SMTPPassword == "" || len(c.Password) > 4096 || len(c.SMTPPassword) > 4096 || strings.ContainsAny(c.Username+c.Password+c.SMTPUsername+c.SMTPPassword, "\x00\r\n") {
		return errors.New("invalid IMAP/SMTP configuration")
	}
	if len(c.Folders) > 20 {
		return errors.New("too many IMAP folders")
	}
	seen := map[string]bool{}
	for _, folder := range c.Folders {
		if strings.TrimSpace(folder) == "" || len(folder) > 255 || strings.ContainsAny(folder, "\x00\r\n") || seen[strings.ToLower(folder)] {
			return errors.New("invalid IMAP folder")
		}
		seen[strings.ToLower(folder)] = true
	}
	return nil
}

func (g *Graph) dialIMAP(ctx context.Context) (*imapclient.Client, error) {
	if err := g.IMAP.Validate(); err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	c, err := imapclient.DialWithDialerTLS(dialer, net.JoinHostPort(g.IMAP.Host, strconv.Itoa(g.IMAP.Port)), &tls.Config{ServerName: g.IMAP.Host, MinVersion: tls.VersionTLS12})
	if err != nil {
		return nil, errors.New("IMAP connection failed")
	}
	c.Timeout = 20 * time.Second
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	// The caller closes the client; stop only disarms the cancellation hook.
	_ = stop
	if err := c.Login(g.IMAP.Username, g.IMAP.Password); err != nil {
		_ = c.Close()
		return nil, errors.New("IMAP authentication failed")
	}
	return c, nil
}

func (g *Graph) checkIMAP(ctx context.Context) (Inbox, error) {
	c, err := g.dialIMAP(ctx)
	if err != nil {
		return Inbox{}, err
	}
	defer c.Close()
	folders := g.IMAP.folders()
	inbox := Inbox{Name: folders[0]}
	if len(folders) > 1 {
		inbox.Name = fmt.Sprintf("%d IMAP-Ordner", len(folders))
	}
	for _, folder := range folders {
		box, err := c.Status(folder, []imap.StatusItem{imap.StatusMessages, imap.StatusUnseen})
		if err != nil {
			return Inbox{}, errors.New("IMAP folder unavailable")
		}
		inbox.Total += int64(box.Messages)
		inbox.Unread += int64(box.Unseen)
	}
	return inbox, nil
}

func (g *Graph) ListFolders(ctx context.Context) ([]string, error) {
	if g.IMAP == nil {
		return nil, errors.New("IMAP is not configured")
	}
	c, err := g.dialIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	items := make(chan *imap.MailboxInfo)
	done := make(chan error, 1)
	go func() { done <- c.List("", "*", items) }()
	folders := []string{}
	for item := range items {
		if item == nil || item.Name == "" || len(item.Name) > 255 || strings.ContainsAny(item.Name, "\x00\r\n") {
			continue
		}
		selectable := true
		for _, attr := range item.Attributes {
			if strings.EqualFold(attr, imap.NoSelectAttr) {
				selectable = false
			}
		}
		if selectable && len(folders) < 200 {
			folders = append(folders, item.Name)
		}
	}
	if err := <-done; err != nil {
		return nil, errors.New("IMAP folder list unavailable")
	}
	sort.Strings(folders)
	return folders, nil
}

type imapFolderCursor struct {
	Folders map[string]string `json:"folders"`
	Next    int               `json:"next"`
}

func decodeIMAPCursor(raw string) (imapFolderCursor, error) {
	state := imapFolderCursor{Folders: map[string]string{}}
	if raw == "" {
		return state, nil
	}
	if strings.HasPrefix(raw, "imap:") {
		state.Folders["INBOX"] = raw
		return state, nil
	}
	if !strings.HasPrefix(raw, "imap2:") || len(raw) > 8192 {
		return state, errors.New("IMAP cursor invalid")
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(raw, "imap2:"))
	if err != nil || json.Unmarshal(data, &state) != nil || state.Folders == nil {
		return state, errors.New("IMAP cursor invalid")
	}
	return state, nil
}

func encodeIMAPCursor(state imapFolderCursor) string {
	data, _ := json.Marshal(state)
	return "imap2:" + base64.RawURLEncoding.EncodeToString(data)
}

func (g *Graph) fetchIMAP(ctx context.Context, cursor string) (Page, error) {
	state, err := decodeIMAPCursor(cursor)
	if err != nil {
		return Page{}, err
	}
	c, err := g.dialIMAP(ctx)
	if err != nil {
		return Page{}, err
	}
	defer c.Close()
	folders := g.IMAP.folders()
	if state.Next < 0 || state.Next >= len(folders) {
		state.Next = 0
	}
	page := Page{Messages: []Message{}}
	updated := imapFolderCursor{Folders: map[string]string{}}
	for _, folder := range folders {
		updated.Folders[folder] = state.Folders[folder]
	}
	for offset := range folders {
		index := (state.Next + offset) % len(folders)
		folder := folders[index]
		messages, next, err := fetchIMAPFolder(c, folder, updated.Folders[folder], 50-len(page.Messages))
		if err != nil {
			return Page{}, err
		}
		page.Messages = append(page.Messages, messages...)
		updated.Folders[folder] = next
		updated.Next = (index + 1) % len(folders)
		if len(page.Messages) == 50 {
			break
		}
	}
	if len(page.Messages) == 50 {
		page.Next = encodeIMAPCursor(updated)
	} else {
		page.Delta = encodeIMAPCursor(updated)
	}
	return page, nil
}

func fetchIMAPFolder(c *imapclient.Client, folder, cursor string, limit int) ([]Message, string, error) {
	box, err := c.Select(folder, true)
	if err != nil {
		return nil, "", errors.New("IMAP folder unavailable")
	}
	var last uint32
	fresh := cursor == ""
	if cursor != "" {
		parts := strings.Split(cursor, ":")
		if len(parts) != 3 || parts[0] != "imap" {
			return nil, "", errors.New("IMAP cursor invalid")
		}
		validity, err := strconv.ParseUint(parts[1], 10, 32)
		if err != nil {
			return nil, "", errors.New("IMAP cursor invalid")
		}
		uid, err := strconv.ParseUint(parts[2], 10, 32)
		if err != nil {
			return nil, "", errors.New("IMAP cursor invalid")
		}
		last = uint32(uid)
		if uint32(validity) != box.UidValidity {
			last, fresh = 0, true
		}
	}
	if last == ^uint32(0) {
		return nil, cursor, nil
	}
	uids := &imap.SeqSet{}
	uids.AddRange(last+1, 0)
	found, err := c.UidSearch(&imap.SearchCriteria{Uid: uids})
	if err != nil {
		return nil, "", fmt.Errorf("IMAP search failed: %w", err)
	}
	sort.Slice(found, func(i, j int) bool { return found[i] < found[j] })
	if fresh {
		// Start after the newest message: mail from before the first sync is never imported
		// (sync skips it anyway), and reading a large folder's history would exceed the timeout.
		if len(found) > 0 {
			last = found[len(found)-1]
		}
		return nil, fmt.Sprintf("imap:%d:%d", box.UidValidity, last), nil
	}
	if len(found) > limit {
		found = found[:limit]
	}
	if len(found) == 0 {
		return nil, fmt.Sprintf("imap:%d:%d", box.UidValidity, last), nil
	}
	section := &imap.BodySectionName{Peek: true}
	result := make(chan *imap.Message)
	requested := &imap.SeqSet{}
	for _, uid := range found {
		requested.AddNum(uid)
	}
	fetchError := make(chan error, 1)
	go func() {
		fetchError <- c.UidFetch(requested, []imap.FetchItem{imap.FetchUid, imap.FetchRFC822Size, imap.FetchInternalDate, section.FetchItem()}, result)
	}()
	messages := make([]Message, 0, len(found))
	var parseError error
	for item := range result {
		if parseError != nil {
			continue
		}
		if item == nil || item.Uid == 0 {
			parseError = errors.New("IMAP message invalid; cursor retained")
			continue
		}
		// An unreadable message must not block the folder forever: it becomes an
		// unassigned placeholder in the admin queue and the cursor moves on.
		var msg Message
		raw, err := []byte(nil), error(nil)
		if body := item.GetBody(section); body == nil || item.Size > 16*1024*1024 {
			err = errors.New("unreadable")
		} else if raw, err = io.ReadAll(io.LimitReader(body, 16*1024*1024+1)); err == nil && len(raw) > 16*1024*1024 {
			err = errors.New("too large")
		}
		if err == nil {
			msg, err = parseIMAPMessage(raw, item.InternalDate)
		}
		if err != nil {
			msg = unreadableIMAPMessage(item.InternalDate)
		}
		msg.ID = imapMessageID(folder, box.UidValidity, item.Uid, msg)
		messages = append(messages, msg)
	}
	if err := <-fetchError; err != nil {
		return nil, "", errors.New("IMAP fetch failed")
	}
	if parseError != nil {
		return nil, "", parseError
	}
	if len(messages) != len(found) {
		return nil, "", errors.New("IMAP fetch incomplete; cursor retained")
	}
	return messages, fmt.Sprintf("imap:%d:%d", box.UidValidity, found[len(found)-1]), nil
}

func imapMessageID(folder string, validity, uid uint32, msg Message) string {
	if msg.RFCMessageID != "" {
		sum := sha256.Sum256([]byte(strings.ToLower(msg.From.EmailAddress.Address) + "\x00" + msg.RFCMessageID))
		return "imap-msg:" + hex.EncodeToString(sum[:])
	}
	if strings.EqualFold(folder, "INBOX") {
		return fmt.Sprintf("imap:%d:%d", validity, uid)
	}
	return fmt.Sprintf("imap:%s:%d:%d", base64.RawURLEncoding.EncodeToString([]byte(folder)), validity, uid)
}

func unreadableIMAPMessage(received time.Time) Message {
	if received.IsZero() {
		received = time.Now()
	}
	m := Message{ReceivedAt: received.UTC(), Subject: "E-Mail konnte nicht gelesen werden"}
	m.Body.ContentType, m.Body.Content = "text", "Diese E-Mail ist zu groß oder fehlerhaft aufgebaut. Bitte direkt im Postfach prüfen."
	return m
}

func parseIMAPMessage(raw []byte, received time.Time) (Message, error) {
	parsed, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		return Message{}, errors.New("invalid IMAP message; cursor retained")
	}
	var m Message
	m.ReceivedAt = received.UTC()
	m.Subject, _ = (&mime.WordDecoder{}).DecodeHeader(parsed.Header.Get("Subject"))
	m.RFCMessageID = strings.TrimSpace(parsed.Header.Get("Message-ID"))
	m.ConversationID = strings.TrimSpace(parsed.Header.Get("In-Reply-To"))
	if m.ConversationID == "" {
		m.ConversationID = strings.TrimSpace(parsed.Header.Get("References"))
	}
	if m.ConversationID == "" {
		m.ConversationID = strings.TrimSpace(parsed.Header.Get("Message-ID"))
	}
	from, err := mail.ParseAddress(parsed.Header.Get("From"))
	if err == nil {
		m.From.EmailAddress.Address = from.Address
	}
	for _, name := range []string{"Auto-Submitted", "Precedence"} {
		if value := parsed.Header.Get(name); value != "" {
			m.Headers = append(m.Headers, struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			}{Name: name, Value: value})
		}
	}
	// All of them, topmost first, for SenderVerification.
	for _, value := range parsed.Header["Authentication-Results"] {
		m.Headers = append(m.Headers, struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}{Name: "Authentication-Results", Value: value})
	}
	plain, html, attachments, err := readMIMEPart(textproto.MIMEHeader(parsed.Header), parsed.Body, 0)
	if err != nil {
		return Message{}, errors.New("invalid IMAP MIME message; cursor retained")
	}
	m.HasAttachments = attachments
	if plain != "" {
		m.Body.ContentType, m.Body.Content = "text", plain
	} else {
		m.Body.ContentType, m.Body.Content = "html", html
	}
	return m, nil
}

func readMIMEPart(header textproto.MIMEHeader, body io.Reader, depth int) (plain, html string, attachments bool, err error) {
	if depth > 8 {
		return "", "", false, errors.New("MIME nesting too deep")
	}
	media, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil {
		media = "text/plain"
	}
	if strings.HasPrefix(media, "multipart/") {
		if params["boundary"] == "" {
			return "", "", false, errors.New("missing MIME boundary")
		}
		r := multipart.NewReader(body, params["boundary"])
		for {
			part, e := r.NextPart()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", "", false, e
			}
			p, h, a, e := readMIMEPart(part.Header, part, depth+1)
			part.Close()
			if e != nil {
				return "", "", false, e
			}
			if plain == "" {
				plain = p
			}
			if html == "" {
				html = h
			}
			attachments = attachments || a
		}
		return
	}
	if media != "text/plain" && media != "text/html" || header.Get("Content-Disposition") != "" && strings.HasPrefix(strings.ToLower(header.Get("Content-Disposition")), "attachment") {
		return "", "", true, nil
	}
	var decoded io.Reader = body
	switch strings.ToLower(header.Get("Content-Transfer-Encoding")) {
	case "base64":
		decoded = base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		decoded = quotedprintable.NewReader(body)
	}
	if charsetName := params["charset"]; charsetName != "" {
		decoded, err = charset.NewReaderLabel(charsetName, decoded)
		if err != nil {
			return "", "", false, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(decoded, 1024*1024+1))
	if err != nil || len(data) > 1024*1024 {
		return "", "", false, errors.New("MIME text too large")
	}
	if media == "text/html" {
		return "", string(data), false, nil
	}
	return string(data), "", false, nil
}

func (g *Graph) sendSMTP(ctx context.Context, auto bool, recipient, subject, body string, cc []string) error {
	c := g.IMAP
	rich := strings.HasPrefix(body, RichPrefix)
	if rich {
		body = strings.TrimPrefix(body, RichPrefix)
	}
	return mailer.Send(ctx, mailer.Settings{Host: c.SMTPHost, Port: c.SMTPPort, Username: c.SMTPUsername, Password: c.SMTPPassword, From: g.Config.Mailbox, RequiresAuth: true}, mailer.Message{Subject: subject, Body: body, HTML: rich, Recipients: []string{recipient}, Cc: cc, AutoSubmitted: auto})
}
