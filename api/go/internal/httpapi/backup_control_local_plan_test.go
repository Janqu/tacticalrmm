package httpapi

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestBackupControlLocalPlanRequiresHeaderAuthentication(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerBackupControl(app)
	for _, method := range []string{"GET", "PUT"} {
		req := httptest.NewRequest(method, "/qdt_backup/control/sites/11/profiles/00000000-0000-0000-0000-000000000001/local-plan/", strings.NewReader(`{}`))
		req.Header.Set("Cookie", "sessionid=untrusted; csrftoken=untrusted")
		req.Header.Set("X-CSRFToken", "untrusted")
		req.Header.Set("Origin", "https://other.example")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal("cookie-only cross-origin request authenticated", res.StatusCode)
		}
	}
}

func TestBackupControlLocalPlanValidationAndProjection(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	calls := 0
	responseID, reportID := id, id
	status := 200
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/profiles/"+id+"/local-plan" || r.Header.Get("Authorization") != "Bearer private-token" {
			t.Error("wrong management target")
		}
		if r.Method == "PUT" {
			var input map[string]any
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["expected_revision"] != float64(2) || len(input) != 5 {
				t.Error("CAS or input changed")
			}
		}
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"profile_id": responseID, "settings": map[string]any{"revision": 3}, "report": map[string]any{"profile_id": reportID, "revision": 2, "error": "private-token", "lease_token": "must-not-return"}, "token": "must-not-return"})
	}))
	defer upstream.Close()
	client := &backupControlClient{client: upstream.Client(), origin: upstream.URL, token: "private-token"}
	profile := backupControlProfile{ID: id, StorageMode: "online"}
	app := fiber.New()
	app.All("/local-plan", func(c fiber.Ctx) error { return backupControlLocalPlan(c, client, profile, id) })
	request := func(method, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/local-plan", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		res, err := app.Test(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("status=%d expected=%d body=%s", res.StatusCode, want, raw)
		}
		return string(raw)
	}
	valid := `{"expected_revision":2,"enabled":true,"destination_path":"/mnt/backup","interval_seconds":60,"upload_after_local":true}`
	for _, input := range []string{strings.Replace(valid, ":60", ":59", 1), strings.Replace(valid, "/mnt/backup", "relative", 1), strings.Replace(valid, "/mnt/backup", "/mnt/../backup", 1), strings.Replace(valid, `"expected_revision":2`, `"expected_revision":-1`, 1), strings.TrimSuffix(valid, "}") + `,"agent_id":"other"}`, valid + `{}`} {
		request("PUT", input, 400)
	}
	for _, field := range []string{"expected_revision", "enabled", "destination_path", "interval_seconds", "upload_after_local"} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(valid), &fields); err != nil {
			t.Fatal(err)
		}
		delete(fields, field)
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		request("PUT", string(raw), 400)
		fields[field] = json.RawMessage("null")
		raw, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		request("PUT", string(raw), 400)
	}
	if calls != 0 {
		t.Fatal("invalid input forwarded")
	}
	for _, method := range []string{"GET", "PUT"} {
		raw := request(method, valid, 200)
		if strings.Contains(raw, "private-token") || strings.Contains(raw, "must-not-return") || strings.Contains(raw, "lease_token") {
			t.Fatal("private upstream diagnostics returned")
		}
	}
	status = 409
	request("PUT", valid, 409)
	status, responseID = 200, "other"
	request("GET", "", 502)
	responseID, reportID = id, "other"
	request("GET", "", 502)
	profile.StorageMode = "local"
	before := calls
	request("GET", "", 409)
	if calls != before {
		t.Fatal("local controller profile forwarded")
	}
}

func TestBackupControlLocalPlanPostgresScope(t *testing.T) {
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
	const id = "00000000-0000-0000-0000-000000000001"
	agent, tenant, calls, planCalls := "agent-visible", "customer", 0, 0
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/v1/identity":
			json.NewEncoder(w).Encode(map[string]string{"tenant": tenant, "role": "operator"})
		case "/v1/profiles/" + id:
			json.NewEncoder(w).Encode(backupControlProfile{ID: id, AgentID: agent, StorageMode: "online"})
		default:
			planCalls++
			json.NewEncoder(w).Encode(backupControlLocalPlanState{ProfileID: id})
		}
	}))
	defer upstream.Close()
	row := backupControlConnection{SiteID: 11, Name: "Test", BaseURL: upstream.URL, Tenant: "customer", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	row.TokenCipher, err = s.backupControlEncrypt(row, "private-token")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	principal := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanListSites: true, CanManageSites: true}}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", principal); return c.Next() })
	app.Get("/sites/:site_id/profiles/:profile_id/local-plan/", backupControlReadPermission, s.backupControlOperation)
	app.Put("/sites/:site_id/profiles/:profile_id/local-plan/", require("can_manage_sites"), s.backupControlOperation)
	request := func(method, site string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/sites/"+site+"/profiles/"+id+"/local-plan/", strings.NewReader(`{"expected_revision":0,"enabled":false,"destination_path":"/mnt/backup","interval_seconds":60,"upload_after_local":false}`))
		res, err := app.Test(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			raw, _ := io.ReadAll(res.Body)
			t.Fatalf("%s %s status=%d expected=%d body=%s", method, site, res.StatusCode, want, raw)
		}
	}
	request("GET", "12", 404)
	if calls != 0 {
		t.Fatal("hidden site contacted")
	}
	request("GET", "11", 200)
	request("PUT", "11", 200)
	if s.NATS != nil || planCalls != 2 {
		t.Fatal("unexpected standalone dispatch")
	}
	principal.Role.CanManageSites = false
	before := calls
	request("PUT", "11", 403)
	if calls != before {
		t.Fatal("reader mutation forwarded")
	}
	agent = "agent-hidden"
	before = planCalls
	request("GET", "11", 404)
	if planCalls != before {
		t.Fatal("foreign agent accessed")
	}
	agent, tenant = "agent-visible", "wrong"
	request("GET", "11", 502)
	if planCalls != before {
		t.Fatal("wrong tenant accessed")
	}
}
