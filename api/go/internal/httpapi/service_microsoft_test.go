package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
)

const testMicrosoftApp = "11111111-1111-4111-8111-111111111111"
const testMicrosoftTenant = "22222222-2222-4222-8222-222222222222"
const testMicrosoftSP = "33333333-3333-4333-8333-333333333333"

func microsoftTestServer(t *testing.T) (*Server, *fiber.App) {
	t.Helper()
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://rmm.example.test")
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ServiceDesk: ServiceDeskConfig{Settings: store}, microsoftSetup: &serviceMicrosoftSetup{cli: "fake-az"}}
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
	app.Post("/setup/:setup/apply/", serviceDeskAdminPermission, s.serviceMicrosoftApply)
	app.Post("/setup/:setup/cancel/", serviceDeskAdminPermission, s.serviceMicrosoftCancel)
	return s, app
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
	if strings.Contains(string(raw), "secret-never-expose") {
		t.Fatal("secret disclosed")
	}
	return raw
}
func microsoftWait(t *testing.T, m *serviceMicrosoftSetup, state string) *serviceMicrosoftJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		job := m.job
		got := job.view.State
		m.mu.Unlock()
		if got == state {
			return job
		}
		time.Sleep(time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Fatalf("expected %s, got %+v", state, m.job.view)
	return nil
}
func TestServiceMicrosoftAutomaticSetup(t *testing.T) {
	for _, mode := range []string{"success", "cancel", "conflict", "missing-permission", "cancel-during-check"} {
		t.Run(mode, func(t *testing.T) {
			s, app := microsoftTestServer(t)
			m := s.microsoftSetup
			deleted := make(chan string, 1)
			entered := make(chan struct{})
			release := make(chan struct{})
			m.login = func(ctx context.Context, cache, tenant string, report func(string)) error {
				report("ABCDE1234")
				return nil
			}
			m.run = func(ctx context.Context, cache string, args ...string) ([]byte, error) {
				joined := strings.Join(args, " ")
				switch {
				case strings.HasPrefix(joined, "ad app create "):
					if !strings.Contains(joined, microsoftMailRead) || !strings.Contains(joined, microsoftMailSend) {
						return nil, errors.New("missing requested roles")
					}
					return []byte(`{"appId":"` + testMicrosoftApp + `"}`), nil
				case strings.HasPrefix(joined, "ad app credential reset "):
					if !strings.Contains(joined, "--append") {
						return nil, errors.New("unsafe reset")
					}
					return []byte(`{"password":"secret-never-expose","tenant":"` + testMicrosoftTenant + `"}`), nil
				case strings.HasPrefix(joined, "ad app delete "):
					deleted <- joined
					return nil, nil
				case strings.HasPrefix(joined, "ad sp show "):
					return []byte(testMicrosoftSP), nil
				case strings.HasPrefix(joined, "rest "):
					send := microsoftMailSend
					if mode == "missing-permission" {
						send = "wrong-role"
					}
					return []byte(`{"value":[{"resourceId":"` + testMicrosoftSP + `","appRoleId":"` + microsoftMailRead + `"},{"resourceId":"` + testMicrosoftSP + `","appRoleId":"` + send + `"}]}`), nil
				}
				return nil, errors.New("unexpected command")
			}
			m.check = func(ctx context.Context, cfg servicemail.Config) error {
				if cfg.ClientSecret != "secret-never-expose" || cfg.Mailbox != "support@example.test" {
					return errors.New("wrong credentials")
				}
				if mode == "cancel-during-check" {
					close(entered)
					<-release
				}
				return nil
			}
			body := `{"mailbox":"support@example.test","origin":"https://rmm.example.test","expected_version":0}`
			microsoftCall(t, app, "POST", "/setup/", "limited", body, 403)
			microsoftCall(t, app, "POST", "/setup/", "installer", body, 403)
			microsoftCall(t, app, "POST", "/setup/", "", strings.Replace(body, "https://rmm.example.test", "https://attacker.example", 1), 400)
			microsoftCall(t, app, "POST", "/setup/", "", body, 202)
			job := microsoftWait(t, m, "consent")
			t.Cleanup(func() {
				job.cancel()
				select {
				case <-job.done:
				case <-time.After(3 * time.Second):
					t.Error("setup did not stop")
				}
			})
			microsoftCall(t, app, "POST", "/setup/", "", body, 409)
			microsoftCall(t, app, "POST", "/setup/"+job.view.ID+"/apply/", "other", "", 404)
			raw := microsoftCall(t, app, "GET", "/setup/", "other", "", 200)
			if strings.Contains(string(raw), testMicrosoftApp) {
				t.Fatal("other admin sees setup")
			}
			microsoftCall(t, app, "GET", "/setup/", "", "", 200)
			if mode == "conflict" {
				if err := s.ServiceDesk.Settings.save(serviceDeskSettingsInput{PortalURL: "https://portal.example.test"}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "cancel" {
				microsoftCall(t, app, "POST", "/setup/"+job.view.ID+"/cancel/", "", "", 204)
			} else {
				microsoftCall(t, app, "POST", "/setup/"+job.view.ID+"/apply/", "", "", 202)
				if mode == "cancel-during-check" {
					<-entered
					microsoftCall(t, app, "POST", "/setup/"+job.view.ID+"/cancel/", "", "", 204)
					close(release)
				}
				if mode == "missing-permission" {
					microsoftWait(t, m, "consent")
					job.cancel()
				}
			}
			select {
			case <-job.done:
			case <-time.After(3 * time.Second):
				t.Fatal("setup did not finish")
			}
			doc, _, err := s.ServiceDesk.Settings.current()
			if err != nil {
				t.Fatal(err)
			}
			if mode == "success" {
				if doc.Version != 1 || doc.ClientID != testMicrosoftApp || doc.ClientSecret != "secret-never-expose" || doc.MailEnabled || doc.SecretExpiresAt == nil {
					t.Fatalf("not safely saved: version=%d active=%v", doc.Version, doc.MailEnabled)
				}
				if job.view.State != "connected" {
					t.Fatal(job.view.State)
				}
				select {
				case <-deleted:
					t.Fatal("removed successful app")
				default:
				}
			} else {
				if doc.ClientSecret != "" {
					t.Fatal("unconfirmed setup changed credentials")
				}
				select {
				case cmd := <-deleted:
					if !strings.Contains(cmd, testMicrosoftApp) {
						t.Fatal("deleted wrong app")
					}
				default:
					t.Fatal("incomplete app not cleaned up")
				}
			}
			if _, err := os.Stat(job.cache); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("admin token cache retained")
			}
		})
	}
}
func TestServiceMicrosoftDeviceCodeAndRoleValidation(t *testing.T) {
	var codes []string
	w := &microsoftLoginOutput{report: func(code string) { codes = append(codes, code) }}
	w.Write([]byte("To sign in, use a web browser to open https://microsoft.com/devicelogin and enter the co"))
	w.Write([]byte("de ABCDE1234 to authenticate."))
	if len(codes) != 1 || codes[0] != "ABCDE1234" {
		t.Fatal(codes)
	}
	if validMicrosoftID("00000000-0000-0000-0000-000000000000") || validMicrosoftID("bad") {
		t.Fatal("accepted invalid id")
	}
	m := &serviceMicrosoftSetup{run: func(ctx context.Context, cache string, args ...string) ([]byte, error) {
		if args[0] == "ad" {
			return []byte(testMicrosoftSP), nil
		}
		return []byte(`{"value":[{"resourceId":"wrong-resource","appRoleId":"` + microsoftMailRead + `"},{"resourceId":"wrong-resource","appRoleId":"` + microsoftMailSend + `"}]}`), nil
	}}
	if microsoftGranted(context.Background(), m, &serviceMicrosoftJob{view: serviceMicrosoftView{AppID: testMicrosoftApp}}) == nil {
		t.Fatal("accepted permissions on a different resource")
	}
	cmd := microsoftCommand(context.Background(), "az", "/private/cache", "login")
	joined := strings.Join(cmd.Env, "\n")
	if !strings.Contains(joined, "AZURE_CONFIG_DIR=/private/cache") {
		t.Fatal("shared Azure cache")
	}
	view, _ := json.Marshal(serviceMicrosoftView{AppID: testMicrosoftApp})
	if strings.Contains(string(view), "password") {
		t.Fatal("unsafe status projection")
	}
}
