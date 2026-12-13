package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/oauth2"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OIDC login, ported from django-allauth 65.2 headless + TacticalSocialAdapter:
//
//	POST /_allauth/browser/v1/auth/provider/redirect/   (form post from the SPA)
//	GET  /accounts/oidc/<provider_id>/login/callback/   (IdP redirect)
//	POST /accounts/ssoproviders/token/                  (session -> Knox token)
//
// State lives in the Django session under allauth's "socialaccount_states" key,
// and the login result is a Django-readable authenticated session carrying
// "account_authentication_methods", so either backend can mint the token.
// Stricter than allauth: PKCE and an ID-token nonce are always used, the ID
// token is verified (allauth only reads userinfo) and must match the userinfo
// subject, the state is bound to the provider, and SSO must be enabled.

var (
	ssoHTTPClient    = &http.Client{Timeout: 15 * time.Second}
	ssoCheckTokenURL = "https://agents.tacticalrmm.com/api/v2/checktoken"
)

const (
	ssoStatesKey   = "socialaccount_states"
	ssoMethodsKey  = "account_authentication_methods"
	ssoMaxStates   = 10
	ssoMaxResponse = 1 << 20
)

func (h *ssoHandlers) registerFlow(app *fiber.App) {
	app.Post("/_allauth/browser/v1/auth/provider/redirect/", h.redirectToProvider)
	app.Get("/accounts/oidc/:provider_id/login/callback/", h.oidcCallback)
	app.Post("/accounts/ssoproviders/token/", h.ssoToken)
}

func ssoPost(ctx context.Context, target string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return ssoHTTPClient.Do(req)
}

// ssoSafeURL accepts https, or plain http only for loopback test providers.
func ssoSafeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "http" && (u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))
}

func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// trustedOrigin matches Django's CSRF_TRUSTED_ORIGINS: the frontend origins
// and this API's own public origin.
func (h *ssoHandlers) trustedOrigin(raw string) bool {
	origin := originOf(raw)
	if origin == "" {
		return false
	}
	for _, candidate := range append([]string{h.apiBase}, h.origins...) {
		if originOf(candidate) == origin {
			return true
		}
	}
	return false
}

// allowedCallback replaces allauth's is_safe_url: the SPA callback must be an
// absolute URL on a configured frontend origin.
func (h *ssoHandlers) allowedCallback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || strings.ContainsAny(raw, "\\\r\n\t") {
		return false
	}
	origin := originOf(raw)
	for _, candidate := range h.origins {
		if origin != "" && originOf(candidate) == origin {
			return true
		}
	}
	return false
}

const csrfChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// csrfSecret mirrors django.middleware.csrf._get_secret/_unmask_cipher_token.
func csrfSecret(token string) (string, bool) {
	for _, r := range token {
		if !strings.ContainsRune(csrfChars, r) {
			return "", false
		}
	}
	switch len(token) {
	case 32:
		return token, true
	case 64:
		mask, cipher := token[:32], token[32:]
		out := make([]byte, 32)
		for i := range out {
			x, y := strings.IndexByte(csrfChars, cipher[i]), strings.IndexByte(csrfChars, mask[i])
			out[i] = csrfChars[(x-y+len(csrfChars))%len(csrfChars)]
		}
		return string(out), true
	}
	return "", false
}

// csrfFailure reproduces CsrfViewMiddleware for an HTTPS request: a trusted
// Origin (or Referer when Origin is absent) and a token matching the cookie.
func (h *ssoHandlers) csrfFailure(c fiber.Ctx, token string) string {
	if origin := c.Get("Origin"); origin != "" {
		if !h.trustedOrigin(origin) {
			return "Origin checking failed - " + origin + " does not match any trusted origins."
		}
	} else {
		referer := c.Get("Referer")
		if referer == "" {
			return "Referer checking failed - no Referer."
		}
		if u, err := url.Parse(referer); err != nil || u.Scheme != "https" && !ssoSafeURL(referer) || !h.trustedOrigin(referer) {
			return "Referer checking failed - Referer is not trusted."
		}
	}
	cookie, ok := csrfSecret(c.Cookies("csrftoken"))
	if !ok {
		return "CSRF cookie not set."
	}
	secret, ok := csrfSecret(token)
	if !ok {
		return "CSRF token missing."
	}
	if !hmac.Equal([]byte(cookie), []byte(secret)) {
		return "CSRF token incorrect."
	}
	return ""
}

