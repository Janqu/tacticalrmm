package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestInstallerToken(t *testing.T) {
	secret := strings.Repeat("x", 32)
	now := time.Now()
	scope := installerScope{User: 42, Site: 7, MonitoringType: "server", Expires: now.Add(time.Hour).Unix()}
	token, err := signInstaller(scope, secret)
	if err != nil {
		t.Fatal(err)
	}
	got, err := verifyInstaller(token, secret, now)
	if err != nil || *got != scope {
		t.Fatalf("round trip: %v %v", got, err)
	}
	for _, tc := range []struct {
		token, secret string
		now           time.Time
	}{{token, "", now}, {token, strings.Repeat("y", 32), now}, {token, secret, now.Add(time.Hour)}, {token + "x", secret, now}, {"qdti2." + token, secret, now}} {
		if _, err := verifyInstaller(tc.token, tc.secret, tc.now); err == nil {
			t.Fatal("accepted invalid credential")
		}
	}
	if _, err := signInstaller(scope, ""); err == nil {
		t.Fatal("accepted empty key")
	}
}
func TestInstallerScope(t *testing.T) {
	for _, scope := range []installerScope{{Site: 2, MonitoringType: "server"}, {Site: 1, MonitoringType: "workstation"}} {
		s := &Server{}
		app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		app.Post("/", func(c fiber.Ctx) error { c.Locals("installerScope", &scope); return c.Next() }, s.enrollAgent)
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"agent_id":"agent_identifier_123456789","hostname":"test","site":1,"monitoring_type":"server","plat":"linux","goarch":"amd64"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("got %d", res.StatusCode)
		}
	}
}
func TestInstallerURL(t *testing.T) {
	for _, raw := range []string{"", "file:///tmp/agent", "https://a/x?token=1", "https://a/$(id)", "https://a/x;id", "https://a/x(id)", "https://a/%PATH%", "https://u:p@a/file", "https://a/x\ncommand"} {
		if _, err := installerURL(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	if _, err := installerURL("http://localhost:8088/downloads"); err != nil {
		t.Fatal(err)
	}
}
