package httpapi

import (
	"fmt"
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
	"gorm.io/gorm/logger"
)

// Role create and edit write every Role column; each migration that adds a role
// permission must keep both working (production once broke on a missing column).
func TestRoleWritesWithAllPermissionColumnsPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SERVICE_DESK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	exec := func(q string) {
		t.Helper()
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("role_columns_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	for _, file := range []string{"001_mesh_sync", "023_mdm", "030_usb_control", "045_mcp_permissions", "048_remote_permissions", "077_ticket_manager_role", "109_device_message_permission",
		"051_service_desk", "055_service_desk_portal", "122_asset_notes", "123_asset_credentials", "124_portal_tags"} {
		sql, err := os.ReadFile("../../migrations/" + file + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(strings.NewReplacer("BEGIN;", "", "COMMIT;", "").Replace(string(sql)))
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "admin", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/roles/", s.addRole)
	app.Put("/roles/:pk/", s.mutateRole)
	send := func(method, path, body string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s %s: %v %v", method, path, res.StatusCode, err)
		}
	}
	flags := []string{"can_view_customer_private_notes", "can_view_device_credentials"}
	on := []string{`"name":"Neue Rechte"`}
	for _, flag := range flags {
		on = append(on, `"`+flag+`":true`)
	}
	send("POST", "/roles/", "{"+strings.Join(on, ",")+"}")
	var role accounts.Role
	if err := tx.Where("name=?", "Neue Rechte").Take(&role).Error; err != nil || !role.CanViewCustomerPrivateNotes || !role.CanViewDeviceCredentials {
		t.Fatalf("created role: %+v %v", role, err)
	}
	send("PUT", fmt.Sprintf("/roles/%d/", role.ID), `{"name":"Neue Rechte","can_view_customer_private_notes":false,"can_view_device_credentials":false}`)
	if err := tx.Where("id=?", role.ID).Take(&role).Error; err != nil || role.CanViewCustomerPrivateNotes || role.CanViewDeviceCredentials {
		t.Fatalf("edited role: %+v %v", role, err)
	}
}
