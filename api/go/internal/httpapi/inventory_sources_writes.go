package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerInventorySourceWrites(app *fiber.App) {
	app.Post("/qdt_inventory/from-agent/:agentid/", s.authenticate, inventoryWritePermission, s.inventoryFromAgent)
	app.Post("/qdt_inventory/from-snmp/:pk<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.inventoryFromSNMP)
	app.Post("/qdt_inventory/import/", s.authenticate, inventoryWritePermission, s.inventoryImportSources)
}

func (s *Server) inventoryFromAgent(c fiber.Ctx) error {
	return s.inventoryFromSource(c, "agent", c.Params("agentid"))
}
func (s *Server) inventoryFromSNMP(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	return s.inventoryFromSource(c, "snmp_device", id)
}

func inventorySource(tx *gorm.DB, c fiber.Ctx, kind string, key any) (map[string]any, error) {
	table, column, model := "agents_agent", "agent_id", "Agent"
	if kind == "snmp_device" {
		table, column, model = "qdt_snmp_snmpdevice", "id", "SnmpDevice"
	}
	sites := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
	var source struct{ ID int64 }
	if err := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).Where(column+"=? AND site_id IN (?)", key, sites).Take(&source).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fiber.NewError(404, "No "+model+" matches the given query.")
		}
		return nil, err
	}
	return readRow(tx, table, source.ID, false)
}

func sourceAssetNumber(kind string, source map[string]any) string {
	prefix := "PC-"
	if kind == "snmp_device" {
		prefix = "SNMP-"
	}
	return prefix + fmt.Sprint(source["id"])
}

func createSourceAsset(tx *gorm.DB, c fiber.Ctx, kind string, source map[string]any) (map[string]any, error) {
	number := sourceAssetNumber(kind, source)
	var duplicate int64
	if err := tx.Table("qdt_inventory_asset").Where("inventory_number=?", number).Count(&duplicate).Error; err != nil {
		return nil, err
	}
	if duplicate > 0 {
		return nil, validationError{"inventory_number": {"asset with this inventory number already exists."}}
	}
	if err := tx.Table("qdt_inventory_asset").Where(kind+"_id=?", source["id"]).Count(&duplicate).Error; err != nil {
		return nil, err
	}
	if duplicate > 0 {
		return nil, validationError{kind: {"asset with this " + strings.ReplaceAll(kind, "_", " ") + " already exists."}}
	}
	category, name, serial, link := "computer", source["hostname"], any(""), source["agent_id"]
	if kind == "agent" {
		if source["monitoring_type"] == "server" {
			category = "server"
		}
		serial = serialNumber(checkResultText(source["plat"]), source["wmi_detail"])
	} else {
		name, serial, link = source["name"], source["serial"], source["id"]
		category = map[string]string{"printer": "printer", "ups": "ups", "nas": "nas", "server": "server", "switch": "network", "firewall": "network"}[checkResultText(source["device_type"])]
		if category == "" {
			category = "other"
		}
	}
	if serial == nil {
		serial = ""
	}
	input := map[string]json.RawMessage{}
	for key, value := range map[string]any{"site": source["site_id"], kind: link, "inventory_number": number, "name": name, "category": category, "serial_number": serial} {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		input[key] = raw
	}
	output, err := saveInventoryAsset(tx, c, input, nil, 0, true)
	if err != nil {
		return nil, err
	}
	// Match AssetSerializer's public writable field names in the creation event.
	changes := map[string]any{}
	for _, key := range strings.Fields("site profile agent snmp_device inventory_number name category state manufacturer model_name serial_number location assigned_to supplier purchase_date purchase_price warranty_until maintenance_due documentation_url notes attributes") {
		if output[key] != nil {
			changes[key] = map[string]any{"before": nil, "after": output[key]}
		}
	}
	raw, err := json.Marshal(changes)
	if err != nil {
		return nil, err
	}
	if err := tx.Table("qdt_inventory_assetevent").Where("asset_id=?", output["id"]).Update("changes", gorm.Expr("?::jsonb", string(raw))).Error; err != nil {
		return nil, err
	}
	return output, nil
}

func sourceWriteError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "23") {
		return validationError{"non_field_errors": {"Inventarnummer, Quellenzuordnung oder Profilname ist bereits vergeben."}}
	}
	return err
}

func (s *Server) inventoryFromSource(c fiber.Ctx, kind string, key any) error {
	var output map[string]any
	created := false
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		source, err := inventorySource(tx, c, kind, key)
		if err != nil {
			return err
		}
		var ids []int64
		if err := inventoryVisibleAssets(tx, c).Where("a."+kind+"_id=?", source["id"]).Order("a.inventory_number,a.id").Limit(1).Pluck("a.id", &ids).Error; err != nil {
			return err
		}
		if len(ids) > 0 {
			output, err = inventorySavedAsset(tx, c, ids[0])
		} else {
			created = true
			output, err = createSourceAsset(tx, c, kind, source)
		}
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return sourceWriteError(err)
	}
	if created {
		c.Status(201)
	}
	return c.JSON(output)
}

func (s *Server) inventoryImportSources(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	id, problems := positiveIntegerField(input["site"])
	if len(problems) == 1 && problems[0] == "Ensure this value is greater than or equal to 0." {
		problems[0] = "Ensure this value is greater than or equal to 1."
	}
	if len(problems) > 0 {
		return c.Status(400).JSON(problems)
	}
	if id < 1 {
		return c.Status(400).JSON([]string{"Ensure this value is greater than or equal to 1."})
	}
	db := s.DB.WithContext(c.Context())
	var visible int64
	if err := clientSiteScope(db.Table("clients_site x"), c, false, false).Where("x.id=?", id).Count(&visible).Error; err != nil {
		return err
	}
	if visible == 0 {
		return fiber.NewError(404, "No Site matches the given query.")
	}
	created, existing := 0, 0
	conflicts := []string{}
	for _, kind := range []string{"agent", "snmp_device"} {
		table, order := "agents_agent", "id"
		if kind == "snmp_device" {
			table, order = "qdt_snmp_snmpdevice", "name,id"
		}
		var sources []struct {
			ID      int64
			AgentID string
		}
		if err := db.Table(table).Where("site_id=?", id).Order(order).Find(&sources).Error; err != nil {
			return err
		}
		for _, row := range sources {
			var key any = row.ID
			if kind == "agent" {
				key = row.AgentID
			}
			number := ""
			linked := false
			err := db.Transaction(func(tx *gorm.DB) error {
				source, err := inventorySource(tx, c, kind, key)
				if err != nil {
					return err
				}
				if int64(checkResultInt(source["site_id"])) != id {
					return fiber.NewError(404, "Source moved.")
				}
				number = sourceAssetNumber(kind, source)
				var count int64
				if err := tx.Table("qdt_inventory_asset").Where(kind+"_id=?", row.ID).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					linked = true
					return nil
				}
				_, err = createSourceAsset(tx, c, kind, source)
				return err
			})
			if err != nil {
				var validation validationError
				if errors.As(sourceWriteError(err), &validation) {
					conflicts = append(conflicts, number)
					continue
				}
				return err
			}
			if linked {
				existing++
			} else {
				created++
			}
		}
	}
	return c.JSON(fiber.Map{"created": created, "already_linked": existing, "conflicts": conflicts})
}
