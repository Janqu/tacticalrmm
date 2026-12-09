package httpapi

import (
	"encoding/json"
	"fmt"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestServiceSettingsPersistenceAndReload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "settings")
	store, err := newServiceDeskSettings(dir, ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	other, err := newServiceDeskSettings(dir, ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{PortalURL: " https://portal.example.test/ ", MailEnabled: true, Mailbox: "Support@Example.test", TenantID: "tenant", ClientID: "application", ClientSecret: "first-secret"}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, err := other.current()
	if err != nil || cfg.PortalURL != "https://portal.example.test" || cfg.Graph == nil || cfg.Graph.Config.Mailbox != "support@example.test" || doc.Version != 1 {
		t.Fatalf("settings not reloaded: %v", err)
	}
	_, again, err := other.current()
	if err != nil || cfg.Graph != again.Graph {
		t.Fatal("unchanged settings lost the cached Graph client")
	}
	info, err := os.Stat(store.path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("credential file permissions")
	}
	info, err = os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("credential directory permissions")
	}
	input.ExpectedVersion = 1
	input.ClientSecret = ""
	input.PortalURL = "https://new.example.test"
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, err = other.current()
	if err != nil || cfg.PortalURL != input.PortalURL || cfg.Graph.Config.ClientSecret != "first-secret" {
		t.Fatal("URL change or secret retention failed")
	}
	input.ExpectedVersion = 2
	input.ClientSecret = "replacement-secret"
	if err := other.save(input); err != nil {
		t.Fatal(err)
	}
	input.ClientSecret = "stale-secret"
	if err := store.save(input); err == nil {
		t.Fatal("stale editor overwrote settings")
	}
	doc, cfg, err = store.current()
	if err != nil || doc.Version != 3 || cfg.Graph.Config.ClientSecret != "replacement-secret" {
		t.Fatal("secret rotation failed")
	}
	input.ExpectedVersion = 3
	input.ClientSecret = ""
	input.ClearSecret = true
	if err := store.save(input); err == nil {
		t.Fatal("active mailbox accepted without secret")
	}
	input.MailEnabled = false
	input.PortalURL = ""
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	_, cfg, err = other.current()
	if err != nil || cfg.Graph != nil || cfg.PortalURL != "" {
		t.Fatal("disable did not reach other instance")
	}
	t.Setenv("SERVICE_DESK_SETTINGS_DIR", dir)
	t.Setenv("SERVICE_DESK_PORTAL_URL", "https://legacy.example.test")
	t.Setenv("SERVICE_DESK_M365_CLIENT_SECRET_FILE", "/missing/legacy-secret")
	cfg, err = LoadServiceDeskConfig()
	if err != nil || cfg.Graph != nil || cfg.PortalURL != "" || cfg.Settings == nil {
		t.Fatal("restart reactivated legacy configuration")
	}
	if err := os.WriteFile(store.path, []byte("broken settings"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Server{ServiceDesk: cfg}).serviceDeskConfig(); err == nil {
		t.Fatal("corrupt settings silently used cached credentials")
	}
}

func TestServiceSettingsIMAPAlternative(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{MailEnabled: true, MailProvider: "imap", Mailbox: "support@example.test", IMAP: &serviceIMAPInput{Host: "imap.example.test", Port: 993, Username: "support@example.test", Password: "inbound-secret", Folders: []string{"INBOX", "Tickets/Neu"}, SMTPHost: "smtp.example.test", SMTPPort: 587, SMTPUsername: "support@example.test", SMTPPassword: "outbound-secret"}}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, err := store.current()
	if err != nil || cfg.Graph == nil || cfg.Graph.IMAP == nil || doc.MailProvider != "imap" || len(cfg.Graph.IMAP.Folders) != 2 {
		t.Fatalf("IMAP settings lost: %v", err)
	}
	input.ExpectedVersion = doc.Version
	input.IMAP.Password, input.IMAP.SMTPPassword = "", ""
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	_, cfg, err = store.current()
	if err != nil || cfg.Graph.IMAP.Password != "inbound-secret" || cfg.Graph.IMAP.SMTPPassword != "outbound-secret" {
		t.Fatal("IMAP secrets were not retained")
	}
	input.ExpectedVersion++
	input.IMAP.ClearPasswords = true
	if err := store.save(input); err == nil {
		t.Fatal("active IMAP mailbox accepted cleared passwords")
	}
}

func TestServiceSettingsMultipleIMAPInboxes(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	imapFor := func(user, password string) serviceIMAPInput {
		return serviceIMAPInput{Host: "imap.example.test", Port: 993, Username: user, Password: password, SMTPHost: "smtp.example.test", SMTPPort: 587, SMTPUsername: user, SMTPPassword: password}
	}
	main := imapFor("support@example.test", "main-secret")
	input := serviceDeskSettingsInput{MailEnabled: true, MailProvider: "imap", Mailbox: "support@example.test", IMAP: &main, Inboxes: []string{"tech@example.test"}}
	if store.save(input) == nil {
		t.Fatal("IMAP inbox without credentials accepted")
	}
	input.IMAPInboxes = []serviceIMAPInboxInput{{Mailbox: " TECH@example.test ", serviceIMAPInput: imapFor("tech@example.test", "tech-secret")}}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, err := store.current()
	if err != nil || len(cfg.Inboxes) != 1 || cfg.Inboxes[0].IMAP == nil || cfg.Inboxes[0].Config.Mailbox != "tech@example.test" || cfg.Inboxes[0].IMAP.Password != "tech-secret" || cfg.Graph.IMAP.Password != "main-secret" {
		t.Fatalf("additional IMAP inbox not configured: %v", err)
	}
	// Empty passwords keep the stored ones, per inbox.
	input.ExpectedVersion = doc.Version
	input.IMAPInboxes[0].Password, input.IMAPInboxes[0].SMTPPassword = "", ""
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	// Saves from other settings pages send no imap_inboxes and must keep them.
	doc, _, _ = store.current()
	if err := store.save(serviceDeskSettingsInput{MailEnabled: true, Mailbox: doc.Mailbox, Inboxes: doc.Inboxes, ExpectedVersion: doc.Version}); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ = store.current()
	if len(cfg.Inboxes) != 1 || cfg.Inboxes[0].IMAP.Password != "tech-secret" || cfg.Inboxes[0].IMAP.SMTPPassword != "tech-secret" {
		t.Fatal("IMAP inbox secrets were not retained")
	}
	// Removing the inbox drops its stored credentials.
	if err := store.save(serviceDeskSettingsInput{MailEnabled: true, MailProvider: "imap", Mailbox: doc.Mailbox, Inboxes: []string{}, IMAPInboxes: []serviceIMAPInboxInput{}, ExpectedVersion: doc.Version}); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ = store.current()
	if len(cfg.Inboxes) != 0 || len(doc.IMAPInboxes) != 0 {
		t.Fatal("removed IMAP inbox kept its credentials")
	}
}

func TestServiceSettingsValidationAndConcurrentEditors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "settings")
	a, err := newServiceDeskSettings(dir, ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := newServiceDeskSettings(dir, ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []serviceDeskSettingsInput{{PortalURL: "http://portal.example.test"}, {PortalURL: "https://portal.example.test/path"}, {MailEnabled: true}, {Mailbox: "not-an-address"}, {TenantID: strings.Repeat("x", 201)}, {ClientSecret: "bad\nsecret"}} {
		if err := a.save(input); err == nil {
			t.Fatalf("invalid settings accepted: portal=%q", input.PortalURL)
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, store := range []*ServiceDeskSettings{a, b} {
		wg.Add(1)
		go func(s *ServiceDeskSettings) {
			defer wg.Done()
			results <- s.save(serviceDeskSettingsInput{PortalURL: "https://portal.example.test"})
		}(store)
	}
	wg.Wait()
	close(results)
	saved := 0
	for err := range results {
		if err == nil {
			saved++
		}
	}
	if saved != 1 {
		t.Fatalf("concurrent writers both succeeded: %d", saved)
	}
	unsafe := filepath.Join(t.TempDir(), "unsafe")
	if err := os.Mkdir(unsafe, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := newServiceDeskSettings(unsafe, ServiceDeskConfig{}); err == nil {
		t.Fatal("unsafe directory accepted")
	}
	links := filepath.Join(t.TempDir(), "links")
	os.Mkdir(links, 0700)
	os.Symlink(a.path, filepath.Join(links, "service-desk.json"))
	if _, err := newServiceDeskSettings(links, ServiceDeskConfig{}); err == nil {
		t.Fatal("credential symlink accepted")
	}
}

func TestServiceSettingsAPIAndLivePortalGuard(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ServiceDesk: ServiceDeskConfig{Settings: store}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		actor := c.Get("X-Test-Role")
		p := &accounts.Principal{User: accounts.User{IsSuperuser: actor == "admin" || actor == "installer" || actor == "agent"}, Role: &accounts.Role{CanManageSites: true}}
		if actor == "installer" {
			p.User.IsInstallerUser = true
		}
		if actor == "agent" {
			id := int64(1)
			p.User.AgentID = &id
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/settings/", serviceDeskAdminPermission, s.serviceDeskSettings)
	app.Put("/settings/", serviceDeskAdminPermission, s.serviceDeskSettings)
	s.registerServicePortal(app)
	call := func(method, path, role, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Test-Role", role)
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d: %s", method, path, res.StatusCode, data)
		}
		if strings.Contains(string(data), "never-return-this-secret") || strings.Contains(string(data), store.path) {
			t.Fatal("secret or server path disclosed")
		}
		return data
	}
	for _, role := range []string{"manager", "installer", "agent"} {
		call("GET", "/settings/", role, "", 403)
		call("PUT", "/settings/", role, `{}`, 403)
	}
	call("GET", "/service_desk/portal/me/", "", "", 503)
	data := call("PUT", "/settings/", "admin", `{"portal_url":"https://portal.example.test","mail_enabled":true,"mailbox":"support@example.test","tenant_id":"tenant","client_id":"client","client_secret":"never-return-this-secret","expected_version":0}`, 200)
	var settings struct {
		Version int64 `json:"version"`
		Secret  bool  `json:"secret_configured"`
	}
	if err := json.Unmarshal(data, &settings); err != nil || settings.Version != 1 || !settings.Secret {
		t.Fatal("missing safe settings metadata")
	}
	call("GET", "/service_desk/portal/me/", "", "", 401)
	call("PUT", "/settings/", "admin", `{"portal_url":"https://portal.example.test","expected_version":0}`, 409)
	call("GET", "/settings/", "admin", "", 200)
	call("PUT", "/settings/", "admin", `{"portal_url":"","mail_enabled":false,"expected_version":1}`, 200)
	call("GET", "/service_desk/portal/me/", "", "", 503)
}

func TestServiceSettingsMultipleInboxes(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{Mailbox: "support@example.test", Inboxes: []string{" TECH@EXAMPLE.TEST ", "support@example.test", "tech@example.test"}, TenantID: "tenant", ClientID: "app", ClientSecret: "secret", MailEnabled: true}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, err := store.current()
	if err != nil || len(doc.Inboxes) != 1 || len(cfg.Inboxes) != 1 || cfg.Inboxes[0].Config.Mailbox != "tech@example.test" || cfg.Graph.Config.Mailbox != "support@example.test" {
		t.Fatal("inboxes were not normalized independently")
	}
	_, again, _ := store.current()
	if cfg.Inboxes[0] != again.Inboxes[0] {
		t.Fatal("cached mailbox client was lost")
	}
	input.ExpectedVersion = 1
	input.Inboxes = []string{"not-an-email"}
	if store.save(input) == nil {
		t.Fatal("invalid inbox accepted")
	}
	input.Inboxes = []string{}
	input.ClientSecret = ""
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	_, cfg, _ = store.current()
	if len(cfg.Inboxes) != 0 || cfg.Graph == nil {
		t.Fatal("removing additional inboxes changed primary mailbox")
	}
}

func TestServiceWhatsAppSettingsPreserveOtherChannelsAndSecrets(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{PortalURL: "https://portal.example.test", Mailbox: "support@example.test", ClientSecret: "mail-secret", WhatsApp: &whatsappSettingsInput{Enabled: true, PhoneID: "123456789", APIVersion: "v23.0", Token: strings.Repeat("t", 32), AppSecret: strings.Repeat("s", 32), VerifyToken: strings.Repeat("v", 32)}}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, err := store.current()
	if err != nil || cfg.WhatsApp == nil || doc.ClientSecret != "mail-secret" {
		t.Fatal("WhatsApp settings lost mail credentials")
	}
	input.ExpectedVersion = 1
	input.WhatsApp = nil
	input.ClientSecret = ""
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ = store.current()
	if cfg.WhatsApp == nil || doc.WhatsApp.Token != strings.Repeat("t", 32) {
		t.Fatal("mail settings wiped WhatsApp")
	}
	input.ExpectedVersion = 2
	input.WhatsApp = &whatsappSettingsInput{Enabled: true, PhoneID: "123456789", APIVersion: "v23.0"}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ = store.current()
	if cfg.WhatsApp == nil || doc.WhatsApp.AppSecret != strings.Repeat("s", 32) {
		t.Fatal("blank secret replacement")
	}
	input.ExpectedVersion = 3
	input.WhatsApp.ClearSecrets = true
	if store.save(input) == nil {
		t.Fatal("active channel lost required credentials")
	}
	input.WhatsApp.Enabled = false
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, cfg, _ = store.current()
	if cfg.WhatsApp != nil || doc.WhatsApp.Token != "" || doc.ClientSecret != "mail-secret" {
		t.Fatal("channel disable changed unrelated config")
	}
}

func TestServiceWhatsAppSettingsAPIKeepsCredentialsPrivate(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ServiceDesk: ServiceDeskConfig{Settings: store}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: c.Get("X-Role") == "admin"}})
		return c.Next()
	})
	app.Get("/settings/", serviceDeskAdminPermission, s.serviceWhatsAppSettings)
	app.Put("/settings/", serviceDeskAdminPermission, s.serviceWhatsAppSettings)
	secret := strings.Repeat("private-token", 3)
	input := fmt.Sprintf(`{"enabled":true,"phone_id":"123456789","api_version":"v23.0","token":%q,"app_secret":%q,"verify_token":%q,"expected_version":0}`, secret, secret, secret)
	for _, tc := range []struct {
		method, role, body string
		want               int
	}{{"GET", "reader", "", 403}, {"PUT", "admin", input, 200}, {"GET", "admin", "", 200}, {"PUT", "admin", input, 409}} {
		req := httptest.NewRequest(tc.method, "/settings/", strings.NewReader(tc.body))
		req.Header.Set("X-Role", tc.role)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.want || strings.Contains(string(body), secret) || strings.Contains(string(body), store.path) {
			t.Fatalf("unsafe settings response: %d %s", res.StatusCode, body)
		}
	}
}

