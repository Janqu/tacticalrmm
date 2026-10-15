package httpapi

import (
	"bytes"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFrontendErrors(t *testing.T) {
	var log bytes.Buffer
	app := New(nil, slog.New(slog.NewJSONHandler(&log, nil)), Config{Origins: []string{"https://rmm.example.test"}})
	for _, tc := range []struct {
		origin, body string
		status       int
	}{
		{"https://rmm.example.test", `{"kind":"error","name":"TypeError","asset":"main.123.js","line":5,"column":7}`, 204},
		{"https://evil.test", `{}`, 403},
		{"https://rmm.example.test", `{"kind":"error","name":"secret-value"}`, 400},
		{"https://rmm.example.test", `{"kind":"error","name":"Error","asset":"https://evil.test/secret.js?token=secret-value"}`, 400},
	} {
		req := httptest.NewRequest("POST", "/frontend-errors/", strings.NewReader(tc.body))
		req.Header.Set("Origin", tc.origin)
		response, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatalf("got %d want %d", response.StatusCode, tc.status)
		}
	}
	if strings.Contains(log.String(), "secret-value") || !strings.Contains(log.String(), "frontend runtime error") {
		t.Fatal("unsafe or missing log")
	}
}
