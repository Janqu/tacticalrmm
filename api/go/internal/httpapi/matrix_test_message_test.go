package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestMatrixTransport(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		state    string
		wantSend bool
	}{
		{"plain room", 404, `{"errcode":"M_NOT_FOUND"}`, true},
		{"encrypted", 200, `{"algorithm":"m.megolm.v1.aes-sha2"}`, false},
		{"forbidden", 403, `{"error":"secret-must-not-leak"}`, false},
		{"generic 404", 404, `{}`, false},
		{"invalid response", 404, `bad`, false},
		{"redirect", 302, `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends, redirects := 0, 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/redirect" {
					redirects++
					return
				}
				if r.Header.Get("Authorization") != "Bearer test-secret" {
					t.Error("missing authorization")
				}
				if strings.HasSuffix(r.URL.Path, "/state/m.room.encryption") {
					w.Header().Set("Location", "/redirect")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.state))
					return
				}
				sends++
				if r.Method != "PUT" || !strings.HasSuffix(r.URL.Path, "/send/m.room.message/stable-id") {
					t.Error("wrong message request")
				}
				var message map[string]string
				if json.NewDecoder(r.Body).Decode(&message) != nil || message["body"] != "Test" || message["msgtype"] != "m.notice" {
					t.Error("wrong message")
				}
				_, _ = w.Write([]byte(`{"event_id":"$sent"}`))
			}))
			defer server.Close()
			err := sendMatrixMessage(context.Background(), server.Client(), server.URL, "!room:example.org", "test-secret", "Test", "stable-id")
			if (err == nil) != tc.wantSend || (sends == 1) != tc.wantSend || redirects != 0 {
				t.Fatalf("send=%d redirects=%d err=%v", sends, redirects, err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Fatal("secret leaked")
			}
		})
	}
	for _, server := range []string{"http://example.org", "https://user:pass@example.org", "https://example.org/path", "https://example.org?q=1"} {
		if sendMatrixMessage(context.Background(), http.DefaultClient, server, "!room:example.org", "token", "Test", "id") == nil {
			t.Fatalf("accepted %s", server)
		}
	}
}

func TestMatrixTestPermissions(t *testing.T) {
	for _, tc := range []struct {
		role   accounts.Role
		status int
	}{
		{accounts.Role{}, 403}, {accounts.Role{CanEditCoreSettings: true}, 403},
		{accounts.Role{CanViewGlobalKeystore: true}, 403},
		{accounts.Role{CanEditCoreSettings: true, CanViewGlobalKeystore: true}, 204},
	} {
		app := fiber.New()
		app.Post("/", func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{Role: &tc.role})
			return c.Next()
		}, matrixTestPermission, func(c fiber.Ctx) error { return c.SendStatus(204) })
		response, err := app.Test(httptest.NewRequest("POST", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("status %d", response.StatusCode)
		}
	}
}
