package httpapi

import (
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
)

func TestCustomerTicketBodyCannotBeRich(t *testing.T) {
	xss := servicemail.RichPrefix + "<img src=x onerror=alert(1)>"
	for _, body := range []string{xss, " " + xss, servicemail.RichPrefix + xss} {
		if got := plainServiceText(body); strings.Contains(got, servicemail.RichPrefix) || got != "<img src=x onerror=alert(1)>" {
			t.Fatalf("marker kept: %q", got)
		}
	}
	// Portal, WhatsApp and mail triage tickets all pass validateServiceRecord.
	r := serviceRecord{Kind: "tickets", SiteID: 1, Title: "t", Body: xss, Status: "open", Priority: "normal"}
	if err := validateServiceRecord(&r); err != nil || strings.HasPrefix(r.Body, servicemail.RichPrefix) {
		t.Fatalf("ticket stored as rich: %q %v", r.Body, err)
	}
	r.Body = servicemail.RichPrefix
	if validateServiceRecord(&r) == nil {
		t.Fatal("empty body after marker accepted")
	}
	if plainServiceText("Hallo <!--qdt-rich-->") != "Hallo <!--qdt-rich-->" {
		t.Fatal("plain text changed")
	}
}

func TestIMAPPasswordStaysWithItsServer(t *testing.T) {
	stored := servicemail.IMAPConfig{Host: "imap.example.test", Port: 993, Username: "support", Password: "imap-secret", SMTPHost: "smtp.example.test", SMTPPort: 465, SMTPUsername: "support", SMTPPassword: "smtp-secret"}
	same := serviceIMAPInput{Host: "IMAP.example.test", Port: 993, Username: "support", SMTPHost: "smtp.example.test", SMTPPort: 465, SMTPUsername: "support"}
	if got := same.apply(stored); got.Password != "imap-secret" || got.SMTPPassword != "smtp-secret" {
		t.Fatal("unchanged server lost its password")
	}
	for name, change := range map[string]func(*serviceIMAPInput){
		"host": func(in *serviceIMAPInput) { in.Host = "imap.attacker.test" },
		"port": func(in *serviceIMAPInput) { in.Port = 994 },
		"user": func(in *serviceIMAPInput) { in.Username = "other" },
	} {
		in := same
		change(&in)
		if got := in.apply(stored); got.Password != "" || got.SMTPPassword != "smtp-secret" {
			t.Fatalf("IMAP %s change kept password", name)
		}
		in.Password = "new"
		if in.apply(stored).Password != "new" {
			t.Fatalf("IMAP %s change rejected new password", name)
		}
	}
	for name, change := range map[string]func(*serviceIMAPInput){
		"host": func(in *serviceIMAPInput) { in.SMTPHost = "smtp.attacker.test" },
		"port": func(in *serviceIMAPInput) { in.SMTPPort = 587 },
		"user": func(in *serviceIMAPInput) { in.SMTPUsername = "other" },
	} {
		in := same
		change(&in)
		if got := in.apply(stored); got.SMTPPassword != "" || got.Password != "imap-secret" {
			t.Fatalf("SMTP %s change kept password", name)
		}
	}
	in := same
	in.SMTPHost = "smtp.attacker.test"
	if in.apply(stored).Validate() == nil {
		t.Fatal("redirected config valid without re-entered password")
	}
}

func TestTrustedAuthServIDSettings(t *testing.T) {
	d := serviceDeskDocument{Mailbox: "support@example.test", Inboxes: []string{"tech@example.test"}, MailEnabled: true, MailProvider: "imap",
		TrustedAuthServIDs: map[string]string{"Support@example.test": " mx.example.test ", "tech@example.test": "", "gone@example.test": "mx.example.test"}}
	d.IMAP = servicemail.IMAPConfig{Host: "imap.example.test", Port: 993, Username: "u", Password: "p", SMTPHost: "smtp.example.test", SMTPPort: 465, SMTPUsername: "u", SMTPPassword: "p"}
	d.IMAPInboxes = map[string]servicemail.IMAPConfig{"tech@example.test": d.IMAP}
	if err := d.normalize(); err != nil {
		t.Fatal(err)
	}
	if len(d.TrustedAuthServIDs) != 1 || d.TrustedAuthServIDs["support@example.test"] != "mx.example.test" {
		t.Fatalf("trusted ids: %v", d.TrustedAuthServIDs)
	}
	c := d.config()
	if c.Graph.TrustedAuthServID != "mx.example.test" || c.Inboxes[0].TrustedAuthServID != "" {
		t.Fatal("trusted id not bound to its inbox")
	}
	d.TrustedAuthServIDs = map[string]string{"support@example.test": "mx; dmarc=pass"}
	if d.normalize() == nil {
		t.Fatal("invalid authserv-id accepted")
	}
}
