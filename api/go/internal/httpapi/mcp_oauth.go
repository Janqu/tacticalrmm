package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type mcpOAuthClient struct {
	ID           string
	Name         string
	RedirectURIs json.RawMessage
	CreatedAt    time.Time
}

func (mcpOAuthClient) TableName() string { return "qdt_mcp_oauth_clients" }

type mcpOAuthGrant struct {
	ID, ClientID                  string
	UserID                        *int64
	RedirectURI, Challenge, State string
	Approved, Revoked             bool
	CreatedAt, ExpiresAt          time.Time
}

func (mcpOAuthGrant) TableName() string { return "qdt_mcp_oauth_grants" }

type mcpOAuthToken struct {
	Hash          string `gorm:"primaryKey"`
	GrantID, Kind string
	Used          bool
	ExpiresAt     time.Time
}

func (mcpOAuthToken) TableName() string { return "qdt_mcp_oauth_tokens" }

type mcpInternalCredentialKey struct{}

func mcpOAuthRandom() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func mcpOAuthHash(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}
func mcpOAuthError(c fiber.Ctx, status int, code string) error {
	return c.Status(status).JSON(fiber.Map{"error": code})
}
func mcpOAuthRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Host == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Scheme == "http" {
		return mcpOAuthLoopback(u.Hostname())
	}
	if u.Scheme != "https" {
		return false
	}
	allowed := mcpOAuthRedirectHosts()
	return allowed == nil || allowed[strings.ToLower(u.Hostname())] || mcpOAuthLoopback(u.Hostname())
}

func mcpOAuthLoopback(host string) bool {
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

// mcpOAuthRedirectHosts reads QDT_MCP_OAUTH_REDIRECT_HOSTS (comma-separated
// host names). nil means unset: every https redirect host is accepted.
func mcpOAuthRedirectHosts() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("QDT_MCP_OAUTH_REDIRECT_HOSTS"))
	if raw == "" {
		return nil
	}
	hosts := map[string]bool{}
	for _, host := range strings.Split(raw, ",") {
		if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
			hosts[host] = true
		}
	}
	return hosts
}

// mcpOAuthKnownRedirect: loopback or explicitly allowed; the consent page warns otherwise.
func mcpOAuthKnownRedirect(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	return host, mcpOAuthLoopback(host) || mcpOAuthRedirectHosts()[host]
}
func mcpOAuthPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for _, r := range verifier {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)) {
			return false
		}
	}
	h := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(h[:])), []byte(challenge)) == 1
}

func (s *Server) mcpOAuthIssuer() string {
	if issuer := strings.TrimSpace(os.Getenv("QDT_MCP_PUBLIC_URL")); issuer != "" {
		return strings.TrimRight(issuer, "/")
	}
	return strings.TrimRight(s.AgentAPIURL, "/")
}

