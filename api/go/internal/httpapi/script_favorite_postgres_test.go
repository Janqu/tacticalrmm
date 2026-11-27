package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestScriptFavoritePostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SCRIPT_FAVORITE_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_SCRIPT_FAVORITE_TEST_POSTGRES to a disposable PostgreSQL DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	for _, statement := range []string{
		`CREATE TEMP TABLE scripts_script (id bigint PRIMARY KEY, name text, script_type text, favorite bool, script_body text, category text)`,
		`CREATE TEMP TABLE alerts_alerttemplate (action_id bigint, action_type text, resolved_action_id bigint, resolved_action_type text)`,
		`CREATE TEMP TABLE logs_auditlog (id bigserial PRIMARY KEY, username text, agent text, agent_id text, entry_time timestamptz, action text, object_type text, before_value jsonb, after_value jsonb, message text, debug_info jsonb)`,
		`INSERT INTO scripts_script VALUES (7, 'Service health', 'userdefined', false, 'original', 'Maintenance')`,
		`INSERT INTO alerts_alerttemplate (action_id, action_type) VALUES (7, 'server')`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Put("/scripts/:pk/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{
			User: accounts.User{Username: "script-editor"},
			Role: &accounts.Role{CanManageScripts: true},
		})
		return c.Next()
	}, require("can_manage_scripts"), s.writeScript)
	put := func(body string, expected int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/scripts/7/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != expected {
			t.Fatalf("PUT %s returned %d, wanted %d", body, res.StatusCode, expected)
		}
	}
	assertStored := func(favorite bool) {
		t.Helper()
		var row struct {
			Favorite   bool
			ScriptBody string
			Category   string
		}
		if err := tx.Table("scripts_script").Where("id = 7").Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		if row.Favorite != favorite || row.ScriptBody != "original" || row.Category != "Maintenance" {
			t.Fatalf("favorite or untouched script metadata changed: %#v", row)
		}
	}
	put(`{"favorite":true}`, 200)
	assertStored(true)
	put(`{"favorite":false,"script_body":"different"}`, 403)
	put(`{"favorite":"false"}`, 403)
	assertStored(true)
	put(`{"favorite":false}`, 200)
	assertStored(false)
}
