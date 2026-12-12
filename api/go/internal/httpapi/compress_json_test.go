package httpapi

import (
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestCompressJSON(t *testing.T) {
	app := fiber.New()
	app.Use(compressJSON)
	big := strings.Repeat("x", 4096)
	app.Get("/big", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"v": big}) })
	app.Get("/small", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"v": 1}) })
	app.Get("/text", func(c fiber.Ctx) error { return c.SendString(big) })
	get := func(path, encoding string) (string, string) {
		req := httptest.NewRequest("GET", path, nil)
		if encoding != "" {
			req.Header.Set("Accept-Encoding", encoding)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		var body io.Reader = res.Body
		if res.Header.Get("Content-Encoding") == "gzip" {
			if body, err = gzip.NewReader(res.Body); err != nil {
				t.Fatal(err)
			}
		}
		data, _ := io.ReadAll(body)
		return res.Header.Get("Content-Encoding"), string(data)
	}
	if enc, body := get("/big", "gzip, br"); enc != "gzip" || body != `{"v":"`+big+`"}` {
		t.Fatal(enc, len(body))
	}
	for _, c := range []struct{ path, accept string }{{"/big", ""}, {"/small", "gzip"}, {"/text", "gzip"}} {
		if enc, _ := get(c.path, c.accept); enc != "" {
			t.Fatal(c, enc)
		}
	}
}