// ensureCSRFCookie is Django's get_token(): reuse a valid cookie or mint one.
func (s *Server) ensureCSRFCookie(c fiber.Ctx) error {
	value, ok := csrfSecret(c.Cookies("csrftoken"))
	if !ok {
		var err error
		if value, err = accounts.CSRFToken(); err != nil {
			return err
		}
	}
	c.Response().Header.Add("Set-Cookie", (&http.Cookie{Name: "csrftoken", Value: value, Path: "/", Domain: s.Login.CookieDomain, MaxAge: 31449600, Expires: time.Now().Add(31449600 * time.Second), Secure: true, SameSite: http.SameSiteLaxMode}).String())
	c.Vary("Cookie")
	return nil
}

func (h *ssoHandlers) setSessionCookie(c fiber.Ctx, session accounts.Session) {
	cookie := &http.Cookie{Name: "sessionid", Value: session.SessionKey, Path: "/", Domain: h.Login.CookieDomain, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: session.CookieMaxAge, Expires: session.ExpireDate}
	c.Response().Header.Add("Set-Cookie", cookie.String())
	c.Vary("Cookie")
}

func (h *ssoHandlers) clearSessionCookie(c fiber.Ctx) {
	c.Response().Header.Add("Set-Cookie", (&http.Cookie{Name: "sessionid", Value: "", Path: "/", Domain: h.Login.CookieDomain, MaxAge: -1, Expires: time.Unix(0, 0), SameSite: http.SameSiteLaxMode}).String())
	c.Vary("Cookie")
}

func ssoRedirect(c fiber.Ctx, target string) error {
	c.Set("Location", target)
	return c.SendStatus(fiber.StatusFound)
}

// ssoErrorRedirect is allauth's headless on_authentication_error redirect.
func (h *ssoHandlers) ssoErrorRedirect(c fiber.Ctx, next, code string) error {
	if next == "" {
		next = strings.TrimRight(h.origins[0], "/") + "/account/provider/callback" // HEADLESS_FRONTEND_URLS
	}
	u, err := url.Parse(next)
	if err != nil {
		return err
	}
	query := u.Query()
	query.Set("error", code)
	query.Set("error_process", "login")
	u.RawQuery = query.Encode()
	return ssoRedirect(c, u.String())
}

func (h *ssoHandlers) ssoConfigured() bool {
	return h.Login.SecretKey != "" && h.apiBase != "" && len(h.origins) > 0
}

// ssoEnabledApp loads the OpenID Connect app for provider_id while SSO is on.
func (h *ssoHandlers) ssoEnabledApp(ctx context.Context, providerID string) (*ssoApp, error) {
	var core struct{ SSOEnabled bool }
	if err := h.DB.WithContext(ctx).Table(coreSettingsTable).Select("sso_enabled").Order("id").Take(&core).Error; err != nil {
		return nil, err
	}
	var apps []ssoApp
	if err := h.DB.WithContext(ctx).Where("provider_id = ? AND provider = ?", providerID, "openid_connect").Limit(2).Find(&apps).Error; err != nil {
		return nil, err
	}
	if !core.SSOEnabled || len(apps) != 1 || providerID == "" {
		return nil, errors.New("sso provider unavailable")
	}
	return &apps[0], nil
}

type ssoDiscovery struct {
	oidc.ProviderConfig
	TokenAuthMethods []string `json:"token_endpoint_auth_methods_supported"`
}

func ssoGetJSON(ctx context.Context, target string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	response, err := ssoHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", response.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(response.Body, ssoMaxResponse)).Decode(out)
}

// ssoDiscover reads the provider's OpenID configuration; server_url gets
// allauth's "/.well-known/openid-configuration" suffix unless it has one.
func ssoDiscover(ctx context.Context, app *ssoApp) (*ssoDiscovery, error) {
	var settings struct {
		ServerURL string `json:"server_url"`
	}
	if json.Unmarshal(app.Settings, &settings) != nil || settings.ServerURL == "" {
		return nil, errors.New("server_url missing")
	}
	target := settings.ServerURL
	if !strings.Contains(target, "/.well-known/") {
		target += "/.well-known/openid-configuration"
	}
	if !ssoSafeURL(target) {
		return nil, errors.New("server_url must use https")
	}
	var discovery ssoDiscovery
	if err := ssoGetJSON(ctx, target, &discovery); err != nil {
		return nil, err
	}
	for _, endpoint := range []string{discovery.AuthURL, discovery.TokenURL, discovery.UserInfoURL, discovery.JWKSURL} {
		if !ssoSafeURL(endpoint) {
			return nil, errors.New("provider endpoints must use https")
		}
	}
	if discovery.IssuerURL == "" {
		return nil, errors.New("issuer missing")
	}
	return &discovery, nil
}

