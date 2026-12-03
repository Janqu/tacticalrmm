package httpapi

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/fernet/fernet-go"
	"github.com/gofiber/fiber/v3"
)

func backupControlTestKey(t *testing.T) *Server {
	t.Helper()
	var key fernet.Key
	if err := key.Generate(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte(key.Encode()), 0600); err != nil {
		t.Fatal(err)
	}
	return &Server{BackupControlKeyFile: file}
}
func TestBackupControlOriginAndSecretBinding(t *testing.T) {
	for _, raw := range []string{"http://example.test", "https://u:p@example.test", "https://example.test/x", "https://example.test/?", "https://example.test/#x"} {
		if _, err := backupControlOrigin(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	origin, err := backupControlOrigin("https://EXAMPLE.test:443/")
	if err != nil || origin != "https://example.test" {
		t.Fatalf("%s %v", origin, err)
	}
	s := backupControlTestKey(t)
	row := backupControlConnection{SiteID: 11, BaseURL: origin, Tenant: "customer"}
	row.TokenCipher, err = s.backupControlEncrypt(row, "secret-value")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row.TokenCipher, "secret-value") {
		t.Fatal("plaintext persisted")
	}
	if token, err := s.backupControlDecrypt(row); err != nil || token != "secret-value" {
		t.Fatal("decrypt", err)
	}
	changed := row
	changed.SiteID++
	if _, err = s.backupControlDecrypt(changed); err == nil {
		t.Fatal("site replay accepted")
	}
	changed = row
	changed.Tenant = "other"
	if _, err = s.backupControlDecrypt(changed); err == nil {
		t.Fatal("tenant replay accepted")
	}
	changed = row
	changed.BaseURL = "https://other.test"
	if _, err = s.backupControlDecrypt(changed); err == nil {
		t.Fatal("origin replay accepted")
	}
	raw, _ := json.Marshal(row)
	if strings.Contains(string(raw), row.TokenCipher) {
		t.Fatal("cipher returned")
	}
}

func TestBackupControlAgentRequiresBoundPrincipal(t *testing.T) {
	s := &Server{}
	for _, bound := range []bool{false, true} {
		app := fiber.New()
		app.Post("/claim/", func(c fiber.Ctx) error {
			if bound {
				c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{})
			}
			return s.backupControlAgentCallback(c)
		})
		res, err := app.Test(httptest.NewRequest("POST", "/claim/", strings.NewReader(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345"}`)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 404 {
			t.Fatalf("unboundprincipal %d", res.StatusCode)
		}
	}
}

func TestBackupControlTransportIdentityAndRedaction(t *testing.T) {
	tenant, role := "tenant-a", "operator"
	mode := "identity"
	hits := 0
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Authorization") != "Bearer credential" {
			t.Error("missing bearer")
		}
		switch mode {
		case "identity":
			json.NewEncoder(w).Encode(map[string]string{"tenant": tenant, "role": role})
		case "redirect":
			http.Redirect(w, r, "/leak", 302)
		case "error":
			http.Error(w, "credential secret debug", 500)
		case "large":
			io.WriteString(w, strings.Repeat("x", 1048577))
		}
	}))
	defer upstream.Close()
	s := backupControlTestKey(t)
	row := backupControlConnection{SiteID: 11, BaseURL: upstream.URL, Tenant: "tenant-a", CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	var err error
	row.TokenCipher, err = s.backupControlEncrypt(row, "credential")
	if err != nil {
		t.Fatal(err)
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		t.Fatal(err)
	}
	defer client.client.CloseIdleConnections()
	if err = client.identity(context.Background()); err != nil {
		t.Fatal(err)
	}
	tenant = "tenant-b"
	if err = client.identity(context.Background()); err == nil {
		t.Fatal("wrong tenant accepted")
	}
	tenant = "tenant-a"
	role = "reader"
	if err = client.identity(context.Background()); err == nil {
		t.Fatal("reader accepted")
	}
	for _, m := range []string{"redirect", "error", "large"} {
		mode = m
		before := hits
		err = client.call(context.Background(), "GET", "/v1/identity", "", nil, new(any))
		if err == nil || strings.Contains(err.Error(), "credential") {
			t.Fatalf("%s error %v", m, err)
		}
		if hits != before+1 {
			t.Fatal("redirect followed")
		}
	}
}

