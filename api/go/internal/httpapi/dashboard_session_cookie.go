package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

// Das Dashboard hält sein Knox-Token nicht mehr im localStorage, sondern in einem
// HttpOnly-Cookie. Die Middleware setzt das Token aus dem Cookie als Authorization-Header,
// damit alle bestehenden Prüfungen (Rechte, Ablauf, Widerruf, interne KI-Aufrufe) unverändert
// greifen. Clients mit eigenem Authorization- oder X-API-KEY-Header (Desktop, ERP, MCP,
// Mobil) berührt sie nicht.
const (
	dashboardCookie     = "__Host-qdt_dashboard_session"
	dashboardCSRFHeader = "X-QDT-CSRF"
	dashboardCookieAuth = "dashboard_cookie_auth"
)

// Wege mit eigener Anmeldung: Login (ein abgelaufenes Cookie darf ihn nicht blockieren),
// Kundenportal (wertet jeden Authorization-Header als Gerätesitzung), SSO und MCP-OAuth.
var dashboardCookieExcludedPrefixes = []string{
	"/v2/login/", "/v2/checkcreds/", "/v2/session/cookie/",
	"/service_desk/portal/", "/_allauth/", "/auth/oidc/", "/accounts/ssoproviders/token/",
	"/mcp/oauth/token", "/mcp/oauth/register", "/mcp/oauth/revoke", "/mcp/oauth/authorize",
	"/api/v3/", "/api/v4/",
}

// SessionSecretKey liest den Schlüssel, mit dem die API das CSRF-Token der Dashboard-Sitzung
// bildet. Alle Prozesse, die das Sitzungscookie annehmen (API, Live-Status, Service-Desk,
// Fernsteuerung), brauchen denselben Wert, sonst passt das CSRF-Token nicht.
func SessionSecretKey(getenv func(string) string) string {
	if key := getenv("API_SECRET_KEY"); key != "" {
		return key
	}
	return getenv("DJANGO_SECRET_KEY") // Existing installations retain their signing key.
}

// useDashboardSession hängt Sicherheitsheader und die Cookie-Anmeldung an einen eigenen
// Prozess; nginx leitet dorthin dieselben Dashboard-Anfragen wie an die API.
func (s *Server) useDashboardSession(app *fiber.App) {
	if s.Login.SecretKey == "" && s.Logger != nil {
		s.Logger.Warn("API_SECRET_KEY is not set; dashboard writes over the session cookie fail the CSRF check")
	}
	app.Use(s.dashboardCookieMiddleware)
}

func (s *Server) registerDashboardSession(app *fiber.App) {
	app.Post("/v2/session/cookie/", s.tokenAuthentication, s.dashboardSessionCookie)
	app.Get("/v2/session/", s.tokenAuthentication, s.dashboardSessionInfo)
}

// dashboardCSRF bindet das CSRF-Token an das Sitzungstoken: wer das Token nicht kennt,
// kann es nicht berechnen. Ein eigener Header statt X-CSRFToken, weil der für das
// Django-csrftoken der SSO-Wege belegt ist und das Dashboard Cookies des API-Hosts nicht lesen kann.
func (s *Server) dashboardCSRF(token string) string {
	mac := hmac.New(sha256.New, []byte(s.Login.SecretKey))
	_, _ = mac.Write([]byte("qdt-dashboard-csrf\x00" + token))
	return hex.EncodeToString(mac.Sum(nil))
}

