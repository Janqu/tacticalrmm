package httpapi

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) RegisterInventorySourceReads(app *fiber.App) {
	read := []string{fiber.MethodGet, fiber.MethodHead}
	app.Add(read, "/qdt_inventory/sources/", s.authenticate, inventoryReadPermission, s.inventorySources)
	app.Add(read, "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/history/", s.authenticate, inventoryReadPermission, s.inventoryAssetHistory)
	app.Add(read, "/qdt_inventory/from-agent/:agent_id/", s.authenticate, inventoryReadPermission, s.inventoryAssetFromAgent)
	app.Add(read, "/qdt_inventory/from-snmp/:device_id<regex(^[0-9]+$)>/", s.authenticate, inventoryReadPermission, s.inventoryAssetFromSNMP)
}

func (s *Server) inventorySources(c fiber.Ctx) error {
	raw, _ := lastQuery(c, "site")
	integer, ok := registryPage(raw) // Python int(): signs, Unicode decimal digits and underscores.
	if !ok {
		return c.Status(400).JSON(fiber.Map{"site": "Standort erforderlich."})
	}
	site, err := strconv.ParseInt(string(integer), 10, 64)
	if err != nil {
		return fiber.NewError(404, "No Site matches the given query.")
	}
	db := s.DB.WithContext(c.Context())
	var count int64
	if err := clientSiteScope(db.Table("clients_site x"), c, false, false).Where("x.id=?", site).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fiber.NewError(404, "No Site matches the given query.")
	}
	out := fiber.Map{}
	for _, source := range []struct{ key, table, name, kind, foreign string }{
		{"agents", "agents_agent", "hostname", "monitoring_type", "agent_id"},
		{"snmp_devices", "qdt_snmp_snmpdevice", "name", "device_type", "snmp_device_id"},
	} {
		rows, err := db.Table(source.table+" x").Joins("LEFT JOIN qdt_inventory_asset a ON a."+source.foreign+"=x.id").Where("x.site_id=?", site).
			Select("jsonb_build_object('id',x.id,'" + source.name + "',x." + source.name + ",'" + source.kind + "',x." + source.kind + ",'asset__id',a.id)").Order("x." + source.name).Rows()
		if err != nil {
			return err
		}
		items := []json.RawMessage{}
		for rows.Next() {
			var value json.RawMessage
			if err := rows.Scan(&value); err != nil {
				rows.Close()
				return err
			}
			items = append(items, value)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		out[source.key] = items
	}
	return c.JSON(out)
}

func (s *Server) inventoryAssetHistory(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var count int64
	if err := inventoryVisibleAssets(db, c).Where("a.id=?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fiber.NewError(404, "No Asset matches the given query.")
	}
	query := db.Table("qdt_inventory_assetevent").Where("asset_id=?", id)
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	pages := max(int64(1), (count+49)/50)
	page, err := pageNumber(c, pages)
	if err != nil {
		return err
	}
	rows, err := query.Select("jsonb_build_object('id',id,'actor_name',actor_name,'timestamp',timestamp,'changes',changes)").Order("timestamp DESC,id DESC").Limit(50).Offset(int((page - 1) * 50)).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		row, err := decodeRow(raw)
		if err != nil {
			return err
		}
		// DRF JSONRenderer receives a datetime from values(), not a DateTimeField.
		if value := inventoryTime(row["timestamp"]); value != nil {
			row["timestamp"] = datetime(value)
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var next, previous any
	if page < pages {
		next = pageLink(c, page+1)
	}
	if page > 1 {
		previous = pageLink(c, page-1)
	}
	return c.JSON(fiber.Map{"count": count, "next": next, "previous": previous, "results": items})
}

func (s *Server) inventoryAssetFromAgent(c fiber.Ctx) error {
	return s.inventoryAssetFromSource(c, true)
}
func (s *Server) inventoryAssetFromSNMP(c fiber.Ctx) error {
	return s.inventoryAssetFromSource(c, false)
}
func (s *Server) inventoryAssetFromSource(c fiber.Ctx, agent bool) error {
	db := s.DB.WithContext(c.Context())
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	table, field, model := "qdt_snmp_snmpdevice", "snmp_device_id", "SnmpDevice"
	var target any
	if agent {
		table, field, model = "agents_agent", "agent_id", "Agent"
		target = c.Params("agent_id")
	} else {
		id, err := strconv.ParseInt(c.Params("device_id"), 10, 64)
		if err != nil {
			return fiber.NewError(404, "No SnmpDevice matches the given query.")
		}
		target = id
	}
	query := db.Table(table).Where("site_id IN (?)", sites)
	if agent {
		query = query.Where("agent_id=?", target)
	} else {
		query = query.Where("id=?", target)
	}
	var ids []int64
	if err := query.Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return fiber.NewError(404, "No "+model+" matches the given query.")
	}
	var assets []int64
	if err := inventoryVisibleAssets(db, c).Where("a."+field+"=?", ids[0]).Pluck("a.id", &assets).Error; err != nil {
		return err
	}
	if len(assets) == 0 {
		return fiber.NewError(404, "No Asset matches the given query.")
	}
	row, err := inventorySavedAsset(db, c, assets[0])
	if err != nil {
		return err
	}
	return c.JSON(row)
}

