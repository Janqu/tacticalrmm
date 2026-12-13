package main

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	// Only one concurrent setup may publish credentials.
	results := make(chan error, 8)
	for range cap(results) {
		go func() { results <- configure(path) }()
	}
	winners := 0
	for range cap(results) {
		if err := <-results; err == nil {
			winners++
		} else if !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("got %d successful creators, want 1", winners)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	values := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || values[key] != "" {
			t.Fatal("invalid or duplicate configuration entry")
		}
		values[key] = value
	}
	if len(values) != 13 || !strings.HasSuffix(string(data), "\n") {
		t.Fatal("unexpected configuration shape")
	}
	for key, want := range map[string]string{
		"COMPOSE_PROJECT_NAME": "qdt-rmm",
		"HTTP_PORT":            "8088",
		"BIND_ADDRESS":         "127.0.0.1",
		"PUBLIC_ORIGINS":       "http://localhost:8088,http://127.0.0.1:8088",
		"ROOT_USER":            "admin",
		"NATS_URL":             "tls://nats:4222",
	} {
		if values[key] != want {
			t.Errorf("unexpected default for %s", key)
		}
	}
	if values["QDT_TLS_GID"] == "" {
		t.Fatal("missing TLS supplemental group")
	}
	seen := make(map[string]bool)
	for key, size := range map[string]int{
		"POSTGRES_PASSWORD":        32,
		"POSTGRES_ADMIN_PASSWORD":  32,
		"API_SECRET_KEY":           48,
		"NATS_PASSWORD":            32,
		"REDIS_PASSWORD":           32,
		"BOOTSTRAP_ADMIN_PASSWORD": 24,
	} {
		value := values[key]
		decoded, err := hex.DecodeString(value)
		if key == "BOOTSTRAP_ADMIN_PASSWORD" {
			decoded, err = base64.RawURLEncoding.DecodeString(value)
		}
		if err != nil || len(decoded) != size || seen[value] {
			t.Errorf("invalid or repeated secret for %s", key)
		}
		seen[value] = true
	}
	if err := configure(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second setup: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) {
		t.Fatal("existing credentials changed")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("temporary configuration files left behind")
	}
	tlsDir := filepath.Join(dir, "nats-tls")
	for _, name := range []string{"ca.pem", "server.pem", "server-key.pem", "api.pem", "api-key.pem"} {
		info, err := os.Stat(filepath.Join(tlsDir, name))
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0o644)
		if strings.HasSuffix(name, "-key.pem") {
			want = 0o640
		}
		if info.Mode().Perm() != want {
			t.Fatalf("%s mode %o want %o", name, info.Mode().Perm(), want)
		}
	}
	serverPEM, err := os.ReadFile(filepath.Join(tlsDir, "server.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(serverPEM)
	if block == nil {
		t.Fatal("server certificate is not PEM")
	}
	serverCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || serverCert.VerifyHostname("nats") != nil {
		t.Fatal("server certificate does not authenticate nats")
	}
}

func TestConfigureRefusesSymlinksAndInvalidParent(t *testing.T) {
	for _, existing := range []bool{false, true} {
		dir := t.TempDir()
		target := filepath.Join(dir, "target")
		if existing {
			if err := os.WriteFile(target, []byte("unchanged"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, ".env")
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if err := configure(path); !errors.Is(err, os.ErrExist) {
			t.Fatalf("symlink setup: %v", err)
		}
		if link, err := os.Readlink(path); err != nil || link != target {
			t.Fatal("symlink replaced")
		}
		data, err := os.ReadFile(target)
		if existing && (err != nil || string(data) != "unchanged") {
			t.Fatal("symlink target changed")
		}
		if !existing && !errors.Is(err, os.ErrNotExist) {
			t.Fatal("dangling target created")
		}
		leftovers, err := filepath.Glob(filepath.Join(dir, ".qdt-config-*"))
		if err != nil || len(leftovers) != 0 {
			t.Fatal("temporary configuration files left behind")
		}
	}
	if err := configure(filepath.Join(t.TempDir(), "missing", ".env")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing parent: %v", err)
	}
}

func TestCreateNATSTLSFillsEmptyComposeMount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nats-tls")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := createNATSTLS(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, "api-key.pem")); err != nil {
		t.Fatal(err)
	}
	if err := createNATSTLS(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing TLS assets replaced: %v", err)
	}
}

func TestCreateNATSTLSRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "nats-tls")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := createNATSTLS(link); !errors.Is(err, os.ErrExist) {
		t.Fatalf("symlink accepted: %v", err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatal("symlink changed")
	}
}
