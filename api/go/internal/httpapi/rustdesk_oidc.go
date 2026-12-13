package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/go-jose/go-jose/v4"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Minimal OIDC provider for exactly one pre-registered confidential client:
// the own RustDesk server. Kept apart from the MCP OAuth tables so that no
// RustDesk credential can ever authenticate against MCP.

const rustDeskIDTokenTTL = 5 * time.Minute

type rustDeskOIDCConfig struct {
	ID         int `gorm:"primaryKey"`
	ClientID   string
	SecretHash string
	SigningKey []byte
}

func (rustDeskOIDCConfig) TableName() string { return "qdt_rustdesk_oidc" }

type rustDeskOIDCGrant struct {
	ID                                   string
	UserID                               *int64
	RedirectURI, Challenge, State, Nonce string
	Approved, Revoked                    bool
	CreatedAt, ExpiresAt                 time.Time
}

func (rustDeskOIDCGrant) TableName() string { return "qdt_rustdesk_oidc_grants" }

type rustDeskOIDCToken struct {
	Hash          string `gorm:"primaryKey"`
	GrantID, Kind string
	Used          bool
	ExpiresAt     time.Time
}

func (rustDeskOIDCToken) TableName() string { return "qdt_rustdesk_oidc_tokens" }

func (s *Server) rustDeskOIDCIssuer() string {
	return strings.TrimRight(s.AgentAPIURL, "/") + "/rustdesk/oidc"
}

// The RustDesk server builds its callback from the API address configured in
// the RustDesk settings; only that exact URI is accepted.
func rustDeskOIDCRedirect(settings rustDeskSettings) string {
	if settings.API == "" {
		return ""
	}
	return strings.TrimRight(settings.API, "/") + "/api/oidc/callback"
}

func (cfg rustDeskOIDCConfig) key() (ed25519.PrivateKey, string) {
	priv := ed25519.NewKeyFromSeed(cfg.SigningKey)
	h := sha256.Sum256(priv.Public().(ed25519.PublicKey))
	return priv, base64.RawURLEncoding.EncodeToString(h[:12])
}

// Only interactive dashboard users with remote-control permission (the same
// as for the browser remote control) may sign in to RustDesk. Re-checked on
// every code and refresh exchange.
func rustDeskOIDCAllowed(p *accounts.Principal) bool {
	return p.User.IsActive && !p.User.IsInstallerUser && !p.User.BlockDashboardLogin && remoteProxyPermissions(p, "vnc")
}

// RustDesk IDs of all agents inside the user's client/site scope. Geräte mit Einwilligungspflicht
// fehlen, damit das Adressbuch keinen Weg an der Abfrage vorbei enthält.
func rustDeskDeviceScope(db *gorm.DB, p *accounts.Principal) ([]string, error) {
	ids := []string{}
	if !remoteProxyPermissions(p, "vnc") {
		return ids, nil
	}
	q := db.Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id = a.site_id").
		Joins("JOIN qdt_rustdesk_device d ON d.agent_id = a.agent_id").
		Joins(remoteConsentJoins).
		Where("d.rustdesk_id IS NOT NULL AND d.rustdesk_id <> ''").
		Where(remoteConsentMode + " = 'off'")
	err := agentScopeFor(q, p).Order("d.rustdesk_id").Pluck("d.rustdesk_id", &ids).Error
	return ids, err
}

func rustDeskIDToken(cfg rustDeskOIDCConfig, issuer string, p *accounts.Principal, devices []string, nonce string, now time.Time) (string, error) {
	priv, kid := cfg.key()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: priv}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid))
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(p.User.FirstName + " " + p.User.LastName)
	if name == "" {
		name = p.User.Username
	}
	claims := map[string]any{
		"iss": issuer, "aud": cfg.ClientID, "sub": strconv.FormatInt(p.User.ID, 10),
		"iat": now.Unix(), "exp": now.Add(rustDeskIDTokenTTL).Unix(),
		"preferred_username": p.User.Username, "name": name, "email": p.User.Email,
		"rmm_devices": devices,
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return jws.CompactSerialize()
}