func dashboardCookieToken(raw string) bool {
	if len(raw) != 64 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func safeMethod(method string) bool {
	return method == fiber.MethodGet || method == fiber.MethodHead || method == fiber.MethodOptions
}

func (s *Server) dashboardCookieMiddleware(c fiber.Ctx) error {
	path := c.Path()
	raw := c.Cookies(dashboardCookie)
	if raw != "" && (path == "/logout/" || path == "/logoutall/") {
		// Abmelden löscht das Cookie auch dann, wenn das Token schon ungültig ist.
		defer s.clearDashboardCookie(c)
	}
	if raw == "" || c.Get(fiber.HeaderAuthorization) != "" || c.Get("X-API-KEY") != "" {
		return c.Next()
	}
	for _, prefix := range dashboardCookieExcludedPrefixes {
		if strings.HasPrefix(path, prefix) {
			return c.Next()
		}
	}
	if !dashboardCookieToken(raw) {
		s.clearDashboardCookie(c)
		return c.Next()
	}
	if !safeMethod(c.Method()) {
		sent := c.Get(dashboardCSRFHeader)
		if sent == "" {
			// Ohne Header keine Cookie-Anmeldung: ein fremdes Formular bleibt anonym.
			return c.Next()
		}
		if !hmac.Equal([]byte(sent), []byte(s.dashboardCSRF(raw))) {
			return c.Status(403).JSON(fiber.Map{"detail": "CSRF-Prüfung fehlgeschlagen."})
		}
	}
	c.Request().Header.Set(fiber.HeaderAuthorization, "Token "+raw)
	c.Locals(dashboardCookieAuth, true)
	return c.Next()
}

func (s *Server) setDashboardCookie(c fiber.Ctx, token string) {
	cookie := &http.Cookie{Name: dashboardCookie, Value: token, Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(accounts.SessionAge.Seconds()), Expires: time.Now().Add(accounts.SessionAge)}
	c.Response().Header.Add(fiber.HeaderSetCookie, cookie.String())
}

func (s *Server) clearDashboardCookie(c fiber.Ctx) {
	cookie := &http.Cookie{Name: dashboardCookie, Value: "", Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: -1, Expires: time.Unix(0, 0)}
	c.Response().Header.Add(fiber.HeaderSetCookie, cookie.String())
}

func requestKnoxToken(c fiber.Ctx) string {
	parts := strings.Fields(c.Get(fiber.HeaderAuthorization))
	if len(parts) == 2 && strings.EqualFold(parts[0], "Token") {
		return parts[1]
	}
	return ""
}

// dashboardSessionCookie tauscht ein Knox-Token (nach Login oder aus dem alten
// localStorage) einmalig gegen das HttpOnly-Cookie.
func (s *Server) dashboardSessionCookie(c fiber.Ctx) error {
	p := principal(c)
	token := requestKnoxToken(c)
	if p.Token == nil || token == "" || !dashboardCookieToken(token) {
		return errForbidden()
	}
	if p.User.BlockDashboardLogin || p.User.IsInstallerUser {
		return errForbidden()
	}
	s.setDashboardCookie(c, token)
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"username": p.User.Username, "csrf_token": s.dashboardCSRF(token)})
}

// dashboardSessionInfo liefert nach einem Neuladen das CSRF-Token zurück; das Dashboard
// hält es nur im Speicher.
func (s *Server) dashboardSessionInfo(c fiber.Ctx) error {
	p := principal(c)
	token := requestKnoxToken(c)
	if p.Token == nil || token == "" {
		return errForbidden()
	}
	cookie, _ := c.Locals(dashboardCookieAuth).(bool)
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"username": p.User.Username, "csrf_token": s.dashboardCSRF(token), "cookie": cookie})
}

// wsCredential liest das Knox-Token für WebSockets: bevorzugt aus dem Dashboard-Cookie
// (von der Middleware als Authorization gesetzt), sonst aus dem veralteten access_token.
// Der Origin-Check im Upgrade schützt den Cookie-Weg gegen fremde Seiten.
func wsCredential(c fiber.Ctx) (token string, legacy bool) {
	if token := requestKnoxToken(c); token != "" {
		return strings.Clone(token), false
	}
	if token := c.Query("access_token"); token != "" {
		return strings.Clone(token), true
	}
	return "", false
}

func (s *Server) logLegacyWSToken(c fiber.Ctx) {
	if s.Logger != nil {
		s.Logger.Warn("deprecated websocket access_token query; reload the dashboard to use the session cookie", "path", c.Route().Path)
	}
}