// inventoryAssetDetailDetected enriches the public asset response only. Lists
// retain their small summary; individual records use the existing report data.
func inventoryAssetDetailDetected(db *gorm.DB, asset map[string]any) error {
	detected, _ := asset["detected"].(map[string]any)
	if detected == nil {
		return nil
	}
	if seen := inventoryTime(detected["last_seen"]); seen != nil {
		detected["last_seen"] = reportISO(*seen)
	}
	if agentID, ok := asset["agent"].(string); ok && agentID != "" {
		var agents []healthReportAgent
		if err := db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Where("a.agent_id=?", agentID).
			Select("a.id,a.agent_id,a.hostname,a.site_id,s.name AS site,a.monitoring_type,a.operating_system,a.last_seen,a.total_ram,a.disks,a.needs_reboot,a.offline_time,a.overdue_time").Find(&agents).Error; err != nil {
			return err
		}
		topic, err := buildInventoryReportTopic(db, int64(checkResultInt(asset["client_id"])), agents, fiber.Map{"ram_below_gb": int64(8), "disk_free_below_percent": int64(10), "include_assets": false}, time.Now())
		if err != nil {
			return err
		}
		for _, row := range topic.Rows {
			detected[fmt.Sprint(row[2])+" · "+fmt.Sprint(row[3])] = row[4]
		}
		detected["Datenstand"] = "Zuletzt gemeldetes Inventar; kein Live-Scan. Letzter Kontakt ist kein Inventarzeitstempel."
		return nil
	}
	if id := int64(checkResultInt(asset["snmp_device"])); id != 0 {
		var devices []struct {
			DeviceType     string
			SwitchSnapshot json.RawMessage
		}
		if err := db.Table("qdt_snmp_snmpdevice").Select("device_type,switch_snapshot").Where("id=?", id).Find(&devices).Error; err != nil {
			return err
		}
		if len(devices) == 0 || devices[0].DeviceType != "switch" {
			return nil
		}
		snapshot, err := decodeRow(devices[0].SwitchSnapshot)
		if err != nil {
			return err
		}
		if len(snapshot) == 0 {
			return nil
		}
		detected["Switch · Datenstand"], detected["Switch · Unvollständige Abfrage"] = snapshot["collected_at"], snapshot["incomplete"]
		for _, port := range reportWMIRecords(snapshot["ports"]) {
			for _, field := range [][2]string{{"name", "Name"}, {"alias", "Beschreibung"}, {"if_type", "Interface-Typ (IANA)"}, {"admin_status", "Administration"}, {"oper_status", "Linkstatus"}, {"speed_mbps", "Geschwindigkeit (Mbit/s)"}, {"in_octets", "Empfangen (Bytes, Zähler)"}, {"out_octets", "Gesendet (Bytes, Zähler)"}, {"in_errors", "Empfangsfehler"}, {"out_errors", "Sendefehler"}, {"in_discards", "Verworfen eingehend"}, {"out_discards", "Verworfen ausgehend"}} {
				value, present := port[field[0]]
				if !present {
					continue
				}
				if field[0] == "admin_status" {
					value = inventorySwitchState(value, []string{"Unbekannt", "Aktiv", "Deaktiviert", "Test"})
				}
				if field[0] == "oper_status" {
					value = inventorySwitchState(value, []string{"Unbekannt", "Verbunden", "Getrennt", "Test", "Unbekannt", "Ruhend", "Fehlt", "Unterverbindung getrennt"})
				}
				detected[fmt.Sprintf("Interface %v · %s", port["index"], field[1])] = value
			}
		}
		for _, port := range reportWMIRecords(snapshot["poe_ports"]) {
			detected[fmt.Sprintf("PoE %v/%v · Versorgung", port["group"], port["port"])] = inventorySwitchState(port["status"], []string{"Unbekannt", "Deaktiviert", "Sucht Gerät", "Versorgt", "Fehler", "Test", "Sonstiger Fehler"})
		}
		for _, group := range reportWMIRecords(snapshot["poe_power"]) {
			detected[fmt.Sprintf("PoE Gruppe %v · Verbrauch (W)", group["group"])] = group["watts"]
		}
	}
	return nil
}

func inventorySwitchState(value any, labels []string) string {
	// Python's integer-keyed maps do not coerce strings such as "1".
	if value == true {
		return labels[1]
	}
	number, ok := value.(json.Number)
	if !ok {
		return "Unbekannt"
	}
	n, err := number.Float64()
	if err != nil || n < 1 || n >= float64(len(labels)) || n != float64(int(n)) {
		return "Unbekannt"
	}
	return labels[int(n)]
}
