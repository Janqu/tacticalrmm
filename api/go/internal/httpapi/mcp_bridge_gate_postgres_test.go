package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

// The remote-desktop bridge applies the same MCP gates as /mcp.
func TestMCPBridgeAppliesMCPGatesPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	if err := db.Model(&accounts.Role{}).Where("id = 1").Updates(map[string]any{"can_write_mcp": true, "can_use_mesh": true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&accounts.Role{}).Where("id = 1").Update("can_remote_input", false).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&accounts.APIKey{Name: "mcp", UserID: 1, Key: accounts.HashAPIKey("bridge-api-key")}).Error; err != nil {
		t.Fatal(err)
	}
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/remote-control/ai/:tool/", s.mcpBridgeAuthenticate, func(c fiber.Ctx) error { return c.SendString("passed") })
	call := func(tool string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/remote-control/ai/"+tool+"/", strings.NewReader("{}"))
		r.Header.Set(remoteMCPCredentialHeader, "bridge-api-key")
		res, err := app.Test(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d want %d", tool, res.StatusCode, want)
		}
	}
	call("remote_screenshot", 200)
	call("remote_open", 403) // not enabled in QDT_MCP_ALLOWED_WRITE_TOOLS
	t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", "remote_open,remote_action")
	call("remote_open", 200)
	call("remote_action", 403) // execution gate: can_remote_input missing
	t.Setenv("QDT_MCP_WRITE_USER_IDS", "99")
	call("remote_open", 403)
	if err := s.authorizeMCPTool(context.Background(), "bridge-api-key", "remote_action", false); err == nil {
		t.Fatal("MCP path allowed remote_action without can_remote_input")
	}
}

func TestMCPRemoteForwardRefusesPlainHTTPToNetwork(t *testing.T) {
	t.Setenv("QDT_REMOTE_DESKTOP_URL", "http://remote.example:8080")
	if _, forwarded, err := mcpRemoteForward(context.Background(), "secret", "/remote-control/ai/remote_open/", nil); !forwarded || err == nil {
		t.Fatal("credentials sent over plain http")
	}
	for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
		if !loopbackHost(host) {
			t.Errorf("%s not loopback", host)
		}
	}
	if loopbackHost("10.0.0.1") {
		t.Fatal("private address treated as loopback")
	}
}