func TestBackupControlPostgresScopeAndSave(t *testing.T) {
	db := healthReportTestDB(t)
	migration, err := os.ReadFile("../../migrations/094_backup_control.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	s := backupControlTestKey(t)
	s.DB = db
	p := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanEditCoreSettings: true}}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	app.Put("/sites/:site_id/connection/", require("can_edit_core_settings"), s.backupControlConnectionPut)
	app.Get("/sites/:site_id/connection/", require("can_edit_core_settings"), s.backupControlConnectionGet)
	request := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, e := app.Test(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, raw)
		}
		return string(raw)
	}
	payload := `{"name":"Backup","base_url":"https://control.test","tenant":"customer","enabled":true,"token":"secret-value","version":0,"ca_pem":""}`
	request("PUT", "/sites/12/connection/", payload, 404)
	result := request("PUT", "/sites/11/connection/", payload, 200)
	if strings.Contains(result, "secret-value") {
		t.Fatal("secret response")
	}
	request("PUT", "/sites/11/connection/", payload, 409)
	request("PUT", "/sites/11/connection/", `{"name":"Backup","base_url":"https://other.test","tenant":"customer","enabled":true,"token":"","version":1}`, 400)
	request("PUT", "/sites/11/connection/", `{"name":"Backup","base_url":"https://control.test","tenant":"customer","enabled":false,"token":"","version":1}`, 200)
	request("GET", "/sites/12/connection/", "", 404)
	p.Role.CanEditCoreSettings = false
	request("GET", "/sites/11/connection/", "", 403)
}

func TestBackupControlPostgresOperationIsolation(t *testing.T) {
	db := healthReportTestDB(t)
	migration, err := os.ReadFile("../../migrations/094_backup_control.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	s := backupControlTestKey(t)
	s.DB = db
	identityTenant := "customer"
	calls, dataCalls := 0, 0
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/v1/identity" {
			json.NewEncoder(w).Encode(map[string]string{"tenant": identityTenant, "role": "operator"})
			return
		}
		dataCalls++
		switch r.URL.Path {
		case "/v1/profiles":
			json.NewEncoder(w).Encode([]backupControlProfile{{ID: "visible", AgentID: "agent-visible"}, {ID: "hidden", AgentID: "agent-hidden"}})
		case "/v1/runs/1":
			json.NewEncoder(w).Encode(backupControlRun{ID: 1, AgentID: "agent-hidden", ProfileSnapshot: backupControlProfile{AgentID: "agent-hidden"}})
		default:
			json.NewEncoder(w).Encode(backupControlProfile{ID: "00000000-0000-0000-0000-000000000001", AgentID: "agent-hidden"})
		}
	}))
	defer upstream.Close()
	row := backupControlConnection{SiteID: 11, Name: "Test", BaseURL: upstream.URL, Tenant: "customer", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	row.TokenCipher, err = s.backupControlEncrypt(row, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	p := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanListSites: true, CanManageSites: true}}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	app.Get("/sites/:site_id/profiles/", backupControlReadPermission, s.backupControlOperation)
	app.Get("/sites/:site_id/profiles/:profile_id/schedule/", backupControlReadPermission, s.backupControlOperation)
	app.Post("/sites/:site_id/profiles/:profile_id/runs/", require("can_manage_sites"), s.backupControlOperation)
	app.Post("/sites/:site_id/runs/:run_id/cancel/", require("can_manage_sites"), s.backupControlOperation)
	request := func(method, path string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Idempotency-Key", "test")
		res, e := app.Test(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s: %d %s", path, res.StatusCode, raw)
		}
		return string(raw)
	}
	request("GET", "/sites/12/profiles/", 404)
	if calls != 0 {
		t.Fatal("hidden site contacted upstream")
	}
	raw := request("GET", "/sites/11/profiles/", 200)
	if strings.Contains(raw, "hidden") || !strings.Contains(raw, "visible") {
		t.Fatal("profile filtering", raw)
	}
	identityTenant = "wrong"
	before := dataCalls
	request("GET", "/sites/11/profiles/", 502)
	if dataCalls != before {
		t.Fatal("wrong identity accessed data")
	}
	identityTenant = "customer"
	for _, item := range []struct{ method, path string }{{"GET", "/sites/11/profiles/00000000-0000-0000-0000-000000000001/schedule/"}, {"POST", "/sites/11/profiles/00000000-0000-0000-0000-000000000001/runs/"}, {"POST", "/sites/11/runs/1/cancel/"}} {
		before = dataCalls
		request(item.method, item.path, 404)
		if dataCalls != before+1 {
			t.Fatal("foreign operation forwarded")
		}
	}
	p.Role.CanManageSites = false
	before = calls
	request("POST", "/sites/11/runs/1/cancel/", 403)
	if calls != before {
		t.Fatal("reader forwarded mutation")
	}
}

