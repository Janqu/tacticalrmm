package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSIEMSiteMuteLifecyclePostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SIEM_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_SIEM_TEST_POSTGRES to a disposable local PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	migration, err := os.ReadFile("../../migrations/081_siem_site_mutes.sql")
	if err != nil {
		t.Fatal(err)
	}
	nonce := time.Now().UnixNano()
	for _, statement := range []string{
		fmt.Sprintf("CREATE SCHEMA siem_mute_%d", nonce),
		fmt.Sprintf("SET LOCAL search_path TO siem_mute_%d", nonce),
		`CREATE TABLE clients_site(id bigint PRIMARY KEY, client_id bigint)`,
		`CREATE TABLE accounts_user(id bigint PRIMARY KEY)`,
		`CREATE TABLE agents_agent(id bigint PRIMARY KEY, site_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites(role_id bigint, site_id bigint)`,
		`CREATE TABLE accounts_role_can_view_clients(role_id bigint, client_id bigint)`,
		`CREATE TABLE go_siem_alert(id bigint PRIMARY KEY, site_id bigint, agent_id bigint, vector text,
			direction text, destination_ip text, destination_port int)`,
		`INSERT INTO clients_site VALUES (21, 110), (22, 120)`,
		`INSERT INTO accounts_user VALUES (1), (2), (3)`,
		`INSERT INTO agents_agent VALUES (111, 21), (222, 22)`,
		`INSERT INTO accounts_role_can_view_sites VALUES (1, 21), (2, 22), (3, 21)`,
		`INSERT INTO go_siem_alert VALUES
			(55, 21, 111, 'outbound_sensitive_service', 'outbound', '192.0.2.8', 445),
			(56, 22, 222, 'outbound_sensitive_service', 'outbound', '192.0.2.8', 445),
			(57, 21, 111, 'outbound_beacon', 'outbound', '192.0.2.8', 445)`,
		string(migration),
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		var id int64 = 1
		switch c.Get("X-Test-Role") {
		case "other-site":
			id = 2
		case "viewer":
			id = 3
		}
		user := accounts.User{ID: id}
		if c.Get("X-Test-Role") == "agent" {
			user.AgentID = &id
		}
		c.Locals("principal", &accounts.Principal{
			User: user, Role: &accounts.Role{ID: id, CanListAlerts: true, CanManageAlerts: id != 3},
		})
		return c.Next()
	})
	app.Post("/alerts/siem/:pk/mute/", s.createSIEMSiteMute)
	app.Get("/alerts/siem/mutes/", s.listSIEMSiteMutes)
	app.Delete("/alerts/siem/mutes/:pk/", s.deleteSIEMSiteMute)
	app.Get("/visible/", func(c fiber.Ctx) error {
		query := tx.Table("go_siem_alert e").
			Joins("JOIN agents_agent a ON a.id=e.agent_id JOIN clients_site s ON s.id=e.site_id AND s.id=a.site_id")
		var ids []int64
		if err := s.excludeSIEMExceptions(agentScope(query, c), c).Order("e.id").Pluck("e.id", &ids).Error; err != nil {
			return err
		}
		return c.JSON(ids)
	})
	request := func(method, path, role string, status int, decoded any) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-Test-Role", role)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("%s %s as %q returned %d, expected %d", method, path, role, resp.StatusCode, status)
		}
		if decoded != nil && json.NewDecoder(resp.Body).Decode(decoded) != nil {
			t.Fatalf("%s %s returned an invalid JSON response", method, path)
		}
	}
	request("POST", "/alerts/siem/55/mute/", "other-site", 404, nil)
	request("POST", "/alerts/siem/55/mute/", "viewer", 403, nil)
	request("POST", "/alerts/siem/55/mute/", "agent", 403, nil)
	var created, repeated map[string]int64
	request("POST", "/alerts/siem/55/mute/", "", 200, &created)
	request("POST", "/alerts/siem/55/mute/", "", 200, &repeated)
	if created["mute_id"] != 1 || repeated["mute_id"] != created["mute_id"] {
		t.Fatalf("mute creation should be idempotent: %v %v", created, repeated)
	}
	var ids []int64
	request("GET", "/visible/", "", 200, &ids)
	if !slices.Equal(ids, []int64{57}) {
		t.Fatalf("mute should spare the other vector: %v", ids)
	}
	request("GET", "/visible/?include_muted=true", "", 200, &ids)
	if !slices.Equal(ids, []int64{55, 57}) {
		t.Fatalf("muted evidence should remain available: %v", ids)
	}
	request("GET", "/visible/", "other-site", 200, &ids)
	if !slices.Equal(ids, []int64{56}) {
		t.Fatalf("the same destination at a different site was affected: %v", ids)
	}
	request("DELETE", "/alerts/siem/mutes/1/", "other-site", 404, nil)
	request("DELETE", "/alerts/siem/mutes/1/", "", 204, nil)
	request("GET", "/visible/", "", 200, &ids)
	if !slices.Equal(ids, []int64{55, 57}) {
		t.Fatalf("removing the mute should restore both alerts: %v", ids)
	}
}
