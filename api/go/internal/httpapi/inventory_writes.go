package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerInventoryWrites(app *fiber.App) {
	path := "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/"
	app.Post("/qdt_inventory/assets/", s.authenticate, inventoryWritePermission, s.inventoryWriteAsset)
	app.Add([]string{fiber.MethodPatch, fiber.MethodPut, fiber.MethodDelete}, path, s.authenticate, inventoryWritePermission, s.inventoryWriteAsset)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, path, s.authenticate, inventoryReadPermission, s.inventoryAssetDetail)
}

func inventoryWritePermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || !p.Can("can_manage_sites") {
		return errForbidden()
	}
	return c.Next()
}

func inventoryVisibleAssets(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	clients := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.client_id")
	return scopedInventoryAssets(db, sites, clients)
}

// scopedInventoryAssets limits assets, and their linked agent, SNMP device and
// profile, to the given site and client sets.
func scopedInventoryAssets(db *gorm.DB, sites, clients any) *gorm.DB {
	return db.Table("qdt_inventory_asset a").Where("a.site_id IN (?)", sites).
		Where("a.agent_id IS NULL OR a.agent_id IN (SELECT id FROM agents_agent WHERE site_id IN (?))", sites).
		Where("a.snmp_device_id IS NULL OR a.snmp_device_id IN (SELECT id FROM qdt_snmp_snmpdevice WHERE site_id IN (?))", sites).
		Where("a.profile_id IS NULL OR a.profile_id IN (SELECT id FROM qdt_inventory_deviceprofile WHERE client_id IN (?))", clients)
}

func inventorySavedAsset(db *gorm.DB, c fiber.Ctx, id int64) (map[string]any, error) {
	var raw []byte
	row := inventoryVisibleAssets(db, c).Joins("JOIN clients_site x ON x.id=a.site_id JOIN clients_client parent ON parent.id=x.client_id").
		Joins("LEFT JOIN qdt_inventory_deviceprofile p ON p.id=a.profile_id LEFT JOIN agents_agent g ON g.id=a.agent_id LEFT JOIN qdt_snmp_snmpdevice d ON d.id=a.snmp_device_id").Where("a.id=?", id).
		Select(`to_jsonb(a) || jsonb_build_object('site_name',x.name,'client_id',x.client_id,'client_name',parent.name,'profile_name',p.name,'profile_defaults',p.defaults,'purchase_price',a.purchase_price::text,
 'agent_data',CASE WHEN g.id IS NULL THEN NULL ELSE jsonb_build_object('agent_id',g.agent_id,'hostname',g.hostname,'plat',g.plat,'wmi_detail',g.wmi_detail,'operating_system',g.operating_system,'total_ram',g.total_ram,'public_ip',g.public_ip,'last_seen',g.last_seen,'offline_time',g.offline_time,'overdue_time',g.overdue_time,'monitoring_type',g.monitoring_type) END,
 'snmp_data',CASE WHEN d.id IS NULL THEN NULL ELSE jsonb_build_object('name',d.name,'model_name',d.model_name,'serial',d.serial,'ip',d.ip,'last_seen',d.last_seen,'offline_minutes',d.offline_minutes,'last_error',d.last_error) END)`).Row()
	if err := row.Scan(&raw); err != nil {
		return nil, err
	}
	result, err := decodeRow(raw)
	if err != nil {
		return nil, err
	}
	result = inventoryAssetResponse(result, time.Now())
	if err := inventoryAssetDetailDetected(db, result); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Server) inventoryAssetDetail(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var count int64
	db := s.DB.WithContext(c.Context())
	if err := inventoryVisibleAssets(db, c).Where("a.id=?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fiber.NewError(404, "Not found.")
	}
	row, err := inventorySavedAsset(db, c, id)
	if err != nil {
		return err
	}
	return c.JSON(row)
}

var inventoryStringLimits = map[string]int{"inventory_number": 100, "name": 255, "category": 20, "state": 20, "manufacturer": 120, "model_name": 120, "serial_number": 255, "location": 255, "assigned_to": 255, "supplier": 255, "documentation_url": 1000, "notes": 20000}
var inventoryPrice = regexp.MustCompile(`^(0|[1-9][0-9]{0,9})(\.[0-9]{1,2})?$`)

