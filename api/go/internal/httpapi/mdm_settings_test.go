package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestMDMSettings(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	raw, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "mdm-test", "client_email": "test@example.test", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))})
	account, err := parseGoogleServiceAccount(raw, "https://www.googleapis.com/auth/androidmanagement")
	if err != nil {
		t.Fatal(err)
	}
	status := 403
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/enterprises" || r.URL.Query().Get("projectId") != "mdm-test" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("unexpected verification request")
		}
		w.WriteHeader(status)
		fmt.Fprint(w, `{"enterprises":[]}`)
	}))
	defer mock.Close()
	account.client, account.accessToken, account.expires = mock.Client(), "test", time.Now().Add(time.Hour)
	client := &AndroidClient{account: account, baseURL: mock.URL + "/"}
	dir := filepath.Join(t.TempDir(), "settings")
	settings, err := NewAndroidSettings(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = settings.install(context.Background(), raw, client); err == nil {
		t.Fatal("unverified credentials accepted")
	}
	if _, err = os.Stat(settings.path); !os.IsNotExist(err) || settings.client.Load() != nil {
		t.Fatal("failed verification persisted credentials")
	}
	status = 200
	if err = settings.install(context.Background(), raw, client); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(settings.path)
	if info.Mode().Perm() != 0600 {
		t.Fatal("credentials permissions")
	}
	if err = settings.install(context.Background(), []byte("replacement"), client); err == nil {
		t.Fatal("credentials overwritten")
	}
	saved, _ := os.ReadFile(settings.path)
	if string(saved) != string(raw) {
		t.Fatal("saved credentials changed")
	}
	reloaded, err := NewAndroidSettings(dir, nil)
	if err != nil || reloaded.client.Load() == nil {
		t.Fatal("saved setup did not survive restart", err)
	}
	if _, err = NewAndroidSettings(dir, client); err == nil {
		t.Fatal("conflicting legacy credentials accepted")
	}
	server := &Server{AndroidSettings: reloaded, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: server.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{IsSuperuser: c.Get("X-Test-Role") == "admin"}, Role: &accounts.Role{CanManageMDM: true}}
		if c.Get("X-Test-Role") == "installer" {
			p.User.IsSuperuser = true
			p.User.IsInstallerUser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.All("/setup", mdmWritePermission, server.mdmAndroidSetup)
	app.Get("/choices", mdmWritePermission, server.mdmAndroidChoices)
	for _, test := range []struct {
		method, path, role string
		want               int
	}{{"GET", "/setup", "admin", 200}, {"POST", "/setup", "admin", 409}, {"GET", "/setup", "manager", 403}, {"POST", "/setup", "manager", 403}, {"GET", "/setup", "installer", 403}, {"GET", "/choices", "manager", 403}} {
		req := httptest.NewRequest(test.method, test.path, strings.NewReader(string(raw)))
		req.Header.Set("X-Test-Role", test.role)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != test.want {
			t.Fatalf("%s %s %s: %d", test.method, test.path, test.role, res.StatusCode)
		}
		if strings.Contains(string(body), "PRIVATE") || strings.Contains(string(body), "test@example.test") || strings.Contains(string(body), dir) {
			t.Fatal("secret leaked")
		}
	}
	unsafe := filepath.Join(t.TempDir(), "unsafe")
	_ = os.Mkdir(unsafe, 0755)
	if _, err = NewAndroidSettings(unsafe, nil); err == nil {
		t.Fatal("unsafe directory accepted")
	}
	symlinkDir := filepath.Join(t.TempDir(), "links")
	_ = os.Mkdir(symlinkDir, 0700)
	_ = os.Symlink(settings.path, filepath.Join(symlinkDir, "android.json"))
	if _, err = NewAndroidSettings(symlinkDir, nil); err == nil {
		t.Fatal("credential symlink accepted")
	}
}

func TestMDMGoogleChoices(t *testing.T) {
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("choice lookup wrote to Google")
		}
		switch r.URL.Path {
		case "/enterprises":
			if r.URL.Query().Get("projectId") != "test" {
				t.Error("missing project scope")
			}
			if r.URL.Query().Get("pageToken") == "page2" {
				fmt.Fprint(w, `{"enterprises":[{"name":"enterprises/b","enterpriseDisplayName":"Customer B"}]}`)
			} else {
				fmt.Fprint(w, `{"enterprises":[{"name":"enterprises/a","enterpriseDisplayName":"Customer A","secret":"hidden"}],"nextPageToken":"page2"}`)
			}
		case "/enterprises/a/policies":
			fmt.Fprint(w, `{"policies":[{"name":"enterprises/a/policies/default","wifiSecret":"hidden"}]}`)
		case "/enterprises/b/policies":
			fmt.Fprint(w, `{"policies":[{"name":"enterprises/a/policies/foreign"}]}`)
		}
	}))
	defer mock.Close()
	client := &AndroidClient{baseURL: mock.URL + "/", account: &googleServiceAccount{client: mock.Client(), project: "test", accessToken: "test", expires: time.Now().Add(time.Hour)}}
	choices, err := client.choices(context.Background(), "", false)
	if err != nil || len(choices) != 2 || choices[1].Label != "Customer B" {
		t.Fatal("enterprise pagination", choices, err)
	}
	choices, err = client.choices(context.Background(), "enterprises/a", true)
	if err != nil || len(choices) != 1 || choices[0].Label != "default" {
		t.Fatal("policy choices", choices, err)
	}
	encoded, _ := json.Marshal(choices)
	if strings.Contains(string(encoded), "hidden") {
		t.Fatal("policy data leaked")
	}
	if _, err = client.choices(context.Background(), "enterprises/b", true); err == nil {
		t.Fatal("foreign policy accepted")
	}
}
