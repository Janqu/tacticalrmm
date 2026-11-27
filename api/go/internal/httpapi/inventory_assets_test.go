package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestInventoryAssetResponse(t *testing.T) {
	now := time.Now().UTC()
	row := map[string]any{"id": json.Number("7"), "site_id": json.Number("1"), "profile_id": json.Number("2"), "profile_name": "Profile", "profile_defaults": map[string]any{"owner": "default", "color": "red"}, "attributes": map[string]any{"owner": "local"}, "warranty_notified_for": "secret-internal",
		"agent_data": map[string]any{"agent_id": "abc", "hostname": "PC1", "plat": "linux", "wmi_detail": map[string]any{"make_model": "Dell", "serialnumber": "123"}, "offline_time": json.Number("5"), "overdue_time": json.Number("30"), "last_seen": now.Format(time.RFC3339Nano)}}
	result := inventoryAssetResponse(row, now)
	if _, ok := result["warranty_notified_for"]; ok {
		t.Fatal("internal column leaked")
	}
	if _, ok := result["agent_data"]; ok {
		t.Fatal("raw source leaked")
	}
	if result["agent"] != "abc" || result["agent_id"] != "abc" {
		t.Fatal("agent must be public ID")
	}
	effective := result["effective_attributes"].(map[string]any)
	if effective["owner"] != "local" || effective["color"] != "red" {
		t.Fatal("profile merge precedence incorrect")
	}
	detected := result["detected"].(map[string]any)
	if detected["status"] != "online" || detected["model"] != "Dell" || detected["serial"] != "123" {
		t.Fatalf("wrong detected: %v", detected)
	}
	delete(row, "agent_data")
	row["profile_id"] = nil
	result = inventoryAssetResponse(row, now)
	if _, ok := result["agent_id"]; ok {
		t.Fatal("absent agent must omit agent_id")
	}
	if _, ok := result["profile_name"]; ok {
		t.Fatal("absent profile must omit profile_name")
	}
	if len(result["detected"].(map[string]any)) != 0 {
		t.Fatal("unlinked asset has no detected data")
	}
}

func TestInventoryAssetSourceFilters(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: "host=inventory.invalid user=test dbname=test", PreferSimpleProtocol: true}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]string{
		"agent":  "a.agent_id IS NOT NULL",
		"snmp":   "a.snmp_device_id IS NOT NULL",
		"manual": "a.agent_id IS NULL AND a.snmp_device_id IS NULL",
	} {
		t.Run(source, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", func(c fiber.Ctx) error {
				query, invalid := inventoryAssetFilters(db.Table("qdt_inventory_asset a"), c)
				if invalid != "" {
					t.Fatalf("unexpected invalid filter %q", invalid)
				}
				sql := query.Find(&[]map[string]any{}).Statement.SQL.String()
				if !strings.Contains(sql, want) {
					t.Fatalf("query %q missing %q", sql, want)
				}
				return c.SendStatus(204)
			})
			res, err := app.Test(httptest.NewRequest("GET", "/?source="+source, nil))
			if err != nil || res.StatusCode != 204 {
				t.Fatalf("request: %v status %d", err, res.StatusCode)
			}
			res.Body.Close()
		})
	}
}

func TestInventoryAssetSourceFilterRejectsUnknown(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		_, invalid := inventoryAssetFilters(&gorm.DB{}, c)
		return c.SendString(invalid)
	})
	res, err := app.Test(httptest.NewRequest("GET", "/?source=unknown", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := make([]byte, 16)
	n, _ := res.Body.Read(buf)
	if string(buf[:n]) != "source" {
		t.Fatalf("invalid filter = %q", buf[:n])
	}
}