func (s *Server) registerRustDeskOIDC(app *fiber.App, origins []string) {
	app.Get("/core/rustdesk/oidc/", s.authenticate, require("can_edit_core_settings"), s.rustDeskOIDCSettings)
	app.Post("/core/rustdesk/oidc/", s.authenticate, require("can_edit_core_settings"), s.rustDeskOIDCSettings)
	app.Delete("/core/rustdesk/oidc/", s.authenticate, require("can_edit_core_settings"), s.rustDeskOIDCSettings)

	issuer, err := url.Parse(s.AgentAPIURL)
	if err != nil || issuer.Scheme != "https" || issuer.Host == "" || strings.Trim(issuer.Path, "/") != "" || len(origins) == 0 {
		return
	}
	frontend, err := url.Parse(origins[0])
	if err != nil || frontend.Scheme != "https" || frontend.Host == "" {
		return
	}
	app.Use("/rustdesk/oidc", s.mcpLimitRate("rustdesk-oidc-ip", 120, time.Minute, mcpRateIP), func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		c.Set("Referrer-Policy", "no-referrer")
		if len(c.Body()) > 8192 {
			return fiber.ErrRequestEntityTooLarge
		}
		return c.Next()
	})
	app.Get("/rustdesk/oidc/.well-known/openid-configuration", func(c fiber.Ctx) error {
		iss := s.rustDeskOIDCIssuer()
		return c.JSON(fiber.Map{
			"issuer": iss, "authorization_endpoint": iss + "/authorize", "token_endpoint": iss + "/token", "jwks_uri": iss + "/jwks",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"EdDSA"}, "scopes_supported": []string{"openid", "profile", "email"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_post"}, "code_challenge_methods_supported": []string{"S256"},
			"grant_types_supported": []string{"authorization_code", "refresh_token"},
			"claims_supported":      []string{"sub", "name", "preferred_username", "email", "rmm_devices"},
		})
	})
	app.Get("/rustdesk/oidc/jwks", s.rustDeskOIDCJWKS)
	app.Get("/rustdesk/oidc/authorize", func(c fiber.Ctx) error {
		return s.rustDeskOIDCAuthorize(c, frontend.Scheme+"://"+frontend.Host)
	})
	app.Post("/rustdesk/oidc/token", s.rustDeskOIDCToken)
	app.Get("/rustdesk/oidc/request/:id", s.tokenAuthentication, s.rustDeskOIDCRequest)
	app.Post("/rustdesk/oidc/request/:id", s.tokenAuthentication, s.rustDeskOIDCRequest)
}

func (s *Server) loadRustDeskOIDC(db *gorm.DB) (*rustDeskOIDCConfig, error) {
	var cfg rustDeskOIDCConfig
	err := db.First(&cfg, 1).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if cfg.SigningKey, err = openSecretBytes("qdt_rustdesk_oidc", int64(cfg.ID), "signing_key", cfg.SigningKey); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// GET shows the client registration without the secret; POST (re)issues the
// secret and returns it exactly once; DELETE switches SSO off.
func (s *Server) rustDeskOIDCSettings(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	db := s.DB.WithContext(c.Context())
	settings, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	out := fiber.Map{"issuer": s.rustDeskOIDCIssuer(), "redirect_uri": rustDeskOIDCRedirect(settings), "enabled": false, "client_id": ""}
	switch c.Method() {
	case fiber.MethodDelete:
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, Action: "rustdesk_settings", ObjectType: "core", Message: "RustDesk SSO disabled"}); err != nil {
				return err
			}
			if err := tx.Exec("DELETE FROM qdt_rustdesk_oidc_grants").Error; err != nil {
				return err
			}
			return tx.Exec("DELETE FROM qdt_rustdesk_oidc").Error
		})
		if err != nil {
			return err
		}
		return c.JSON(out)
	case fiber.MethodPost:
		secret := mcpOAuthRandom()
		err := db.Transaction(func(tx *gorm.DB) error {
			cfg, err := s.loadRustDeskOIDC(tx.Clauses(clause.Locking{Strength: "UPDATE"}))
			if err != nil {
				return err
			}
			if cfg == nil {
				seed := make([]byte, ed25519.SeedSize)
				if _, err := rand.Read(seed); err != nil {
					return err
				}
				cfg = &rustDeskOIDCConfig{ID: 1, ClientID: "rustdesk-" + mcpOAuthRandom()[:16], SigningKey: seed}
			}
			cfg.SecretHash = mcpOAuthHash(secret)
			if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, Action: "rustdesk_settings", ObjectType: "core", Message: "RustDesk SSO client secret issued"}); err != nil {
				return err
			}
			// A new secret means the old one may be compromised: end every login.
			if err := tx.Model(&rustDeskOIDCGrant{}).Where("TRUE").Update("revoked", true).Error; err != nil {
				return err
			}
			out["client_id"] = cfg.ClientID
			stored := *cfg
			sealed, err := sealSecret("qdt_rustdesk_oidc", int64(cfg.ID), "signing_key", string(cfg.SigningKey))
			if err != nil {
				return err
			}
			stored.SigningKey = []byte(sealed)
			return tx.Save(&stored).Error
		})
		if err != nil {
			return err
		}
		out["enabled"], out["client_secret"] = true, secret
		return c.JSON(out)
	}
	cfg, err := s.loadRustDeskOIDC(db)
	if err != nil {
		return err
	}
	if cfg != nil {
		out["enabled"], out["client_id"] = true, cfg.ClientID
	}
	return c.JSON(out)
}