func inventoryAssetValues(input map[string]json.RawMessage, before map[string]any, full bool) (map[string]any, error) {
	values := map[string]any{}
	if before == nil {
		for key := range inventoryStringLimits {
			values[key] = ""
		}
		values["category"], values["state"], values["attributes"] = "other", "active", map[string]any{}
	}
	for key, limit := range inventoryStringLimits {
		raw, ok := input[key]
		if !ok {
			if full && (key == "name" || key == "inventory_number") {
				return nil, validationError{key: {"This field is required."}}
			}
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil || jsonType(raw) != "str" || strings.ContainsRune(value, 0) || utf8.RuneCountInString(value) > limit {
			return nil, validationError{key: {"Invalid text or maximum length exceeded."}}
		}
		value = strings.TrimSpace(value)
		if (key == "name" || key == "inventory_number") && value == "" {
			return nil, validationError{key: {"This field may not be blank."}}
		}
		values[key] = value
	}
	for _, key := range []string{"site", "profile", "snmp_device"} {
		raw, ok := input[key]
		if !ok {
			if full && key == "site" {
				return nil, validationError{key: {"This field is required."}}
			}
			continue
		}
		if string(raw) == "null" && key != "site" {
			values[key+"_id"] = nil
			continue
		}
		id, problems := relatedID(raw)
		if len(problems) > 0 || id <= 0 {
			return nil, validationError{key: {"A positive ID is required."}}
		}
		values[key+"_id"] = id
	}
	if raw, ok := input["agent"]; ok {
		if string(raw) == "null" {
			values["agent_id"] = nil
		} else {
			var id string
			if json.Unmarshal(raw, &id) != nil || id == "" || len(id) > 200 {
				return nil, validationError{"agent": {"A valid agent ID is required."}}
			}
			values["agent_id"] = id
		}
	}
	for _, key := range []string{"purchase_date", "warranty_until", "maintenance_due"} {
		raw, ok := input[key]
		if !ok {
			continue
		}
		if string(raw) == "null" {
			values[key] = nil
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return nil, validationError{key: {"Use YYYY-MM-DD."}}
		}
		if _, err := time.Parse("2006-01-02", value); err != nil {
			return nil, validationError{key: {"Use YYYY-MM-DD."}}
		}
		values[key] = value
	}
	if raw, ok := input["purchase_price"]; ok {
		if string(raw) == "null" {
			values["purchase_price"] = nil
		} else {
			price := strings.Trim(string(raw), "\"")
			if !inventoryPrice.MatchString(price) {
				return nil, validationError{"purchase_price": {"Use a nonnegative price with at most 10 integer and 2 decimal digits."}}
			}
			values["purchase_price"] = price
		}
	}
	if raw, ok := input["attributes"]; ok {
		var attrs map[string]any
		if json.Unmarshal(raw, &attrs) != nil || attrs == nil || len(attrs) > 50 {
			return nil, validationError{"attributes": {"Up to 50 named text attributes are allowed."}}
		}
		for key, value := range attrs {
			text, ok := value.(string)
			if !ok || key == "" || key != strings.TrimSpace(key) || utf8.RuneCountInString(key) > 100 || utf8.RuneCountInString(text) > 2000 || strings.ContainsRune(key, 0) || strings.ContainsRune(text, 0) {
				return nil, validationError{"attributes": {"Invalid attribute name or text value."}}
			}
		}
		values["attributes"] = attrs
	}
	merged := map[string]any{}
	for key, value := range before {
		merged[key] = value
	}
	for key, value := range values {
		merged[key] = value
	}
	if !slices.Contains([]string{"computer", "server", "printer", "network", "ups", "nas", "display", "phone", "projector", "rack", "cable", "power_supply", "other"}, fmt.Sprint(merged["category"])) {
		return nil, validationError{"category": {"Invalid choice."}}
	}
	if !slices.Contains([]string{"planned", "stock", "active", "repair", "retired", "disposed"}, fmt.Sprint(merged["state"])) {
		return nil, validationError{"state": {"Invalid choice."}}
	}
	if merged["purchase_date"] != nil && merged["warranty_until"] != nil && fmt.Sprint(merged["warranty_until"]) < fmt.Sprint(merged["purchase_date"]) {
		return nil, validationError{"warranty_until": {"Warranty ends before purchase date."}}
	}
	if raw, ok := merged["documentation_url"].(string); ok && raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, validationError{"documentation_url": {"A valid HTTP(S) URL is required."}}
		}
	}
	return values, nil
}

func inventoryAssetRelations(tx *gorm.DB, c fiber.Ctx, values, before map[string]any) error {
	merged := map[string]any{}
	for k, v := range before {
		merged[k] = v
	}
	for k, v := range values {
		merged[k] = v
	}
	sites := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
	var site struct{ ID, ClientID int64 }
	if err := tx.Table("clients_site").Clauses(clause.Locking{Strength: "SHARE"}).Where("id=? AND id IN (?)", merged["site_id"], sites).Take(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return validationError{"site": {"Unknown or inaccessible site."}}
		}
		return err
	}
	for _, link := range []struct{ key, table string }{{"agent_id", "agents_agent"}, {"snmp_device_id", "qdt_snmp_snmpdevice"}} {
		value := merged[link.key]
		if value == nil {
			continue
		}
		column := "id"
		if link.key == "agent_id" {
			if _, changed := values[link.key]; changed {
				column = "agent_id"
			}
		}
		var source struct{ ID, SiteID int64 }
		if err := tx.Table(link.table).Clauses(clause.Locking{Strength: "SHARE"}).Where(column+"=? AND site_id IN (?)", value, sites).Take(&source).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return validationError{strings.TrimSuffix(link.key, "_id"): {"Unknown or inaccessible source."}}
			}
			return err
		}
		if source.SiteID != site.ID {
			return validationError{"site": {"Source and asset must belong to the same site."}}
		}
		if _, changed := values[link.key]; changed {
			values[link.key] = source.ID
		}
		merged[link.key] = source.ID
	}
	if merged["agent_id"] != nil && merged["snmp_device_id"] != nil {
		return validationError{"non_field_errors": {"Only one technical source may be assigned."}}
	}
	if id := merged["profile_id"]; id != nil {
		var profile struct {
			ClientID int64
			Category string
		}
		if err := tx.Table("qdt_inventory_deviceprofile").Clauses(clause.Locking{Strength: "SHARE"}).Where("id=? AND client_id=?", id, site.ClientID).Take(&profile).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return validationError{"profile": {"Unknown profile or different client."}}
			}
			return err
		}
		if profile.Category != merged["category"] {
			return validationError{"profile": {"Profile and asset must have the same category."}}
		}
	}
	return nil
}

