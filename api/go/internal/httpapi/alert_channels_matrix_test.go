package httpapi

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestMatrixChannelPermissions(t *testing.T) {
	for _, tc := range []struct {
		method string
		role   accounts.Role
		status int
	}{
		{"GET", accounts.Role{}, 403},
		{"GET", accounts.Role{CanViewCoreSettings: true}, 204},
		{"HEAD", accounts.Role{CanViewCoreSettings: true}, 403},
		{"HEAD", accounts.Role{CanEditCoreSettings: true}, 204},
		{"POST", accounts.Role{CanEditCoreSettings: true}, 403},
		{"POST", accounts.Role{CanViewGlobalKeystore: true}, 403},
		{"POST", accounts.Role{CanEditCoreSettings: true, CanViewGlobalKeystore: true}, 204},
		{"PUT", accounts.Role{CanViewCoreSettings: true, CanViewGlobalKeystore: true}, 403},
		{"PUT", accounts.Role{IsSuperuser: true}, 204},
	} {
		app := fiber.New(fiber.Config{ErrorHandler: (&Server{}).handleError})
		app.Use(func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{User: accounts.User{}, Role: &tc.role})
			return c.Next()
		})
		app.All("/", matrixChannelPermission, func(c fiber.Ctx) error { return c.SendStatus(204) })
		response, err := app.Test(httptest.NewRequest(tc.method, "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("%s %+v: got %d want %d", tc.method, tc.role, response.StatusCode, tc.status)
		}
	}
}

func TestMatrixDestinationAndURL(t *testing.T) {
	for _, tc := range []struct {
		server, room string
		ok           bool
	}{
		{"https://m.example.test", "!a:example.test", true},
		{"https://m.example.test/", "!a:example.test", true},
		{"http://m.example.test", "!a:example.test", false},
		{"https://m.example.test/x", "!a:example.test", false},
		{"https://u:p@m.example.test", "!a:example.test", false},
		{"https://m.example.test?x=1", "!a:example.test", false},
		{"https://m.example.test#f", "!a:example.test", false},
		{"https://m.example.test", "a:example.test", false},
		{"https://m.example.test", "!a:b/c", false},
		{"https://m.example.test", "!a b:c", false},
		{"https://m.example.test", "!a:b:c", true},
		{"https://m.example.test", "!:c", false},
	} {
		if got := validateMatrixDestination(tc.server, tc.room) == ""; got != tc.ok {
			t.Errorf("%q %q: got %v want %v", tc.server, tc.room, got, tc.ok)
		}
	}
	for url, ok := range map[string]bool{
		"https://matrix.example.test": true, "https://localhost:8448/": true, "https://1.2.3.4": true,
		"nonsense": false, "https://nodot": false, "https://a b.test": false, "gopher://x.test": false, "https://": false,
	} {
		if validDjangoURL(url) != ok {
			t.Errorf("%q: want %v", url, ok)
		}
	}
}

// Field errors are returned before any database access, so a Server without DB is enough.
func TestMatrixChannelFieldErrors(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/", func(c fiber.Ctx) error {
		if _, err := s.matrixChannelParse(c); err != nil {
			return err
		}
		return nil
	})
	for body, want := range map[string]string{
		`{}`: `{"name":["This field is required."],"homeserver":["This field is required."],"room_id":["This field is required."],"token_key":["This field is required."],"severities":["This field is required."]}`,
		`{"name":"","homeserver":"nonsense","room_id":"x","token_key":"k","severities":["bad",null]}`:                 `{"homeserver":["Enter a valid URL."],"name":["This field may not be blank."],"severities":{"0":["\"bad\" is not a valid choice."],"1":["This field may not be null."]}}`,
		`{"name":"n","homeserver":"https://m.example.test","room_id":"x","token_key":"k","severities":[]}`:            `{"severities":["This list may not be empty."]}`,
		`{"name":"n","homeserver":"http://m.example.test","room_id":"!a:b","token_key":"k","severities":["info"]}`:    `{"non_field_errors":["Homeserver muss eine HTTPS-Adresse ohne Pfad oder Zugangsdaten sein."]}`,
		`{"name":"n","homeserver":"https://m.example.test","room_id":"!a:b","token_key":"a b","severities":["info"]}`: `{"token_key":["Name eines globalen Schlüssels, ohne Platzhalter."]}`,
	} {
		request := httptest.NewRequest("POST", "/", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response, err := app.Test(request)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != 400 || !matrixSameJSON(t, string(raw), want) {
			t.Errorf("%s: got %d %s want %s", body, response.StatusCode, raw, want)
		}
	}
}

func matrixSameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}
