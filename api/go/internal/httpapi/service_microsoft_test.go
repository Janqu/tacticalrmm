package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
)

const testMicrosoftApp = "11111111-1111-4111-8111-111111111111"
const testMicrosoftTenant = "22222222-2222-4222-8222-222222222222"
const testMicrosoftSP = "33333333-3333-4333-8333-333333333333"
const testMicrosoftObject = "44444444-4444-4444-8444-444444444444"
const testMicrosoftGraphSP = "55555555-5555-4555-8555-555555555555"
const testSetupClient = "66666666-6666-4666-8666-666666666666"

// fakeMicrosoft stands in for login.microsoftonline.com and graph.microsoft.com.
type fakeMicrosoft struct {
	mu       sync.Mutex
	mode     string
	calls    []string
	token    url.Values
	deleted  []string
	notFound int
}

func (f *fakeMicrosoft) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if r.URL.Path == "/example.test/oauth2/v2.0/token" {
		f.token, _ = url.ParseQuery(string(raw))
		if f.mode == "exchange-blocked" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"invalid_grant","error_description":"AADSTS53003: Access has been blocked by Conditional Access policies. user@example.test"}`)
			return
		}
		claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tid":"` + testMicrosoftTenant + `"}`))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"admin-token-never-expose","token_type":"Bearer","expires_in":3600,"id_token":"e30.`+claims+`.sig"}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer admin-token-never-expose" {
		w.WriteHeader(401)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == "GET" && r.URL.Path == "/v1.0/applications":
		if r.URL.Query().Get("$filter") != "displayName eq 'QDT RMM Service Desk'" {
			w.WriteHeader(400)
			return
		}
		if f.mode == "exists" {
			io.WriteString(w, `{"value":[{"appId":"`+testMicrosoftApp+`"}]}`)
			return
		}
		io.WriteString(w, `{"value":[]}`)
	case r.Method == "POST" && r.URL.Path == "/v1.0/applications":
		if f.mode == "no-app-role" {
			w.WriteHeader(403)
			return
		}
		if !strings.Contains(string(raw), microsoftMailRead) || !strings.Contains(string(raw), microsoftMailSend) || !strings.Contains(string(raw), "AzureADMyOrg") {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"`+testMicrosoftObject+`","appId":"`+testMicrosoftApp+`"}`)
	case r.Method == "POST" && r.URL.Path == "/v1.0/applications/"+testMicrosoftObject+"/addPassword":
		if f.notFound > 0 {
			f.notFound--
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `{"secretText":"secret-never-expose"}`)
	case r.Method == "POST" && r.URL.Path == "/v1.0/servicePrincipals":
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"`+testMicrosoftSP+`"}`)
	case r.Method == "GET" && r.URL.Path == "/v1.0/servicePrincipals(appId='"+microsoftGraphApp+"')":
		io.WriteString(w, `{"id":"`+testMicrosoftGraphSP+`"}`)
	case r.Method == "POST" && r.URL.Path == "/v1.0/servicePrincipals/"+testMicrosoftGraphSP+"/appRoleAssignedTo":
		var body map[string]string
		json.Unmarshal(raw, &body)
		if f.mode == "no-grant-role" {
			w.WriteHeader(403)
			return
		}
		if body["principalId"] != testMicrosoftSP || body["resourceId"] != testMicrosoftGraphSP || (body["appRoleId"] != microsoftMailRead && body["appRoleId"] != microsoftMailSend) {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(201)
		io.WriteString(w, `{}`)
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1.0/applications/"):
		f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/v1.0/applications/"))
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

func microsoftTestServer(t *testing.T) (*Server, *fiber.App, *fakeMicrosoft) {
	t.Helper()
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://rmm.example.test")
	t.Setenv("AGENT_API_URL", "https://api.example.test")
	t.Setenv("QDT_M365_SETUP_CLIENT_ID", testSetupClient)
	t.Setenv("QDT_M365_SETUP_CLIENT_SECRET", "setup-secret-never-expose")
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeMicrosoft{}
	ms := httptest.NewServer(fake)
	t.Cleanup(ms.Close)
	m := &serviceMicrosoftSetup{login: ms.URL, graph: ms.URL, client: ms.Client(), pause: time.Millisecond}
	m.check = func(ctx context.Context, cfg servicemail.Config) error { return nil }
	s := &Server{ServiceDesk: ServiceDeskConfig{Settings: store}, microsoftSetup: m}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: c.Get("Role") != "limited"}}
		if c.Get("Role") == "other" {
			p.User.ID = 2
		}
		if c.Get("Role") == "installer" {
			p.User.IsInstallerUser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/setup/", serviceDeskAdminPermission, s.serviceMicrosoftStatus)
	app.Post("/setup/", serviceDeskAdminPermission, s.serviceMicrosoftStart)
	app.Get("/callback/", s.serviceMicrosoftSetupCallback)
	app.Post("/setup/:setup/apply/", serviceDeskAdminPermission, s.serviceMicrosoftApply)
	app.Post("/setup/:setup/cancel/", serviceDeskAdminPermission, s.serviceMicrosoftCancel)
	return s, app, fake
}

