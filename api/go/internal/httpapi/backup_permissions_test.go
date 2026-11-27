package httpapi

import (
	"encoding/json"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestBackupRestorePermission(t *testing.T) {
	for _, tc := range []struct {
		role accounts.Role
		want int
	}{
		{accounts.Role{}, 403}, {accounts.Role{CanManageSites: true}, 403}, {accounts.Role{CanRunScripts: true, CanUseMesh: true, CanUpdateAgents: true}, 403}, {accounts.Role{CanRestoreBackups: true}, 204}, {accounts.Role{IsSuperuser: true}, 204},
	} {
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error { c.Locals("principal", &accounts.Principal{Role: &tc.role}); return c.Next() })
		app.Post("/", require("can_restore_backups"), func(c fiber.Ctx) error { return c.SendStatus(204) })
		res, err := app.Test(httptest.NewRequest("POST", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("%+v: %d", tc.role, res.StatusCode)
		}
	}
}

func TestBackupOperationAuditPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "restore-operator"}, Role: &accounts.Role{CanRestoreBackups: true}})
		return c.Next()
	})
	calls := 0
	app.Post("/profiles/:pk/key/", require("can_restore_backups"), s.auditBackupOperation, func(c fiber.Ctx) error {
		calls++
		c.Locals("backup_audit_target", "resolved-device")
		return c.JSON(fiber.Map{"package": "SECRET_RESPONSE"})
	})
	req := httptest.NewRequest("POST", "/profiles/7/key/", strings.NewReader(`{"operation":"export","target_agent":"recovery-device","password":"SECRET_PASSWORD","package":"SECRET_INPUT"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || calls != 1 {
		t.Fatalf("%d calls %d", res.StatusCode, calls)
	}
	var rows []map[string]any
	if err := db.Table("logs_auditlog").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if len(rows) != 2 || strings.Contains(string(raw), "SECRET_") || !strings.Contains(string(raw), "resolved-device") || !strings.Contains(string(raw), "restore-operator") {
		t.Fatalf("unsafe or missing audit: %s", raw)
	}
	if err := db.Exec("DROP TABLE logs_auditlog").Error; err != nil {
		t.Fatal(err)
	}
	res, err = app.Test(httptest.NewRequest("POST", "/profiles/7/key/", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode < 500 || calls != 1 {
		t.Fatal("operation executed without intent audit")
	}
}

func TestBackupPermissionMigrationPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, query := range []string{`ALTER TABLE accounts_role DROP COLUMN can_restore_backups`, `INSERT INTO accounts_role(id,name,can_manage_sites) VALUES(1,'manager',true),(2,'reader',false)`} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("../../deploy/backup-restore-permission.sql")
	if err != nil {
		t.Fatal(err)
	}
	apply := func() {
		t.Helper()
		if err := db.Exec(string(migration)).Error; err != nil {
			t.Fatal(err)
		}
	}
	apply()
	var allowed []int64
	if err := db.Table("accounts_role").Where("can_restore_backups").Pluck("id", &allowed).Error; err != nil {
		t.Fatal(err)
	}
	if len(allowed) != 1 || allowed[0] != 1 {
		t.Fatal(allowed)
	}
	if err := db.Exec("UPDATE accounts_role SET can_restore_backups=false WHERE id=1").Error; err != nil {
		t.Fatal(err)
	}
	apply()
	var count int64
	if err := db.Table("accounts_role").Where("can_restore_backups").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("migration regranted permission: %d %v", count, err)
	}
}

func TestBackupRoutesDenySiteManagerPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, query := range []string{
		`INSERT INTO accounts_role(id,name,can_manage_sites,is_superuser) VALUES(7,'Sites only',true,false)`,
		`INSERT INTO accounts_user(id,username,role_id,is_active,is_superuser,is_staff,is_installer_user) VALUES(7,'sites-only',7,true,false,false,false)`,
		`INSERT INTO accounts_apikey(id,user_id,key) VALUES(7,7,'sha256:'||encode(sha256(convert_to('sites-only-test','UTF8')),'hex'))`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	app := New(db, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	for _, path := range []string{"/qdt_backup/runs/1/restore/", "/qdt_backup/runs/1/verify/", "/qdt_backup/runs/1/inspect/", "/qdt_backup/restores/1/cancel/", "/qdt_backup/profiles/1/key/", "/qdt_backup/recovery-agents/"} {
		method := "POST"
		if strings.Contains(path, "recovery-agents") {
			method = "GET"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.Header.Set("X-API-KEY", "sites-only-test")
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
}
