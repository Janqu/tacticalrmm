package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestSecurityHeadersDefaultAndOverride(t *testing.T) {
	app := fiber.New()
	app.Use(securityHeaders)
	app.Get("/json", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"ok": true}) })
	app.Get("/file", func(c fiber.Ctx) error {
		c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		return c.SendString("x")
	})
	res, err := app.Test(httptest.NewRequest("GET", "/json", nil))
	if err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY", "Content-Security-Policy": "frame-ancestors 'none'"} {
		if got := res.Header.Get(header); got != want {
			t.Fatalf("%s = %q, want %q", header, got, want)
		}
	}
	res, err = app.Test(httptest.NewRequest("GET", "/file", nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Header.Values("Content-Security-Policy"); len(got) != 1 || got[0] != "default-src 'none'; sandbox" {
		t.Fatalf("route CSP overridden: %q", got)
	}
}
