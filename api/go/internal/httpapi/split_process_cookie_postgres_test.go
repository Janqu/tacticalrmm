package httpapi

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/net/websocket"
)

// Live-Status, Service-Desk und Fernsteuerung laufen als eigene Prozesse hinter nginx. Sie
// müssen das Sitzungscookie wie die API annehmen und ein CSRF-Token akzeptieren, das die API
// mit ihrem Schlüssel gebildet hat; sonst meldet das Dashboard den Benutzer ab.
func TestSplitProcessesAcceptDashboardCookiePostgres(t *testing.T) {
	db := accountSecurityDB(t)
	t.Setenv("API_SECRET_KEY", "split-process-signing-key")
	token := securitySession(t, db, 2, false)
	// Das CSRF-Token, wie es die Haupt-API (cmd/api) ausgibt.
	mainAPI := &Server{Login: LoginConfig{SecretKey: SessionSecretKey(os.Getenv)}}
	csrf := mainAPI.dashboardCSRF(token)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	const origin = "https://rmm.example.test"

	call := func(app *fiber.App, method, path string, headers map[string]string, cookie bool) (int, string, http.Header) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if cookie {
			req.AddCookie(&http.Cookie{Name: dashboardCookie, Value: token})
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body), res.Header
	}
	authenticated := func(name string, status int, body string) {
		t.Helper()
		if status == 401 || strings.Contains(body, "CSRF") {
			t.Fatalf("%s: cookie session rejected: %d %s", name, status, body)
		}
	}

	live := NewDashboardLive(db, logger, []string{origin})
	if status, _, _ := call(live, "GET", "/ws/dashinfo/", map[string]string{"Origin": origin}, false); status != 401 {
		t.Fatalf("dashboard-live without cookie: %d", status)
	}
	// Echter WebSocket-Handshake: app.Test kann den Upgrade nicht abbilden.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = live.Listener(listener, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = live.Shutdown() })
	dial := func(cookie string) error {
		config, err := websocket.NewConfig("ws://"+listener.Addr().String()+"/ws/dashinfo/", origin)
		if err != nil {
			t.Fatal(err)
		}
		if cookie != "" {
			config.Header.Set("Cookie", dashboardCookie+"="+cookie)
		}
		ws, err := websocket.DialConfig(config)
		if err == nil {
			ws.Close()
		}
		return err
	}
	if err := dial(""); err == nil {
		t.Fatal("dashboard-live accepted a websocket without cookie")
	}
	if err := dial(token); err != nil {
		t.Fatalf("dashboard-live rejected the cookie session: %v", err)
	}

	desk := NewServiceDesk(db, logger, []string{origin})
	preview := "/service_desk/articles/preview/"
	if status, _, _ := call(desk, "POST", preview, nil, true); status != 401 {
		t.Fatalf("service desk write without CSRF header: %d", status)
	}
	if status, _, _ := call(desk, "POST", preview, map[string]string{dashboardCSRFHeader: "falsch"}, true); status != 403 {
		t.Fatalf("service desk wrong CSRF token: %d", status)
	}
	status, body, header := call(desk, "POST", preview, map[string]string{dashboardCSRFHeader: csrf}, true)
	authenticated("service desk write", status, body)
	status, body, header = call(desk, "GET", "/service_desk/saved-views/", nil, true)
	authenticated("service desk read", status, body)
	if header.Get(fiber.HeaderXFrameOptions) != "DENY" {
		t.Fatal("service desk lacks security headers")
	}
	status, _, header = call(desk, "OPTIONS", preview, map[string]string{"Origin": origin, "Access-Control-Request-Method": "POST",
		"Access-Control-Request-Headers": dashboardCSRFHeader}, false)
	if status != 204 || !strings.Contains(strings.ToLower(header.Get("Access-Control-Allow-Headers")), strings.ToLower(dashboardCSRFHeader)) {
		t.Fatalf("service desk CORS preflight: %d %q", status, header.Get("Access-Control-Allow-Headers"))
	}

	remote := NewRemoteDesktop(db, logger, Config{Origins: []string{origin}, Login: LoginConfig{SecretKey: SessionSecretKey(os.Getenv)}})
	session := "/agents/agent-visible-abcdefghijklmnop/remote-control/session/"
	if status, _, _ := call(remote, "POST", session, map[string]string{dashboardCSRFHeader: "falsch"}, true); status != 403 {
		t.Fatalf("remote desktop wrong CSRF token: %d", status)
	}
	status, body, _ = call(remote, "POST", session, map[string]string{dashboardCSRFHeader: csrf}, true)
	authenticated("remote desktop session", status, body)
	status, body, _ = call(remote, "GET", "/agents/agent-visible-abcdefghijklmnop/remote-control/preflight/", nil, true)
	authenticated("remote desktop preflight", status, body)
	status, _, header = call(remote, "OPTIONS", session, map[string]string{"Origin": origin, "Access-Control-Request-Method": "POST",
		"Access-Control-Request-Headers": dashboardCSRFHeader}, false)
	if status != 204 || !strings.Contains(strings.ToLower(header.Get("Access-Control-Allow-Headers")), strings.ToLower(dashboardCSRFHeader)) {
		t.Fatalf("remote desktop CORS preflight: %d %q", status, header.Get("Access-Control-Allow-Headers"))
	}
}
