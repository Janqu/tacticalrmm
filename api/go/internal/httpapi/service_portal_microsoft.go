package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type portalMicrosoftConfig struct {
	Enabled      bool   `json:"enabled"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
}

type portalMicrosoftSettingsInput struct {
	Enabled      bool   `json:"enabled"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	ClearSecret  bool   `json:"clear_secret"`
}

func (p portalMicrosoftConfig) validate() error {
	if len(p.ClientSecret) > 4096 || strings.ContainsAny(p.ClientSecret, "\x00\r\n") || p.ClientID != "" && !validMicrosoftID(p.ClientID) || p.Enabled && (p.ClientID == "" || p.ClientSecret == "") {
		return errors.New("invalid portal Microsoft credentials")
	}
	return nil
}

type portalMicrosoftIdentity struct {
	TenantID  string
	ObjectID  string
	ContactID int64
}
type portalMicrosoftState struct {
	Digest        string
	BrowserDigest string
	Email         string
	DomainID      int64
	DomainVersion int64
	ClientID      int64
	AppID         string
	TenantID      string
	Nonce         string
	Verifier      string
	ExpiresAt     time.Time
}

const portalMicrosoftCookie = "__Host-qdt_portal_microsoft"
const portalMicrosoftCallback = "/service_desk/portal/microsoft/callback/"

func portalMicrosoftIssuer(tenant string) string {
	return "https://login.microsoftonline.com/" + tenant + "/v2.0"
}

func portalMicrosoftOAuth(ctx context.Context, config ServiceDeskConfig, tenant string) (*oauth2.Config, *ssoDiscovery, error) {
	settings, _ := json.Marshal(map[string]string{"server_url": portalMicrosoftIssuer(tenant)})
	discovery, err := ssoDiscover(ctx, &ssoApp{Settings: settings})
	if err != nil {
		return nil, nil, err
	}
	if discovery.IssuerURL != portalMicrosoftIssuer(tenant) {
		return nil, nil, errors.New("unexpected Microsoft issuer")
	}
	return &oauth2.Config{ClientID: config.PortalMicrosoft.ClientID, ClientSecret: config.PortalMicrosoft.ClientSecret, RedirectURL: config.PortalURL + portalMicrosoftCallback, Scopes: []string{"openid", "profile", "email"}, Endpoint: oauth2.Endpoint{AuthURL: discovery.AuthURL, TokenURL: discovery.TokenURL, AuthStyle: oauth2.AuthStyleInParams}}, discovery, nil
}

