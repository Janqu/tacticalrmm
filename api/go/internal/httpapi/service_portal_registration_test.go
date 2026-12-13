package httpapi

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestServicePortalRegistrationValidation(t *testing.T) {
	trustTestPeer(t)
	for _, raw := range []string{"*.example.test", "@example.test", "https://example.test", "example.test/path", "localhost", "example..test", "-bad.test", "example.test.", "a_b.test", "127.0.0.1"} {
		_, err := normalizePortalDomain(raw)
		if err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if got, err := normalizePortalDomain(" BÜRO.de "); err != nil || got != "xn--bro-hoa.de" {
		t.Fatalf("IDN: %s %v", got, err)
	}
	if got, err := normalizedPortalRegistrationEmail(" Alice@BÜRO.de "); err != nil || got != "alice@xn--bro-hoa.de" {
		t.Fatalf("email IDN: %s %v", got, err)
	}
	store, err := newServiceDeskSettings(filepath.Join(t.TempDir(), "settings"), ServiceDeskConfig{})
	if err != nil {
		t.Fatal(err)
	}
	input := serviceDeskSettingsInput{PortalURL: "https://portal.example.test", PortalMicrosoft: &portalMicrosoftSettingsInput{Enabled: true, ClientID: testMicrosoftApp, ClientSecret: "private-portal-secret"}}
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, config, _ := store.current()
	if !config.PortalMicrosoft.Enabled || config.PortalMicrosoft.ClientSecret != "private-portal-secret" || config.Graph != nil {
		t.Fatal("portal identity config coupled to mailbox config")
	}
	input.ExpectedVersion = doc.Version
	input.PortalMicrosoft = nil
	if err := store.save(input); err != nil {
		t.Fatal(err)
	}
	doc, _, _ = store.current()
	if doc.PortalMicrosoft.ClientSecret != "private-portal-secret" {
		t.Fatal("mail settings removed portal secret")
	}
	s := &Server{ServiceDesk: ServiceDeskConfig{Settings: store}}
	app := fiber.New()
	app.Get("/", s.serviceDeskSettings)
	res, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if strings.Contains(string(raw), "private-portal-secret") || !strings.Contains(string(raw), `"secret_configured":true`) {
		t.Fatal("unsafe portal credentials projection")
	}
	input.ExpectedVersion = doc.Version
	input.PortalMicrosoft = &portalMicrosoftSettingsInput{Enabled: true, ClientID: testMicrosoftApp, ClearSecret: true}
	if store.save(input) == nil {
		t.Fatal("enabled incomplete app accepted")
	}
}

func testServicePortalRegistrationPostgres(t *testing.T, db *gorm.DB) {
	// The calls below stand in for nginx and vary X-Forwarded-For per request.
	trustTestPeer(t)
	t.Helper()
	mail := make(chan string, 50)
	graph := &servicemail.Graph{Config: servicemail.Config{Mailbox: "support@example.test", TenantID: "tenant", ClientID: "mail-app", ClientSecret: "mail-secret"}, Client: &http.Client{Transport: serviceTestTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/sendMail") {
			body, _ := io.ReadAll(r.Body)
			auto, text := serviceTestMIME(string(body))
			if !auto {
				t.Error("registration mail not marked auto-generated")
			}
			mail <- text
			return serviceTestResponse(202, ""), nil
		}
		return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
	})}}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test", Graph: graph, PortalMicrosoft: portalMicrosoftConfig{Enabled: true, ClientID: testMicrosoftApp, ClientSecret: "portal-secret"}}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	admin := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	admin.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{IsSuperuser: c.Get("Role") == "admin"}}
		if c.Get("Role") == "installer" {
			p.User.IsSuperuser = true
			p.User.IsInstallerUser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	admin.Post("/domains/", serviceDeskAdminPermission, s.portalDomainSave)
	admin.Put("/domains/:pk/", serviceDeskAdminPermission, s.portalDomainSave)
	sequence := 0
	call := func(target *fiber.App, method, path, body string, cookies []*http.Cookie, role string, want int) ([]byte, *http.Response) {
		t.Helper()
		sequence++
		req := httptest.NewRequest(method, "https://portal.example.test"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Portal-Request", "1")
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("192.0.2.%d", sequence))
		req.Header.Set("Role", role)
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		res, err := target.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d %s", method, path, res.StatusCode, want, raw)
		}
		return raw, res
	}
	domainBody := `{"domain":"SIGNUP.TEST","site_id":1,"enabled":true,"microsoft_tenant_id":"` + testMicrosoftTenant + `"}`
	for _, role := range []string{"limited", "installer"} {
		call(admin, "POST", "/domains/", domainBody, nil, role, 403)
	}
	raw, _ := call(admin, "POST", "/domains/", domainBody, nil, "admin", 201)
	var domain portalDomain
	if json.Unmarshal(raw, &domain) != nil || domain.ID == 0 || domain.ClientID != 1 {
		t.Fatal("missing domain")
	}
	call(admin, "POST", "/domains/", domainBody, nil, "admin", 409)
	call(admin, "PUT", fmt.Sprintf("/domains/%d/", domain.ID), `{"domain":"signup.test","site_id":1,"enabled":true,"expected_version":0}`, nil, "admin", 409)
	call(admin, "PUT", fmt.Sprintf("/domains/%d/", domain.ID), `{"domain":"signup.test","site_id":3,"enabled":true,"expected_version":1}`, nil, "admin", 400)
	base := "/service_desk/portal/"
	register := func(email string) {
		t.Helper()
		call(app, "POST", base+"registration/", fmt.Sprintf(`{"email":%q,"name":"New customer","client_id":2,"site_id":3}`, email), nil, "", 202)
	}
	verification := func() string {
		t.Helper()
		select {
		case body := <-mail:
			found := regexp.MustCompile(`#verify=([a-f0-9]{64})`).FindStringSubmatch(body)
			if len(found) != 2 {
				t.Fatalf("bad verification mail %s", body)
			}
			return found[1]
		case <-time.After(2 * time.Second):
			t.Fatal("missing verification mail")
		}
		return ""
	}
	count := func(table, where string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := db.Table(table).Where(where, args...).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	register("unknown@other-domain.test")
	register("unknown@sub.signup.test")
	if count("go_service_portal_registration", "email LIKE ?", "unknown@%") != 0 {
		t.Fatal("unapproved domain registered")
	}
	register("new@signup.test")
	token := verification()
	register("new@signup.test")
	if count("go_service_contact", "email=?", "new@signup.test") != 0 {
		t.Fatal("contact created before email proof")
	}
	if count("go_service_portal_registration", "email=?", "new@signup.test") != 1 {
		t.Fatal("cooldown duplicated registration")
	}
	_, res := call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, token), nil, "", 200)
	var session *http.Cookie
	for _, cookie := range res.Cookies() {
		if cookie.Name == portalCookie {
			session = cookie
		}
	}
	if session == nil || !session.Secure || !session.HttpOnly || session.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe session")
	}
	call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, token), nil, "", 401)
	var contact serviceContact
	if err := db.Table("go_service_contact").Where("email=?", "new@signup.test").Take(&contact).Error; err != nil || contact.ClientID != 1 || contact.SiteID != 1 {
		t.Fatal("registration escaped company policy")
	}
	call(app, "GET", base+"me/", "", []*http.Cookie{session}, "", 200)
	if err := db.Exec(`INSERT INTO go_service_contact(email,site_id,client_id,enabled) VALUES('blocked@signup.test',1,1,false),('cross@signup.test',3,2,true)`).Error; err != nil {
		t.Fatal(err)
	}
	register("blocked@signup.test")
	register("cross@signup.test")
	if count("go_service_portal_registration", "email IN ?", []string{"blocked@signup.test", "cross@signup.test"}) != 0 {
		t.Fatal("re-enabled or reassigned contact")
	}
	register("expired@signup.test")
	expired := verification()
	if err := db.Exec("UPDATE go_service_portal_registration SET expires_at=now()-interval '1 second' WHERE email='expired@signup.test'").Error; err != nil {
		t.Fatal(err)
	}
	call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, expired), nil, "", 401)
	register("revoked@signup.test")
	revoked := verification()
	if err := db.Exec("UPDATE go_service_portal_domain SET enabled=false,version=version+1 WHERE id=?", domain.ID).Error; err != nil {
		t.Fatal(err)
	}
	call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, revoked), nil, "", 403)
	if count("go_service_contact", "email IN ?", []string{"expired@signup.test", "revoked@signup.test"}) != 0 {
		t.Fatal("expired or revoked verification created contact")
	}
	if err := db.Exec("UPDATE go_service_portal_domain SET enabled=true,version=version+1 WHERE id=?", domain.ID).Error; err != nil {
		t.Fatal(err)
	}
	// Mock Microsoft's actual signed ID tokens and JWKS, not a bypass of verification.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "portal-key"))
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	var verifier string
	oldHTTP := ssoHTTPClient
	defer func() { ssoHTTPClient = oldHTTP }()
	ssoHTTPClient = &http.Client{Transport: serviceTestTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/.well-known/openid-configuration"):
			body, _ := json.Marshal(map[string]any{"issuer": portalMicrosoftIssuer(testMicrosoftTenant), "authorization_endpoint": "https://login.microsoftonline.com/authorize", "token_endpoint": "https://login.microsoftonline.com/token", "userinfo_endpoint": "https://graph.microsoft.com/oidc/userinfo", "jwks_uri": "https://login.microsoftonline.com/keys"})
			return serviceTestResponse(200, string(body)), nil
		case r.URL.Path == "/keys":
			body, _ := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "portal-key", Algorithm: "RS256", Use: "sig"}}})
			return serviceTestResponse(200, string(body)), nil
		case r.URL.Path == "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("code_verifier") != verifier || r.Form.Get("client_secret") != "portal-secret" {
				t.Fatal("missing PKCE or client authentication")
			}
			signed, err := jwt.Signed(signer).Claims(claims).Serialize()
			if err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(map[string]any{"access_token": "not-used", "token_type": "Bearer", "id_token": signed})
			response := serviceTestResponse(200, string(body))
			response.Header.Set("Content-Type", "application/json")
			return response, nil
		}
		t.Fatalf("unexpected identity URL %s", r.URL)
		return nil, nil
	})}
	start := func(email string) (url.Values, []*http.Cookie) {
		t.Helper()
		raw, res := call(app, "POST", base+"microsoft/start/", fmt.Sprintf(`{"email":%q}`, email), nil, "", 200)
		var body struct {
			URL string `json:"authorization_url"`
		}
		if json.Unmarshal(raw, &body) != nil {
			t.Fatal(string(raw))
		}
		u, err := url.Parse(body.URL)
		if err != nil {
			t.Fatal(err)
		}
		for _, cookie := range res.Cookies() {
			if cookie.Name == portalMicrosoftCookie && (!cookie.Secure || !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode) {
				t.Fatal("unsafe OAuth browser cookie")
			}
		}
		q := u.Query()
		var state portalMicrosoftState
		if err := db.Table("go_service_portal_oidc").Where("digest=?", portalDigest(q.Get("state"))).Take(&state).Error; err != nil {
			t.Fatal(err)
		}
		verifier = state.Verifier
		claims = map[string]any{"iss": portalMicrosoftIssuer(testMicrosoftTenant), "aud": testMicrosoftApp, "sub": "subject", "tid": testMicrosoftTenant, "oid": testMicrosoftSP, "nonce": q.Get("nonce"), "exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix(), "email": "forged@other-firm.test", "name": "Microsoft User"}
		if q.Get("scope") != "openid profile email" || q.Get("code_challenge_method") != "S256" {
			t.Fatal("excess scopes or missing PKCE")
		}
		return q, res.Cookies()
	}
	q, browser := start("ms@signup.test")
	callback := base + "microsoft/callback/?state=" + q.Get("state") + "&code=good"
	_, res = call(app, "GET", callback, "", nil, "", 302)
	if !strings.HasSuffix(res.Header.Get("Location"), "failed") {
		t.Fatal("callback without browser accepted")
	}
	// The browser mismatch did not consume the legitimate state.
	_, res = call(app, "GET", callback, "", browser, "", 302)
	if !strings.HasSuffix(res.Header.Get("Location"), "verify") {
		t.Fatal("first login skipped verification")
	}
	msToken := verification()
	call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, msToken), nil, "", 403)
	if count("go_service_portal_identity", "tenant_id=?", testMicrosoftTenant) != 0 {
		t.Fatal("identity linked without browser-bound email proof")
	}
	call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, msToken), browser, "", 200)
	if count("go_service_portal_identity", "tenant_id=? AND object_id=?", testMicrosoftTenant, testMicrosoftSP) != 1 {
		t.Fatal("identity not linked")
	}
	if count("go_service_contact", "email=?", "forged@other-firm.test") != 0 {
		t.Fatal("email claim used to authorize")
	}
	q, browser = start("ms@signup.test")
	_, res = call(app, "GET", base+"microsoft/callback/?state="+q.Get("state")+"&code=good", "", browser, "", 302)
	if !strings.HasSuffix(res.Header.Get("Location"), "connected") {
		t.Fatal("linked identity not signed in")
	}
	// A consumed authorization response never logs in twice.
	_, replay := call(app, "GET", base+"microsoft/callback/?state="+q.Get("state")+"&code=good", "", browser, "", 302)
	if !strings.HasSuffix(replay.Header.Get("Location"), "failed") {
		t.Fatal("OAuth state replay accepted")
	}
	q, browser = start("ms@signup.test")
	claims["oid"] = "44444444-4444-4444-8444-444444444444"
	_, res = call(app, "GET", base+"microsoft/callback/?state="+q.Get("state")+"&code=good", "", browser, "", 302)
	if !strings.HasSuffix(res.Header.Get("Location"), "verify") {
		t.Fatal("new identity authorized by email")
	}
	conflict := verification()
	call(app, "POST", base+"registration/verify/", fmt.Sprintf(`{"token":%q}`, conflict), browser, "", 409)
	if count("go_service_portal_identity", "tenant_id=? AND object_id=?", testMicrosoftTenant, testMicrosoftSP) != 1 {
		t.Fatal("existing identity replaced")
	}
	for _, bad := range []string{"nonce", "tenant", "audience", "issuer", "expiry", "state-expiry", "signature"} {
		q, browser = start("ms@signup.test")
		originalSigner := signer
		switch bad {
		case "nonce":
			claims["nonce"] = "bad"
		case "tenant":
			claims["tid"] = testMicrosoftSP
		case "audience":
			claims["aud"] = "wrong-app"
		case "issuer":
			claims["iss"] = portalMicrosoftIssuer(testMicrosoftSP)
		case "expiry":
			claims["exp"] = time.Now().Add(-time.Hour).Unix()
		case "state-expiry":
			if err := db.Exec("UPDATE go_service_portal_oidc SET expires_at=now()-interval '1 second' WHERE digest=?", portalDigest(q.Get("state"))).Error; err != nil {
				t.Fatal(err)
			}
		case "signature":
			otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				t.Fatal(err)
			}
			signer, err = jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: otherKey}, (&jose.SignerOptions{}).WithHeader("kid", "portal-key"))
			if err != nil {
				t.Fatal(err)
			}
		}
		_, res = call(app, "GET", base+"microsoft/callback/?state="+q.Get("state")+"&code=good", "", browser, "", 302)
		signer = originalSigner
		if !strings.HasSuffix(res.Header.Get("Location"), "failed") {
			t.Fatalf("accepted invalid %s", bad)
		}
		for _, cookie := range res.Cookies() {
			if cookie.Name == portalCookie && cookie.Value != "" {
				t.Fatalf("invalid %s got session", bad)
			}
		}
	}
}
