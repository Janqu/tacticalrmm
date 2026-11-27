package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPNSSender(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	path := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QDT_APNS_KEY_FILE", path)
	t.Setenv("QDT_APNS_KEY_ID", "ABCDE12345")
	t.Setenv("QDT_APNS_TEAM_ID", "TEAM123456")
	t.Setenv("QDT_APNS_TOPIC", "computer.qdt.rmm")
	sender, err := newAPNSSender()
	if err != nil || sender == nil {
		t.Fatal("sender not configured", err)
	}
	token := strings.Repeat("ab", 32)
	reason := ""
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/device/"+token || r.Header.Get("apns-topic") != "computer.qdt.rmm" ||
			r.Header.Get("apns-push-type") != "alert" || !strings.HasPrefix(r.Header.Get("authorization"), "bearer ey") {
			t.Error("bad APNs request", r.URL.Path, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if reason != "" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"reason":"` + reason + `"}`))
		}
	}))
	defer server.Close()
	sender.url = server.URL + "/3/device/"
	if err := sender.send(context.Background(), token, "MCP-Freigabe", "x", map[string]string{"type": "mcp_flow_approval"}); err != nil {
		t.Fatal(err)
	}
	if got["type"] != "mcp_flow_approval" || got["gcm.message_id"] == nil || got["aps"] == nil {
		t.Fatal("payload missing deep link or alert", got)
	}
	first := sender.jwt
	reason = "InvalidProviderToken"
	var rejected *apnsError
	if err := sender.send(context.Background(), token, "t", "b", nil); !errors.As(err, &rejected) || rejected.Reason != reason || strings.Contains(err.Error(), token) {
		t.Fatal("rejection not reported safely", err)
	}
	if sender.jwt != "" || first == "" {
		t.Fatal("invalid provider token was not dropped")
	}
	if err := sender.send(context.Background(), "not-hex", "t", "b", nil); err == nil {
		t.Fatal("accepted malformed device token")
	}
	t.Setenv("QDT_APNS_KEY_ID", "bad")
	if _, err := newAPNSSender(); err == nil {
		t.Fatal("accepted malformed key id")
	}
}
