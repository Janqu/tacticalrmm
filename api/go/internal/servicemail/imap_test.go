package servicemail

import (
	"strings"
	"testing"
	"time"
)

func TestIMAPConfigAndMIME(t *testing.T) {
	c := IMAPConfig{Host: "imap.example.test", Port: 993, Username: "support@example.test", Password: "secret", SMTPHost: "smtp.example.test", SMTPPort: 587, SMTPUsername: "support@example.test", SMTPPassword: "secret"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.SMTPHost = "localhost\nattacker"
	if c.Validate() == nil {
		t.Fatal("unsafe host accepted")
	}
	raw := strings.Join([]string{
		"From: Alice <alice@example.test>", "Subject: =?UTF-8?Q?Pr=C3=BCfung?=", "Message-ID: <one@example.test>",
		"Auto-Submitted: auto-replied", "MIME-Version: 1.0", "Content-Type: multipart/mixed; boundary=x", "",
		"--x", "Content-Type: text/plain; charset=utf-8", "Content-Transfer-Encoding: quoted-printable", "", "Hallo Pr=C3=BCfung", "--x", "Content-Type: application/pdf", "Content-Disposition: attachment; filename=a.pdf", "", "binary", "--x--", "",
	}, "\r\n")
	m, err := parseIMAPMessage([]byte(raw), time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	if err != nil || m.Subject != "Prüfung" || m.RFCMessageID != "<one@example.test>" || m.From.EmailAddress.Address != "alice@example.test" || !m.HasAttachments || strings.TrimSpace(m.Text()) != "Hallo Prüfung" || len(m.Headers) != 1 {
		t.Fatalf("MIME parse: %+v, %v", m, err)
	}
}

func TestIMAPFoldersAndCursor(t *testing.T) {
	c := IMAPConfig{Host: "imap.example.test", Port: 993, Username: "support@example.test", Password: "secret", SMTPHost: "smtp.example.test", SMTPPort: 587, SMTPUsername: "support@example.test", SMTPPassword: "secret"}
	if got := c.folders(); len(got) != 1 || got[0] != "INBOX" {
		t.Fatalf("legacy folder: %v", got)
	}
	c.Folders = []string{"INBOX", "Tickets/Neu", "Tickets/Archiv"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	state, err := decodeIMAPCursor("imap:7:42")
	if err != nil || state.Folders["INBOX"] != "imap:7:42" {
		t.Fatalf("legacy cursor: %+v, %v", state, err)
	}
	state.Folders["Tickets/Neu"] = "imap:8:12"
	state.Next = 2
	decoded, err := decodeIMAPCursor(encodeIMAPCursor(state))
	if err != nil || decoded.Next != 2 || decoded.Folders["INBOX"] != "imap:7:42" || decoded.Folders["Tickets/Neu"] != "imap:8:12" {
		t.Fatalf("folder checkpoints: %+v, %v", decoded, err)
	}
	if _, err := decodeIMAPCursor("imap2:broken"); err == nil {
		t.Fatal("invalid cursor accepted")
	}
	message := Message{RFCMessageID: "<one@example.test>"}
	message.From.EmailAddress.Address = "alice@example.test"
	if imapMessageID("INBOX", 7, 42, message) != imapMessageID("Tickets/Neu", 8, 12, message) {
		t.Fatal("same message in two folders would import twice")
	}
	if imapMessageID("INBOX", 7, 42, Message{}) == imapMessageID("Tickets/Neu", 8, 12, Message{}) {
		t.Fatal("UID fallback collides across folders")
	}
	c.Folders = []string{"INBOX", "inbox"}
	if c.Validate() == nil {
		t.Fatal("duplicate folder accepted")
	}
	c.Folders = []string{"Tickets\nOther"}
	if c.Validate() == nil {
		t.Fatal("unsafe folder accepted")
	}
}
