package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSNMPWriteValidation(t *testing.T) {
	for _, body := range []string{`{"name":"test","ip":"--bad","site":1}`, `{"name":"test","ip":"127.0.0.1","site":1,"community":"{{global.secret}}"}`, `{"name":"test","ip":"127.0.0.1","site":1,"port":65536}`, `{"name":"test","ip":"127.0.0.1","site":1,"matrix_channels":[1,1]}`} {
		var input map[string]json.RawMessage
		json.Unmarshal([]byte(body), &input)
		if _, _, _, err := parseSNMPWrite(input, true); err == nil {
			t.Fatalf("accepted bad input: %s", body)
		}
	}
	updates, _, _, err := parseSNMPWrite(map[string]json.RawMessage{"community": json.RawMessage(`"••••abcd"`)}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := updates["community"]; ok {
		t.Fatal("masked community overwritten")
	}
	for _, tc := range []struct {
		threshold bool
		body      string
		valid     bool
	}{
		{false, `{"pages":{"oid":"1.3.6.1","scale":0.5}}`, true}, {false, `{"pages":{"oid":"--bad"}}`, false}, {false, `{"pages":{"oid":"1.3","scale":true}}`, false}, {false, `{"pages":{"oid":"1.3","scale":1e999}}`, false},
		{true, `{"toner":{"warning":20,"error":10}}`, true}, {true, `{"toner":{"warning":10,"error":20}}`, false}, {true, `{"cpu":{"warning":80,"error":90,"direction":"above"}}`, true}, {true, `{"cpu":{"error":null}}`, false},
	} {
		if err := validateSNMPMetrics(json.RawMessage(tc.body), tc.threshold); (err == nil) != tc.valid {
			t.Fatalf("metric validation %s: %v", tc.body, err)
		}
	}
}

func TestSNMPWritesPostgres(t *testing.T) {
	if os.Getenv("TRMM_SNMP_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_SNMP_TEST_POSTGRES=1 for isolated local test DB")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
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
	schema := fmt.Sprintf("snmp_write_test_%d", time.Now().UnixNano())
	data, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(strings.ReplaceAll(string(data), "public", schema)).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Test',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Allowed',1,false,'{}'),(2,'Denied',1,false,'{}')`,
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	role := accounts.Role{ID: 7, Name: "SNMP test", CanListSites: true, CanManageSites: true}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,1)").Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx}
	p := &accounts.Principal{User: accounts.User{Username: "test"}, Role: &role}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	app.Post("/devices/", require("can_manage_sites"), s.saveSNMPDevice)
	app.Put("/devices/:pk/", require("can_manage_sites"), s.saveSNMPDevice)
	app.Get("/devices/:pk/", require("can_list_sites"), s.getSNMPDevice)
	app.Delete("/devices/:pk/", require("can_manage_sites"), s.deleteSNMPDevice)
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, res.StatusCode, want, out)
		}
		if strings.Contains(string(out), "sensitive-community") {
			t.Fatal("community leaked")
		}
		return out
	}
	body := call("POST", "/devices/", `{"site":1,"name":"Switch","device_type":"switch","ip":"192.0.2.1","community":"sensitive-community","thresholds":{"cpu":{"warning":80,"error":90,"direction":"above"}},"matrix_channels":[]}`, 200)
	var device snmpDeviceRow
	if err := json.Unmarshal(body, &device); err != nil {
		t.Fatal(err)
	}
	if device.ID == 0 || device.Site != 1 {
		t.Fatalf("invalid created device: %#v", device)
	}
	path := fmt.Sprintf("/devices/%d/", device.ID)
	call("GET", path, "", 200)
	call("PUT", path, `{"site":2}`, 403)
	call("PUT", path, `{"probe_agent":999}`, 403)
	p.Role.CanRunScripts = true
	call("PUT", path, `{"probe_agent":999}`, 404)
	p.Role.CanRunScripts = false
	p.User.IsInstallerUser = true
	call("GET", path, "", 403)
	call("PUT", path, `{"name":"denied installer"}`, 403)
	p.User.IsInstallerUser = false

	masked, _ := json.Marshal(map[string]any{"name": "Updated", "community": device.Community, "description": nil})
	call("PUT", path, string(masked), 200)
	var stored string
	if err := tx.Table("qdt_snmp_snmpdevice").Select("community").Where("id=?", device.ID).Scan(&stored).Error; err != nil || stored != "sensitive-community" {
		t.Fatal("community not preserved")
	}
	call("PUT", path, `{"name":"must roll back","matrix_channels":[999]}`, 400)
	var name string
	tx.Table("qdt_snmp_snmpdevice").Select("name").Where("id=?", device.ID).Scan(&name)
	if name != "Updated" {
		t.Fatal("invalid channel changed device")
	}
	p.Role = &accounts.Role{ID: 8, CanListSites: true, CanManageSites: true}
	if err := tx.Create(p.Role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(8,2)").Error; err != nil {
		t.Fatal(err)
	}
	call("GET", path, "", 404)
	call("PUT", path, `{"name":"hidden"}`, 404)
	call("DELETE", path, "", 404)
	p.Role = &role
	call("DELETE", path, "", 200)
	call("GET", path, "", 404)
}
