package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestInventorySourceReadRoutesRejectAnonymous(t *testing.T) {
	server := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: server.handleError})
	server.RegisterInventorySourceReads(app)
	for _, path := range []string{"/qdt_inventory/sources/?site=1", "/qdt_inventory/assets/1/history/", "/qdt_inventory/from-agent/test/", "/qdt_inventory/from-snmp/1/"} {
		for _, method := range []string{"GET", "HEAD"} {
			response, err := app.Test(httptest.NewRequest(method, path, nil))
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != 401 {
				t.Fatalf("%s %s: %d", method, path, response.StatusCode)
			}
		}
	}
}

func TestInventorySwitchIntegerKeys(t *testing.T) {
	labels := []string{"Unbekannt", "Aktiv", "Deaktiviert", "Test"}
	for _, test := range []struct {
		value any
		want  string
	}{{json.Number("1"), "Aktiv"}, {json.Number("1.0"), "Aktiv"}, {true, "Aktiv"}, {"1", "Unbekannt"}, {json.Number("1.5"), "Unbekannt"}, {json.Number("99"), "Unbekannt"}, {nil, "Unbekannt"}} {
		if actual := inventorySwitchState(test.value, labels); actual != test.want {
			t.Fatalf("%#v: %s want %s", test.value, actual, test.want)
		}
	}
}

func TestPageNumberPythonIntegerSyntax(t *testing.T) {
	server := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: server.handleError})
	app.Get("/", func(c fiber.Ctx) error {
		page, err := pageNumber(c, 12)
		if err != nil {
			return err
		}
		return c.JSON(page)
	})
	for _, test := range []struct {
		raw    string
		status int
		page   int
	}{{"", 200, 1}, {"last", 200, 12}, {"٢", 200, 2}, {"１_２", 200, 12}, {"+2", 200, 2}, {"-1", 404, 0}, {"0", 404, 0}, {"1__2", 404, 0}, {"999999999999999999999999999", 404, 0}, {" ", 404, 0}} {
		response, err := app.Test(httptest.NewRequest("GET", "/?page="+url.QueryEscape(test.raw), nil))
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != test.status {
			response.Body.Close()
			t.Fatalf("%q: status=%d", test.raw, response.StatusCode)
		}
		if test.status == 200 {
			var page int
			if err := json.NewDecoder(response.Body).Decode(&page); err != nil || page != test.page {
				t.Fatalf("%q: page=%d error=%v", test.raw, page, err)
			}
		}
		response.Body.Close()
	}
}
