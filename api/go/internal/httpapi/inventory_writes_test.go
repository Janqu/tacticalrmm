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

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestInventoryWritesPostgres(t *testing.T) {
	if os.Getenv("TRMM_INVENTORY_WRITES_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_INVENTORY_WRITES_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	schema := fmt.Sprintf("inventory_writes_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(sql))).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	// Role permission columns the accounts.Role model writes.
	for _, f := range []string{"023_mdm", "030_usb_control", "045_mcp_permissions", "048_remote_permissions", "077_ticket_manager_role"} {
		m, err := os.ReadFile("../../migrations/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(string(m)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Status test',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Local',1,false,'{}')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: func(c fiber.Ctx, err error) error { t.Logf("handler error: %v", err); return s.handleError(c, err) }})

	app.Post("/enroll/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "test-installer", IsSuperuser: true}})
		return c.Next()
	}, s.enrollAgent)
	call := func(method, path, body, token string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Token "+token)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		result, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, result)
		}
		return result
	}
	type enrollment struct {
		PK    int64  `json:"pk"`
		Token string `json:"token"`
	}
	ids := []string{"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN", "ZYXWVUTSRQPONMLKJIHGFEDCBAabcdefghijklmn"}
	agents := make([]enrollment, 2)
	for i, id := range ids {
		input := enrollmentInput()
		input["agent_id"], _ = json.Marshal(id)
		body, _ := json.Marshal(input)
		if err := json.Unmarshal(call("POST", "/enroll/", string(body), "", 200), &agents[i]); err != nil {
			t.Fatal(err)
		}
		if agents[i].Token == "" || agents[i].PK == 0 {
			t.Fatal("enrollment credentials missing")
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	var actorID int64
	if err := tx.Table("accounts_user").Select("id").Where("username=?", ids[0]).Scan(&actorID).Error; err != nil {
		t.Fatal(err)
	}
	role := accounts.Role{Name: "Scoped inventory", CanManageSites: true, CanListSites: true}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)", role.ID)
	exec("INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(2,'Hidden',1,false,'{}')")
	app.Use(func(c fiber.Ctx) error {
		user := accounts.User{ID: actorID, Username: "inventory-tester", IsSuperuser: true}
		p := &accounts.Principal{User: user}
		switch c.Get("Authorization") {
		case "Token limited":
			p.User.IsSuperuser = false
			p.Role = &role
		case "Token readonly":
			p.User.IsSuperuser = false
			p.Role = &accounts.Role{CanListSites: true}
		case "Token installer":
			p.User.IsInstallerUser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	path := "/qdt_inventory/assets/"
	app.Post(path, inventoryWritePermission, s.inventoryWriteAsset)
	app.Add([]string{"PATCH", "PUT", "DELETE"}, path+":pk/", inventoryWritePermission, s.inventoryWriteAsset)
	app.Get(path+":pk/", inventoryReadPermission, s.inventoryAssetDetail)
	body := fmt.Sprintf(`{"site":1,"inventory_number":"INV-1","name":"Device","category":"computer","agent":%q,"attributes":{"Owner":"QDT"},"purchase_price":"123.45"}`, ids[0])
	call("POST", path, body, "readonly", 403)
	call("POST", path, body, "installer", 403)
	var asset map[string]any
	if err := json.Unmarshal(call("POST", path, body, "limited", 201), &asset); err != nil {
		t.Fatal(err)
	}
	id := int64(asset["id"].(float64))
	if id == 0 || asset["agent"] != ids[0] || asset["purchase_price"] != "123.45" {
		t.Fatalf("bad asset response: %+v", asset)
	}
	detail := fmt.Sprintf("%s%d/", path, id)
	call("GET", detail, "", "limited", 200)
	call("POST", path, body, "limited", 400)
	call("PATCH", detail, `{"name":"Stale"}`, "limited", 409)
	call("PATCH", detail, `{"expected_version":9,"name":"Stale"}`, "limited", 409)
	call("PATCH", detail, `{"expected_version":1,"site":2}`, "limited", 400)
	call("PATCH", detail, `{"expected_version":1,"site":2}`, "root", 400)
	call("PATCH", detail, `{"expected_version":1,"name":"Renamed","attributes":{"Owner":"Alice"}}`, "limited", 200)
	var count int64
	tx.Table("qdt_inventory_assetevent").Where("asset_id=?", id).Count(&count)
	if count != 2 {
		t.Fatal("missing asset audit events")
	}
	// Moving the linked agent out of scope hides the full asset for reads AND writes.
	exec("UPDATE agents_agent SET site_id=2 WHERE id=?", agents[0].PK)
	call("GET", detail, "", "limited", 404)
	call("PATCH", detail, `{"expected_version":2,"name":"Hidden"}`, "limited", 404)
	exec("UPDATE agents_agent SET site_id=1 WHERE id=?", agents[0].PK)
	// Rejected audit insertion must roll back the asset mutation/version too.
	exec("SET CONSTRAINTS ALL IMMEDIATE")
	exec("ALTER TABLE qdt_inventory_assetevent ADD CONSTRAINT reject_events CHECK(false) NOT VALID")
	call("PATCH", detail, `{"expected_version":2,"name":"Rollback"}`, "limited", 500)
	exec("ALTER TABLE qdt_inventory_assetevent DROP CONSTRAINT reject_events")
	if err := json.Unmarshal(call("GET", detail, "", "limited", 200), &asset); err != nil {
		t.Fatal(err)
	}
	if asset["version"] != float64(2) || asset["name"] != "Renamed" {
		t.Fatal("failed event did not roll back asset")
	}
	call("DELETE", detail, `{"expected_version":1}`, "limited", 409)
	exec("INSERT INTO qdt_inventory_assetattachment(asset_id,encrypted_name,encrypted_content,size,uploaded_at) VALUES(?,decode('aa','hex'),decode('bb','hex'),1,now())", id)
	call("DELETE", detail, `{"expected_version":2}`, "limited", 204)
	call("GET", detail, "", "limited", 404)
	tx.Table("qdt_inventory_assetevent").Where("asset_id=?", id).Count(&count)
	if count != 0 {
		t.Fatal("asset events not cleaned")
	}
	tx.Table("qdt_inventory_assetattachment").Where("asset_id=?", id).Count(&count)
	if count != 0 {
		t.Fatal("attachments not cleaned")
	}
	tx.Table("logs_auditlog").Where("object_type='inventory' AND action='delete'").Count(&count)
	if count != 1 {
		t.Fatal("durable deletion audit missing")
	}
}

func TestInventoryWriteValidation(t *testing.T) {
	base := map[string]json.RawMessage{"site": json.RawMessage("1"), "name": json.RawMessage(`"Device"`), "inventory_number": json.RawMessage(`"INV"`)}
	for key, value := range map[string]string{"purchase_price": `"-1"`, "purchase_date": `"2026-02-30"`, "attributes": `{"key":42}`, "documentation_url": `"javascript:alert(1)"`, "category": `"invalid"`, "state": `"invalid"`, "name": `null`} {
		input := map[string]json.RawMessage{}
		for k, v := range base {
			input[k] = v
		}
		input[key] = json.RawMessage(value)
		if _, err := inventoryAssetValues(input, nil, true); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
	}
}
