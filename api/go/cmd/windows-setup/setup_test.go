package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupFilename(t *testing.T) {
	id := strings.Repeat("ab", 24)
	for _, name := range []string{"QDT-Setup_" + id + ".exe", "QDT-Setup_" + id + " (1).exe", "QDT-Setup_" + strings.ToUpper(id) + ".EXE"} {
		got, err := setupID(name)
		if err != nil || got != id {
			t.Fatalf("%q: %q %v", name, got, err)
		}
	}
	for _, name := range []string{"agent.exe", "QDT-Setup_.exe", "QDT-Setup_" + id + ".exe.cmd", "QDT-Setup_" + id + "x.exe", "QDT-Setup_" + strings.Repeat("z", 48) + ".exe"} {
		if _, err := setupID(name); err == nil {
			t.Fatal("accepted invalid filename", name)
		}
	}
}

func TestSetupResolveAndDownload(t *testing.T) {
	payload := []byte("signed agent fixture")
	hash := sha256.Sum256(payload)
	cfg := setupConfig{Token: "qdti1.test.signature", SHA256: hex.EncodeToString(hash[:])}
	status := http.StatusOK
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent.exe" {
			w.Write(payload)
			return
		}
		if r.Method != "POST" || r.URL.RawQuery != "" {
			t.Error("setup ID not sent in POST body")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["id"] != strings.Repeat("a", 48) {
			t.Error("invalid setup request")
		}
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(cfg)
	}))
	defer server.Close()
	cfg.API = server.URL
	cfg.URL = server.URL + "/agent.exe"
	client := server.Client()
	ctx := context.Background()
	got, err := resolveSetup(ctx, client, server.URL, strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	if err := downloadAgent(ctx, client, got, filepath.Join(t.TempDir(), "agent.exe")); err != nil {
		t.Fatal(err)
	}
	got.SHA256 = strings.Repeat("0", 64)
	if downloadAgent(ctx, client, got, filepath.Join(t.TempDir(), "bad.exe")) == nil {
		t.Fatal("accepted hash mismatch")
	}
	for _, mutate := range []func(){func() { cfg.API = "https://evil.test" }, func() { cfg.API = server.URL; cfg.URL = "http://insecure.test/agent.exe" }, func() { cfg.URL = server.URL + "/agent.exe"; cfg.SHA256 = "bad" }, func() { cfg.SHA256 = hex.EncodeToString(hash[:]); cfg.Token = "bad" }} {
		mutate()
		if _, err := resolveSetup(ctx, client, server.URL, strings.Repeat("a", 48)); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	status = 403
	if _, err := resolveSetup(ctx, client, server.URL, strings.Repeat("a", 48)); err == nil {
		t.Fatal("accepted consumed permission")
	}
}

func TestSetupDoesNotFollowRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://example.invalid", 302) }))
	defer server.Close()
	if _, err := resolveSetup(context.Background(), setupClient(), server.URL, strings.Repeat("a", 48)); err == nil {
		t.Fatal("accepted redirect")
	}
}

func TestRefreshSetupTokenKeepsVerifiedArtifact(t *testing.T) {
	fresh := setupConfig{Token: "qdti1.fresh.signature", SHA256: strings.Repeat("a", 64)}
	status := http.StatusOK
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(fresh)
	}))
	defer server.Close()
	fresh.API, fresh.URL = server.URL, server.URL+"/current-agent.exe"
	cfg := fresh
	cfg.Token, cfg.URL = "qdti1.old.signature", server.URL+"/verified-agent.exe"
	cfg.SHA256 = strings.ToUpper(cfg.SHA256)
	got, err := refreshSetupToken(context.Background(), server.Client(), cfg, strings.Repeat("a", 48))
	if err != nil || got.Token != fresh.Token || got.URL != cfg.URL || got.SHA256 != cfg.SHA256 {
		t.Fatalf("refresh changed verified artifact or kept old token: %+v, %v", got, err)
	}
	fresh.SHA256 = strings.Repeat("b", 64)
	got, err = refreshSetupToken(context.Background(), server.Client(), cfg, strings.Repeat("a", 48))
	if err == nil || got != cfg || !strings.Contains(err.Error(), "während des Setups geändert") {
		t.Fatalf("changed artifact accepted: %+v, %v", got, err)
	}
	status = http.StatusForbidden
	if _, err := refreshSetupToken(context.Background(), server.Client(), cfg, strings.Repeat("a", 48)); err == nil {
		t.Fatal("accepted revoked or exhausted grant")
	}
}

