package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestDashboardSessionCookiePostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(s.dashboardCookieMiddleware)
	app.Post("/logout/", s.setupAuthentication, s.logout)
	s.registerDashboardSession(app)
	app.Add([]string{"GET", "POST"}, "/protected/", s.authenticate, func(c fiber.Ctx) error { return c.SendString(principal(c).User.Username) })
	app.Get("/ws/agent/:agent_id/cmd/", s.wsAuthenticate, func(c fiber.Ctx) error { return c.SendStatus(200) })
	token := securitySession(t, db, 2, false)

	call := func(method, path string, headers map[string]string, cookie string, status int) (*http.Response, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: dashboardCookie, Value: cookie})
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, res.StatusCode, body, status)
		}
		return res, string(body)
	}

	// Tausch: Token aus Login oder altem localStorage gegen das Cookie.
	call("POST", "/v2/session/cookie/", nil, "", 401)
	res, body := call("POST", "/v2/session/cookie/", map[string]string{"Authorization": "Token " + token}, "", 200)
	if set := res.Header.Get("Set-Cookie"); !strings.Contains(set, dashboardCookie+"="+token) || !strings.Contains(set, "HttpOnly") {
		t.Fatalf("exchange did not set the cookie: %q", set)
	}
	var session struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal([]byte(body), &session)
	if session.CSRF != s.dashboardCSRF(token) {
		t.Fatalf("csrf token missing: %s", body)
	}

	// Cookie-Anmeldung, CSRF bei schreibenden Anfragen.
	call("GET", "/protected/", nil, token, 200)
	call("POST", "/protected/", nil, token, 401)
	call("POST", "/protected/", map[string]string{dashboardCSRFHeader: "x"}, token, 403)
	call("POST", "/protected/", map[string]string{dashboardCSRFHeader: session.CSRF}, token, 200)
	_, body = call("GET", "/v2/session/", nil, token, 200)
	if !strings.Contains(body, session.CSRF) || !strings.Contains(body, `"cookie":true`) {
		t.Fatalf("session info after reload: %s", body)
	}

	// Bearer/Token-Header und API-Schlüssel bleiben unverändert.
	call("POST", "/protected/", map[string]string{"Authorization": "Token " + token}, "", 200)
	call("POST", "/protected/", map[string]string{"Authorization": "Token " + strings.Repeat("0", 64)}, token, 401)

	// WebSocket: Cookie statt access_token; der alte Query-Weg bleibt.
	call("GET", "/ws/agent/abc/cmd/", nil, token, 200)
	call("GET", "/ws/agent/abc/cmd/?access_token="+token, nil, "", 200)
	call("GET", "/ws/agent/abc/cmd/", nil, "", 401)

	// Abmelden widerruft das Token und löscht das Cookie.
	res, _ = call("POST", "/logout/", map[string]string{dashboardCSRFHeader: session.CSRF}, token, 204)
	if !strings.Contains(res.Header.Get("Set-Cookie"), dashboardCookie+"=;") {
		t.Fatalf("logout kept the cookie: %q", res.Header.Get("Set-Cookie"))
	}
	digest, _ := accounts.TokenDigest(token)
	var count int64
	db.Model(&accounts.Token{}).Where("digest = ?", digest).Count(&count)
	if count != 0 {
		t.Fatal("logout did not revoke the token")
	}
	call("GET", "/protected/", nil, token, 401)
}