func (s *Server) rustDeskOIDCJWKS(c fiber.Ctx) error {
	cfg, err := s.loadRustDeskOIDC(s.DB.WithContext(c.Context()))
	if err != nil {
		return err
	}
	keys := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{}}
	if cfg != nil {
		priv, kid := cfg.key()
		keys.Keys = append(keys.Keys, jose.JSONWebKey{Key: priv.Public(), KeyID: kid, Algorithm: string(jose.EdDSA), Use: "sig"})
	}
	return c.JSON(keys)
}

func (s *Server) rustDeskOIDCAuthorize(c fiber.Ctx, frontend string) error {
	db := s.DB.WithContext(c.Context())
	cfg, err := s.loadRustDeskOIDC(db)
	if err != nil {
		return err
	}
	if cfg == nil || subtle.ConstantTimeCompare([]byte(c.Query("client_id")), []byte(cfg.ClientID)) != 1 {
		return mcpOAuthError(c, 400, "invalid_client")
	}
	settings, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	redirect := rustDeskOIDCRedirect(settings)
	challenge, err := base64.RawURLEncoding.DecodeString(c.Query("code_challenge"))
	state, nonce := c.Query("state"), c.Query("nonce")
	if redirect == "" || c.Query("redirect_uri") != redirect || c.Query("response_type") != "code" || c.Query("code_challenge_method") != "S256" || err != nil || len(challenge) != 32 ||
		state == "" || len(state) > 512 || nonce == "" || len(nonce) > 512 || !strings.Contains(" "+c.Query("scope")+" ", " openid ") {
		return mcpOAuthError(c, 400, "invalid_request")
	}
	now := time.Now().UTC()
	if err := db.Where("expires_at < ?", now).Delete(&rustDeskOIDCGrant{}).Error; err != nil {
		return err
	}
	grant := rustDeskOIDCGrant{ID: mcpOAuthRandom(), RedirectURI: redirect, Challenge: c.Query("code_challenge"), State: state, Nonce: nonce, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}
	if err := db.Create(&grant).Error; err != nil {
		return err
	}
	return c.Redirect().Status(302).To(frontend + "/rustdesk/authorize?request=" + grant.ID)
}

// GET binds the pending request to the signed-in dashboard user; POST
// {"allow": bool} answers it and returns the redirect back to RustDesk.
func (s *Server) rustDeskOIDCRequest(c fiber.Ctx) error {
	p := principal(c)
	var allow *bool
	if c.Method() == fiber.MethodPost {
		var input struct {
			Allow *bool `json:"allow"`
		}
		if json.Unmarshal(c.Body(), &input) != nil || input.Allow == nil {
			return fiber.ErrBadRequest
		}
		allow = input.Allow
	}
	if p.Token == nil || !rustDeskOIDCAllowed(p) {
		return errForbidden()
	}
	var out fiber.Map
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var grant rustDeskOIDCGrant
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&grant, "id = ? AND approved = false AND revoked = false AND expires_at > ?", c.Params("id"), time.Now().UTC()).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.ErrNotFound
		}
		if err != nil {
			return err
		}
		if grant.UserID != nil && *grant.UserID != p.User.ID {
			return errForbidden()
		}
		if allow == nil {
			out = fiber.Map{"username": p.User.Username, "redirect_uri": grant.RedirectURI}
			return tx.Model(&grant).Update("user_id", p.User.ID).Error
		}
		if grant.UserID == nil {
			return errForbidden()
		}
		u, err := url.Parse(grant.RedirectURI)
		if err != nil {
			return err
		}
		q := u.Query()
		q.Set("state", grant.State)
		if !*allow {
			q.Set("error", "access_denied")
			grant.Revoked = true
		} else {
			code := mcpOAuthRandom()
			if err := tx.Create(&rustDeskOIDCToken{Hash: mcpOAuthHash(code), GrantID: grant.ID, Kind: "code", ExpiresAt: time.Now().UTC().Add(time.Minute)}).Error; err != nil {
				return err
			}
			q.Set("code", code)
			grant.Approved = true
			grant.ExpiresAt = time.Now().UTC().Add(30 * 24 * time.Hour)
		}
		u.RawQuery = q.Encode()
		out = fiber.Map{"redirect_uri": u.String()}
		return tx.Save(&grant).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(out)
}