func (h *ssoHandlers) oauthConfig(app *ssoApp, discovery *ssoDiscovery) *oauth2.Config {
	style := oauth2.AuthStyleInParams
	for _, method := range discovery.TokenAuthMethods {
		if method == "client_secret_basic" {
			style = oauth2.AuthStyleInHeader
		}
	}
	return &oauth2.Config{
		ClientID: app.ClientID, ClientSecret: app.Secret, Scopes: []string{"openid", "profile", "email"},
		RedirectURL: *h.callbackURL(app.ProviderID),
		Endpoint:    oauth2.Endpoint{AuthURL: discovery.AuthURL, TokenURL: discovery.TokenURL, AuthStyle: style},
	}
}

func ssoRandom(length int) (string, error) {
	value := make([]byte, length)
	for i := range value {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(csrfChars))))
		if err != nil {
			return "", err
		}
		value[i] = csrfChars[n.Int64()]
	}
	return string(value), nil
}

func (h *ssoHandlers) redirectToProvider(c fiber.Ctx) error {
	if !h.ssoConfigured() {
		return fiber.NewError(503, "SSO is not configured.")
	}
	token := c.FormValue("csrfmiddlewaretoken")
	if token == "" {
		token = c.Get("X-CSRFToken")
	}
	if reason := h.csrfFailure(c, token); reason != "" {
		return fiber.NewError(403, "CSRF Failed: "+reason)
	}
	providerID, next := c.FormValue("provider"), c.FormValue("callback_url")
	// Only the login process is supported; "connect" needs an authenticated
	// browser session the SPA never establishes.
	if c.FormValue("process") != "login" || !h.allowedCallback(next) {
		return h.ssoErrorRedirect(c, "", "unknown")
	}
	app, err := h.ssoEnabledApp(c.Context(), providerID)
	if err != nil {
		return h.ssoErrorRedirect(c, "", "unknown")
	}
	ctx := oidc.ClientContext(c.Context(), ssoHTTPClient)
	discovery, err := ssoDiscover(ctx, app)
	if err != nil {
		return h.ssoErrorRedirect(c, next, "unknown")
	}
	stateID, err := ssoRandom(16)
	if err != nil {
		return err
	}
	nonce, err := ssoRandom(32)
	if err != nil {
		return err
	}
	verifier := oauth2.GenerateVerifier()
	now := time.Now().UTC()
	var session accounts.Session
	err = h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var data map[string]any
		var err error
		session, data, err = accounts.LoadSession(tx, c.Cookies("sessionid"), h.Login.SecretKey, now, true)
		if err != nil {
			return err
		}
		states, _ := data[ssoStatesKey].(map[string]any)
		if states == nil {
			states = map[string]any{}
		}
		if len(states) > ssoMaxStates { // allauth gc_states: drop the oldest
			oldest, oldestTS := "", 0.0
			for id, entry := range states {
				if ts := ssoStateTime(entry); oldest == "" || ts < oldestTS {
					oldest, oldestTS = id, ts
				}
			}
			delete(states, oldest)
		}
		state := map[string]any{
			"process": "login", "data": nil, "headless": true, "next": next, "pkce_code_verifier": verifier,
			"qdt_nonce": nonce, "qdt_provider_id": app.ProviderID,
		}
		states[stateID] = []any{state, float64(now.UnixNano()) / 1e9}
		data[ssoStatesKey] = states
		return accounts.SaveSession(tx, &session, data, h.Login.SecretKey, now)
	})
	if err != nil {
		return err
	}
	h.setSessionCookie(c, session)
	target := h.oauthConfig(app, discovery).AuthCodeURL(stateID, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("nonce", nonce))
	return ssoRedirect(c, target)
}

func ssoStateTime(entry any) float64 {
	pair, _ := entry.([]any)
	if len(pair) != 2 {
		return 0
	}
	switch ts := pair[1].(type) {
	case json.Number:
		value, _ := ts.Float64()
		return value
	case float64:
		return ts
	}
	return 0
}

type ssoIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
	Claims        map[string]any // userinfo
	IDClaims      map[string]any // verified ID token (tid, acct, idp, upn live here)
	Raw           json.RawMessage
}

// ssoExchange redeems the code (with the PKCE verifier), verifies the ID
// token (signature, issuer, audience, expiry, nonce, at_hash) and reads the
// userinfo claims allauth stores, requiring the same subject.
func ssoExchange(ctx context.Context, config *oauth2.Config, discovery *ssoDiscovery, code, verifier, nonce string) (*ssoIdentity, error) {
	ctx = oidc.ClientContext(ctx, ssoHTTPClient)
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, err
	}
	rawID, _ := token.Extra("id_token").(string)
	if rawID == "" {
		return nil, errors.New("id_token missing")
	}
	provider := discovery.ProviderConfig.NewProvider(ctx)
	idToken, err := provider.Verifier(&oidc.Config{ClientID: config.ClientID}).Verify(ctx, rawID)
	if err != nil {
		return nil, err
	}
	if nonce == "" || !hmac.Equal([]byte(idToken.Nonce), []byte(nonce)) {
		return nil, errors.New("id_token nonce mismatch")
	}
	if idToken.AccessTokenHash != "" {
		if err := idToken.VerifyAccessToken(token.AccessToken); err != nil {
			return nil, err
		}
	}
	info, err := provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return nil, err
	}
	if info.Subject == "" || info.Subject != idToken.Subject {
		return nil, errors.New("userinfo subject mismatch")
	}
	identity := &ssoIdentity{Subject: info.Subject, Email: info.Email, EmailVerified: info.EmailVerified}
	if err := idToken.Claims(&identity.IDClaims); err != nil {
		return nil, err
	}
	if err := info.Claims(&identity.Raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(identity.Raw))
	decoder.UseNumber()
	if err := decoder.Decode(&identity.Claims); err != nil {
		return nil, err
	}
	if len(identity.Subject) > 191 { // SOCIALACCOUNT_UID_MAX_LENGTH
		return nil, errors.New("uid too long")
	}
	return identity, nil
}

func (h *ssoHandlers) oidcCallback(c fiber.Ctx) error {
	if !h.ssoConfigured() {
		return fiber.NewError(503, "SSO is not configured.")
	}
	providerID, err := url.PathUnescape(c.Params("provider_id"))
	if err != nil {
		return fiber.NewError(404, "Not found.")
	}
	now := time.Now().UTC()
	cookie := c.Cookies("sessionid")
	var state map[string]any
	// Pop the state atomically so it can be used only once.
	err = h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		session, data, err := accounts.LoadSession(tx, cookie, h.Login.SecretKey, now, true)
		if err != nil || session.SessionKey == "" {
			return err
		}
		states, _ := data[ssoStatesKey].(map[string]any)
		entry, ok := states[c.Query("state")]
		if !ok || c.Query("state") == "" {
			return nil
		}
		pair, _ := entry.([]any)
		if len(pair) == 2 {
			state, _ = pair[0].(map[string]any)
		}
		delete(states, c.Query("state"))
		data[ssoStatesKey] = states
		return accounts.SaveSession(tx, &session, data, h.Login.SecretKey, now)
	})
	if err != nil {
		return err
	}
	if state == nil {
		return h.ssoErrorRedirect(c, "", "unknown")
	}
	next, _ := state["next"].(string)
	verifier, _ := state["pkce_code_verifier"].(string)
	nonce, _ := state["qdt_nonce"].(string)
	if !h.allowedCallback(next) {
		return h.ssoErrorRedirect(c, "", "unknown")
	}
	// States stashed by Django carry no nonce/provider binding: reject them.
	if state["qdt_provider_id"] != providerID || state["headless"] != true || state["process"] != "login" || verifier == "" || nonce == "" {
		return h.ssoErrorRedirect(c, next, "unknown")
	}
	if c.Query("error") != "" || c.Query("code") == "" {
		code := "unknown"
		if c.Query("error") == "access_denied" {
			code = "cancelled"
		}
		return h.ssoErrorRedirect(c, next, code)
	}
	app, err := h.ssoEnabledApp(c.Context(), providerID)
	if err != nil {
		return h.ssoErrorRedirect(c, next, "unknown")
	}
	discovery, err := ssoDiscover(oidc.ClientContext(c.Context(), ssoHTTPClient), app)
	if err != nil {
		return h.ssoErrorRedirect(c, next, "unknown")
	}
	identity, err := ssoExchange(c.Context(), h.oauthConfig(app, discovery), discovery, c.Query("code"), verifier, nonce)
	if err != nil {
		h.Logger.Warn("sso login rejected", "provider_id", providerID, "error_type", fmt.Sprintf("%T", err))
		return h.ssoErrorRedirect(c, next, "unknown")
	}
	var session accounts.Session
	failure := ""
	err = h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		user, code, err := h.socialLogin(c, tx, app, identity, now)
		if err != nil || code != "" {
			failure = code
			return err
		}
		if err := tx.Model(&accounts.User{}).Where("id = ?", user.ID).Update("last_login", now).Error; err != nil {
			return err
		}
		// Django's login() discards the pre-login session (fixation defense).
		if err := tx.Where("session_key = ?", cookie).Delete(&accounts.Session{}).Error; err != nil {
			return err
		}
		data := accounts.LoginSessionData(*user, h.Login.SecretKey)
		data[ssoMethodsKey] = []any{map[string]any{
			"method": "socialaccount", "at": float64(now.UnixNano()) / 1e9, "provider": app.ProviderID, "uid": identity.Subject,
		}}
		return accounts.SaveSession(tx, &session, data, h.Login.SecretKey, now)
	})
	if err != nil {
		return err
	}
	if failure != "" {
		return h.ssoErrorRedirect(c, next, failure)
	}
	h.setSessionCookie(c, session)
	return ssoRedirect(c, next)
}