func (s *Server) inventoryWriteAsset(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	id := int64(0)
	if c.Method() != fiber.MethodPost {
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	var output map[string]any
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before map[string]any
		if id != 0 {
			var count int64
			if err := inventoryVisibleAssets(tx, c).Where("a.id=?", id).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return fiber.NewError(404, "Not found.")
			}
			before, err = readRow(tx, "qdt_inventory_asset", id, true)
			if err != nil {
				return err
			}
			// Recheck scope after the lock: another editor may have moved the record.
			if err := inventoryVisibleAssets(tx, c).Where("a.id=?", id).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return fiber.NewError(404, "Not found.")
			}
			expected, problems := relatedID(input["expected_version"])
			version, _ := pyInt(before["version"])
			if len(problems) > 0 || expected != version {
				return fiber.NewError(409, "Der Datensatz wurde zwischenzeitlich geändert. Bitte neu laden.")
			}
		}
		actor := principal(c).User
		if c.Method() == fiber.MethodDelete {
			deleted, err := inventorySavedAsset(tx, c, id)
			if err != nil {
				return err
			}
			if err := audit.Write(tx, audit.Entry{Username: actor.Username, ObjectType: "inventory", Action: "delete", BeforeValue: deleted, Message: fmt.Sprintf("Inventory asset %d deleted", id)}); err != nil {
				return err
			}
			for _, table := range []string{"qdt_inventory_assetattachment", "qdt_inventory_assetevent"} {
				if err := tx.Table(table).Where("asset_id=?", id).Delete(&struct{}{}).Error; err != nil {
					return err
				}
			}
			return tx.Table("qdt_inventory_asset").Where("id=?", id).Delete(&struct{}{}).Error
		}
		output, err = saveInventoryAsset(tx, c, input, before, id, c.Method() != fiber.MethodPatch)
		return err
	})
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return validationError{"non_field_errors": {"Inventarnummer oder Quellenzuordnung ist bereits vergeben."}}
		}
		return err
	}
	if c.Method() == fiber.MethodDelete {
		return c.SendStatus(204)
	}
	if c.Method() == fiber.MethodPost {
		c.Status(201)
	}
	return c.JSON(output)
}

func inventoryEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func saveInventoryAsset(tx *gorm.DB, c fiber.Ctx, input map[string]json.RawMessage, before map[string]any, id int64, full bool) (map[string]any, error) {
	values, err := inventoryAssetValues(input, before, full)
	if err != nil {
		return nil, err
	}
	if err := inventoryAssetRelations(tx, c, values, before); err != nil {
		return nil, err
	}
	actor := principal(c).User
	changes := map[string]any{}
	for key, value := range values {
		if before == nil || !inventoryEqual(before[key], value) {
			changes[key] = map[string]any{"before": before[key], "after": value}
		}
	}
	now := time.Now().UTC()
	values["updated_at"] = now
	if attrs, ok := values["attributes"]; ok {
		raw, err := json.Marshal(attrs)
		if err != nil {
			return nil, err
		}
		values["attributes"] = gorm.Expr("?::jsonb", string(raw))
	}
	if id == 0 {
		values["version"], values["created_at"] = 1, now
		if err := tx.Table("qdt_inventory_asset").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
			return nil, err
		}
		id, err = strconv.ParseInt(fmt.Sprint(values["id"]), 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("inventory insert returned invalid ID")
		}
	} else {
		version, _ := pyInt(before["version"])
		values["version"] = version + 1
		if err := tx.Table("qdt_inventory_asset").Where("id=?", id).Updates(values).Error; err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(changes)
	if err != nil {
		return nil, err
	}
	if err := tx.Exec(`INSERT INTO qdt_inventory_assetevent(asset_id,actor_id,actor_name,timestamp,changes) VALUES(?,?,?,?,?::jsonb)`, id, actor.ID, actor.Username, now, string(raw)).Error; err != nil {
		return nil, err
	}
	return inventorySavedAsset(tx, c, id)
}
