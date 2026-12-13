// Package mailer sends one SMTP message without retrying ambiguous deliveries.
package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	Host, Username, Password, From, FromName string
	Port                                     int
	RequiresAuth                             bool
	Recipients                               []string
}

func (s Settings) Configured() bool {
	return s.Host != "" && s.From != "" && s.Port > 0 && s.Port <= 65535 &&
		(!s.RequiresAuth || (s.Username != "" && s.Password != ""))
}

type Message struct {
	Subject, Body string
	HTML          bool
	// Text is the plain-text alternative of an HTML body (multipart/alternative).
	Text string
	// Overrides follow CoreSettings.send_mail: explicit recipients beat template
	// recipients, then global recipients. The caller resolves the template first.
	From string
	// Same value for every attempt of one message, so that receivers can drop repetitions.
	MessageID                                           string
	Recipients                                          []string
	Cc                                                  []string
	Attachment                                          []byte
	AttachmentName, AttachmentType, AttachmentExtension string
	// Inline images of an HTML body, referenced as src="cid:<ContentID>"
	// (multipart/related around the HTML part).
	Inline []InlineImage
	// Generated mail (RFC 3834): auto-responders must not answer it.
	AutoSubmitted bool
}

type InlineImage struct {
	ContentID, Type, Name string
	Data                  []byte
}

// ErrUnconfirmed: the server received the whole message and did not answer.
var ErrUnconfirmed = errors.New("SMTP acceptance unknown")

// Send requires verified TLS on port 465 and whenever credentials are used.
// Unauthenticated relays retain Django's plaintext behavior except Gmail relay.
func Send(ctx context.Context, settings Settings, message Message) error {
	return send(ctx, settings, message, &tls.Config{ServerName: settings.Host, MinVersion: tls.VersionTLS12}, settings.Port == 465)
}

func send(ctx context.Context, settings Settings, message Message, tlsConfig *tls.Config, implicitTLS bool) error {
	if !settings.Configured() {
		return errors.New("SMTP messaging not configured.")
	}
	data, from, recipients, err := encode(settings, message)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dialer := &net.Dialer{}
	address := net.JoinHostPort(settings.Host, strconv.Itoa(settings.Port))
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("SMTP connect: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	var transport net.Conn = conn
	if implicitTLS {
		secure := tls.Client(conn, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("SMTP TLS: %w", err)
		}
		transport = secure
	}
	client, err := smtp.NewClient(transport, settings.Host)
	if err != nil {
		return fmt.Errorf("SMTP greeting: %w", err)
	}
	defer client.Close()
	if !implicitTLS && (settings.RequiresAuth || settings.Host == "smtp-relay.gmail.com") {
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("SMTP STARTTLS: %w", err)
		}
	}
	if settings.RequiresAuth {
		_, methods := client.Extension("AUTH")
		var auth smtp.Auth
		methods = " " + strings.ToUpper(methods) + " "
		switch {
		case strings.Contains(methods, " CRAM-MD5 "):
			auth = smtp.CRAMMD5Auth(settings.Username, settings.Password)
		case strings.Contains(methods, " PLAIN "):
			auth = smtp.PlainAuth("", settings.Username, settings.Password, settings.Host)
		case strings.Contains(methods, " LOGIN "):
			auth = &loginAuth{username: settings.Username, password: settings.Password}
		}
		if auth == nil {
			return errors.New("SMTP authentication mechanism unsupported")
		}
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP authentication: %w", err)
		}
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("SMTP sender: %w", err)
	}
	// Refuse the whole message if any recipient is rejected; do not silently
	// deliver to only a subset or retry an already accepted DATA transaction.
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient); err != nil {
			return fmt.Errorf("SMTP recipient: %w", err)
		}
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA: %w", err)
	}
	if _, err := writer.Write(data); err != nil {
		return fmt.Errorf("SMTP body: %w", err)
	}
	if err := writer.Close(); err != nil {
		var refused *textproto.Error
		if !errors.As(err, &refused) {
			return fmt.Errorf("SMTP acceptance: %w: %w", ErrUnconfirmed, err)
		}
		return fmt.Errorf("SMTP acceptance: %w", err)
	}
	// DATA's 250 is definitive acceptance; a later QUIT error must not invite
	// callers to send the same message again.
	_ = client.Quit()
	return nil
}