func (s *Server) registerMCPOAuth(app *fiber.App, origins []string) {
	issuer := s.mcpOAuthIssuer()
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || len(origins) == 0 {
		return
	}
	frontend, err := url.Parse(origins[0])
	if err != nil || frontend.Scheme != "https" || frontend.Host == "" {
		return
	}
	resource := issuer + "/mcp"
	metadata := func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"resource": resource, "authorization_servers": []string{issuer}, "scopes_supported": []string{"mcp"}, "bearer_methods_supported": []string{"header"}})
	}
	discovery := s.mcpLimitRate("oauth-discovery-ip", 120, time.Minute, mcpRateIP)
	app.Get("/.well-known/oauth-protected-resource", discovery, metadata)
	app.Get("/.well-known/oauth-protected-resource/mcp", discovery, metadata)
	app.Get("/.well-known/oauth-authorization-server", discovery, func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"issuer": issuer, "authorization_endpoint": issuer + "/mcp/oauth/authorize", "token_endpoint": issuer + "/mcp/oauth/token", "registration_endpoint": issuer + "/mcp/oauth/register", "revocation_endpoint": issuer + "/mcp/oauth/revoke", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": []string{"mcp"}})
	})
	app.Use("/mcp/oauth", s.mcpLimitRate("oauth-ip", 120, time.Minute, mcpRateIP), func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		c.Set("Referrer-Policy", "no-referrer")
		if len(c.Body()) > 8192 {
			return fiber.ErrRequestEntityTooLarge
		}
		return c.Next()
	})
	// Apply the coarse quota only to new registrations. Traffic from strangers
	// cannot consume the global login/refresh budget of established clients.
	registerIP := s.mcpLimitRate("oauth-register-ip", 12, time.Hour, mcpRateIP)
	registerTotal := s.mcpLimitRate("oauth-register-total", 300, time.Hour, func(fiber.Ctx) string { return "global" })
	app.Post("/mcp/oauth/register", registerIP, registerTotal, s.mcpOAuthRegister)
	app.Get("/mcp/oauth/authorize", func(c fiber.Ctx) error { return s.mcpOAuthAuthorize(c, frontend.Scheme+"://"+frontend.Host) })
	app.Post("/mcp/oauth/token", s.mcpOAuthExchange)
	app.Post("/mcp/oauth/revoke", s.mcpOAuthRevoke)
	app.Get("/mcp/oauth/request/:id", s.tokenAuthentication, s.mcpOAuthConsentInfo)
	app.Post("/mcp/oauth/request/:id", s.tokenAuthentication, s.mcpOAuthConsent)
	app.Get("/mcp/oauth/connections", s.tokenAuthentication, s.mcpOAuthConnections)
	app.Delete("/mcp/oauth/connections/:id", s.tokenAuthentication, func(c fiber.Ctx) error {
		if err := s.DB.WithContext(c.Context()).Model(&mcpOAuthGrant{}).Where("id = ? AND user_id = ?", c.Params("id"), principal(c).User.ID).Update("revoked", true).Error; err != nil {
			return err
		}
		return c.SendStatus(204)
	})
}

