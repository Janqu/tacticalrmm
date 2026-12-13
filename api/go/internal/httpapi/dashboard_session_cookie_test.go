package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

const cookieTestToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func cookieTestApp() (*Server, *fiber.App) {
	s := &Server{Login: LoginConfig{SecretKey: "local-test-signing-key"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New()
	app.Use(s.dashboardCookieMiddleware)
	echo := func(c fiber.Ctx) error {
		cookie, _ := c.Locals(dashboardCookieAuth).(bool)
		return c.JSON(fiber.Map{"authorization": c.Get("Authorization"), "cookie": cookie})
	}
	app.All("/agents/", echo)
	app.All("/service_desk/portal/me/", echo)
	app.All("/v2/login/", echo)
	app.Post("/logout/", func(c fiber.Ctx) error { return c.SendStatus(401) })
	app.Get("/ws/dashinfo/", func(c fiber.Ctx) error {
		token, legacy := wsCredential(c)
		return c.JSON(fiber.Map{"token": token, "legacy": legacy})
	})
	return s, app
}

func cookieTestCall(t *testing.T, app *fiber.App, method, path string, headers map[string]string, cookie string) (*http.Response, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: dashboardCookie, Value: cookie})
	}
	res, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body := map[string]any{}
	raw, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(raw, &body)
	return res, body
}

func TestDashboardCookieAuthenticatesSafeRequests(t *testing.T) {
	_, app := cookieTestApp()
	res, body := cookieTestCall(t, app, "GET", "/agents/", nil, cookieTestToken)
	if res.StatusCode != 200 || body["authorization"] != "Token "+cookieTestToken || body["cookie"] != true {
		t.Fatalf("cookie not used: %d %v", res.StatusCode, body)
	}
}

func TestDashboardCookieCSRF(t *testing.T) {
	s, app := cookieTestApp()
	// Ohne Header bleibt die Anfrage anonym (z. B. ein fremdes Formular).
	_, body := cookieTestCall(t, app, "POST", "/agents/", nil, cookieTestToken)
	if body["authorization"] != "" || body["cookie"] != false {
		t.Fatalf("unsafe request without CSRF header used the cookie: %v", body)
	}
	res, _ := cookieTestCall(t, app, "POST", "/agents/", map[string]string{dashboardCSRFHeader: "falsch"}, cookieTestToken)
	if res.StatusCode != 403 {
		t.Fatalf("wrong CSRF token: got %d, want 403", res.StatusCode)
	}
	other := strings.Repeat("f", 64)
	res, _ = cookieTestCall(t, app, "DELETE", "/agents/", map[string]string{dashboardCSRFHeader: s.dashboardCSRF(other)}, cookieTestToken)
	if res.StatusCode != 403 {
		t.Fatalf("CSRF token of another session: got %d, want 403", res.StatusCode)
	}
	res, body = cookieTestCall(t, app, "POST", "/agents/", map[string]string{dashboardCSRFHeader: s.dashboardCSRF(cookieTestToken)}, cookieTestToken)
	if res.StatusCode != 200 || body["authorization"] != "Token "+cookieTestToken {
		t.Fatalf("valid CSRF token rejected: %d %v", res.StatusCode, body)
	}
}

func TestDashboardCookieLeavesHeaderClientsAlone(t *testing.T) {
	_, app := cookieTestApp()
	for _, headers := range []map[string]string{
		{"Authorization": "Token abc"},
		{"Authorization": "Bearer mobile-or-mcp"},
		{"X-API-KEY": "erp-key"},
	} {
		_, body := cookieTestCall(t, app, "POST", "/agents/", headers, cookieTestToken)
		if body["cookie"] != false || body["authorization"] != headers["Authorization"] {
			t.Fatalf("header client changed by cookie: %v -> %v", headers, body)
		}
	}
}

func TestDashboardCookieExcludedPaths(t *testing.T) {
	_, app := cookieTestApp()
	for _, path := range []string{"/service_desk/portal/me/", "/v2/login/"} {
		_, body := cookieTestCall(t, app, "GET", path, nil, cookieTestToken)
		if body["authorization"] != "" {
			t.Fatalf("%s received the dashboard cookie: %v", path, body)
		}
	}
}

func TestDashboardCookieMalformedAndLogoutCleared(t *testing.T) {
	_, app := cookieTestApp()
	res, body := cookieTestCall(t, app, "GET", "/agents/", nil, "kein-token")
	if body["authorization"] != "" || !strings.Contains(res.Header.Get("Set-Cookie"), dashboardCookie+"=;") {
		t.Fatalf("malformed cookie not cleared: %v %q", body, res.Header.Get("Set-Cookie"))
	}
	// Logout löscht das Cookie auch, wenn das Token serverseitig schon ungültig ist.
	res, _ = cookieTestCall(t, app, "POST", "/logout/", nil, cookieTestToken)
	set := res.Header.Get("Set-Cookie")
	if !strings.Contains(set, dashboardCookie+"=;") || !strings.Contains(set, "Max-Age=0") {
		t.Fatalf("logout did not clear the cookie: %q", set)
	}
}

func TestWSCredentialPrefersCookieOverLegacyQuery(t *testing.T) {
	_, app := cookieTestApp()
	_, body := cookieTestCall(t, app, "GET", "/ws/dashinfo/?access_token=legacy", nil, cookieTestToken)
	if body["token"] != cookieTestToken || body["legacy"] != false {
		t.Fatalf("cookie not preferred: %v", body)
	}
	_, body = cookieTestCall(t, app, "GET", "/ws/dashinfo/?access_token=legacy", nil, "")
	if body["token"] != "legacy" || body["legacy"] != true {
		t.Fatalf("legacy query fallback broken: %v", body)
	}
}

func TestDashboardCookieAttributes(t *testing.T) {
	s := &Server{}
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error { s.setDashboardCookie(c, cookieTestToken); return nil })
	res, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	set := res.Header.Get("Set-Cookie")
	for _, want := range []string{dashboardCookie + "=" + cookieTestToken, "Path=/", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(set, want) {
			t.Fatalf("cookie %q misses %q", set, want)
		}
	}
	if strings.Contains(set, "Domain=") {
		t.Fatalf("__Host- cookie must not carry a domain: %q", set)
	}
}