type loginAuth struct {
	username, password string
	step               int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("SMTP LOGIN requires TLS")
	}
	a.step = 0
	return "LOGIN", nil, nil
}
func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.username), nil
	case 2:
		return []byte(a.password), nil
	default:
		return nil, errors.New("unexpected SMTP LOGIN challenge")
	}
}

// Encode renders the RFC 5322 message that Send would transmit.
func Encode(settings Settings, message Message) ([]byte, error) {
	raw, _, _, err := encode(settings, message)
	return raw, err
}

func encode(settings Settings, message Message) ([]byte, string, []string, error) {
	from := message.From
	if from == "" {
		from = settings.From
	}
	recipients := message.Recipients
	if len(recipients) == 0 {
		recipients = settings.Recipients
	}
	if len(recipients) == 0 {
		return nil, "", nil, errors.New("There needs to be at least one email recipient configured")
	}
	for _, value := range append(append([]string{from, settings.FromName, message.Subject, message.AttachmentName, message.AttachmentExtension, message.MessageID}, recipients...), message.Cc...) {
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, "", nil, errors.New("invalid mail header")
		}
	}
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, "", nil, errors.New("invalid sender address")
	}
	if settings.FromName != "" {
		sender.Name = settings.FromName
	}
	to, envelope := make([]string, len(recipients)), make([]string, len(recipients))
	for i, value := range recipients {
		address, err := mail.ParseAddress(value)
		if err != nil {
			return nil, "", nil, errors.New("invalid recipient address")
		}
		to[i], envelope[i] = address.String(), address.Address
	}
	cc := make([]string, len(message.Cc))
	for i, value := range message.Cc {
		address, err := mail.ParseAddress(value)
		if err != nil {
			return nil, "", nil, errors.New("invalid recipient address")
		}
		cc[i] = address.String()
		envelope = append(envelope, address.Address)
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\n", sender.String(), strings.Join(to, ", "), mime.QEncoding.Encode("utf-8", message.Subject), time.Now().Format(time.RFC1123Z))
	if message.MessageID != "" {
		_, domain, _ := strings.Cut(sender.Address, "@")
		fmt.Fprintf(&out, "Message-ID: <%s@%s>\r\n", message.MessageID, domain)
	}
	if len(cc) > 0 {
		fmt.Fprintf(&out, "Cc: %s\r\n", strings.Join(cc, ", "))
	}
	if message.AutoSubmitted {
		out.WriteString("Auto-Submitted: auto-generated\r\nX-Auto-Response-Suppress: All\r\n")
	}
	writeQP := func(w io.Writer, text string) error {
		qp := quotedprintable.NewWriter(w)
		body := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		if !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		if _, err := io.WriteString(qp, body); err != nil {
			return err
		}
		return qp.Close()
	}
	bodyType := "text/plain; charset=utf-8"
	if message.HTML {
		bodyType = "text/html; charset=utf-8"
	}
	writeBase64 := func(w io.Writer, data []byte) error {
		encoded := base64.StdEncoding.EncodeToString(data)
		for len(encoded) > 0 {
			n := min(76, len(encoded))
			if _, err := io.WriteString(w, encoded[:n]+"\r\n"); err != nil {
				return err
			}
			encoded = encoded[n:]
		}
		return nil
	}
	// writeMain emits the main body part: the text, or for HTML with inline
	// images a multipart/related of the HTML and the images.
	writeMain := func(header func(string), w io.Writer) error {
		if !message.HTML || len(message.Inline) == 0 {
			header("Content-Type: " + bodyType + "\r\nContent-Transfer-Encoding: quoted-printable")
			return writeQP(w, message.Body)
		}
		related := multipart.NewWriter(w)
		header(fmt.Sprintf("Content-Type: multipart/related; type=\"text/html\"; boundary=%q", related.Boundary()))
		part, err := related.CreatePart(textproto.MIMEHeader{"Content-Type": {bodyType}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return err
		}
		if err := writeQP(part, message.Body); err != nil {
			return err
		}
		for _, image := range message.Inline {
			part, err := related.CreatePart(textproto.MIMEHeader{"Content-Type": {image.Type}, "Content-Transfer-Encoding": {"base64"}, "Content-ID": {"<" + image.ContentID + ">"},
				"Content-Disposition": {mime.FormatMediaType("inline", map[string]string{"filename": image.Name})}})
			if err != nil {
				return err
			}
			if err := writeBase64(part, image.Data); err != nil {
				return err
			}
		}
		return related.Close()
	}
	// writeBody emits the body headers (without the blank line) and content.
	writeBody := func(header func(string), w io.Writer) error {
		if !message.HTML || message.Text == "" {
			return writeMain(header, w)
		}
		alt := multipart.NewWriter(w)
		header(fmt.Sprintf("Content-Type: multipart/alternative; boundary=%q", alt.Boundary()))
		part, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return err
		}
		if err := writeQP(part, message.Text); err != nil {
			return err
		}
		// The HTML part's headers are only known once writeMain picks a layout.
		var main bytes.Buffer
		mainHeader := textproto.MIMEHeader{}
		if err := writeMain(func(h string) {
			for _, line := range strings.Split(h, "\r\n") {
				key, value, _ := strings.Cut(line, ": ")
				mainHeader.Set(key, value)
			}
		}, &main); err != nil {
			return err
		}
		if part, err = alt.CreatePart(mainHeader); err != nil {
			return err
		}
		if _, err := part.Write(main.Bytes()); err != nil {
			return err
		}
		return alt.Close()
	}
	kind, extension := "", ""
	switch message.AttachmentType {
	case "pdf":
		kind, extension = "application/pdf", "pdf"
	case "html":
		kind, extension = "text/html; charset=utf-8", "html"
	case "plaintext":
		kind, extension = "text/plain; charset=utf-8", message.AttachmentExtension
		if extension == "" {
			extension = "txt"
		}
	}
	if len(message.Attachment) == 0 || kind == "" {
		if err := writeBody(func(h string) { out.WriteString(h + "\r\n\r\n") }, &out); err != nil {
			return nil, "", nil, err
		}
	} else {
		multi := multipart.NewWriter(&out)
		fmt.Fprintf(&out, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", multi.Boundary())
		// The body part's headers are only known once writeBody picks a layout.
		var body bytes.Buffer
		header := textproto.MIMEHeader{}
		if err := writeBody(func(h string) {
			for _, line := range strings.Split(h, "\r\n") {
				key, value, _ := strings.Cut(line, ": ")
				header.Set(key, value)
			}
		}, &body); err != nil {
			return nil, "", nil, err
		}
		part, err := multi.CreatePart(header)
		if err != nil {
			return nil, "", nil, err
		}
		if _, err := part.Write(body.Bytes()); err != nil {
			return nil, "", nil, err
		}
		name := message.AttachmentName
		if name == "" {
			name = "attachment"
		}
		part, err = multi.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}, "Content-Transfer-Encoding": {"base64"}, "Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": name + "." + extension})}})
		if err != nil {
			return nil, "", nil, err
		}
		if err := writeBase64(part, message.Attachment); err != nil {
			return nil, "", nil, err
		}
		if err := multi.Close(); err != nil {
			return nil, "", nil, err
		}
	}
	return out.Bytes(), sender.Address, envelope, nil
}
