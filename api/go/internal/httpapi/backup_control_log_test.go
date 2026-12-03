package httpapi

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestBackupControlRunLogPostgres(t *testing.T) {
	x := newBrowseTest(t)
	if body := x.call("GET", "/sites/11/runs/7/log/", "", 200); !strings.Contains(body, "/srv/SECRET") || !strings.Contains(body, `"truncated":true`) || !strings.Contains(body, `"source":"agent"`) {
		t.Fatal(body)
	}
	x.p.Role.CanRestoreBackups = false
	if body := x.call("GET", "/sites/11/runs/7/log/", "", 200); strings.Contains(body, "SECRET") || !strings.Contains(body, `"code":"claimed"`) {
		t.Fatal(body)
	}
	x.call("GET", "/sites/11/runs/8/log/", "", 404) // another site's device
	x.call("GET", "/sites/12/runs/7/log/", "", 404)
	x.call("GET", "/sites/11/runs/x/log/", "", 404)
	x.set(func() { x.grant = 404 })
	if body := x.call("GET", "/sites/11/runs/7/log/", "", 409); !strings.Contains(body, "unterstützt") {
		t.Fatal(body)
	}
	x.p.Role.CanListSites = false
	x.call("GET", "/sites/11/runs/7/log/", "", 403)
}

func TestBackupControlErrorCodes(t *testing.T) {
	status, body, actor := 200, "", ""
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor = r.Header.Get("X-QDT-Actor")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer upstream.Close()
	s := backupControlTestKey(t)
	s.Logger = slog.New(slog.DiscardHandler)
	row := backupControlConnection{SiteID: 11, BaseURL: upstream.URL, Tenant: "t", CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	var err error
	if row.TokenCipher, err = s.backupControlEncrypt(row, "credential"); err != nil {
		t.Fatal(err)
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		t.Fatal(err)
	}
	defer client.client.CloseIdleConnections()
	client.actor = "Jörg"
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Get("/", func(c fiber.Ctx) error { return client.call(c.Context(), "GET", "/v1/x", "", nil, nil) })
	for _, tc := range []struct {
		upstream int
		body     string
		want     int
		code     string
	}{
		{409, `{"error":"conflict secret-detail","code":"run_active"}`, 409, "run_active"},
		{409, `{"code":"maintenance"}`, 409, "maintenance"},
		{400, `{"code":"profile_limits"}`, 400, "profile_limits"},
		{409, `{"code":"<script>"}`, 409, "conflict"},
		{409, "conflict: active run, old controller secret-detail", 409, "conflict"},
		{404, `{"code":"run_active"}`, 404, "not_found"},
		{503, `{"code":"busy"}`, 503, "busy"},
		{401, "", 502, "token_rejected"},
		{500, "secret-detail", 502, "error"},
	} {
		status, body = tc.upstream, tc.body
		res, err := app.Test(httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		var out map[string]string
		if json.Unmarshal(raw, &out) != nil || res.StatusCode != tc.want || out["code"] != tc.code || out["detail"] != backupControlTexts[tc.code] || strings.Contains(string(raw), "secret") {
			t.Fatal(tc, res.StatusCode, string(raw))
		}
		var old *fiber.Error
		if err = client.call(context.Background(), "GET", "/v1/x", "", nil, nil); !errors.As(err, &old) || old.Code != tc.want {
			t.Fatal(err)
		}
	}
	if actor != "Jörg" {
		t.Fatal(actor)
	}
	upstream.Close()
	if err = client.call(context.Background(), "GET", "/v1/x", "", nil, nil); backupControlErrorCode(err) != "unavailable" {
		t.Fatal(err)
	}
}
