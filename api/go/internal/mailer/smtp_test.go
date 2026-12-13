package mailer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSMTPDelivery(t *testing.T) {
	certServer := httptest.NewTLSServer(nil)
	cert := certServer.TLS.Certificates[0]
	root := x509.NewCertPool()
	root.AddCert(certServer.Certificate())
	certServer.Close()
	for _, tc := range []struct {
		name, auth                                 string
		tls, implicit, reject, lostQuit, untrusted bool
	}{
		{name: "relay"}, {name: "starttls-plain", auth: "PLAIN", tls: true},
		{name: "starttls-login", auth: "LOGIN", tls: true},
		{name: "starttls-cram", auth: "CRAM-MD5", tls: true},
		{name: "implicit", auth: "PLAIN", tls: true, implicit: true},
		{name: "refused-recipient", reject: true}, {name: "accepted-lost-quit", lostQuit: true},
		{name: "no-starttls", auth: "PLAIN"}, {name: "untrusted-cert", auth: "PLAIN", tls: true, untrusted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			result := make(chan string, 1)
			go func() {
				captured := ""
				defer func() { result <- captured }()
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				secure := tc.implicit
				if secure {
					conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
				}
				reader := textproto.NewReader(bufio.NewReader(conn))
				_, _ = io.WriteString(conn, "220 local test\r\n")
				for {
					line, err := reader.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						_, _ = io.WriteString(conn, "250-local\r\n")
						if tc.tls && !secure {
							_, _ = io.WriteString(conn, "250-STARTTLS\r\n")
						}
						_, _ = io.WriteString(conn, "250 AUTH "+tc.auth+"\r\n")
					case line == "STARTTLS":
						if !tc.tls {
							_, _ = io.WriteString(conn, "500 TLS unavailable\r\n")
							continue
						}
						_, _ = io.WriteString(conn, "220 ready\r\n")
						conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
						reader = textproto.NewReader(bufio.NewReader(conn))
						secure = true
					case strings.HasPrefix(line, "AUTH PLAIN "):
						decoded, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "AUTH PLAIN "))
						if !secure || string(decoded) != "\x00user\x00password" {
							captured = "bad credentials"
							return
						}
						_, _ = io.WriteString(conn, "235 authenticated\r\n")
					case line == "AUTH CRAM-MD5":
						challenge := []byte("local-test-challenge")
						_, _ = io.WriteString(conn, "334 "+base64.StdEncoding.EncodeToString(challenge)+"\r\n")
						response, _ := reader.ReadLine()
						decoded, _ := base64.StdEncoding.DecodeString(response)
						mac := hmac.New(md5.New, []byte("password"))
						_, _ = mac.Write(challenge)
						if !secure || string(decoded) != "user "+hex.EncodeToString(mac.Sum(nil)) {
							captured = "bad credentials"
							return
						}
						_, _ = io.WriteString(conn, "235 authenticated\r\n")
					case line == "AUTH LOGIN":
						_, _ = io.WriteString(conn, "334 VXNlcm5hbWU6\r\n")
						user, _ := reader.ReadLine()
						_, _ = io.WriteString(conn, "334 UGFzc3dvcmQ6\r\n")
						password, _ := reader.ReadLine()
						if !secure || user != base64.StdEncoding.EncodeToString([]byte("user")) || password != base64.StdEncoding.EncodeToString([]byte("password")) {
							captured = "bad credentials"
							return
						}
						_, _ = io.WriteString(conn, "235 authenticated\r\n")
					case strings.HasPrefix(line, "MAIL FROM:"):
						_, _ = io.WriteString(conn, "250 sender accepted\r\n")
					case strings.HasPrefix(line, "RCPT TO:"):
						if tc.reject {
							_, _ = io.WriteString(conn, "550 denied\r\n")
						} else {
							_, _ = io.WriteString(conn, "250 recipient accepted\r\n")
						}
					case line == "DATA":
						_, _ = io.WriteString(conn, "354 send data\r\n")
						body, _ := reader.ReadDotBytes()
						captured = string(body)
						_, _ = io.WriteString(conn, "250 accepted\r\n")
					case line == "QUIT":
						if !tc.lostQuit {
							_, _ = io.WriteString(conn, "221 bye\r\n")
						}
						return
					default:
						_, _ = io.WriteString(conn, "500 unexpected\r\n")
					}
				}
			}()
			_, port, _ := net.SplitHostPort(listener.Addr().String())
			n, _ := strconv.Atoi(port)
			settings := Settings{Host: "127.0.0.1", Port: n, From: "from@example.com", Recipients: []string{"to@example.com"}, Username: "user", Password: "password", RequiresAuth: tc.auth != ""}
			tlsConfig := &tls.Config{ServerName: "example.com", RootCAs: root, MinVersion: tls.VersionTLS12}
			if tc.untrusted {
				tlsConfig.RootCAs = x509.NewCertPool()
			}
			err = send(context.Background(), settings, Message{Subject: "test", Body: "hello"}, tlsConfig, tc.implicit)
			wantError := tc.reject || tc.untrusted || (tc.auth != "" && !tc.tls)
			if (err != nil) != wantError {
				t.Fatalf("got error %v, want error %v", err, wantError)
			}
			captured := <-result
			if wantError && captured != "" {
				t.Fatalf("unexpected delivery: %s", captured)
			}
			if !wantError && !strings.Contains(captured, "hello") {
				t.Fatalf("missing delivery: %s", captured)
			}
		})
	}
}

