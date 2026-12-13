package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

const testInternalToken = "0123456789abcdef0123456789abcdef"

func TestRemoteInternalToken(t *testing.T) {
	app := fiber.New()
	app.Post("/remote-control/ai/:tool/", remoteInternalToken, func(c fiber.Ctx) error { return c.SendString("ok") })
	status := func(header string) int {
		req := httptest.NewRequest("POST", "/remote-control/ai/remote_open/", nil)
		if header != "" {
			req.Header.Set(remoteInternalTokenHeader, header)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	t.Setenv("QDT_REMOTE_INTERNAL_TOKEN", "")
	if status("") != 404 {
		t.Fatal("bridge open without configured token")
	}
	t.Setenv("QDT_REMOTE_INTERNAL_TOKEN", "short-token")
	if status("short-token") != 404 {
		t.Fatal("token below 32 bytes accepted")
	}
	t.Setenv("QDT_REMOTE_INTERNAL_TOKEN", testInternalToken)
	if status("") != 404 || status(testInternalToken+"x") != 404 || status(strings.ToUpper(testInternalToken)) != 404 {
		t.Fatal("wrong token accepted")
	}
	if status(testInternalToken) != 200 {
		t.Fatal("valid token rejected")
	}
}

func TestMCPRemoteForward(t *testing.T) {
	var got *http.Request
	var body map[string]any
	status := 200
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(status)
		io.WriteString(w, `{"sessions":[]}`)
	}))
	defer upstream.Close()
	t.Setenv("QDT_REMOTE_INTERNAL_TOKEN", testInternalToken)
	t.Setenv("QDT_REMOTE_DESKTOP_URL", "")
	if _, forwarded, _ := mcpRemoteForward(context.Background(), "key", "/remote-control/ai/remote_list_sessions/", nil); forwarded {
		t.Fatal("forwarded without QDT_REMOTE_DESKTOP_URL")
	}
	t.Setenv("QDT_REMOTE_DESKTOP_URL", upstream.URL+"/")
	if _, forwarded, _ := mcpRemoteForward(context.Background(), "key", "/agents/", nil); forwarded {
		t.Fatal("non-bridge path forwarded")
	}
	// The MCP API helper forwards bridge calls instead of using the in-process handler.
	inProcess := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("bridge call stayed in-process") })
	result, err := mcpAPI(context.Background(), inProcess, "Bearer user-token", "POST", "/remote-control/ai/remote_list_sessions/", nil, map[string]any{"a": 1})
	if err != nil || result.(map[string]any)["sessions"] == nil {
		t.Fatalf("forward result %v %v", result, err)
	}
	if got.URL.Path != "/remote-control/ai/remote_list_sessions/" || got.Header.Get(remoteInternalTokenHeader) != testInternalToken ||
		got.Header.Get(remoteMCPCredentialHeader) != "Bearer user-token" || body["a"] != float64(1) {
		t.Fatalf("forwarded request %s %v %v", got.URL.Path, got.Header, body)
	}
	status = 403
	if _, err := mcpAPI(context.Background(), inProcess, "k", "POST", "/remote-control/ai/remote_list_sessions/", nil, map[string]any{}); err == nil || !strings.Contains(err.Error(), "returned 403") {
		t.Fatalf("upstream denial lost: %v", err)
	}
	t.Setenv("QDT_REMOTE_DESKTOP_URL", "ftp://x")
	if _, forwarded, err := mcpRemoteForward(context.Background(), "k", "/remote-control/ai/remote_list_sessions/", nil); !forwarded || err == nil {
		t.Fatal("bad URL not rejected")
	}
}

func TestRemoteDesktopRoutes(t *testing.T) {
	t.Setenv("QDT_REMOTE_INTERNAL_TOKEN", testInternalToken)
	app := NewRemoteDesktop(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	res, err := app.Test(httptest.NewRequest("GET", "/agents/agent-visible-abcdefghijklmnop/remote-control/session/live/", nil))
	if err != nil || res.StatusCode != 401 {
		t.Fatalf("anonymous live listing: %v %v", res.StatusCode, err)
	}
	res, err = app.Test(httptest.NewRequest("POST", "/remote-control/ai/remote_open/", bytes.NewReader([]byte("{}"))))
	if err != nil || res.StatusCode != 404 {
		t.Fatalf("bridge without secret: %v %v", res.StatusCode, err)
	}
	req := httptest.NewRequest("POST", "/remote-control/ai/remote_open/", bytes.NewReader([]byte("{}")))
	req.Header.Set(remoteInternalTokenHeader, testInternalToken)
	res, err = app.Test(req)
	if err != nil || res.StatusCode != 401 {
		t.Fatalf("bridge without user credential: %v %v", res.StatusCode, err)
	}
}

func TestRemoteLiveSessionsListing(t *testing.T) {
	s := testServer("nats://127.0.0.1:1")
	open := newRemoteLive("agent-a", "s-open", 7, false, (&sentInput{}).send)
	open.ownerName = "alice"
	open.join(&remoteViewer{owner: true})
	open.join(&remoteViewer{})
	consent := newRemoteLive("agent-a", "s-ask", 7, true, (&sentInput{}).send)
	consent.consent, consent.ownerName = "ask", "alice"
	other := newRemoteLive("agent-b", "s-other", 7, false, (&sentInput{}).send)
	for _, live := range []*remoteLive{open, consent, other} {
		s.registerRemoteLive(live)
	}
	ids := func(userID int64) string {
		var out []string
		for _, row := range s.remoteLiveSessions("agent-a", userID) {
			out = append(out, row["session_id"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := ids(8); got != "s-open" {
		t.Fatalf("other user sees %s", got)
	}
	if got := ids(7); !strings.Contains(got, "s-open") || !strings.Contains(got, "s-ask") || strings.Contains(got, "s-other") {
		t.Fatalf("owner sees %s", got)
	}
	for _, row := range s.remoteLiveSessions("agent-a", 7) {
		if row["session_id"] == "s-open" && (row["viewers"] != 1 || row["actor"] != "user" || row["state"] != "human" || row["started_by"] != "alice") {
			t.Fatalf("row %v", row)
		}
		if row["session_id"] == "s-ask" && (row["actor"] != "mcp" || row["state"] != "ai") {
			t.Fatalf("row %v", row)
		}
	}
}

func TestRemoteBridgeWarnsWithoutWriteAllowlist(t *testing.T) {
	env := map[string]string{}
	warned := func() bool {
		var out bytes.Buffer
		warnRemoteBridgePolicy(slog.New(slog.NewTextHandler(&out, nil)), func(key string) string { return env[key] })
		return strings.Contains(out.String(), "QDT_MCP_ALLOWED_WRITE_TOOLS")
	}
	if warned() {
		t.Fatal("warned although the bridge is off")
	}
	env["QDT_REMOTE_INTERNAL_TOKEN"] = testInternalToken
	if !warned() {
		t.Fatal("bridge without write allowlist did not warn")
	}
	env["QDT_MCP_ALLOWED_WRITE_TOOLS"] = "remote_open"
	if warned() {
		t.Fatal("warned although the allowlist is set")
	}
}
