package httpapi

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestAgentLiteralRoutesAreNotDeviceIDs(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	// Exercise the real router without a database or authentication fixture.
	for _, stack := range app.Stack() {
		for _, route := range stack {
			if route.Method == fiber.MethodGet && strings.HasPrefix(route.Path, "/agents/") {
				route.Handlers[0] = func(c fiber.Ctx) error { return c.SendString(c.Route().Path) }
			}
		}
	}
	for _, path := range []string{"/agents/versions/", "/agents/scripthistory/", "/agents/history/", "/agents/notes/", "/agents/012345678901234567890/"} {
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		want := path
		if strings.Contains(path, "012345678901234567890") {
			want = "/agents/:agent_id/"
		}
		if res.StatusCode != 200 || string(body) != want {
			t.Errorf("%s matched %q (HTTP %d), want %q", path, body, res.StatusCode, want)
		}
	}
}