func TestMIMEAndHeaderSafety(t *testing.T) {
	settings := Settings{From: "from@example.com", FromName: "Büro", Recipients: []string{"to@example.com"}}
	htmlMessage, _, _, err := encode(settings, Message{Subject: "Ticket", Body: "<p>Antwort</p>", HTML: true})
	if err != nil || !bytes.Contains(htmlMessage, []byte("Content-Type: text/html; charset=utf-8")) {
		t.Fatal("formatted ticket mail must be sent as HTML", err)
	}
	for _, kind := range []string{"pdf", "html", "plaintext"} {
		message := Message{Subject: "Grüße", Body: "Hallo\n.Zeile", Attachment: []byte("ä\x00binary"), AttachmentName: "Bericht ü", AttachmentType: kind}
		data, from, to, err := encode(settings, message)
		if err != nil || from != settings.From || to[0] != settings.Recipients[0] {
			t.Fatal(err, from, to)
		}
		parsed, err := mail.ReadMessage(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
		if err != nil || subject != message.Subject {
			t.Fatal(subject, err)
		}
		_, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		parts := multipart.NewReader(parsed.Body, params["boundary"])
		body, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		text, err := io.ReadAll(body)
		if err != nil || string(text) != "Hallo\r\n.Zeile\r\n" {
			t.Fatal(string(text), err)
		}
		attachment, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, attachment))
		if err != nil || !bytes.Equal(decoded, message.Attachment) {
			t.Fatal(decoded, err)
		}
		if attachment.FileName() != "Bericht ü."+map[string]string{"pdf": "pdf", "html": "html", "plaintext": "txt"}[kind] {
			t.Fatal(attachment.FileName())
		}
	}
	for _, message := range []Message{{Subject: "x\r\nBcc: bad@example.com"}, {From: "x\n"}, {Recipients: []string{"to@example.com\r\n"}}, {AttachmentName: "x\x00y"}} {
		if _, _, _, err := encode(settings, message); err == nil {
			t.Fatal("accepted injected header")
		}
	}
}

func TestCancellationClosesConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		cancel()
		_, _ = io.Copy(io.Discard, conn)
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	n, _ := strconv.Atoi(port)
	err = Send(ctx, Settings{Host: "127.0.0.1", Port: n, From: "a@example.com", Recipients: []string{"b@example.com"}}, Message{Body: "cancelled"})
	if err == nil {
		t.Fatal("cancelled message accepted")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("connection left open")
	}
}

