package httpapi

import (
	"encoding/json"
	"net"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func (s *Server) registerSNMPWrites(app *fiber.App) {
	const detail = "/qdt_snmp/devices/:pk<regex(^[0-9]+$)>/"
	app.Get(detail, s.authenticate, require("can_list_sites"), s.getSNMPDevice)
	app.Post("/qdt_snmp/devices/", s.authenticate, require("can_manage_sites"), s.saveSNMPDevice)
	app.Add([]string{fiber.MethodPut, fiber.MethodPatch}, detail, s.authenticate, require("can_manage_sites"), s.saveSNMPDevice)
	app.Delete(detail, s.authenticate, require("can_manage_sites"), s.deleteSNMPDevice)
}

func snmpHuman(c fiber.Ctx) error {
	p := principal(c)
	if p.User.AgentID != nil || p.User.IsInstallerUser {
		return fiber.NewError(403, forbiddenMessage)
	}
	return nil
}

func (s *Server) snmpDevice(c fiber.Ctx, id int64) (snmpDeviceRow, error) {
	row := snmpDeviceRow{}
	query, err := s.snmpDeviceQuery(c, false)
	if err != nil {
		return row, err
	}
	err = query.Joins("LEFT JOIN agents_agent probe ON probe.id=d.probe_agent_id").Select(snmpDeviceSelect).Where("d.id = ?", id).Take(&row).Error
	return row, lookupError(err, "SNMP device")
}

func (s *Server) getSNMPDevice(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	row, err := s.snmpDevice(c, id)
	if err != nil {
		return err
	}
	row.prepareResponse(time.Now())
	return c.JSON(row)
}

var snmpHostname = regexp.MustCompile(`^[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?(\.[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?)*\.?$`)
var snmpOID = regexp.MustCompile(`^\d+(\.\d+)+$`)

func parseSNMPWrite(input map[string]json.RawMessage, create bool) (map[string]any, []int64, bool, error) {
	updates := map[string]any{}
	if create {
		updates = map[string]any{"port": int64(161), "community": "public", "enabled": true, "device_type": "printer", "description": nil, "offline_minutes": int64(30), "metric_map": gorm.Expr("'{}'::jsonb"), "thresholds": gorm.Expr("'{}'::jsonb"), "switch_snapshot": gorm.Expr("'{}'::jsonb"), "email_alerts": false}
	}
	bad := func(field string) error { return validationError{field: {"Invalid value."}} }
	for _, field := range []string{"name", "ip", "community", "description", "device_type"} {
		raw, ok := input[field]
		if !ok {
			if create && (field == "name" || field == "ip") {
				return nil, nil, false, bad(field)
			}
			continue
		}
		if field == "description" && jsonType(raw) == "NoneType" {
			updates[field] = nil
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) != nil || jsonType(raw) != "str" {
			return nil, nil, false, bad(field)
		}
		if field != "community" {
			value = strings.TrimSpace(value)
		}
		if utf8.RuneCountInString(value) > 255 || strings.ContainsRune(value, 0) || (value == "" && field != "description") {
			return nil, nil, false, bad(field)
		}
		if field == "ip" && (len(value) > 253 || (net.ParseIP(value) == nil && !snmpHostname.MatchString(value))) {
			return nil, nil, false, bad(field)
		}
		if field == "community" {
			if strings.Contains(value, "•") {
				if create {
					return nil, nil, false, bad(field)
				}
				continue
			}
			if strings.HasPrefix(value, "-") || strings.ContainsAny(value, "\r\n") || strings.Contains(value, "{{") || strings.Contains(value, "}}") {
				return nil, nil, false, bad(field)
			}
		}
		if field == "device_type" && !strings.Contains("|printer|ups|switch|firewall|nas|server|other|", "|"+value+"|") {
			return nil, nil, false, bad(field)
		}
		updates[field] = value
	}
	for _, field := range []string{"site", "port", "offline_minutes", "probe_agent"} {
		raw, ok := input[field]
		if !ok {
			if create && field == "site" {
				return nil, nil, false, bad(field)
			}
			continue
		}
		column := field
		if field == "site" || field == "probe_agent" {
			column += "_id"
		}
		if field == "probe_agent" && string(raw) == "null" {
			updates[column] = nil
			continue
		}
		value, messages := relatedID(raw)
		if len(messages) > 0 || value <= 0 || (field == "port" && value > 65535) || (field == "offline_minutes" && value > 10080) {
			return nil, nil, false, bad(field)
		}
		updates[column] = value
	}
	for _, field := range []string{"enabled", "email_alerts"} {
		if raw, ok := input[field]; ok {
			var value bool
			if json.Unmarshal(raw, &value) != nil || jsonType(raw) != "bool" {
				return nil, nil, false, bad(field)
			}
			updates[field] = value
		}
	}
	for _, field := range []string{"metric_map", "thresholds"} {
		if raw, ok := input[field]; ok {
			if err := validateSNMPMetrics(raw, field == "thresholds"); err != nil {
				return nil, nil, false, bad(field)
			}
			updates[field] = gorm.Expr("?::jsonb", string(raw))
		}
	}
	raw, channelsSet := input["matrix_channels"]
	channels := []int64{}
	if channelsSet {
		if json.Unmarshal(raw, &channels) != nil || jsonType(raw) != "list" || len(channels) > 100 {
			return nil, nil, false, bad("matrix_channels")
		}
		seen := map[int64]bool{}
		for _, id := range channels {
			if id <= 0 || seen[id] {
				return nil, nil, false, bad("matrix_channels")
			}
			seen[id] = true
		}
	}
	return updates, channels, channelsSet, nil
}

func validateSNMPMetrics(raw json.RawMessage, threshold bool) error {
	fail := fiber.NewError(400, "Invalid SNMP metric specification.")
	var metrics map[string]map[string]json.RawMessage
	if json.Unmarshal(raw, &metrics) != nil || metrics == nil || len(metrics) > 64 {
		return fail
	}
	for name, spec := range metrics {
		if name == "" || utf8.RuneCountInString(name) > 100 || spec == nil {
			return fail
		}
		for key, value := range spec {
			if threshold {
				switch key {
				case "warning", "error":
					var number float64
					if jsonType(value) != "int" && jsonType(value) != "float" {
						return fail
					}
					if json.Unmarshal(value, &number) != nil {
						return fail
					}
				case "direction":
					var direction string
					if json.Unmarshal(value, &direction) != nil || (direction != "below" && direction != "above") {
						return fail
					}
				default:
					return fail
				}
			} else {
				switch key {
				case "oid", "max_oid":
					var oid string
					if json.Unmarshal(value, &oid) != nil || !snmpOID.MatchString(oid) {
						return fail
					}
				case "scale":
					var scale float64
					if jsonType(value) != "int" && jsonType(value) != "float" {
						return fail
					}
					if json.Unmarshal(value, &scale) != nil {
						return fail
					}
				default:
					return fail
				}
			}
		}
		if threshold {
			warning, w := spec["warning"]
			errorRaw, e := spec["error"]
			if !w && !e {
				return fail
			}
			if w && e {
				var warn, errValue float64
				json.Unmarshal(warning, &warn)
				json.Unmarshal(errorRaw, &errValue)
				direction := "below"
				if raw, ok := spec["direction"]; ok {
					json.Unmarshal(raw, &direction)
				}
				if (direction == "below" && errValue > warn) || (direction == "above" && errValue < warn) {
					return fail
				}
			}
		} else if _, ok := spec["oid"]; !ok {
			return fail
		}
	}
	return nil
}

func (s *Server) saveSNMPDevice(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	create := c.Method() == fiber.MethodPost
	var id int64
	var err error
	if !create {
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	updates, channels, setChannels, err := parseSNMPWrite(input, create)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Transaction(func(tx *gorm.DB) error {
		local := *s
		local.DB = tx
		previous := snmpDeviceRow{}
		if !create {
			previous, err = local.snmpDevice(c, id)
			if err != nil {
				return err
			}
			var lock int64
			if err := tx.Raw("SELECT id FROM qdt_snmp_snmpdevice WHERE id=? FOR UPDATE", id).Scan(&lock).Error; err != nil {
				return err
			}
			previous, err = local.snmpDevice(c, id)
			if err != nil {
				return err
			}
		}
		site := previous.Site
		if value, ok := updates["site_id"]; ok {
			site = value.(int64)
		}
		if err := hasPermOnObject(tx, c, true, site); err != nil {
			return err
		}
		if _, err := loadOrg(tx, true, site, true); err != nil {
			return err
		}
		probe := previous.ProbeAgent
		if value, ok := updates["probe_agent_id"]; ok {
			changed := (value == nil) != (previous.ProbeAgent == nil)
			if value != nil && previous.ProbeAgent != nil {
				changed = value.(int64) != *previous.ProbeAgent
			}
			if changed && !principal(c).Can("can_run_scripts") {
				return fiber.NewError(403, forbiddenMessage)
			}
			probe = nil
			if value != nil {
				v := value.(int64)
				probe = &v
			}
		}
		if probe != nil {
			var agent struct {
				AgentID string
				SiteID  int64
			}
			if err := tx.Table("agents_agent").Select("agent_id,site_id").Where("id=?", *probe).Take(&agent).Error; err != nil {
				return lookupError(err, "Probe agent")
			}
			if agent.SiteID != site {
				return validationError{"probe_agent": {"Agent must belong to the device site."}}
			}
			if err := local.hasPermOnAgent(c, agent.AgentID); err != nil {
				return err
			}
		}
		for _, channel := range channels {
			var n int64
			if err := tx.Table("alerts_matrixchannel").Where("id=?", channel).Count(&n).Error; err != nil {
				return err
			}
			if n != 1 {
				return validationError{"matrix_channels": {"Unknown channel."}}
			}
		}
		now := time.Now().UTC()
		updates["modified_time"] = now
		// The community is sealed to the row id, so a new row gets it right after the insert.
		community, setCommunity := updates["community"].(string)
		if create {
			updates["created_time"] = now
			updates["community"] = ""
			if err := tx.Table("qdt_snmp_snmpdevice").Create(updates).Error; err != nil {
				return err
			}
			if err := tx.Raw("SELECT currval(pg_get_serial_sequence('qdt_snmp_snmpdevice','id'))").Scan(&id).Error; err != nil {
				return err
			}
			delete(updates, "community")
		}
		if setCommunity {
			sealed, err := sealSecret("qdt_snmp_snmpdevice", id, "community", community)
			if err != nil {
				return err
			}
			if create {
				updates = map[string]any{}
			}
			updates["community"] = sealed
		}
		if len(updates) > 0 {
			if err := tx.Table("qdt_snmp_snmpdevice").Where("id=?", id).Updates(updates).Error; err != nil {
				return err
			}
		}
		if setChannels {
			if err := tx.Exec("DELETE FROM qdt_snmp_snmpdevice_matrix_channels WHERE snmpdevice_id=?", id).Error; err != nil {
				return err
			}
			for _, channel := range channels {
				if err := tx.Exec("INSERT INTO qdt_snmp_snmpdevice_matrix_channels(snmpdevice_id,matrixchannel_id) VALUES(?,?)", id, channel).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	row, err := s.snmpDevice(c, id)
	if err != nil {
		return err
	}
	row.prepareResponse(time.Now())
	return c.JSON(struct {
		snmpDeviceRow
		ProbeWarning string `json:"probe_warning,omitempty"`
	}{row, s.snmpProvisionWarning(c, row)})
}

func (s *Server) deleteSNMPDevice(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		local := *s
		local.DB = tx
		if _, err := local.snmpDevice(c, id); err != nil {
			return err
		}
		var lock int64
		if err := tx.Raw("SELECT id FROM qdt_snmp_snmpdevice WHERE id=? FOR UPDATE", id).Scan(&lock).Error; err != nil {
			return err
		}
		if _, err := local.snmpDevice(c, id); err != nil {
			return err
		}
		if err := tx.Exec("UPDATE qdt_inventory_asset SET snmp_device_id=NULL WHERE snmp_device_id=?", id).Error; err != nil {
			return err
		}
		for _, table := range []string{"qdt_snmp_snmpreading", "qdt_snmp_snmpalert"} {
			if err := tx.Exec("DELETE FROM "+table+" WHERE device_id=?", id).Error; err != nil {
				return err
			}
		}
		if err := tx.Exec("DELETE FROM qdt_snmp_snmpdevice_matrix_channels WHERE snmpdevice_id=?", id).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM qdt_snmp_snmpdevice WHERE id=?", id).Error
	})
	if err != nil {
		return err
	}
	return c.JSON("Device was removed")
}
