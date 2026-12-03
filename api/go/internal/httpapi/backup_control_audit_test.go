package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestBackupControlAuditPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "operator-x"}})
		return c.Next()
	})
	calls := 0
	app.Post("/sites/:site_id/tokens/", s.auditBackupControl("recovery-token-issue"), func(c fiber.Ctx) error {
		calls++
		c.Locals("backup_control_token", "token-id")
		return c.JSON(fiber.Map{"token": "SECRET_TOKEN"})
	})
	send := func() int {
		res, err := app.Test(httptest.NewRequest("POST", "/sites/11/tokens/", strings.NewReader(`{"password":"SECRET_PASSWORD"}`)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := send(); code != 200 || calls != 1 {
		t.Fatal(code, calls)
	}
	var rows []map[string]any
	if err := db.Table("logs_auditlog").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if len(rows) != 2 || strings.Contains(string(raw), "SECRET_") || !strings.Contains(string(raw), "operator-x") || !strings.Contains(string(raw), "token-id") {
		t.Fatalf("unsafe or missing audit: %s", raw)
	}
	if err := db.Exec("DROP TABLE logs_auditlog").Error; err != nil {
		t.Fatal(err)
	}
	if code := send(); code < 500 || calls != 1 {
		t.Fatal("executed without intent audit", code, calls)
	}
}

func TestBackupControlRoutesDenySiteManagerPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, query := range []string{
		`ALTER TABLE accounts_apikey ALTER COLUMN key TYPE varchar(255)`, // digests are longer than the initial column
		`INSERT INTO accounts_role(id,name,can_manage_sites,can_edit_core_settings,is_superuser) VALUES(7,'Sites only',true,true,false)`,
		`INSERT INTO accounts_user(id,username,role_id,is_active,is_superuser,is_staff,is_installer_user) VALUES(7,'sites-only',7,true,false,false,false)`,
		`INSERT INTO accounts_apikey(id,user_id,key) VALUES(7,7,'sha256:'||encode(sha256(convert_to('sites-only-test','UTF8')),'hex'))`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	app := New(db, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	const id = "00000000-0000-0000-0000-000000000001/"
	for _, route := range []string{"POST runs/1/recovery/", "POST runs/1/recovery-key/", "POST runs/1/browse/", "POST runs/1/search/", "POST profiles/" + id + "key/", "GET recovery-tokens/", "POST recovery-tokens/", "DELETE recovery-tokens/" + id} {
		method, path, _ := strings.Cut(route, " ")
		req := httptest.NewRequest(method, "/qdt_backup/control/sites/1/"+path, strings.NewReader(`{}`))
		req.Header.Set("X-API-KEY", "sites-only-test")
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("%s: %d", route, res.StatusCode)
		}
	}
}
