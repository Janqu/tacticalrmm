package httpapi

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPushTransport(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	credentials := map[string]string{"type": "service_account", "project_id": "test-project", "private_key_id": "key-1", "client_email": "test@test-project.iam.gserviceaccount.com", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": "https://oauth2.googleapis.com/token"}
	raw, err := json.Marshal(credentials)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	sender, err := NewPushSender(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", sender, sender), "PRIVATE") {
		t.Fatal("secret formatting")
	}
	var mu sync.Mutex
	mode := "ok"
	expectedScope := "https://www.googleapis.com/auth/firebase.messaging"
	oauthCalls := 0
	sendCalls := 0
	var gotData map[string]string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			oauthCalls++
			if r.Method != "POST" || r.ParseForm() != nil || r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
				t.Error("invalid OAuth request")
				w.WriteHeader(400)
				return
			}
			parts := strings.Split(r.Form.Get("assertion"), ".")
			if len(parts) != 3 {
				t.Error("invalid JWT")
				w.WriteHeader(400)
				return
			}
			signature, err := base64.RawURLEncoding.DecodeString(parts[2])
			if err != nil {
				t.Error(err)
			}
			sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], signature); err != nil {
				t.Error(err)
			}
			encoded, err := base64.RawURLEncoding.DecodeString(parts[1])
			if err != nil {
				t.Error(err)
			}
			var claims map[string]any
			if err := json.Unmarshal(encoded, &claims); err != nil {
				t.Error(err)
			}
			if claims["iss"] != credentials["client_email"] || claims["scope"] != expectedScope || claims["aud"] != sender.tokenURL || claims["exp"].(float64)-claims["iat"].(float64) != 3600 {
				t.Errorf("JWT claims invalid")
			}
			fmt.Fprint(w, `{"access_token":"mock-bearer","expires_in":3600,"token_type":"Bearer"}`)
			return
		}
		sendCalls++
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer mock-bearer" {
			t.Error("invalid send headers")
		}
		var payload struct {
			Message struct {
				Token        string
				Notification struct{ Title, Body string }
				Data         map[string]string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Message.Token != "device-token" || payload.Message.Notification.Title != "Warning alert" || payload.Message.Notification.Body != "Client / Site / host\nÜberlastet" {
			t.Error("FCM payload mismatch")
		}
		gotData = payload.Message.Data
		switch mode {
		case "ok":
			fmt.Fprint(w, `{"name":"projects/test-project/messages/1"}`)
		case "unregistered":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`)
		case "404":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"status":"NOT_FOUND"}}`)
		case "429":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
		case "503":
			w.Header().Set("Retry-After", time.Now().Add(3*time.Minute).UTC().Format(http.TimeFormat))
			w.WriteHeader(503)
		case "500":
			w.WriteHeader(500)
		case "401":
			w.WriteHeader(401)
		case "redirect":
			w.Header().Set("Location", "/redirected")
			w.WriteHeader(307)
		case "malformed":
			fmt.Fprint(w, `{}`)
		}
	}))
	defer server.Close()
	sender.client = server.Client()
	sender.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	sender.tokenURL = server.URL + "/token"
	sender.sendURL = server.URL + "/messages"
	send := func() error {
		return sender.Send(context.Background(), "device-token", "Warning alert", "Client / Site / host\nÜberlastet")
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if oauthCalls != 1 || sendCalls != 2 {
		t.Fatal("OAuth cache unused", oauthCalls, sendCalls)
	}
	if gotData != nil {
		t.Fatal("plain alert sent data keys", gotData)
	}
	if err := sender.SendData(context.Background(), "device-token", "Warning alert", "Client / Site / host\nÜberlastet", map[string]string{"type": "mcp_flow_approval"}); err != nil || gotData["type"] != "mcp_flow_approval" {
		t.Fatal("deep-link data missing", err, gotData)
	}
	for _, tc := range []struct {
		mode        string
		dead, retry bool
	}{{"unregistered", true, false}, {"404", false, false}, {"429", false, true}, {"503", false, true}, {"500", false, false}, {"401", false, true}, {"redirect", false, false}} {
		mu.Lock()
		mode = tc.mode
		mu.Unlock()
		var rejection *PushDeliveryError
		if err := send(); !errors.As(err, &rejection) || rejection.Unregistered != tc.dead || (rejection.RetryAfter > 0) != tc.retry {
			t.Fatalf("%s bad rejection %v", tc.mode, err)
		}
	}
	mu.Lock()
	mode = "malformed"
	mu.Unlock()
	if err := send(); err == nil {
		t.Fatal("accepted malformed success")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	err = sender.Send(cancelled, "device-token", "title", "body")
	if err == nil || strings.Contains(err.Error(), "device-token") {
		t.Fatal("request cancellation leaked token", err)
	}
	android, err := NewAndroidClient(path)
	if err != nil || android == nil {
		t.Fatal("Android credential load failed", err)
	}
	if android.baseURL != "https://androidmanagement.googleapis.com/v1/" {
		t.Fatal("unexpected Android endpoint")
	}
	mu.Lock()
	expectedScope = "https://www.googleapis.com/auth/androidmanagement"
	mu.Unlock()
	android.account.client, android.account.tokenURL = server.Client(), server.URL+"/token"
	if _, err := android.account.oauthToken(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPushCredentialsDisabledAndInvalid(t *testing.T) {
	if client, err := NewAndroidClient(""); client != nil || err != nil {
		t.Fatal("blank Android config must disable connector")
	}
	if client, err := NewAndroidClient(filepath.Join(t.TempDir(), "absent.json")); client != nil || err == nil {
		t.Fatal("configured missing Android credentials must fail closed")
	}
	for _, path := range []string{"", filepath.Join(t.TempDir(), "absent.json")} {
		sender, err := NewPushSender(path)
		if err != nil || sender != nil {
			t.Fatal("missing credentials enabled push")
		}
	}
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte(`{"private_key":"DO-NOT-LOG"}`), 0600); err != nil {
		t.Fatal(err)
	}
	sender, err := NewPushSender(path)
	if sender != nil || err == nil || strings.Contains(err.Error(), "DO-NOT-LOG") {
		t.Fatal("invalid credentials not rejected safely")
	}
}
