package httpapi

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/go-jose/go-jose/v4"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func rustDeskTestClaims(t *testing.T, cfg rustDeskOIDCConfig, token string) map[string]any {
	t.Helper()
	jws, err := jose.ParseSigned(token, []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil {
		t.Fatal(err)
	}
	priv, kid := cfg.key()
	if jws.Signatures[0].Header.KeyID != kid {
		t.Fatal("kid does not match JWKS")
	}
	payload, err := jws.Verify(priv.Public())
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestRustDeskOIDCIDToken(t *testing.T) {
	cfg := rustDeskOIDCConfig{ClientID: "rustdesk-test", SigningKey: make([]byte, ed25519.SeedSize)}
	cfg.SigningKey[0] = 7
	p := &accounts.Principal{User: accounts.User{ID: 42, Username: "techniker", FirstName: "Tina", Email: "tina@example.test"}}
	now := time.Unix(1_800_000_000, 0)
	token, err := rustDeskIDToken(cfg, "https://api.example/rustdesk/oidc", p, []string{"123456789"}, "n-1", now)
	if err != nil {
		t.Fatal(err)
	}
	claims := rustDeskTestClaims(t, cfg, token)
	want := map[string]any{"iss": "https://api.example/rustdesk/oidc", "aud": "rustdesk-test", "sub": "42", "nonce": "n-1", "preferred_username": "techniker", "name": "Tina", "email": "tina@example.test"}
	for k, v := range want {
		if claims[k] != v {
			t.Fatalf("%s = %v, want %v", k, claims[k], v)
		}
	}
	if claims["exp"].(float64)-claims["iat"].(float64) != rustDeskIDTokenTTL.Seconds() {
		t.Fatal("unexpected lifetime")
	}
	if devices, _ := claims["rmm_devices"].([]any); len(devices) != 1 || devices[0] != "123456789" {
		t.Fatalf("rmm_devices = %v", claims["rmm_devices"])
	}
	// A different key (e.g. after a reset) must not verify the token.
	other := cfg
	other.SigningKey = make([]byte, ed25519.SeedSize)
	jws, _ := jose.ParseSigned(token, []jose.SignatureAlgorithm{jose.EdDSA})
	otherKey, _ := other.key()
	if _, err := jws.Verify(otherKey.Public()); err == nil {
		t.Fatal("token verified with a foreign key")
	}
	// No nonce on refresh.
	token, _ = rustDeskIDToken(cfg, "https://api.example/rustdesk/oidc", p, nil, "", now)
	if _, ok := rustDeskTestClaims(t, cfg, token)["nonce"]; ok {
		t.Fatal("refresh token carries a nonce")
	}
}

func TestRustDeskOIDCAllowed(t *testing.T) {
	yes := &accounts.Principal{User: accounts.User{IsActive: true}, Role: &accounts.Role{CanUseMesh: true}}
	if !rustDeskOIDCAllowed(yes) {
		t.Fatal("remote-control user denied")
	}
	for name, p := range map[string]*accounts.Principal{
		"inactive":     {User: accounts.User{IsActive: false}, Role: &accounts.Role{CanUseMesh: true}},
		"no mesh":      {User: accounts.User{IsActive: true}, Role: &accounts.Role{}},
		"no input":     {User: accounts.User{IsActive: true}, Role: &accounts.Role{CanUseMesh: true, CanRemoteInput: new(bool)}},
		"no clipboard": {User: accounts.User{IsActive: true}, Role: &accounts.Role{CanUseMesh: true, CanRemoteClipboard: new(bool)}},
		"installer":    {User: accounts.User{IsActive: true, IsInstallerUser: true}, Role: &accounts.Role{CanUseMesh: true}},
		"no role":      {User: accounts.User{IsActive: true}},
	} {
		if rustDeskOIDCAllowed(p) {
			t.Fatalf("%s allowed", name)
		}
	}
}

func TestRustDeskOIDCPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_OAUTH_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_OAUTH_TEST_POSTGRES for a rolled-back isolated schema test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	schema := fmt.Sprintf("qdt_rdoidc_test_%d", time.Now().UnixNano())
	for _, sql := range []string{"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.Token{}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"CREATE TABLE clients_site (id bigint PRIMARY KEY, client_id bigint NOT NULL)",
		"CREATE TABLE agents_agent (id bigint PRIMARY KEY, agent_id varchar(255) UNIQUE NOT NULL, site_id bigint NOT NULL)",
		"CREATE TABLE accounts_role_can_view_clients (role_id bigint, client_id bigint)",
		"CREATE TABLE accounts_role_can_view_sites (role_id bigint, site_id bigint)",
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"049_rustdesk.sql", "091_rustdesk_oidc.sql", "093_remote_consent.sql"} {
		migration, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(string(migration)).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Two clients, one site each; the role may only see client 1.
	for _, sql := range []string{
		"INSERT INTO clients_site VALUES (10, 1), (20, 2)",
		"INSERT INTO agents_agent VALUES (1, 'agent-a', 10), (2, 'agent-b', 20)",
		`INSERT INTO qdt_rustdesk_device (agent_id, rustdesk_id, status) VALUES ('agent-a', '111111111', '{}'), ('agent-b', '222222222', '{}')`,
		"INSERT INTO accounts_role_can_view_clients VALUES (1, 1)",
		`INSERT INTO qdt_rustdesk_settings VALUES (1, '{"api":"https://desk.example"}')`,
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	role := accounts.Role{ID: 1, CanUseMesh: true}
	user := accounts.User{ID: 29, Username: "rd-test", IsActive: true, RoleID: &role.ID}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	session := strings.Repeat("cd", 32)
	digest, _ := accounts.TokenDigest(session)
	expiry := time.Now().Add(time.Hour)
	if err := tx.Create(&accounts.Token{Digest: digest, TokenKey: session[:8], UserID: user.ID, Created: time.Now(), Expiry: &expiry}).Error; err != nil {
		t.Fatal(err)
	}
	secret := "s3cret-value"
	cfg := rustDeskOIDCConfig{ID: 1, ClientID: "rustdesk-client", SecretHash: mcpOAuthHash(secret), SigningKey: make([]byte, ed25519.SeedSize)}
	if err := tx.Create(&cfg).Error; err != nil {
		t.Fatal(err)
	}

	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, AgentAPIURL: "https://api.example", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerRustDeskOIDC(app, []string{"https://web.example"})
	call := func(method, path, body, auth string, want int) (map[string]any, string) {
		t.Helper()
		req := httptest.NewRequest(method, "https://api.example"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if method == "POST" && strings.HasPrefix(path, "/rustdesk/oidc/token") {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d", method, strings.Split(path, "?")[0], res.StatusCode, want)
		}
		var result map[string]any
		_ = json.NewDecoder(res.Body).Decode(&result)
		return result, res.Header.Get("Location")
	}
	discovery, _ := call("GET", "/rustdesk/oidc/.well-known/openid-configuration", "", "", 200)
	if discovery["issuer"] != "https://api.example/rustdesk/oidc" || discovery["userinfo_endpoint"] != nil {
		t.Fatalf("discovery = %v", discovery)
	}
	call("GET", "/core/rustdesk/oidc/", "", "Token "+session, 403)

	verifier := strings.Repeat("v", 43)
	hash := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {cfg.ClientID}, "redirect_uri": {"https://desk.example/api/oidc/callback"}, "response_type": {"code"}, "scope": {"openid profile email"},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "state": {"st"}, "nonce": {"nn"}}
	for key, wrong := range map[string]string{"client_id": "other", "redirect_uri": "https://evil.example/api/oidc/callback", "code_challenge_method": "plain", "code_challenge": "short", "response_type": "token", "scope": "profile", "nonce": "", "state": ""} {
		original := query.Get(key)
		query.Set(key, wrong)
		call("GET", "/rustdesk/oidc/authorize?"+query.Encode(), "", "", 400)
		query.Set(key, original)
	}
	newCode := func() string {
		t.Helper()
		_, location := call("GET", "/rustdesk/oidc/authorize?"+query.Encode(), "", "", 302)
		u, _ := url.Parse(location)
		if u.Host != "web.example" || u.Path != "/rustdesk/authorize" {
			t.Fatal("bad frontend redirect")
		}
		id := u.Query().Get("request")
		call("POST", "/rustdesk/oidc/request/"+id, `{"allow":true}`, "Token "+session, 403)
		call("GET", "/rustdesk/oidc/request/"+id, "", "", 401)
		info, _ := call("GET", "/rustdesk/oidc/request/"+id, "", "Token "+session, 200)
		if info["username"] != "rd-test" {
			t.Fatal("request not bound")
		}
		answer, _ := call("POST", "/rustdesk/oidc/request/"+id, `{"allow":true}`, "Token "+session, 200)
		cb, _ := url.Parse(answer["redirect_uri"].(string))
		if cb.Host != "desk.example" || cb.Query().Get("state") != "st" {
			t.Fatal("callback binding lost")
		}
		return cb.Query().Get("code")
	}
	exchange := url.Values{"grant_type": {"authorization_code"}, "client_id": {cfg.ClientID}, "client_secret": {secret}, "redirect_uri": {"https://desk.example/api/oidc/callback"}, "code_verifier": {verifier}, "code": {newCode()}}
	exchange.Set("client_secret", "wrong")
	call("POST", "/rustdesk/oidc/token", exchange.Encode(), "", 401)
	exchange.Set("client_secret", secret)
	exchange.Set("code_verifier", strings.Repeat("x", 43))
	call("POST", "/rustdesk/oidc/token", exchange.Encode(), "", 400)
	exchange.Set("code_verifier", verifier)
	tokens, _ := call("POST", "/rustdesk/oidc/token", exchange.Encode(), "", 200)
	claims := rustDeskTestClaims(t, cfg, tokens["id_token"].(string))
	if claims["sub"] != "29" || claims["nonce"] != "nn" || claims["aud"] != cfg.ClientID {
		t.Fatalf("claims = %v", claims)
	}
	if devices := claims["rmm_devices"].([]any); len(devices) != 1 || devices[0] != "111111111" {
		t.Fatalf("scope leaked: %v", devices)
	}
	call("POST", "/rustdesk/oidc/token", exchange.Encode(), "", 400) // code is single use

	exchange.Set("code", newCode())
	tokens, _ = call("POST", "/rustdesk/oidc/token", exchange.Encode(), "", 200)
	refresh := url.Values{"grant_type": {"refresh_token"}, "client_id": {cfg.ClientID}, "client_secret": {secret}, "refresh_token": {tokens["refresh_token"].(string)}}
	// Scope follows the role on refresh.
	if err := tx.Exec("INSERT INTO accounts_role_can_view_sites VALUES (1, 20)").Error; err != nil {
		t.Fatal(err)
	}
	rotated, _ := call("POST", "/rustdesk/oidc/token", refresh.Encode(), "", 200)
	if devices := rustDeskTestClaims(t, cfg, rotated["id_token"].(string))["rmm_devices"].([]any); len(devices) != 2 {
		t.Fatalf("refresh scope = %v", devices)
	}
	call("POST", "/rustdesk/oidc/token", refresh.Encode(), "", 400) // replay revokes the family

	// Einwilligungspflicht: Kunde 2 fehlt im Adressbuch, ein Gerät darf seinen Kunden übersteuern.
	scope := func() string {
		t.Helper()
		ids, err := rustDeskDeviceScope(tx, &accounts.Principal{User: user, Role: &role})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(ids, ",")
	}
	for _, step := range [][2]string{
		{"INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES ('client',2,'ask','test')", "111111111"},
		{"INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES ('global',0,'ask','test')", ""},
		{"INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES ('agent',2,'off','test')", "222222222"},
		{"DELETE FROM qdt_remote_consent", "111111111,222222222"},
	} {
		if err := tx.Exec(step[0]).Error; err != nil {
			t.Fatal(err)
		}
		if got := scope(); got != step[1] {
			t.Fatalf("%s: %q", step[0], got)
		}
	}
	refresh.Set("refresh_token", rotated["refresh_token"].(string))
	call("POST", "/rustdesk/oidc/token", refresh.Encode(), "", 400)

	// Disabled RMM users lose RustDesk on the next refresh.
	exchange.Set("code", newCode())
	tokens, _ = call("POST", "/rustdesk/oidc/token", exchange.Encode(), "", 200)
	refresh.Set("refresh_token", tokens["refresh_token"].(string))
	if err := tx.Model(&role).Update("can_use_mesh", false).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", "/rustdesk/oidc/token", refresh.Encode(), "", 400)
	if err := tx.Model(&role).Update("can_use_mesh", true).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", "/rustdesk/oidc/token", refresh.Encode(), "", 400) // family stays revoked
}
