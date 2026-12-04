package httpapi

import (
	"os"
	"testing"
)

func TestMicrosoftOAuthConnectionLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := newServiceDeskSettings(dir, ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{MailProvider: "microsoft_oauth", Mailbox: "support@example.test", TenantID: "11111111-1111-4111-8111-111111111111", ClientID: "22222222-2222-4222-8222-222222222222", ClientSecret: "secret"}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, err := store.current()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.connectOAuth(doc.Version, "refresh-one"); err != nil {
		t.Fatal(err)
	}
	doc, runtime, err := store.current()
	if err != nil || !doc.MailEnabled || doc.OAuthRefreshToken != "refresh-one" || runtime.Graph == nil || runtime.Graph.SaveRefreshToken == nil {
		t.Fatal("OAuth connection missing")
	}
	if err := runtime.Graph.SaveRefreshToken("refresh-one", "refresh-two"); err != nil {
		t.Fatal(err)
	}
	doc, _, _ = store.current()
	if doc.OAuthRefreshToken != "refresh-two" {
		t.Fatal("rotated token was not stored")
	}
	input.ExpectedVersion = doc.Version
	input.ClientSecret = "changed"
	input.MailEnabled = false
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, _ = store.current()
	if doc.OAuthRefreshToken != "" {
		t.Fatal("old connection survived credential change")
	}
}

func TestMicrosoftOAuthUsesBrowserSignIn(t *testing.T) {
	t.Setenv("AGENT_API_URL", "https://api.example.test")
	doc := serviceDeskDocument{MailProvider: "microsoft_oauth", Mailbox: "support@example.test", ClientID: "22222222-2222-4222-8222-222222222222", ClientSecret: "secret"}
	if err := doc.normalize(); err != nil || doc.TenantID != "example.test" {
		t.Fatalf("tenant not derived from mailbox: %q %v", doc.TenantID, err)
	}
	config, err := serviceMicrosoftOAuthConfig(doc)
	if err != nil || config.Endpoint.AuthURL != "https://login.microsoftonline.com/example.test/oauth2/v2.0/authorize" {
		t.Fatalf("browser sign-in unavailable: %v", err)
	}
	doc.TenantID = "evil/../x"
	if _, err := serviceMicrosoftOAuthConfig(doc); err == nil {
		t.Fatal("unsafe tenant accepted")
	}
	if got := microsoftOAuthFailure("denied", "AADSTS65004: user@example.test declined"); got != "denied&code=AADSTS65004" {
		t.Fatal(got)
	}
	if got := microsoftOAuthFailure("exchange", "secret detail"); got != "exchange" {
		t.Fatal(got)
	}
}