func (s *Server) mcpOAuthRegister(c fiber.Ctx) error {
	var input struct {
		Name          string   `json:"client_name"`
		RedirectURIs  []string `json:"redirect_uris"`
		AuthMethod    string   `json:"token_endpoint_auth_method"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || len(input.Name) > 128 || len(input.RedirectURIs) == 0 || len(input.RedirectURIs) > 5 || (input.AuthMethod != "" && input.AuthMethod != "none") {
		return mcpOAuthError(c, 400, "invalid_client_metadata")
	}
	for _, raw := range input.RedirectURIs {
		if !mcpOAuthRedirect(raw) {
			return mcpOAuthError(c, 400, "invalid_redirect_uri")
		}
	}
	for _, value := range input.GrantTypes {
		if value != "authorization_code" && value != "refresh_token" {
			return mcpOAuthError(c, 400, "invalid_client_metadata")
		}
	}
	for _, value := range input.ResponseTypes {
		if value != "code" {
			return mcpOAuthError(c, 400, "invalid_client_metadata")
		}
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = "MCP Client"
	}
	if mcpOAuthRedirectHosts() == nil {
		for _, raw := range input.RedirectURIs {
			if host, known := mcpOAuthKnownRedirect(raw); !known {
				s.Logger.Warn("MCP OAuth client registered with an unlisted redirect host; set QDT_MCP_OAUTH_REDIRECT_HOSTS to restrict", "host", host)
			}
		}
	}
	redirects, _ := json.Marshal(input.RedirectURIs)
	client := mcpOAuthClient{ID: mcpOAuthRandom(), Name: input.Name, RedirectURIs: redirects, CreatedAt: time.Now().UTC()}
	if err := s.DB.WithContext(c.Context()).Create(&client).Error; err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"client_id": client.ID, "client_name": client.Name, "client_id_issued_at": client.CreatedAt.Unix(), "redirect_uris": input.RedirectURIs, "token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
}

func (s *Server) mcpOAuthAuthorize(c fiber.Ctx, frontend string) error {
	var client mcpOAuthClient
	if err := s.DB.WithContext(c.Context()).First(&client, "id = ?", c.Query("client_id")).Error; err != nil {
		return mcpOAuthError(c, 400, "invalid_client")
	}
	var redirects []string
	if err := json.Unmarshal(client.RedirectURIs, &redirects); err != nil {
		return err
	}
	redirect := c.Query("redirect_uri")
	valid := false
	for _, r := range redirects {
		// Re-check: clients registered before a tighter allowlist must not authorize.
		if r == redirect && mcpOAuthRedirect(r) {
			valid = true
		}
	}
	challenge, err := base64.RawURLEncoding.DecodeString(c.Query("code_challenge"))
	if !valid || c.Query("response_type") != "code" || c.Query("code_challenge_method") != "S256" || err != nil || len(challenge) != 32 || len(c.Query("state")) > 2048 || c.Query("resource") != s.mcpOAuthIssuer()+"/mcp" {
		return mcpOAuthError(c, 400, "invalid_request")
	}
	if scope := c.Query("scope"); scope != "" && scope != "mcp" {
		return mcpOAuthError(c, 400, "invalid_scope")
	}
	grant := mcpOAuthGrant{ID: mcpOAuthRandom(), ClientID: client.ID, RedirectURI: redirect, Challenge: c.Query("code_challenge"), State: c.Query("state"), CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}
	// Expired families include their used refresh tokens; active families retain replay detection.
	if err := s.DB.WithContext(c.Context()).Where("expires_at < ?", time.Now().UTC()).Delete(&mcpOAuthGrant{}).Error; err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Create(&grant).Error; err != nil {
		return err
	}
	return c.Redirect().Status(302).To(frontend + "/mcp/authorize?request=" + grant.ID)
}

func (s *Server) mcpOAuthPending(c fiber.Ctx, tx *gorm.DB) (*mcpOAuthGrant, error) {
	if !mcpRoleAllows(principal(c), true) || principal(c).Token == nil || !mcpPhoneOwnerAllowed(principal(c).User.ID) {
		return nil, errForbidden()
	}
	var grant mcpOAuthGrant
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&grant, "id = ? AND approved = false AND revoked = false AND expires_at > ?", c.Params("id"), time.Now().UTC()).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fiber.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if grant.UserID != nil && *grant.UserID != principal(c).User.ID {
		return nil, errForbidden()
	}
	return &grant, nil
}

func (s *Server) mcpOAuthConsentInfo(c fiber.Ctx) error {
	var grant *mcpOAuthGrant
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		grant, err = s.mcpOAuthPending(c, tx)
		if err != nil {
			return err
		}
		return tx.Model(grant).Update("user_id", principal(c).User.ID).Error
	})
	if err != nil {
		return err
	}
	var client mcpOAuthClient
	if err := s.DB.WithContext(c.Context()).First(&client, "id = ?", grant.ClientID).Error; err != nil {
		return err
	}
	p := principal(c)
	write := mcpRoleAllows(p, false) && mcpWriteUserAllowed(p.User.ID)
	host, known := mcpOAuthKnownRedirect(grant.RedirectURI)
	return c.JSON(fiber.Map{"client_name": client.Name, "redirect_uri": grant.RedirectURI, "redirect_host": host, "redirect_host_known": known, "username": p.User.Username, "can_write": write, "can_run_commands": write && p.Can("can_mcp_run_commands"), "can_run_scripts": write && p.Can("can_mcp_run_scripts")})
}

func (s *Server) mcpOAuthConsent(c fiber.Ctx) error {
	var input struct {
		Allow *bool `json:"allow"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || input.Allow == nil {
		return fiber.ErrBadRequest
	}
	var redirect string
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		grant, err := s.mcpOAuthPending(c, tx)
		if err != nil {
			return err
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
		if !*input.Allow {
			q.Set("error", "access_denied")
			grant.Revoked = true
		} else {
			code := mcpOAuthRandom()
			if err := tx.Create(&mcpOAuthToken{Hash: mcpOAuthHash(code), GrantID: grant.ID, Kind: "code", ExpiresAt: time.Now().UTC().Add(time.Minute)}).Error; err != nil {
				return err
			}
			q.Set("code", code)
			grant.Approved = true
			grant.ExpiresAt = time.Now().UTC().Add(30 * 24 * time.Hour)
		}
		u.RawQuery = q.Encode()
		redirect = u.String()
		return tx.Save(grant).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"redirect_uri": redirect})
}