func (s *Server) portalMicrosoftStart(c fiber.Ctx) error {
	config := c.Locals("service_desk_config").(ServiceDeskConfig)
	if !config.PortalMicrosoft.Enabled {
		return fiber.NewError(503, "Microsoft-Anmeldung ist noch nicht eingerichtet.")
	}
	var input struct {
		Email string `json:"email"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	email, err := normalizedPortalRegistrationEmail(input.Email)
	if err != nil {
		return err
	}
	var domain portalDomain
	if err := portalDomainQuery(s.DB.WithContext(c.Context())).Where("d.domain=? AND d.enabled AND d.microsoft_tenant_id IS NOT NULL", portalEmailDomain(email)).Take(&domain).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.NewError(400, "Microsoft-Anmeldung ist für diese Firmenadresse nicht verfügbar. Alternativ den E-Mail-Zugang verwenden oder den Service Desk kontaktieren.")
		}
		return err
	}
	oauth, _, err := portalMicrosoftOAuth(c.Context(), config, *domain.MicrosoftTenantID)
	if err != nil {
		return fiber.NewError(503, "Microsoft-Anmeldung ist vorübergehend nicht erreichbar.")
	}
	stateRaw, _, err := newPortalToken(0, "", 0)
	if err != nil {
		return err
	}
	browserRaw, _, err := newPortalToken(0, "", 0)
	if err != nil {
		return err
	}
	nonce, _, err := newPortalToken(0, "", 0)
	if err != nil {
		return err
	}
	state := portalMicrosoftState{Digest: portalDigest(stateRaw), BrowserDigest: portalDigest(browserRaw), Email: email, DomainID: domain.ID, DomainVersion: domain.Version, ClientID: domain.ClientID, AppID: config.PortalMicrosoft.ClientID, TenantID: *domain.MicrosoftTenantID, Nonce: nonce, Verifier: oauth2.GenerateVerifier(), ExpiresAt: time.Now().Add(10 * time.Minute)}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("go_service_portal_oidc").Where("expires_at<?", time.Now()).Delete(&portalMicrosoftState{}).Error; err != nil {
			return err
		}
		return tx.Table("go_service_portal_oidc").Create(&state).Error
	})
	if err != nil {
		return err
	}
	c.Cookie(&fiber.Cookie{Name: portalMicrosoftCookie, Value: browserRaw, Path: "/", Secure: true, HTTPOnly: true, SameSite: "Lax", MaxAge: 1800, Expires: time.Now().Add(30 * time.Minute)})
	return c.JSON(fiber.Map{"authorization_url": oauth.AuthCodeURL(stateRaw, oauth2.S256ChallengeOption(state.Verifier), oauth2.SetAuthURLParam("nonce", nonce), oauth2.SetAuthURLParam("login_hint", email), oauth2.SetAuthURLParam("prompt", "select_account"))})
}

func clearPortalMicrosoftCookie(c fiber.Ctx) {
	c.Cookie(&fiber.Cookie{Name: portalMicrosoftCookie, Value: "", Path: "/", Secure: true, HTTPOnly: true, SameSite: "Lax", MaxAge: -1, Expires: time.Unix(1, 0)})
}

func (s *Server) portalMicrosoftCallback(c fiber.Ctx) error {
	c.Set("Referrer-Policy", "no-referrer")
	config := c.Locals("service_desk_config").(ServiceDeskConfig)
	fail := func() error {
		clearPortalMicrosoftCookie(c)
		return ssoRedirect(c, config.PortalURL+"/#microsoft=failed")
	}
	if !config.PortalMicrosoft.Enabled || !portalCredential(c.Query("state")) || !portalCredential(c.Cookies(portalMicrosoftCookie)) {
		return fail()
	}
	var state portalMicrosoftState
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("go_service_portal_oidc").Clauses(clause.Locking{Strength: "UPDATE"}).Where("digest=? AND expires_at>?", portalDigest(c.Query("state")), time.Now()).Take(&state).Error; err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(state.BrowserDigest), []byte(portalDigest(c.Cookies(portalMicrosoftCookie)))) != 1 {
			return errors.New("browser mismatch")
		}
		return tx.Table("go_service_portal_oidc").Where("digest=?", state.Digest).Delete(&portalMicrosoftState{}).Error
	})
	if err != nil || c.Query("error") != "" || c.Query("code") == "" || len(c.Query("code")) > 8192 || state.AppID != config.PortalMicrosoft.ClientID {
		return fail()
	}
	var domain portalDomain
	if err := portalDomainQuery(s.DB.WithContext(c.Context())).Where("d.id=? AND d.version=? AND d.enabled AND s.client_id=? AND d.microsoft_tenant_id=?", state.DomainID, state.DomainVersion, state.ClientID, state.TenantID).Take(&domain).Error; err != nil {
		return fail()
	}
	oauth, discovery, err := portalMicrosoftOAuth(c.Context(), config, state.TenantID)
	if err != nil {
		return fail()
	}
	ctx := oidc.ClientContext(c.Context(), ssoHTTPClient)
	token, err := oauth.Exchange(ctx, c.Query("code"), oauth2.VerifierOption(state.Verifier))
	if err != nil {
		return fail()
	}
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return fail()
	}
	idToken, err := discovery.ProviderConfig.NewProvider(ctx).Verifier(&oidc.Config{ClientID: oauth.ClientID}).Verify(ctx, raw)
	if err != nil {
		return fail()
	}
	var claims struct {
		TenantID string `json:"tid"`
		ObjectID string `json:"oid"`
		Name     string `json:"name"`
	}
	if idToken.Claims(&claims) != nil || idToken.Nonce != state.Nonce || claims.TenantID != state.TenantID || !validMicrosoftID(claims.ObjectID) {
		return fail()
	}
	// Tenant/object IDs are the identity; never authorize using Microsoft's email claim.
	var contact serviceContact
	result := s.DB.WithContext(c.Context()).Table("go_service_contact p").Joins("JOIN go_service_portal_identity i ON i.contact_id=p.id").Joins("JOIN clients_site s ON s.id=p.site_id AND s.client_id=p.client_id").Where("i.tenant_id=? AND i.object_id=? AND p.enabled AND p.client_id=?", claims.TenantID, claims.ObjectID, state.ClientID).Select("p.*").Take(&contact)
	if result.Error == nil {
		raw, session, err := newPortalToken(contact.ID, "session", 8*time.Hour)
		if err != nil {
			return fail()
		}
		if err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error { return storePortalSession(tx, session) }); err != nil {
			return fail()
		}
		setPortalSession(c, raw, session)
		clearPortalMicrosoftCookie(c)
		return ssoRedirect(c, config.PortalURL+"/#microsoft=connected")
	}
	if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return fail()
	}
	if len([]rune(claims.Name)) > 200 || strings.ContainsAny(claims.Name, "\x00\r\n") {
		claims.Name = ""
	}
	if config.Graph == nil {
		return fail()
	}
	if err := s.sendPortalRegistration(c.Context(), config, domain, state.Email, claims.Name, &claims.TenantID, &claims.ObjectID, state.BrowserDigest); err != nil {
		return fail()
	}
	return ssoRedirect(c, config.PortalURL+"/#microsoft=verify")
}