func microsoftCall(t *testing.T, app *fiber.App, method, path, role, body string, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Role", role)
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
	}
	for _, secret := range []string{"secret-never-expose", "admin-token-never-expose", "user@example.test"} {
		if strings.Contains(string(raw), secret) || strings.Contains(res.Header.Get("Location"), secret) {
			t.Fatal("secret disclosed")
		}
	}
	if location := res.Header.Get("Location"); location != "" {
		return []byte(location)
	}
	return raw
}

func microsoftWait(t *testing.T, m *serviceMicrosoftSetup, state string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		got := m.job.view.State
		m.mu.Unlock()
		if got == state {
			return
		}
		time.Sleep(time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Fatalf("expected %s, got %+v", state, m.job.view)
}

func microsoftDone(t *testing.T, job *serviceMicrosoftJob) {
	t.Helper()
	select {
	case <-job.done:
	case <-time.After(3 * time.Second):
		t.Fatal("setup did not finish")
	}
}

func TestServiceMicrosoftBrowserSetup(t *testing.T) {
	for _, mode := range []string{"success", "denied", "exchange-blocked", "exists", "no-app-role", "no-grant-role", "conflict", "verify-later", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s, app, fake := microsoftTestServer(t)
			fake.mode, fake.notFound = mode, 2
			m := s.microsoftSetup
			var checks int
			var checkMu sync.Mutex
			m.check = func(ctx context.Context, cfg servicemail.Config) error {
				if cfg.ClientSecret != "secret-never-expose" || cfg.Mailbox != "support@example.test" || cfg.TenantID != testMicrosoftTenant || cfg.ClientID != testMicrosoftApp {
					return errors.New("wrong credentials")
				}
				checkMu.Lock()
				defer checkMu.Unlock()
				checks++
				if mode == "verify-later" && checks <= 12 {
					return errors.New("not yet")
				}
				return nil
			}
			body := `{"mailbox":"support@example.test","origin":"https://rmm.example.test","expected_version":0}`
			microsoftCall(t, app, "POST", "/setup/", "limited", body, 403)
			microsoftCall(t, app, "POST", "/setup/", "installer", body, 403)
			microsoftCall(t, app, "POST", "/setup/", "", strings.Replace(body, "https://rmm.example.test", "https://attacker.example", 1), 400)
			var view serviceMicrosoftView
			json.Unmarshal(microsoftCall(t, app, "POST", "/setup/", "", body, 202), &view)
			auth, err := url.Parse(view.AuthURL)
			if err != nil {
				t.Fatal(err)
			}
			q := auth.Query()
			if !strings.HasSuffix(auth.Path, "/example.test/oauth2/v2.0/authorize") || q.Get("client_id") != testSetupClient || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
				q.Get("redirect_uri") != "https://api.example.test/service_desk/microsoft/setup/callback/" || !strings.Contains(q.Get("scope"), "Application.ReadWrite.All") || !strings.Contains(q.Get("scope"), "AppRoleAssignment.ReadWrite.All") {
				t.Fatalf("bad authorize URL %s", view.AuthURL)
			}
			job := m.job
			t.Cleanup(func() { job.cancel(); <-job.done })
			microsoftCall(t, app, "POST", "/setup/", "", body, 409)
			if raw := microsoftCall(t, app, "GET", "/setup/", "other", "", 200); strings.Contains(string(raw), view.ID) {
				t.Fatal("other admin sees setup")
			}
			microsoftCall(t, app, "GET", "/callback/?state=forged&code=x", "", "", 400)
			state := url.QueryEscape(q.Get("state"))
			if mode == "cancel" {
				microsoftCall(t, app, "POST", "/setup/"+view.ID+"/cancel/", "other", "", 404)
				microsoftCall(t, app, "POST", "/setup/"+view.ID+"/cancel/", "", "", 204)
				microsoftDone(t, job)
				microsoftCall(t, app, "GET", "/callback/?state="+state+"&code=late", "", "", 400)
				if job.view.State != "cancelled" || len(fake.calls) != 0 {
					t.Fatalf("cancelled setup contacted Microsoft: %v", fake.calls)
				}
				return
			}
			if mode == "conflict" {
				if err := s.ServiceDesk.Settings.save(serviceDeskSettingsInput{PortalURL: "https://portal.example.test"}); err != nil {
					t.Fatal(err)
				}
			}
			callback := "/callback/?state=" + state + "&code=auth-code"
			if mode == "denied" {
				callback = "/callback/?state=" + state + "&error=access_denied&error_description=" + url.QueryEscape("AADSTS65004: user@example.test declined to consent")
			}
			if location := string(microsoftCall(t, app, "GET", callback, "", "", 303)); location != "https://rmm.example.test/tickets/settings?microsoft_setup=1" {
				t.Fatal(location)
			}
			microsoftCall(t, app, "GET", callback, "", "", 400)
			if mode == "verify-later" {
				microsoftWait(t, m, "verify")
				microsoftCall(t, app, "POST", "/setup/"+view.ID+"/apply/", "other", "", 404)
				microsoftCall(t, app, "POST", "/setup/"+view.ID+"/apply/", "", "", 202)
			}
			microsoftDone(t, job)
			raw := microsoftCall(t, app, "GET", "/setup/", "", "", 200)
			doc, _, err := s.ServiceDesk.Settings.current()
			if err != nil {
				t.Fatal(err)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if mode == "success" || mode == "verify-later" {
				if job.view.State != "connected" || doc.Version != 1 || doc.ClientID != testMicrosoftApp || doc.TenantID != testMicrosoftTenant || doc.ClientSecret != "secret-never-expose" || doc.MailEnabled || doc.MailProvider != "microsoft" || doc.SecretExpiresAt == nil {
					t.Fatalf("not safely saved: %+v %s", job.view, raw)
				}
				if fake.token.Get("code") != "auth-code" || fake.token.Get("code_verifier") == "" || fake.token.Get("client_secret") != "setup-secret-never-expose" {
					t.Fatal("token exchange without PKCE or setup credentials")
				}
				if len(fake.deleted) != 0 {
					t.Fatal("removed successful app")
				}
				return
			}
			want := map[string]string{"denied": "abgelehnt", "exchange-blocked": "bedingten Zugriff", "exists": "existiert bereits", "no-app-role": "Anwendungsadministrator", "no-grant-role": "privilegierte Rollen", "conflict": "geändert"}
			if job.view.State != "failed" || !strings.Contains(job.view.Error, want[mode]) || doc.ClientSecret != "" {
				t.Fatalf("%s: %+v", mode, job.view)
			}
			created := mode == "no-grant-role"
			if created != (len(fake.deleted) == 1 && fake.deleted[0] == testMicrosoftObject) {
				t.Fatalf("cleanup mismatch: %v", fake.deleted)
			}
			for _, call := range fake.calls {
				if (mode == "exists" || mode == "denied" || mode == "conflict") && call == "POST /v1.0/applications" {
					t.Fatal("created an app despite failure")
				}
			}
		})
	}
}