func (s *Server) mcpOAuthPrincipal(ctx context.Context, db *gorm.DB, userID int64) (*accounts.Principal, error) {
	p := &accounts.Principal{}
	if err := db.WithContext(ctx).First(&p.User, userID).Error; err != nil {
		return nil, err
	}
	if !p.User.IsActive {
		return nil, fiber.ErrUnauthorized
	}
	if p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		if err := db.WithContext(ctx).First(p.Role, *p.User.RoleID).Error; err != nil {
			return nil, err
		}
	}
	if !mcpRoleAllows(p, true) || !mcpPhoneOwnerAllowed(userID) {
		return nil, errForbidden()
	}
	return p, nil
}

func (s *Server) mcpOAuthExchange(c fiber.Ctx) error {
	if c.Get("Authorization") != "" || c.FormValue("client_secret") != "" {
		return mcpOAuthError(c, 401, "invalid_client")
	}
	if c.FormValue("resource") != s.mcpOAuthIssuer()+"/mcp" {
		return mcpOAuthError(c, 400, "invalid_target")
	}
	if scope := c.FormValue("scope"); scope != "" && scope != "mcp" {
		return mcpOAuthError(c, 400, "invalid_scope")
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
	access, refresh := mcpOAuthRandom(), mcpOAuthRandom()
	valid := false
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var token mcpOAuthToken
		if err := tx.First(&token, "hash = ? AND kind = ?", mcpOAuthHash(raw), kind).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var grant mcpOAuthGrant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&grant, "id = ?", token.GrantID).Error; err != nil {
			return err
		}
		// Reload after the family lock so concurrent refreshes cannot both succeed.
		if err := tx.First(&token, "hash = ?", token.Hash).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		if grant.ClientID != c.FormValue("client_id") || !grant.Approved || grant.Revoked || grant.UserID == nil || !grant.ExpiresAt.After(now) || !token.ExpiresAt.After(now) {
			return nil
		}
		if kind == "code" && (grant.RedirectURI != c.FormValue("redirect_uri") || !mcpOAuthPKCE(c.FormValue("code_verifier"), grant.Challenge)) {
			return nil
		}
		if token.Used {
			return tx.Model(&grant).Update("revoked", true).Error
		}
		if _, err := s.mcpOAuthPrincipal(c.Context(), tx, *grant.UserID); err != nil {
			return nil
		}
		if err := tx.Model(&token).Update("used", true).Error; err != nil {
			return err
		}
		if err := tx.Create(&[]mcpOAuthToken{
			{Hash: mcpOAuthHash(access), GrantID: grant.ID, Kind: "access", ExpiresAt: now.Add(10 * time.Minute)},
			{Hash: mcpOAuthHash(refresh), GrantID: grant.ID, Kind: "refresh", ExpiresAt: grant.ExpiresAt},
		}).Error; err != nil {
			return err
		}
		valid = true
		return nil
	})
	if err != nil {
		return err
	}
	if !valid {
		return mcpOAuthError(c, 400, "invalid_grant")
	}
	return c.JSON(fiber.Map{"access_token": access, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 600, "scope": "mcp"})
}