func (s *Server) rustDeskOIDCToken(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	cfg, err := s.loadRustDeskOIDC(db)
	if err != nil {
		return err
	}
	if cfg == nil || c.FormValue("client_id") != cfg.ClientID || subtle.ConstantTimeCompare([]byte(mcpOAuthHash(c.FormValue("client_secret"))), []byte(cfg.SecretHash)) != 1 {
		return mcpOAuthError(c, 401, "invalid_client")
	}
	kind, raw := "", ""
	switch c.FormValue("grant_type") {
	case "authorization_code":
		kind, raw = "code", c.FormValue("code")
	case "refresh_token":
		kind, raw = "refresh", c.FormValue("refresh_token")
	default:
		return mcpOAuthError(c, 400, "unsupported_grant_type")
	}
	refresh := mcpOAuthRandom()
	var idToken string
	err = db.Transaction(func(tx *gorm.DB) error {
		var token rustDeskOIDCToken
		if err := tx.First(&token, "hash = ? AND kind = ?", mcpOAuthHash(raw), kind).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var grant rustDeskOIDCGrant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&grant, "id = ?", token.GrantID).Error; err != nil {
			return err
		}
		// Reload after the family lock so concurrent refreshes cannot both succeed.
		if err := tx.First(&token, "hash = ?", token.Hash).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		if !grant.Approved || grant.Revoked || grant.UserID == nil || !grant.ExpiresAt.After(now) || !token.ExpiresAt.After(now) {
			return nil
		}
		if kind == "code" && (grant.RedirectURI != c.FormValue("redirect_uri") || !mcpOAuthPKCE(c.FormValue("code_verifier"), grant.Challenge)) {
			return nil
		}
		if token.Used {
			return tx.Model(&grant).Update("revoked", true).Error
		}
		p, err := rustDeskPrincipal(tx, *grant.UserID)
		if err != nil {
			return err
		}
		if !rustDeskOIDCAllowed(p) {
			// Disabled or stripped of remote access: end the family.
			return tx.Model(&grant).Update("revoked", true).Error
		}
		devices, err := rustDeskDeviceScope(tx, p)
		if err != nil {
			return err
		}
		nonce := ""
		if kind == "code" {
			nonce = grant.Nonce
		}
		if idToken, err = rustDeskIDToken(*cfg, s.rustDeskOIDCIssuer(), p, devices, nonce, now); err != nil {
			return err
		}
		if err := tx.Model(&token).Update("used", true).Error; err != nil {
			return err
		}
		return tx.Create(&rustDeskOIDCToken{Hash: mcpOAuthHash(refresh), GrantID: grant.ID, Kind: "refresh", ExpiresAt: grant.ExpiresAt}).Error
	})
	if err != nil {
		return err
	}
	if idToken == "" {
		return mcpOAuthError(c, 400, "invalid_grant")
	}
	return c.JSON(fiber.Map{"id_token": idToken, "refresh_token": refresh, "token_type": "Bearer", "expires_in": int(rustDeskIDTokenTTL.Seconds())})
}

// Loads user and role without the MCP-specific gates of mcpOAuthPrincipal.
// Deleted users cascade their grants away, so a missing row cannot occur here.
func rustDeskPrincipal(db *gorm.DB, userID int64) (*accounts.Principal, error) {
	p := &accounts.Principal{}
	if err := db.First(&p.User, userID).Error; err != nil {
		return nil, err
	}
	if p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		if err := db.First(p.Role, *p.User.RoleID).Error; err != nil {
			return nil, err
		}
	}
	return p, nil
}
