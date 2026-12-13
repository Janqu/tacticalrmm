package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func snmpProbeTestApp(s *Server) *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.mountSNMPProbeDelivery(app, func(c fiber.Ctx) error {
		id, _ := strconv.ParseInt(c.Get("X-Test-User"), 10, 64)
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{UserID: id, IsActive: true})
		return c.Next()
	})
	return app
}

func snmpProbeGet(t *testing.T, app *fiber.App, path, user string) (int, []byte, string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Test-User", user)
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, body, res.Header.Get("X-Content-SHA256")
}

func TestSNMPProbeManifestAndDownload(t *testing.T) {
	dir := t.TempDir()
	s := &Server{SNMPProbeDir: dir, LatestAgentVersion: "2.11.1-qdt11"}
	app := snmpProbeTestApp(s)
	manifest := func(query string) map[string]any {
		status, body, _ := snmpProbeGet(t, app, "/api/v3/snmp-probe/manifest/?"+query, "1")
		var out map[string]any
		if status != 200 || json.Unmarshal(body, &out) != nil {
			t.Fatalf("manifest %s: %d %s", query, status, body)
		}
		return out
	}
	if got := manifest("platform=windows&arch=amd64"); got["available"] != false || len(got) != 1 {
		t.Fatalf("missing artifact reported %v", got)
	}
	if status, _, _ := snmpProbeGet(t, app, "/api/v3/snmp-probe/download/?platform=windows&arch=amd64", "1"); status != 404 {
		t.Fatalf("missing artifact downloaded: %d", status)
	}

	flat := filepath.Join(dir, "qdt-snmp-probe-linux-arm64")
	if err := os.WriteFile(flat, []byte("flat-probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("flat-probe"))
	got := manifest("platform=linux&arch=arm64")
	if got["available"] != true || got["sha256"] != hex.EncodeToString(sum[:]) || got["size"] != float64(10) ||
		got["version"] != "local-"+hex.EncodeToString(sum[:])[:12] || got["url"] != "/api/v3/snmp-probe/download/?platform=linux&arch=arm64" {
		t.Fatalf("flat manifest %v", got)
	}

	// The release directory wins and carries the release version.
	if err := os.MkdirAll(filepath.Join(dir, "2.11.1-qdt11"), 0o755); err != nil {
		t.Fatal(err)
	}
	versioned := filepath.Join(dir, "2.11.1-qdt11", "qdt-snmp-probe-windows-amd64.exe")
	if err := os.WriteFile(versioned, []byte("windows-probe-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum = sha256.Sum256([]byte("windows-probe-v1"))
	if got := manifest("platform=windows&arch=amd64"); got["version"] != "2.11.1-qdt11" || got["sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("versioned manifest %v", got)
	}
	status, body, header := snmpProbeGet(t, app, "/api/v3/snmp-probe/download/?platform=windows&arch=amd64", "1")
	if status != 200 || string(body) != "windows-probe-v1" || header != hex.EncodeToString(sum[:]) {
		t.Fatalf("download %d %q %s", status, body, header)
	}

	// A replaced file (new size/mtime) is hashed again.
	if err := os.WriteFile(versioned, []byte("windows-probe-version-2"), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(versioned, later, later); err != nil {
		t.Fatal(err)
	}
	sum = sha256.Sum256([]byte("windows-probe-version-2"))
	if got := manifest("platform=windows&arch=amd64"); got["sha256"] != hex.EncodeToString(sum[:]) || got["size"] != float64(23) {
		t.Fatalf("stale hash after replacement %v", got)
	}
}

func TestSNMPProbeRejectsUnknownTargets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := snmpProbeTestApp(&Server{SNMPProbeDir: dir})
	for _, query := range []string{"platform=../../etc&arch=amd64", "platform=windows&arch=../secret", "platform=freebsd&arch=386", "platform=windows&arch=riscv64", "", "platform=WINDOWS&arch=amd64"} {
		for _, endpoint := range []string{"manifest", "download"} {
			if status, body, _ := snmpProbeGet(t, app, "/api/v3/snmp-probe/"+endpoint+"/?"+query, "1"); status != 400 {
				t.Fatalf("%s %q: %d %s", endpoint, query, status, body)
			}
		}
	}
}

func TestSNMPProbeFileNameFreeBSD(t *testing.T) {
	for arch, want := range map[string]string{"amd64": "qdt-snmp-probe-freebsd-amd64", "arm64": "qdt-snmp-probe-freebsd-arm64"} {
		if got, err := snmpProbeFileName("freebsd", arch); err != nil || got != want {
			t.Fatalf("freebsd/%s: %q %v", arch, got, err)
		}
	}
	if _, err := snmpProbeFileName("freebsd", "386"); err == nil {
		t.Fatal("freebsd/386 accepted")
	}
}

func TestSNMPProbeDownloadRateLimitPerAgent(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "qdt-snmp-probe-linux-amd64"), []byte("probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	app := snmpProbeTestApp(&Server{SNMPProbeDir: dir})
	path := "/api/v3/snmp-probe/download/?platform=linux&arch=amd64"
	for i := 0; i < 6; i++ {
		if status, _, _ := snmpProbeGet(t, app, path, "7"); status != 200 {
			t.Fatalf("download %d rejected: %d", i, status)
		}
	}
	if status, _, _ := snmpProbeGet(t, app, path, "7"); status != 429 {
		t.Fatalf("seventh download allowed: %d", status)
	}
	if status, _, _ := snmpProbeGet(t, app, path, "8"); status != 200 {
		t.Fatalf("other agent limited: %d", status)
	}
	if status, _, _ := snmpProbeGet(t, app, "/api/v3/snmp-probe/manifest/?platform=linux&arch=amd64", "7"); status != 200 {
		t.Fatalf("manifest limited: %d", status)
	}
}

func TestSNMPProbeRoutesRequireAgentToken(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{SNMPProbeDir: t.TempDir()})
	for _, path := range []string{"/api/v3/snmp-probe/manifest/?platform=linux&arch=amd64", "/api/v3/snmp-probe/download/?platform=linux&arch=amd64"} {
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 && res.StatusCode != 403 {
			t.Fatalf("%s without token: %d", path, res.StatusCode)
		}
	}
}

func TestSNMPScanFallsThroughToNextAgent(t *testing.T) {
	replies := map[string]struct {
		reply any
		err   error
	}{
		"a1": {map[string]any{"snmp_scan": false, "installing": true}, nil},
		"a2": {nil, agentbus.ErrTimeout},
		"a3": {map[string]any{"snmp_scan": true}, nil},
	}
	var asked []string
	request := func(_ context.Context, id string, payload map[string]any, timeout time.Duration) (any, error) {
		if payload["func"] != "snmp_capabilities" || timeout != 5*time.Second {
			t.Fatalf("capability request %v %v", payload, timeout)
		}
		asked = append(asked, id)
		return replies[id].reply, replies[id].err
	}
	candidates := []snmpScanCandidate{{"a1", "pc-one"}, {"a2", "pc-two"}, {"a3", "pc-three"}}
	id, host, release, err := pickSNMPScanAgent(context.Background(), request, candidates)
	if err != nil || id != "a3" || host != "pc-three" || strings.Join(asked, ",") != "a1,a2,a3" {
		t.Fatalf("picked %s %s %v after %v", id, host, err, asked)
	}
	if _, held := snmpScanLocks.Load("agent:a1"); held {
		t.Fatal("rejected agent stayed locked")
	}
	release()
	if _, held := snmpScanLocks.Load("agent:a3"); held {
		t.Fatal("release kept lock")
	}

	replies["a3"] = struct {
		reply any
		err   error
	}{map[string]any{"snmp_scan": false}, nil}
	_, _, _, err = pickSNMPScanAgent(context.Background(), request, candidates)
	var problem *fiber.Error
	if !errors.As(err, &problem) || problem.Code != 409 {
		t.Fatalf("all unsupported: %v", err)
	}
	for _, want := range []string{"pc-one (SNMP probe missing, installation in progress", "pc-two (no answer within 5 s: agent unreachable", "pc-three (SNMP probe missing on the agent)"} {
		if !strings.Contains(problem.Message, want) {
			t.Fatalf("message %q lacks %q", problem.Message, want)
		}
	}
}
