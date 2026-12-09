package servicemail

import (
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/emersion/go-imap/backend/memory"
	imapclient "github.com/emersion/go-imap/client"
	imapserver "github.com/emersion/go-imap/server"
)

func TestIMAPFetchStartsAtNewestAndSkipsUnreadableMail(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := imapserver.New(memory.New()) // INBOX already holds one old message
	srv.AllowInsecureAuth = true
	go srv.Serve(listener)
	defer srv.Close()
	c, err := imapclient.Dial(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	if err := c.Login("username", "password"); err != nil {
		t.Fatal(err)
	}

	// First sync: history is skipped, the cursor points at the newest message.
	messages, cursor, err := fetchIMAPFolder(c, "INBOX", "", 50)
	if err != nil || len(messages) != 0 || cursor == "" {
		t.Fatalf("first sync read history: %d messages, %q, %v", len(messages), cursor, err)
	}

	good := "From: alice@example.test\r\nSubject: Drucker\r\nMessage-ID: <new@example.test>\r\n\r\nGeht nicht.\r\n"
	for _, raw := range []string{"From: bob@example.test\r\nContent-Type: multipart/mixed\r\n\r\nbody\r\n", good} {
		if err := c.Append("INBOX", nil, time.Now(), bytes.NewBufferString(raw)); err != nil {
			t.Fatal(err)
		}
	}
	messages, next, err := fetchIMAPFolder(c, "INBOX", cursor, 50)
	if err != nil || len(messages) != 2 || next == cursor {
		t.Fatalf("new mail not fetched: %d messages, %q, %v", len(messages), next, err)
	}
	if messages[0].Subject != "E-Mail konnte nicht gelesen werden" || messages[0].ID == "" || messages[0].ReceivedAt.IsZero() {
		t.Fatalf("unreadable mail blocked or lost: %+v", messages[0])
	}
	if messages[1].Subject != "Drucker" || messages[1].From.EmailAddress.Address != "alice@example.test" {
		t.Fatalf("readable mail parsed wrong: %+v", messages[1])
	}
	if again, _, err := fetchIMAPFolder(c, "INBOX", next, 50); err != nil || len(again) != 0 {
		t.Fatalf("cursor did not advance: %d, %v", len(again), err)
	}
}