func TestHTMLWithTextAlternative(t *testing.T) {
	settings := Settings{From: "from@example.com", Recipients: []string{"to@example.com"}}
	for _, attach := range []bool{false, true} {
		message := Message{Subject: "Bericht", Body: "<p>Grüße</p>", HTML: true, Text: "Grüße"}
		if attach {
			message.Attachment, message.AttachmentName, message.AttachmentType = []byte("<html></html>"), "bericht", "html"
		}
		data, _, _, err := encode(settings, message)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := mail.ReadMessage(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		kind, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		reader := multipart.NewReader(parsed.Body, params["boundary"])
		if attach {
			if kind != "multipart/mixed" {
				t.Fatal(kind)
			}
			outer, err := reader.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			kind, params, err = mime.ParseMediaType(outer.Header.Get("Content-Type"))
			if err != nil {
				t.Fatal(err)
			}
			defer func(outer *multipart.Reader) {
				if part, err := outer.NextPart(); err != nil || part.FileName() != "bericht.html" {
					t.Fatal("attachment missing", err)
				}
			}(reader)
			reader = multipart.NewReader(outer, params["boundary"])
		}
		if kind != "multipart/alternative" {
			t.Fatal(kind)
		}
		for _, want := range [][2]string{{"text/plain; charset=utf-8", "Grüße\r\n"}, {"text/html; charset=utf-8", "<p>Grüße</p>\r\n"}} {
			part, err := reader.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(part)
			if part.Header.Get("Content-Type") != want[0] || string(body) != want[1] {
				t.Fatalf("%q %q", part.Header.Get("Content-Type"), body)
			}
		}
	}
}

func TestHTMLWithInlineImage(t *testing.T) {
	settings := Settings{From: "from@example.com", Recipients: []string{"to@example.com"}}
	logo := []byte("\x89PNG fake")
	message := Message{Subject: "Bericht", Body: `<img src="cid:logo@x">`, HTML: true, Text: "Bericht",
		Inline: []InlineImage{{ContentID: "logo@x", Type: "image/png", Name: "logo.png", Data: logo}}}
	data, _, _, err := encode(settings, message)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	next := func(r *multipart.Reader, want string) (*multipart.Part, map[string]string) {
		part, err := r.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		kind, params, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if kind != want {
			t.Fatalf("got %q, want %q", kind, want)
		}
		return part, params
	}
	kind, params, _ := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if kind != "multipart/alternative" {
		t.Fatal(kind)
	}
	alt := multipart.NewReader(parsed.Body, params["boundary"])
	next(alt, "text/plain")
	related, params := next(alt, "multipart/related")
	inner := multipart.NewReader(related, params["boundary"])
	html, _ := next(inner, "text/html")
	if body, _ := io.ReadAll(html); string(body) != "<img src=\"cid:logo@x\">\r\n" {
		t.Fatalf("%q", body)
	}
	image, _ := next(inner, "image/png")
	if image.Header.Get("Content-Id") != "<logo@x>" || image.Header.Get("Content-Transfer-Encoding") != "base64" {
		t.Fatal(image.Header)
	}
	raw, _ := io.ReadAll(image)
	if decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(raw), "\r\n", "")); err != nil || !bytes.Equal(decoded, logo) {
		t.Fatal("image data", err)
	}
	// Without a text part the related body stands alone.
	message.Text = ""
	if data, _, _, err = encode(settings, message); err != nil || !strings.Contains(string(data), "Content-Type: multipart/related") {
		t.Fatal("related missing", err)
	}
}

func TestAutoSubmittedHeader(t *testing.T) {
	for _, auto := range []bool{true, false} {
		raw, err := Encode(Settings{From: "support@example.test"}, Message{Subject: "s", Body: "b", Recipients: []string{"c@example.test"}, AutoSubmitted: auto})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "\r\nAuto-Submitted: auto-generated\r\n") != auto {
			t.Fatalf("auto=%v: %s", auto, raw)
		}
	}
}
