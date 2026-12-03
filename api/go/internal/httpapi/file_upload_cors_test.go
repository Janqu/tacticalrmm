package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFileUploadCORSPreflight(t *testing.T) {
	app := New(nil, nil, Config{Origins: []string{"https://rmm.example.test"}})
	for _, origin := range []string{"https://rmm.example.test", "https://untrusted.example.test"} {
		req := httptest.NewRequest("OPTIONS", "/agents/agent/files/upload/00000000-0000-0000-0000-000000000000/chunk/", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "PUT")
		req.Header.Set("Access-Control-Request-Headers", "authorization,content-type,x-file-offset,x-file-sha256")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		allowed := res.Header.Get("Access-Control-Allow-Origin")
		if origin != "https://rmm.example.test" {
			if allowed != "" {
				t.Fatal("untrusted upload origin allowed", allowed)
			}
			continue
		}
		if res.StatusCode != 204 || allowed != origin {
			t.Fatal(res.StatusCode, allowed)
		}
		headers := strings.ToLower(res.Header.Get("Access-Control-Allow-Headers"))
		for _, required := range []string{"x-file-offset", "x-file-sha256", "idempotency-key"} {
			if !strings.Contains(headers, required) {
				t.Fatal("upload header rejected", required, headers)
			}
		}
	}
}