// socialLogin ports SocialLogin.lookup, _accept_login and auto-signup.
// A non-empty code is a headless error redirect; the transaction still
// commits what allauth would have saved before failing.
func (h *ssoHandlers) socialLogin(c fiber.Ctx, tx *gorm.DB, app *ssoApp, identity *ssoIdentity, now time.Time) (*accounts.User, string, error) {
	// Before any lookup: a guest or foreign address must neither sign up nor
	// log in to, or be auto-connected with, an existing account.
	if reason := ssoIdentityRefusal(app, identity, h.allowedDomains); reason != "" {
		return nil, "permission_denied", audit.Write(tx, audit.Entry{Username: truncateRunes(strings.ToLower(identity.Email), 255),
			ObjectType: "user", Action: "failed_login", Message: "SSO login refused: " + reason,
			DebugInfo: map[string]any{"provider": app.ProviderID, "uid": identity.Subject, "ip": loginIP(c)}})
	}
	var account struct {
		ID     int64
		UserID int64
	}
	err := tx.Table("socialaccount_socialaccount").Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, user_id").
		Where("provider = ? AND uid = ?", app.ProviderID, identity.Subject).Take(&account).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", err
	}
	var user accounts.User
	switch {
	case err == nil: // _lookup_by_socialaccount
		if err := tx.Table("socialaccount_socialaccount").Where("id = ?", account.ID).
			Updates(map[string]any{"extra_data": gorm.Expr("?::jsonb", string(identity.Raw)), "last_login": now}).Error; err != nil {
			return nil, "", err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, account.UserID).Error; err != nil {
			return nil, "", err
		}
	default:
		email := strings.ToLower(identity.Email)
		var matches []int64
		if identity.EmailVerified && email != "" { // _lookup_by_email (EMAIL_AUTHENTICATION)
			if matches, err = ssoUsersByEmail(tx, email, true); err != nil {
				return nil, "", err
			}
		}
		switch {
		case len(matches) > 1:
			return nil, "unknown", nil // Django picks an arbitrary user; Go refuses
		case len(matches) == 1:
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, matches[0]).Error; err != nil {
				return nil, "", err
			}
			if !dashboardLoginAllowed(&user) {
				return nil, "unknown", nil
			}
			// An IdP that issues the admin's address must not become an admin login:
			// privileged accounts are only linked from inside an authenticated session.
			if privileged, err := ssoPrivilegedUser(tx, &user); err != nil || privileged {
				return nil, "unknown", err
			}
			if err := ssoWipePassword(tx, &user, email); err != nil {
				return nil, "", err
			}
			// SocialLogin.connect saves the whole user (auto_now modified_time).
			if err := tx.Model(&accounts.User{}).Where("id = ?", user.ID).Update("modified_time", now).Error; err != nil {
				return nil, "", err
			}
		default:
			code, err := h.ssoSignup(c, tx, app, identity, email, &user)
			if err != nil || code != "" {
				return nil, code, err
			}
		}
		// EMAIL_AUTHENTICATION_AUTO_CONNECT / signup: persist the social account.
		if err := tx.Table("socialaccount_socialaccount").Create(map[string]any{
			"provider": app.ProviderID, "uid": identity.Subject, "user_id": user.ID,
			"last_login": now, "date_joined": now, "extra_data": gorm.Expr("?::jsonb", string(identity.Raw)),
		}).Error; err != nil {
			return nil, "", err
		}
	}
	if !user.IsActive || !dashboardLoginAllowed(&user) {
		return nil, "unknown", nil // perform_login stops at the inactive-account stage
	}
	return &user, "", nil
}

