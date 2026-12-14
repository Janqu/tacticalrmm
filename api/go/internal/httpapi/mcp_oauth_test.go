package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestMCPOAuthDedicatedHostname(t *testing.T) {
	t.Setenv("QDT_MCP_PUBLIC_URL", "https://mcp.example.test/")
	app := New(nil, nil, Config{AgentAPIURL: "https://api.example.test", Origins: []string{"https://rmm.example.test"}})
	const endpoint = "https://mcp.example.test"
	res, err := app.Test(httptest.NewRequest(http.MethodGet, endpoint+"/.well-known/oauth-protected-resource/mcp", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var metadata struct {
		Resource string `json:"resource"`
	}
	if err := json.NewDecoder(res.Body).Decode(&metadata); err != nil || metadata.Resource != endpoint+"/mcp" {
		t.Fatalf("resource = %q, error = %v", metadata.Resource, err)
	}
	res, err = app.Test(httptest.NewRequest(http.MethodGet, endpoint+"/mcp", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), endpoint+"/.well-known/") {
		t.Fatalf("unexpected challenge for dedicated host: %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
}

func TestMCPOAuthPKCEAndRedirect(t *testing.T) {
	verifier := strings.Repeat("a", 43)
	hash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hash[:])
	if !mcpOAuthPKCE(verifier, challenge) {
		t.Fatal("valid S256 rejected")
	}
	for _, value := range []string{"", "short", strings.Repeat("a", 129), strings.Repeat("!", 43), strings.Repeat("b", 43)} {
		if mcpOAuthPKCE(value, challenge) {
			t.Fatal("invalid verifier accepted")
		}
	}
	for _, value := range []string{"https://client.example/callback", "http://127.0.0.1:1234/callback", "http://[::1]:3456/callback", "http://localhost:1234/callback"} {
		if !mcpOAuthRedirect(value) {
			t.Fatalf("valid redirect rejected: %s", value)
		}
	}
	for _, value := range []string{"http://client.example/callback", "javascript:alert(1)", "//evil.example", "https://user:password@example.com/cb", "https://example.com/cb#fragment", "http://127.0.0.1.evil.example/cb"} {
		if mcpOAuthRedirect(value) {
			t.Fatalf("invalid redirect accepted: %s", value)
		}
	}
	t.Setenv("QDT_MCP_OAUTH_REDIRECT_HOSTS", "localhost")
	if mcpOAuthRedirect("https://claude.ai/api/mcp/auth_callback") || !mcpOAuthRedirect("http://localhost:1234/callback") {
		t.Fatal("device-only allowlist not enforced")
	}
	t.Setenv("QDT_MCP_OAUTH_REDIRECT_HOSTS", " Claude.AI ,chatgpt.com")
	for value, want := range map[string]bool{"https://claude.ai/api/mcp/auth_callback": true, "https://CHATGPT.com/cb": true,
		"https://client.example/callback": false, "http://127.0.0.1:1234/callback": true, "https://claude.ai.evil.example/cb": false} {
		if got := mcpOAuthRedirect(value); got != want {
			t.Errorf("allowlist %s: got %v want %v", value, got, want)
		}
	}
	if host, known := mcpOAuthKnownRedirect("https://client.example/cb"); known || host != "client.example" {
		t.Fatalf("unknown host reported known: %s %v", host, known)
	}
	if _, known := mcpOAuthKnownRedirect("https://claude.ai/cb"); !known {
		t.Fatal("allowlisted host reported unknown")
	}
}

func TestMCPOAuthInternalBoundary(t *testing.T) {
	app := fiber.New()
	app.Get("/probe", func(c fiber.Ctx) error {
		value, _ := c.RequestCtx().UserValue(mcpInternalCredentialKey{}).(string)
		return c.JSON(fiber.Map{"credential": value, "header": c.Get("X-API-KEY")})
	})
	api := mcpInternalAPI(app)
	for _, credential := range []string{"Bearer test-token", "legacy-key", ""} {
		out, err := mcpAPI(context.Background(), api, credential, "GET", "/probe", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		values := out.(map[string]any)
		if strings.HasPrefix(credential, "Bearer ") {
			if values["credential"] != credential || values["header"] != "" {
				t.Fatal("internal OAuth credential not isolated")
			}
		} else if values["credential"] != "" || values["header"] != credential {
			t.Fatal("credential leaked across requests")
		}
	}
	// The bridge's own transport header cannot be supplied from outside.
	spoof := httptest.NewRequest("GET", "/probe", nil)
	spoof.Header.Set("X-Qdt-Mcp-Internal-Credential", "Bearer spoofed")
	bridged := httptest.NewRecorder()
	api.ServeHTTP(bridged, spoof)
	if strings.Contains(bridged.Body.String(), "spoofed") || bridged.Code != 200 {
		t.Fatalf("bridge accepted a supplied credential: %d %s", bridged.Code, bridged.Body.String())
	}
	req := httptest.NewRequest("GET", "/probe", nil)
	req.Header.Set("Authorization", "Bearer external-token")
	req.Header.Set("mcpInternalCredentialKey", "Bearer spoofed")
	res, err := app.Test(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if strings.Contains(string(b), "external-token") || strings.Contains(string(b), "spoofed") {
		t.Fatal("external header crossed internal boundary")
	}
}

func TestMCPOAuthCredentialPrecedence(t *testing.T) {
	for _, tc := range []struct{ auth, key, want string }{
		{"Bearer oauth", "legacy", "Bearer oauth"}, {"bearer oauth", "", "Bearer oauth"},
		{"Token dashboard", "legacy", ""}, {"Bearer", "legacy", ""}, {"", "legacy", "legacy"},
	} {
		h := http.Header{"Authorization": []string{tc.auth}, "X-Api-Key": []string{tc.key}}
		if got := mcpCredential(h); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}