func TestServiceMicrosoftSetupNotConfigured(t *testing.T) {
	s, app, _ := microsoftTestServer(t)
	t.Setenv("QDT_M365_SETUP_CLIENT_SECRET", "")
	if raw := microsoftCall(t, app, "GET", "/setup/", "", "", 200); !strings.Contains(string(raw), `"available":false`) {
		t.Fatal(string(raw))
	}
	microsoftCall(t, app, "POST", "/setup/", "", `{"mailbox":"support@example.test","origin":"https://rmm.example.test","expected_version":0}`, 503)
	if s.microsoftSetup.job != nil {
		t.Fatal("job started without configuration")
	}
	t.Setenv("QDT_M365_SETUP_CLIENT_SECRET", "x")
	t.Setenv("AGENT_API_URL", "http://api.example.test")
	if _, err := s.microsoftSetup.config("example.test"); err == nil {
		t.Fatal("plain HTTP redirect accepted")
	}
}

func TestServiceMicrosoftSetupFailureMessages(t *testing.T) {
	for detail, want := range map[string]string{
		"AADSTS53003: blocked":           "Richtlinie",
		"AADSTS90094: admin needed":      "Administratorzustimmung",
		"AADSTS700016: app not found":    "mandantenübergreifende",
		"AADSTS50020: user@example.test": "nicht zum Microsoft-Mandanten",
		"internal detail":                "fehlgeschlagen",
	} {
		got := microsoftSetupFailure("", detail)
		if !strings.Contains(got, want) || strings.Contains(got, "example.test") || strings.Contains(got, "detail") {
			t.Fatalf("%q -> %q", detail, got)
		}
	}
	if validMicrosoftID("00000000-0000-0000-0000-000000000000") || validMicrosoftID("bad") {
		t.Fatal("accepted invalid id")
	}
}
