package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDashboardRoutesRejectAnonymous(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{Origins: []string{"https://rmm.example.test"}})
	for _, path := range []string{"/core/dashinfo/", "/ws/dashinfo/"} {
		response, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 401 {
			t.Fatalf("%s: got %d", path, response.StatusCode)
		}
	}
}

func TestDashboardLiveExposesOnlyStreamAndHealth(t *testing.T) {
	app := NewDashboardLive(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	for path, want := range map[string]int{"/healthz": 200, "/ws/dashinfo/": 401, "/core/dashinfo/": 404, "/agents/": 404} {
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d, want %d", path, res.StatusCode, want)
		}
	}
}

func TestDashboardCertificateDays(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "api.example.test"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(49 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TLS_CERT_FILE", path)
	if got := dashboardCertDays(now); got == nil || *got != 2 {
		t.Fatalf("valid certificate days: %v", got)
	}
	if got := dashboardCertDays(now.Add(50 * time.Hour)); got == nil || *got != -1 {
		t.Fatalf("expired certificate must round down: %v", got)
	}
	t.Setenv("TLS_CERT_FILE", filepath.Join(t.TempDir(), "missing"))
	if dashboardCertDays(now) != nil {
		t.Fatal("unknown certificate expiry must not be fabricated")
	}
}

type dashboardLicenseTransport func(*http.Request) (*http.Response, error)

func (f dashboardLicenseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDashboardLicenseUsesAPIHostname(t *testing.T) {
	server := &Server{AgentAPIURL: "https://api.q-dt.de:443/", Login: LoginConfig{CookieDomain: ".q-dt.de"}}
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		called := false
		client := &http.Client{Transport: dashboardLicenseTransport(func(request *http.Request) (*http.Response, error) {
			called = true
			if request.Method != "POST" || request.URL.String() != "https://agents.tacticalrmm.com/api/v2/checktoken" {
				t.Fatal("license verifier changed")
			}
			var body map[string]string
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["api"] != "api.q-dt.de" || body["token"] != "local-fixture-token" || len(body) != 2 {
				t.Fatal("incorrect verification payload")
			}
			if request.Header.Get("Content-Type") != "application/json" {
				t.Fatal("incorrect content type")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
		})}
		expired, err := server.checkDashboardCodeSignToken(context.Background(), "local-fixture-token", client)
		if err != nil || !called || expired != (status == http.StatusUnauthorized) {
			t.Fatalf("status=%d expired=%v error=%v", status, expired, err)
		}
	}
	server.AgentAPIURL = ""
	if _, err := server.checkDashboardCodeSignToken(context.Background(), "local-fixture-token", nil); err == nil {
		t.Fatal("cookie domain used as API fallback")
	}
}