// ssoPrivilegedUser: any role beyond read access (manage, execute, keystore,
// server scripts, remote control) is never linked by e-mail match.
func ssoPrivilegedUser(tx *gorm.DB, user *accounts.User) (bool, error) {
	if user.IsSuperuser {
		return true, nil
	}
	if user.RoleID == nil {
		return false, nil
	}
	var role accounts.Role
	if err := tx.First(&role, *user.RoleID).Error; err != nil {
		return false, err
	}
	return role.Privileged(), nil
}

// ssoUsersByEmail ports filter_users_by_email (exact lowercase matches).
func ssoUsersByEmail(tx *gorm.DB, email string, preferVerified bool) ([]int64, error) {
	var rows []struct {
		UserID   int64
		Verified bool
	}
	if err := tx.Table("account_emailaddress").Select("user_id, verified").Where("email = ?", email).Find(&rows).Error; err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var ids []int64
	add := func(id int64) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, row := range rows {
		if row.Verified {
			add(row.UserID)
		}
	}
	if preferVerified && len(ids) > 0 {
		return ids, nil
	}
	for _, row := range rows {
		add(row.UserID)
	}
	var users []int64
	if err := tx.Table("accounts_user").Where("email = ?", email).Pluck("id", &users).Error; err != nil {
		return nil, err
	}
	for _, id := range users {
		add(id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

// ssoWipePassword ports email_authentication.wipe_password: an account matched
// through an unverified address loses its local password.
func ssoWipePassword(tx *gorm.DB, user *accounts.User, email string) error {
	var verified int64
	if err := tx.Table("account_emailaddress").Where("user_id = ? AND email = ? AND verified", user.ID, email).Count(&verified).Error; err != nil {
		return err
	}
	if verified > 0 || strings.HasPrefix(user.Password, "!") || user.Password == "" {
		return nil
	}
	hash, err := accounts.PasswordHash(nil)
	if err != nil {
		return err
	}
	user.Password = hash
	return tx.Model(&accounts.User{}).Where("id = ?", user.ID).Update("password", hash).Error
}

var ssoUsernameRe = regexp.MustCompile(`^[\pL\pN_.@+-]+$`) // UnicodeUsernameValidator (\w)

func ssoUsernameTaken(tx *gorm.DB, username string) (bool, error) {
	var count int64
	err := tx.Table("accounts_user").Where("UPPER(username::text) = UPPER(?)", username).Count(&count).Error
	return count > 0, err
}

// ssoUsername ports populate_user/clean_username/generate_unique_username.
func ssoUsername(tx *gorm.DB, preferred, first, last, email string) (string, error) {
	if preferred != "" && len([]rune(preferred)) <= 150 && ssoUsernameRe.MatchString(preferred) {
		taken, err := ssoUsernameTaken(tx, preferred)
		if err != nil || !taken {
			return preferred, err
		}
	}
	base := "user"
	for _, text := range []string{first, last, email, preferred, "user"} {
		var ascii strings.Builder
		for _, r := range norm.NFKD.String(text) {
			if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) || strings.ContainsRune("_@+.-", r)) {
				ascii.WriteRune(unicode.ToLower(r))
			}
		}
		candidate, _, _ := strings.Cut(ascii.String(), "@")
		candidate = strings.Join(strings.Fields(candidate), "_")
		if candidate != "" && ssoUsernameRe.MatchString(candidate) {
			base = candidate
			break
		}
	}
	if len(base) > 150 {
		base = base[:150]
	}
	candidates := []string{base}
	for length := 1; length < 7; length++ { // MAX_USERNAME_SUFFIX_LENGTH
		var suffix strings.Builder
		for range length {
			n, err := rand.Int(rand.Reader, big.NewInt(10))
			if err != nil {
				return "", err
			}
			suffix.WriteString(n.String())
		}
		candidates = append(candidates, base[:min(len(base), 150-length)]+suffix.String())
	}
	for _, candidate := range candidates {
		taken, err := ssoUsernameTaken(tx, candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return "", errors.New("unable to find a unique username")
}

func ssoValidEmail(email string) bool {
	address, err := mail.ParseAddress(email)
	return err == nil && address.Address == email && address.Name == "" && len(email) <= 254 && strings.Contains(email, "@")
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

// ssoSignup ports process_signup with TacticalSocialAdapter (license check,
// provider role, random TOTP secret) and allauth's auto-signup rules.
func (h *ssoHandlers) ssoSignup(c fiber.Ctx, tx *gorm.DB, app *ssoApp, identity *ssoIdentity, email string, user *accounts.User) (string, error) {
	valid, err := h.codeSignTokenValid(c)
	if err != nil {
		return "", err
	}
	if !valid {
		return "permission_denied", nil // is_open_for_signup raises PermissionDenied
	}
	// A roleless account could never log in to the dashboard: do not create it.
	role, ok := ssoProviderRole(tx, app)
	if !ok {
		return "permission_denied", nil
	}
	if email != "" {
		existing, err := ssoUsersByEmail(tx, email, false)
		if err != nil {
			return "", err
		}
		if len(existing) > 0 {
			// assess_unique_email is False: allauth falls back to a signup
			// form the SPA cannot show. Refuse instead of auto-connecting.
			return "unknown", nil
		}
	}
	claim := func(name string) string { value, _ := identity.Claims[name].(string); return value }
	first, last := claim("given_name"), claim("family_name")
	nameFirst, nameLast, _ := strings.Cut(claim("name"), " ")
	if first == "" {
		first = nameFirst
	}
	if last == "" {
		last = nameLast
	}
	first, last = truncateRunes(first, 150), truncateRunes(last, 150)
	storedEmail := ""
	if ssoValidEmail(email) {
		storedEmail = email
	}
	username, err := ssoUsername(tx, claim("preferred_username"), first, last, storedEmail)
	if err != nil {
		return "", err
	}
	password, err := accounts.PasswordHash(nil)
	if err != nil {
		return "", err
	}
	var secret [20]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	row := map[string]any{
		"username": username, "email": storedEmail, "password": password, "first_name": first, "last_name": last,
		"is_active": true, "is_staff": false, "is_superuser": false, "date_joined": now, "created_time": now, "modified_time": now,
		"block_dashboard_login": false, "dark_mode": true, "show_community_scripts": true,
		"agent_dblclick_action": "editagent", "default_agent_tbl_tab": "mixed", "agents_per_page": 50,
		"client_tree_sort": "alphafail", "client_tree_splitter": 11, "loading_bar_color": "red",
		"dash_info_color": "info", "dash_positive_color": "positive", "dash_negative_color": "negative",
		"dash_warning_color": "warning", "clear_search_when_switching": true, "is_installer_user": false,
		"totp_key": "", // sealed below, once the row id is known
		"role_id":  role,
	}
	if err := tx.Table("accounts_user").Create(row).Error; err != nil {
		return "", err
	}
	if err := tx.Where("username = ?", username).First(user).Error; err != nil {
		return "", err
	}
	// pyotp.random_base32(): not used for SSO. Without a keyring it stays empty, never plaintext.
	totp, err := secretKeys.Load().SealField(base32.StdEncoding.EncodeToString(secret[:]), attachcrypt.FieldContext("accounts_user", user.ID, "totp_key"))
	if err != nil && !errors.Is(err, attachcrypt.ErrNoKeyring) {
		return "", err
	}
	if err := tx.Table("accounts_user").Where("id = ?", user.ID).Update("totp_key", totp).Error; err != nil {
		return "", err
	}
	user.TOTPKey = &totp
	if storedEmail != "" {
		if err := tx.Table("account_emailaddress").Create(map[string]any{
			"user_id": user.ID, "email": storedEmail, "verified": identity.EmailVerified, "primary": true,
		}).Error; err != nil {
			return "", err
		}
	}
	return "", nil
}

// ssoProviderRole reads settings["role"]; a missing role means no role, as in
// the adapter's "Continuing with blank permissions".
func ssoProviderRole(tx *gorm.DB, app *ssoApp) (int64, bool) {
	var settings map[string]json.RawMessage
	if json.Unmarshal(app.Settings, &settings) != nil {
		return 0, false
	}
	raw := strings.Trim(string(settings["role"]), `"`)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	var count int64
	if tx.Table("accounts_role").Where("id = ?", id).Count(&count).Error != nil || count == 0 {
		return 0, false
	}
	return id, true
}

// ssoToken ports GetAccessToken: exchange the authenticated SSO session for a
// Knox token, then end the session.
func (h *ssoHandlers) ssoToken(c fiber.Ctx) error {
	now := time.Now().UTC().Truncate(time.Microsecond)
	cookie := c.Cookies("sessionid")
	var response any
	status, logout := 200, false
	err := h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		response, status, logout = nil, 200, false
		if h.Login.SecretKey == "" {
			status, response = 403, fiber.Map{"detail": "Authentication credentials were not provided."}
			return nil
		}
		_, data, err := accounts.LoadSession(tx, cookie, h.Login.SecretKey, now, true)
		if err != nil {
			return err
		}
		user, err := accounts.AuthenticateSession(tx, data, h.Login.SecretKey)
		if err != nil {
			return err
		}
		if user == nil {
			status, response = 403, fiber.Map{"detail": "Authentication credentials were not provided."}
			return nil
		}
		if reason := h.csrfFailure(c, c.Get("X-CSRFToken")); reason != "" {
			status, response = 403, fiber.Map{"detail": "CSRF Failed: " + reason}
			return nil
		}
		var social int64
		if err := tx.Table("socialaccount_socialaccount").Where("user_id = ?", user.ID).Count(&social).Error; err != nil {
			return err
		}
		if social == 0 { // SSOLoginPerms
			status, response = 403, fiber.Map{"detail": "You do not have permission to perform this action."}
			return nil
		}
		logout = true
		var core struct{ SSOEnabled bool }
		if err := tx.Table(coreSettingsTable).Select("sso_enabled").Order("id").Take(&core).Error; err != nil {
			return err
		}
		methods, _ := data[ssoMethodsKey].([]any)
		var method map[string]any
		if len(methods) > 0 {
			method, _ = methods[0].(map[string]any)
		}
		provider, _ := method["provider"].(string)
		// Go also refuses non-staff accounts, which Django lets through.
		if !core.SSOEnabled || provider == "" || !dashboardLoginAllowed(user) {
			status, response = 403, "No pending login session found"
			return tx.Where("session_key = ?", cookie).Delete(&accounts.Session{}).Error
		}
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return err
		}
		token := hex.EncodeToString(raw[:])
		digest, err := accounts.TokenDigest(token)
		if err != nil {
			return err
		}
		expires := now.Add(accounts.TokenTTL)
		if err := tx.Create(&accounts.Token{Digest: digest, TokenKey: token[:8], UserID: user.ID, Created: now, Expiry: &expires}).Error; err != nil {
			return err
		}
		values := map[string]any{"last_login": now} // knox user_logged_in -> update_last_login
		if ip := loginIP(c); ip != "" {
			values["last_login_ip"] = ip
			method["ip"] = ip
		}
		if err := tx.Model(&accounts.User{}).Where("id = ?", user.ID).Updates(values).Error; err != nil {
			return err
		}
		if err := audit.Write(tx, audit.Entry{Username: user.Username, ObjectType: "user", Action: "login",
			Message: user.Username + " logged in successfully through SSO Provider " + provider, DebugInfo: method}); err != nil {
			return err
		}
		var name any
		switch {
		case user.FirstName != "" && user.LastName != "":
			name = user.FirstName + " " + user.LastName
		case user.FirstName != "":
			name = user.FirstName
		case user.Email != "":
			name = user.Email
		}
		response = fiber.Map{"expiry": datetime(&expires), "token": token, "username": user.Username, "provider": provider, "name": name}
		return tx.Where("session_key = ?", cookie).Delete(&accounts.Session{}).Error
	})
	if err != nil {
		return err
	}
	if logout {
		h.clearSessionCookie(c)
	}
	return c.Status(status).JSON(response)
}
