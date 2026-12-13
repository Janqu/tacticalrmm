package httpapi

import (
	"context"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func TestMCPIngressLimits(t *testing.T) {
	trustTestPeer(t)
	t.Setenv("QDT_MCP_PUBLIC_URL", "https://mcp.example")
	app := fiber.New()
	server := &Server{}
	server.registerMCP(app, []string{"https://rmm.example"})
	call := func(path, ip, body string, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "https://mcp.example"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		// Stand-in for the trusted proxy's sanitized address.
		req.Header.Set("X-Forwarded-For", ip)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status || (status == 429 && res.Header.Get("Retry-After") == "") {
			t.Fatalf("%s: status %d, Retry-After %q, want %d", path, res.StatusCode, res.Header.Get("Retry-After"), status)
		}
	}
	for range 12 {
		call("/mcp/oauth/register", "2001:db8::1", "{}", 400)
	}
	call("/mcp/oauth/register", "2001:db8::999", "{}", 429)
	call("/mcp/oauth/register", "2001:db8:0:1::1", "{}", 400)
	call("/mcp", "192.0.2.36", strings.Repeat("a", 65537), 413)
	for i := range 180 {
		path := "/mcp"
		if i%2 == 0 {
			path += "/"
		}
		call(path, "192.0.2.40", "{}", 401)
	}
	call("/mcp/", "::ffff:192.0.2.40", "{}", 429)
	call("/mcp", "192.0.2.41", "{}", 401)
}

func TestMCPRedisLimitsAcrossWorkers(t *testing.T) {
	addr := os.Getenv("QDT_SECURITY_TEST_REDIS")
	if addr == "" {
		t.Skip("set QDT_SECURITY_TEST_REDIS to a disposable local Redis address")
	}
	trustTestPeer(t)
	issuer := "https://" + mcpOAuthHash(mcpOAuthRandom())[:16] + ".example"
	t.Setenv("QDT_MCP_PUBLIC_URL", issuer)
	var servers [2]*Server
	var apps [2]*fiber.App
	for i := range servers {
		rdb := redis.NewClient(&redis.Options{Addr: addr})
		t.Cleanup(func() { _ = rdb.Close() })
		server := &Server{Login: LoginConfig{Redis: rdb}}
		app := fiber.New()
		server.registerMCP(app, []string{"https://rmm.example"})
		for _, id := range []int64{42, 43} {
			app.Get("/account/"+strconv.FormatInt(id, 10), func(c fiber.Ctx) error {
				c.Locals("principal", &accounts.Principal{User: accounts.User{ID: id}})
				return c.Next()
			}, server.mcpLimitRate("test-account", 1, time.Minute, mcpRateOwner), func(c fiber.Ctx) error {
				return c.SendStatus(fiber.StatusNoContent)
			})
		}
		servers[i], apps[i] = server, app
	}
	call := func(worker int, method, path, ip string, status int) {
		t.Helper()
		req := httptest.NewRequest(method, issuer+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", ip)
		res, err := apps[worker].Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status || (status == 429 && res.Header.Get("Retry-After") == "") {
			t.Fatalf("worker %d %s: status %d, Retry-After %q, want %d", worker, path, res.StatusCode, res.Header.Get("Retry-After"), status)
		}
	}
	for i := range 12 {
		call(i%2, "POST", "/mcp/oauth/register", "2001:db8::1", 400)
	}
	call(0, "POST", "/mcp/oauth/register", "2001:db8::2", 429)
	call(1, "POST", "/mcp/oauth/register", "2001:db8:0:1::1", 400)
	call(1, "GET", "/.well-known/oauth-authorization-server", "2001:db8::2", 200)
	call(0, "GET", "/account/42", "192.0.2.10", 204)
	call(1, "GET", "/account/42", "192.0.2.11", 429)
	call(1, "GET", "/account/43", "192.0.2.10", 204)

	ctx := context.Background()
	var slots []func()
	for i := range mcpPhoneConcurrent {
		release, err := servers[i%2].acquireMCPPhoneSlot(ctx, 42)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(release)
		slots = append(slots, release)
	}
	if release, err := servers[1].acquireMCPPhoneSlot(ctx, 42); err == nil {
		release()
		t.Fatal("waiting calls exceeded the account limit")
	}
	for _, owner := range []int64{43, 42} {
		if owner == 42 {
			slots[0]()
		}
		release, err := servers[1].acquireMCPPhoneSlot(ctx, owner)
		if err != nil {
			t.Fatalf("owner %d could not acquire an available slot: %v", owner, err)
		}
		release()
	}
	for _, release := range slots[1:] {
		release()
	}
	_ = servers[0].Login.Redis.Close()
	call(0, "POST", "/mcp", "192.0.2.10", 503)
}