func TestBackupControlPostgresAgentBridge(t *testing.T) {
	db := healthReportTestDB(t)
	migration, err := os.ReadFile("../../migrations/094_backup_control.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	s := backupControlTestKey(t)
	s.DB = db
	lastPath := ""
	empty := false
	recoveryJobs := false
	localCopyRecovery := false
	lastManifest := ""
	requestPath := "/claim/"
	responseRaw := ""
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/identity" {
			io.WriteString(w, `{"tenant":"customer","role":"operator"}`)
			return
		}
		lastPath = r.URL.Path
		var claim struct {
			RecoveryJobs      bool   `json:"recovery_jobs"`
			LocalCopyRecovery bool   `json:"local_copy_recovery"`
			ManifestSHA256    string `json:"manifest_sha256"`
		}
		if err := json.NewDecoder(r.Body).Decode(&claim); err != nil {
			t.Error(err)
		}
		recoveryJobs = claim.RecoveryJobs
		localCopyRecovery = claim.LocalCopyRecovery
		lastManifest = claim.ManifestSHA256
		if empty {
			w.WriteHeader(204)
			return
		}
		json.NewEncoder(w).Encode(backupControlRun{LocalManifestSHA256: lastManifest, ID: 1, AgentID: "agent-visible", ProfileSnapshot: backupControlProfile{AgentID: "agent-visible"}})
	}))
	defer upstream.Close()
	row := backupControlConnection{SiteID: 11, Name: "Test", BaseURL: upstream.URL, Tenant: "customer", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	row.TokenCipher, err = s.backupControlEncrypt(row, "operator-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	agentID := int64(21)
	app := fiber.New()
	app.Post("/claim/", func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	}, s.backupControlAgentCallback)
	app.Post("/runs/:run_id/local-commit/", func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	}, s.backupControlAgentCallback)
	request := func(body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", requestPath, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		res, e := app.Test(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		responseRaw = string(raw)
		if res.StatusCode != want {
			t.Fatalf("%d %s", res.StatusCode, raw)
		}
		if strings.Contains(string(raw), "operator-secret") {
			t.Fatal("operator secret exposed")
		}
	}
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345"}`, 200)
	if lastPath != "/v1/operator/agents/agent-visible/claim" {
		t.Fatal(lastPath)
	}
	if recoveryJobs || localCopyRecovery {
		t.Fatal("old agent opted into recovery")
	}
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345","recovery_jobs":true,"local_copy_recovery":true}`, 200)
	if !recoveryJobs || !localCopyRecovery {
		t.Fatal("recovery capability not forwarded")
	}
	lastPath = ""
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345","agent_id":"agent-hidden"}`, 400)
	if lastPath != "" {
		t.Fatal("body selected agent")
	}
	requestPath = "/runs/1/local-commit/"
	proof := strings.Repeat("a", 64)
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345","manifest_sha256":"`+proof+`"}`, 200)
	if lastPath != "/v1/operator/agents/agent-visible/runs/1/local-commit" || lastManifest != proof || !strings.Contains(responseRaw, proof) {
		t.Fatal("local commit proof was not forwarded")
	}
	lastPath = ""
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345","manifest_sha256":"`+strings.Repeat("A", 64)+`"}`, 400)
	if lastPath != "" {
		t.Fatal("invalid commit reached controller")
	}
	requestPath = "/claim/"
	empty = true
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345"}`, 204)
	agentID = 22
	lastPath = ""
	request(`{"lease_token":"abcdefghijklmnopqrstuvwxyz012345"}`, 404)
	if lastPath != "" {
		t.Fatal("other site used saved credential")
	}
}