func TestSetupResolveTransientFailureKeepsExistingSetup(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
		_, err := resolveSetup(context.Background(), setupClient(), server.URL, strings.Repeat("a", 48))
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "dieselbe EXE erneut starten") {
			t.Fatalf("HTTP %d requires unnecessary replacement: %v", code, err)
		}
	}
}

func TestDownloadAgentRetriesInterruptedTransfer(t *testing.T) {
	payload := []byte("signed agent fixture")
	hash := sha256.Sum256(payload)
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		switch attempts {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("partial"))
		default:
			w.Write(payload)
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "agent.exe")
	cfg := setupConfig{URL: server.URL, SHA256: hex.EncodeToString(hash[:])}
	if err := downloadAgent(context.Background(), setupClient(), cfg, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(payload) || attempts != 3 {
		t.Fatalf("download = %q, attempts = %d, err = %v", data, attempts, err)
	}
}

func TestDownloadAgentRetryLimits(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts++
				w.WriteHeader(status)
				w.Write([]byte("bad checksum"))
			}))
			defer server.Close()
			cfg := setupConfig{URL: server.URL, SHA256: strings.Repeat("0", 64)}
			if err := downloadAgent(context.Background(), setupClient(), cfg, filepath.Join(t.TempDir(), "agent.exe")); err == nil {
				t.Fatal("accepted failed download")
			}
			want := 1
			if status == http.StatusServiceUnavailable {
				want = 3
			}
			if attempts != want {
				t.Fatalf("attempts = %d, want %d", attempts, want)
			}
		})
	}
}

func TestDownloadAgentKeepsExistingFile(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("new")) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "agent.exe")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := downloadAgent(context.Background(), setupClient(), setupConfig{URL: server.URL}, path); err == nil {
		t.Fatal("overwrote existing file")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "existing" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}

func TestDownloadAgentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	err := downloadAgent(ctx, setupClient(), setupConfig{URL: server.URL}, filepath.Join(t.TempDir(), "agent.exe"))
	if err == nil || attempts != 1 || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("attempts = %d, err = %v, context = %v", attempts, err, ctx.Err())
	}
}

func TestDownloadProgressReportsOnlySizeAtIntervals(t *testing.T) {
	var output strings.Builder
	progress := &downloadProgress{output: &output}
	chunk := make([]byte, (4<<20)-1)
	progress.Write(chunk)
	if output.Len() != 0 {
		t.Fatal("progress emitted before its interval")
	}
	progress.Write([]byte{0})
	progress.Write([]byte("secret-value"))
	progress.Write(make([]byte, 4<<20))
	want := "Heruntergeladen: 4.0 MiB …\nHeruntergeladen: 8.0 MiB …\n"
	if output.String() != want {
		t.Fatalf("unexpected or unsafe progress: %q", output.String())
	}
}

func TestOversizedDownloadHasSpecificErrorWithoutRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 1<<20)
		for range 65 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	retry, err := downloadAgentAttempt(context.Background(), setupClient(), setupConfig{URL: server.URL}, filepath.Join(t.TempDir(), "large.exe"))
	if retry || err == nil || !strings.Contains(err.Error(), "64 MiB") {
		t.Fatalf("oversized artifact was retried or misreported: retry=%v, error=%v", retry, err)
	}
}