func TestServiceMailActionsRequireConfiguredInboxAndNeverSendOnCheck(t *testing.T) {
	reads := 0
	graph := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "app", ClientSecret: "secret", Mailbox: "tech@example.test"}}
	graph.Client = &http.Client{Transport: serviceTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"token","expires_in":3600}`), nil
		}
		reads++
		if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/mailFolders/inbox") {
			t.Fatal("check tried to change or sync mailbox")
		}
		return serviceTestResponse(200, `{"displayName":"Inbox","totalItemCount":2,"unreadItemCount":1}`), nil
	})}
	s := &Server{ServiceDesk: ServiceDeskConfig{Graph: &servicemail.Graph{Config: servicemail.Config{Mailbox: "support@example.test"}}, Inboxes: []*servicemail.Graph{graph}}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: c.Get("X-Role") == "admin"}})
		return c.Next()
	})
	app.Post("/check/", serviceDeskAdminPermission, s.serviceMailAction)
	for _, tc := range []struct {
		role, box string
		status    int
	}{{"user", "tech@example.test", 403}, {"admin", "arbitrary@example.test", 400}, {"admin", "tech@example.test", 200}} {
		req := httptest.NewRequest("POST", "/check/", strings.NewReader(`{"mailbox":"`+tc.box+`"}`))
		req.Header.Set("X-Role", tc.role)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status || strings.Contains(string(body), "secret") {
			t.Fatalf("action response: %d %s", res.StatusCode, body)
		}
	}
	if reads != 1 {
		t.Fatal("unauthorized/unconfigured inbox reached Microsoft")
	}
}

func TestServiceSettingsSecretExpiryFollowsCredential(t *testing.T) {
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().UTC().AddDate(0, 6, 0).Truncate(time.Second)
	input := serviceDeskSettingsInput{ClientSecret: "first-secret", SecretExpiresAt: &expiry}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, _ := store.current()
	if doc.SecretExpiresAt == nil || !doc.SecretExpiresAt.Equal(expiry) {
		t.Fatal("missing expiry")
	}
	input.ExpectedVersion = doc.Version
	input.ClientSecret = ""
	input.SecretExpiresAt = nil
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, _ = store.current()
	if doc.SecretExpiresAt == nil || !doc.SecretExpiresAt.Equal(expiry) {
		t.Fatal("blank input removed expiry")
	}
	input.ExpectedVersion = doc.Version
	input.ClientSecret = "manually-rotated-secret"
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, _ = store.current()
	if doc.SecretExpiresAt != nil {
		t.Fatal("manual rotation retained stale expiry")
	}
	input.ExpectedVersion = doc.Version
	input.ClientSecret = ""
	input.ClearSecret = true
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, _ = store.current()
	if doc.ClientSecret != "" || doc.SecretExpiresAt != nil {
		t.Fatal("credential not cleared")
	}
}
