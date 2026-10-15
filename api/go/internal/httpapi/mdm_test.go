package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMDMRequiresAuthentication(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerMDM(app)
	for _, route := range []string{"GET /mdm/android/setup/", "POST /mdm/android/setup/", "GET /mdm/android/enterprises/", "GET /mdm/android/policies/", "GET /mdm/options/", "GET /mdm/devices/", "GET /mdm/events/", "POST /mdm/devices/", "PUT /mdm/devices/1/", "DELETE /mdm/devices/1/", "POST /mdm/android/connections/", "POST /mdm/devices/1/enroll/", "POST /mdm/devices/1/sync/", "POST /mdm/devices/1/revoke-enrollment/"} {
		method, path, _ := strings.Cut(route, " ")
		res, err := app.Test(httptest.NewRequest(method, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%s: %d", route, res.StatusCode)
		}
	}
}

func TestMDMInput(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"site_id":1,"platform":"android","name":" Phone ","serial_number":""}`, true},
		{`{"site_id":1,"platform":"ipados","name":"iPad"}`, true},
		{`{"site_id":1,"platform":"ios","name":"iPhone","state":"managed"}`, false},
		{`{"site_id":1,"platform":"windows","name":"Phone"}`, false},
		{`{"site_id":1,"platform":"ios","name":"  "}`, false},
		{`{"site_id":1,"platform":"ios","name":42}`, false},
		{`{"site_id":1,"platform":"ios","name":null}`, false},
		{`{"site_id":1,"platform":"ios","name":"Phone","serial_number":null}`, false},
		{`{"site_id":1,"platform":"ios","name":"bad\u0000value"}`, false},
		{`{"site_id":1.5,"platform":"ios","name":"Phone"}`, false},
		{`{"site_id":0,"platform":"ios","name":"Phone"}`, false},
	} {
		var input map[string]json.RawMessage
		if err := json.Unmarshal([]byte(tc.body), &input); err != nil {
			t.Fatal(err)
		}
		row, err := mdmInput(input, MDMDevice{})
		if (err == nil) != tc.valid {
			t.Fatalf("%s: %v", tc.body, err)
		}
		if tc.valid && (row.State != "planned" || row.Name != strings.TrimSpace(row.Name)) {
			t.Fatalf("invalid state: %+v", row)
		}
	}
}

// Uses a rollback-only schema in the existing disposable test PostgreSQL instance.
func TestMDMPostgres(t *testing.T) {
	if os.Getenv("TRMM_MDM_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_MDM_TEST_POSTGRES=1 for disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("mdm_test_%d", time.Now().UnixNano())
	baseline, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.ReplaceAll(string(baseline), "public", schema))
	exec("SET LOCAL search_path TO " + schema)
	migration, err := os.ReadFile("../../migrations/023_mdm.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(string(migration)) // Upgrade is repeatable.
	androidMigration, err := os.ReadFile("../../migrations/024_mdm_android.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(androidMigration))
	exec(string(androidMigration))
	revocationMigration, err := os.ReadFile("../../migrations/025_mdm_token_revocation.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(revocationMigration))
	exec(string(revocationMigration))
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Customer A',false,'{}'),(2,'Customer B',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'A',1,false,'{}'),(2,'B',2,false,'{}'),(3,'A restricted',1,false,'{}')`)
	role := accounts.Role{Name: "MDM A", CanViewMDM: true, CanManageMDM: true}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)", role.ID)
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{Username: "mdm-tester"}, Role: &role}
		switch c.Get("X-Test-Role") {
		case "admin":
			p.User.IsSuperuser = true
		case "reader":
			r := role
			r.CanManageMDM = false
			p.Role = &r
		case "none":
			p.Role = &accounts.Role{}
		case "installer":
			p.User.IsInstallerUser = true
			p.User.IsSuperuser = true
		case "agent":
			id := int64(1)
			p.User.AgentID = &id
			p.User.IsSuperuser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/mdm/options/", mdmReadPermission, s.mdmOptions)
	app.Get("/mdm/devices/", mdmReadPermission, s.mdmDevices)
	app.Get("/mdm/events/", mdmReadPermission, s.mdmEvents)
	app.Post("/mdm/devices/", mdmWritePermission, s.mdmSaveDevice)
	app.Put("/mdm/devices/:pk/", mdmWritePermission, s.mdmSaveDevice)
	app.Delete("/mdm/devices/:pk/", mdmWritePermission, s.mdmDeleteDevice)
	app.Post("/mdm/android/connections/", mdmWritePermission, s.mdmConnectAndroid)
	app.Post("/mdm/devices/:pk/enroll/", mdmWritePermission, s.mdmEnrollAndroid)
	app.Post("/mdm/devices/:pk/sync/", mdmWritePermission, s.mdmSyncAndroid)
	app.Post("/mdm/devices/:pk/revoke-enrollment/", mdmWritePermission, s.mdmRevokeAndroidEnrollment)
	app.Delete("/clients/sites/:pk/", s.deleteSite)
	app.Delete("/clients/:pk/", s.deleteClient)
	call := func(method, path, body, access string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Role", access)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): got %d want %d: %s", method, path, access, res.StatusCode, want, data)
		}
		return data
	}
	base := "/mdm/devices/"
	body := `{"site_id":1,"name":"Phone A","platform":"android","serial_number":"serial-A"}`
	for _, access := range []string{"none", "installer", "agent"} {
		for _, path := range []string{base, "/mdm/options/", "/mdm/events/"} {
			call("GET", path, "", access, 403)
		}
		call("POST", base, body, access, 403)
	}
	call("POST", base, body, "reader", 403)
	call("POST", base, strings.Replace(body, `"site_id":1`, `"site_id":2`, 1), "", 404)
	call("POST", base, strings.Replace(body, `"site_id":1`, `"site_id":3`, 1), "", 404)
	var a, b MDMDevice
	if err := json.Unmarshal(call("POST", base, body, "", 201), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(call("POST", base, `{"site_id":2,"name":"SECRET B","platform":"ios"}`, "admin", 201), &b); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{base, "/mdm/events/"} {
		data := call("GET", fmt.Sprintf("%s?device=%d", endpoint, a.ID), "", "reader", 200)
		if !strings.Contains(string(data), `"count":1`) || !strings.Contains(string(data), "Phone A") {
			t.Fatalf("device filter missing own record: %s", data)
		}
		for _, filter := range []string{fmt.Sprintf("device=%d", b.ID), fmt.Sprintf("device=%d&client=2", a.ID), fmt.Sprintf("device=%d&site=3", a.ID)} {
			if data := call("GET", endpoint+"?"+filter, "", "reader", 200); !strings.Contains(string(data), `"count":0`) {
				t.Fatalf("device filter bypassed scope: %s", data)
			}
		}
		for _, invalid := range []string{"0", "-1", "abc", "1.5", "9223372036854775808"} {
			call("GET", endpoint+"?device="+invalid, "", "reader", 400)
		}
	}
	var listed struct {
		Results []mdmDeviceView `json:"results"`
	}
	if err := json.Unmarshal(call("GET", base, "", "", 200), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Results) != 1 || listed.Results[0].ID != a.ID || listed.Results[0].Name != "Phone A" || listed.Results[0].ClientName != "Customer A" || listed.Results[0].State != "planned" {
		t.Fatalf("device projection: %+v", listed.Results)
	}
	for _, path := range []string{base, "/mdm/events/", "/mdm/options/"} {
		data := call("GET", path, "", "reader", 200)
		if strings.Contains(string(data), "SECRET B") || strings.Contains(string(data), "Customer B") || strings.Contains(string(data), "A restricted") {
			t.Fatalf("scope leak: %s", data)
		}
	}
	for _, path := range []string{base + "?client=2", base + "?site=3", base + "?client=2&site=1", "/mdm/events/?client=2"} {
		if data := call("GET", path, "", "", 200); !strings.Contains(string(data), `"count":0`) {
			t.Fatalf("filter scope leak: %s", data)
		}
	}
	call("GET", base+"?site=bad", "", "", 400)
	call("GET", base+"?page=-1", "", "", 400)
	other := fmt.Sprintf("%s%d/", base, b.ID)
	call("PUT", other, `{"site_id":2,"name":"Hacked","platform":"ios","version":1}`, "", 404)
	call("DELETE", other+"?version=1", "", "", 404)
	path := fmt.Sprintf("%s%d/", base, a.ID)
	call("DELETE", "/clients/sites/1/", "{}", "admin", 409)
	call("DELETE", "/clients/1/", "{}", "admin", 409)
	update := `{"site_id":1,"name":"Renamed","platform":"android","version":1,"serial_number":""}`
	call("PUT", path, update, "reader", 403)
	call("PUT", path, strings.Replace(update, `"site_id":1`, `"site_id":2`, 1), "admin", 400)
	call("PUT", path, strings.Replace(update, `"version":1`, `"version":0`, 1), "", 409)
	call("PUT", path, update, "", 200)
	call("PUT", path, update, "", 409)
	updated := strings.Replace(update, `"version":1`, `"version":2`, 1)
	call("PUT", path, updated, "", 200) // No-op leaves version and audit count unchanged.
	var history struct {
		Count   int64 `json:"count"`
		Results []struct {
			Before MDMDevice `json:"before_value"`
			After  MDMDevice `json:"after_value"`
		} `json:"results"`
	}
	if err := json.Unmarshal(call("GET", "/mdm/events/", "", "", 200), &history); err != nil {
		t.Fatal(err)
	}
	if history.Count != 2 || len(history.Results) != 2 || history.Results[0].Before.Name != "Phone A" || history.Results[0].After.Name != "Renamed" || history.Results[0].After.SerialNumber != "" {
		t.Fatalf("audit snapshots: %+v", history)
	}
	// Simulate audit storage failure: device mutation must roll back as well.
	exec("ALTER TABLE qdt_mdm_event ADD CONSTRAINT test_reject_events CHECK (action <> 'modify') NOT VALID")
	call("PUT", path, strings.Replace(updated, "Renamed", "Lost update", 1), "", 500)
	exec("ALTER TABLE qdt_mdm_event DROP CONSTRAINT test_reject_events")
	if data := call("GET", base, "", "", 200); strings.Contains(string(data), "Lost update") {
		t.Fatalf("audit failure committed device: %s", data)
	}
	call("DELETE", path+"?version=1", "", "", 409)
	call("DELETE", path+"?version=2", "", "reader", 403)
	call("DELETE", path+"?version=2", "", "", 204)
	if data := call("GET", fmt.Sprintf("/mdm/events/?device=%d", a.ID), "", "reader", 200); !strings.Contains(string(data), `"count":3`) {
		t.Fatalf("deleted device history not addressable: %s", data)
	}
	call("DELETE", "/clients/sites/1/", "{}", "admin", 409) // Retained audit still protects the site.
	if data := call("GET", base, "", "", 200); !strings.Contains(string(data), `"count":0`) {
		t.Fatalf("delete: %s", data)
	}
	if data := call("GET", "/mdm/events/", "", "", 200); !strings.Contains(string(data), `"count":3`) || !strings.Contains(string(data), `"action":"delete"`) {
		t.Fatalf("delete audit: %s", data)
	}
	if data := call("GET", "/mdm/events/?site=2", "", "", 200); strings.Contains(string(data), "SECRET B") {
		t.Fatal("deleted device's audit leaked")
	}
	testMDMAndroidLifecycle(t, tx, s, call)
	exec(string(androidMigration)) // Replay with persisted revocation events.
	exec(string(revocationMigration))
	var global int64
	if err := tx.Table("logs_auditlog").Count(&global).Error; err != nil || global != 0 {
		t.Fatalf("MDM audit must not enter unscoped legacy log: %d %v", global, err)
	}
}
