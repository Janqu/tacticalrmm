package httpapi

import (
	"context"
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
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestMCPOAuthPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_OAUTH_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_OAUTH_TEST_POSTGRES for a rolled-back isolated schema test")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("qdt_oauth_test_%d", time.Now().UnixNano())
	for _, sql := range []string{"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.Token{}, &accounts.APIKey{}); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/046_mcp_oauth.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	role := accounts.Role{ID: 1, CanUseMCP: true, CanWriteMCP: true, CanMCPRunCommands: true, CanMCPRunScripts: true}
	user := accounts.User{ID: 29, Username: "oauth-test", IsActive: true, RoleID: &role.ID}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	session := strings.Repeat("ab", 32)
	digest, _ := accounts.TokenDigest(session)
	expiry := time.Now().Add(time.Hour)
	if err := tx.Create(&accounts.Token{Digest: digest, TokenKey: session[:8], UserID: user.ID, Created: time.Now(), Expiry: &expiry}).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, AgentAPIURL: "https://api.example", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerMCP(app, []string{"https://web.example"})
	app.Get("/probe", s.authenticate, func(c fiber.Ctx) error { return c.JSON(fiber.Map{"id": principal(c).User.ID}) })
	t.Setenv("QDT_MCP_WRITE_USER_IDS", "29")
	call := func(method, path, body, contentType, auth string, want int) (map[string]any, string) {
		t.Helper()
		req := httptest.NewRequest(method, "https://api.example"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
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
	jsonType, formType := "application/json", "application/x-www-form-urlencoded"
	metadata, _ := call("GET", "/.well-known/oauth-protected-resource/mcp", "", "", "", 200)
	if metadata["resource"] != "https://api.example/mcp" {
		t.Fatal("wrong resource")
	}
	call("POST", "/mcp", `{}`, jsonType, "", 401)
	call("POST", "/mcp", `{}`, jsonType, "Token "+session, 401)
	call("POST", "/mcp/oauth/register", `{"redirect_uris":["http://evil.example/cb"]}`, jsonType, "", 400)
	registered, _ := call("POST", "/mcp/oauth/register", `{"client_name":"Test client","redirect_uris":["https://client.example/callback"],"token_endpoint_auth_method":"none"}`, jsonType, "", 201)
	client := registered["client_id"].(string)
	verifier := strings.Repeat("v", 43)
	hash := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {client}, "redirect_uri": {"https://client.example/callback"}, "response_type": {"code"}, "resource": {"https://api.example/mcp"}, "scope": {"mcp"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "state": {"test-state"}}
	for key, wrong := range map[string]string{"redirect_uri": "https://evil.example/callback", "resource": "https://evil.example/mcp", "code_challenge_method": "plain", "code_challenge": "short", "response_type": "token", "scope": "admin"} {
		original := query.Get(key)
		query.Set(key, wrong)
		call("GET", "/mcp/oauth/authorize?"+query.Encode(), "", "", "", 400)
		query.Set(key, original)
	}
	newCode := func(allow bool) string {
		t.Helper()
		_, location := call("GET", "/mcp/oauth/authorize?"+query.Encode(), "", "", "", 302)
		u, err := url.Parse(location)
		if err != nil || u.Host != "web.example" {
			t.Fatal("bad consent redirect")
		}
		id := u.Query().Get("request")
		call("POST", "/mcp/oauth/request/"+id, `{"allow":true}`, jsonType, "Token "+session, 403)
		info, _ := call("GET", "/mcp/oauth/request/"+id, "", "", "Token "+session, 200)
		if info["can_write"] != true || info["can_run_scripts"] != true {
			t.Fatal("consent permissions incorrect")
		}
		answer, _ := call("POST", "/mcp/oauth/request/"+id, fmt.Sprintf(`{"allow":%t}`, allow), jsonType, "Token "+session, 200)
		callback, _ := url.Parse(answer["redirect_uri"].(string))
		if callback.Host != "client.example" || callback.Query().Get("state") != "test-state" {
			t.Fatal("callback binding lost")
		}
		call("POST", "/mcp/oauth/request/"+id, `{"allow":true}`, jsonType, "Token "+session, 404)
		if !allow && callback.Query().Get("error") != "access_denied" {
			t.Fatal("denial not returned")
		}
		return callback.Query().Get("code")
	}
	if newCode(false) != "" {
		t.Fatal("denial issued code")
	}
	exchange := url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "redirect_uri": {"https://client.example/callback"}, "resource": {"https://api.example/mcp"}, "code_verifier": {verifier}, "code": {newCode(true)}}
	exchange.Set("code_verifier", strings.Repeat("x", 43))
	call("POST", "/mcp/oauth/token", exchange.Encode(), formType, "", 400)
	exchange.Set("code_verifier", verifier)
	tokens, _ := call("POST", "/mcp/oauth/token", exchange.Encode(), formType, "", 200)
	credential := "Bearer " + tokens["access_token"].(string)
	if err := s.authorizeMCPTool(context.Background(), credential, "run_script_code", false); err != nil {
		t.Fatal(err)
	}
	call("GET", "/probe", "", "", credential, 401)
	if _, err := mcpAPI(context.Background(), mcpInternalAPI(app), credential, "GET", "/probe", nil, nil); err != nil {
		t.Fatal(err)
	}
	call("POST", "/mcp/oauth/token", exchange.Encode(), formType, "", 400)
	if _, err := s.authenticateMCPCredential(context.Background(), credential); err == nil {
		t.Fatal("code reuse did not revoke family")
	}
	exchange.Set("code", newCode(true))
	tokens, _ = call("POST", "/mcp/oauth/token", exchange.Encode(), formType, "", 200)
	refresh := url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "resource": {"https://api.example/mcp"}, "refresh_token": {tokens["refresh_token"].(string)}}
	refresh.Set("client_id", "wrong-client")
	call("POST", "/mcp/oauth/token", refresh.Encode(), formType, "", 400)
	refresh.Set("client_id", client)
	rotated, _ := call("POST", "/mcp/oauth/token", refresh.Encode(), formType, "", 200)
	if rotated["refresh_token"] == tokens["refresh_token"] {
		t.Fatal("refresh not rotated")
	}
	call("POST", "/mcp/oauth/token", refresh.Encode(), formType, "", 400)
	if _, err := s.authenticateMCPCredential(context.Background(), "Bearer "+rotated["access_token"].(string)); err == nil {
		t.Fatal("refresh replay did not revoke family")
	}
	exchange.Set("code", newCode(true))
	tokens, _ = call("POST", "/mcp/oauth/token", exchange.Encode(), formType, "", 200)
	credential = "Bearer " + tokens["access_token"].(string)
	t.Setenv("QDT_MCP_WRITE_USER_IDS", "30")
	if err := s.authorizeMCPTool(context.Background(), credential, "run_script_code", false); err == nil {
		t.Fatal("write allowlist bypassed")
	}
	t.Setenv("QDT_MCP_WRITE_USER_IDS", "29")
	if err := tx.Model(&role).Update("can_mcp_run_scripts", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.authorizeMCPTool(context.Background(), credential, "run_script_code", false); err == nil {
		t.Fatal("script permission bypassed")
	}
	if err := s.authorizeMCPTool(context.Background(), credential, "run_command", false); err != nil {
		t.Fatal(err)
	}
	if err := tx.Model(&user).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.authenticateMCPCredential(context.Background(), credential); err == nil {
		t.Fatal("inactive user accepted")
	}
	if err := tx.Model(&user).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}
	call("POST", "/mcp/oauth/revoke", url.Values{"client_id": {client}, "token": {tokens["refresh_token"].(string)}}.Encode(), formType, "", 200)
	if _, err := s.authenticateMCPCredential(context.Background(), credential); err == nil {
		t.Fatal("revoked token accepted")
	}
}