func (s *Server) mcpOAuthRevoke(c fiber.Ctx) error {
	if c.Get("Authorization") != "" || c.FormValue("client_secret") != "" {
		return mcpOAuthError(c, 401, "invalid_client")
	}
	err := s.DB.WithContext(c.Context()).Exec(`UPDATE qdt_mcp_oauth_grants SET revoked = true WHERE client_id = ? AND id IN (SELECT grant_id FROM qdt_mcp_oauth_tokens WHERE hash = ?)`, c.FormValue("client_id"), mcpOAuthHash(c.FormValue("token"))).Error
	if err != nil {
		return err
	}
	return c.SendStatus(200)
}

func (s *Server) mcpOAuthConnections(c fiber.Ctx) error {
	var rows []struct {
		ID        string    `json:"id"`
		Name      string    `json:"name"`
		CreatedAt time.Time `json:"created_at"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	err := s.DB.WithContext(c.Context()).Raw(`SELECT g.id, c.name, g.created_at, g.expires_at FROM qdt_mcp_oauth_grants g JOIN qdt_mcp_oauth_clients c ON c.id = g.client_id WHERE g.user_id = ? AND g.approved AND NOT g.revoked AND g.expires_at > now() ORDER BY g.created_at DESC`, principal(c).User.ID).Scan(&rows).Error
	if err != nil {
		return err
	}
	if rows == nil {
		return c.JSON([]any{})
	}
	return c.JSON(rows)
}

func (s *Server) authenticateMCPCredential(ctx context.Context, credential string) (*accounts.Principal, error) {
	if !strings.HasPrefix(credential, "Bearer ") {
		return s.Auth.Authenticate(ctx, "", credential, false)
	}
	p, _, err := s.mcpOAuthToolIdentity(ctx, credential)
	return p, err
}

func (s *Server) mcpOAuthToolIdentity(ctx context.Context, credential string) (*accounts.Principal, mcpOAuthGrant, error) {
	var grant mcpOAuthGrant
	if !strings.HasPrefix(credential, "Bearer ") {
		return nil, grant, fiber.ErrUnauthorized
	}
	err := s.DB.WithContext(ctx).Raw(`SELECT g.* FROM qdt_mcp_oauth_grants g JOIN qdt_mcp_oauth_tokens t ON t.grant_id = g.id WHERE t.hash = ? AND t.kind = 'access' AND t.expires_at > now() AND g.approved AND NOT g.revoked AND g.expires_at > now()`, mcpOAuthHash(strings.TrimPrefix(credential, "Bearer "))).Scan(&grant).Error
	if err != nil {
		return nil, grant, err
	}
	if grant.UserID == nil {
		return nil, grant, fiber.ErrUnauthorized
	}
	p, err := s.mcpOAuthPrincipal(ctx, s.DB, *grant.UserID)
	return p, grant, err
}

func mcpCredential(header http.Header) string {
	if auth := header.Get("Authorization"); auth != "" {
		parts := strings.Fields(auth)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return "Bearer " + parts[1]
		}
		return ""
	}
	return header.Get("X-API-KEY")
}

// Only this in-process adapter can mark a REST request as originating from MCP.
func mcpInternalAPI(app *fiber.App) http.Handler {
	// One bridge with the API's body limit (video parts), not Fiber's 4 MiB default. The
	// adaptor drops the request context, so the credential travels in a header that is
	// always reset here and removed before the API sees the request.
	const header = "X-Qdt-Mcp-Internal-Credential"
	inner := fiber.New(fiber.Config{BodyLimit: app.Config().BodyLimit})
	inner.Use(func(c fiber.Ctx) error {
		c.RequestCtx().SetUserValue(mcpInternalRequestKey{}, true)
		if credential := c.Get(header); credential != "" {
			c.RequestCtx().SetUserValue(mcpInternalCredentialKey{}, credential)
		}
		c.Request().Header.Del(header)
		app.Handler()(c.RequestCtx())
		return nil
	})
	bridge := adaptor.FiberApp(inner)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(header)
		if credential, ok := r.Context().Value(mcpInternalCredentialKey{}).(string); ok {
			r.Header.Set(header, credential)
		}
		bridge.ServeHTTP(w, r)
	})
}
