package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"io"
	"net/http/httptest"
	"testing"
)

func TestBackupAPIURLBehindProxy(t *testing.T) {
	s := &Server{AgentAPIURL: "https://api.example.test/"}
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error { return c.SendString(s.backupAPIURL(c)) })
	req := httptest.NewRequest("GET", "http://untrusted.example/", nil)
	req.Header.Set("X-Forwarded-Proto", "http")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "https://api.example.test" {
		t.Fatalf("external backup URL: %s", b)
	}
}
