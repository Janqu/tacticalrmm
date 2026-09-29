package httpapi

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerSNMPScan(app *fiber.App) {
	app.Post("/qdt_snmp/scan/", s.authenticate, require("can_manage_sites"), require("can_run_scripts"), s.scanSNMPSubnet)
}

type snmpScanInput struct {
	Site, ProbeAgent int64
	Prefix           netip.Prefix
	Port             int64
	Community        string
}

func parseSNMPScan(input map[string]json.RawMessage) (snmpScanInput, error) {
	out := snmpScanInput{Port: 161, Community: "public"}
	bad := func(field string) error { return validationError{field: {"Invalid SNMP scan option."}} }
	var cidr string
	if json.Unmarshal(input["cidr"], &cidr) != nil {
		return out, bad("cidr")
	}
	prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr))
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 {
		return out, bad("cidr")
	}
	out.Prefix = prefix.Masked()
	for _, field := range []struct {
		name     string
		target   *int64
		required bool
	}{{"site", &out.Site, true}, {"probe_agent", &out.ProbeAgent, false}, {"port", &out.Port, false}} {
		raw, ok := input[field.name]
		if !ok {
			if field.required {
				return out, bad(field.name)
			}
			continue
		}
		if field.name == "probe_agent" && jsonType(raw) == "NoneType" {
			continue
		}
		id, messages := relatedID(raw)
		if len(messages) > 0 || id < 1 {
			return out, bad(field.name)
		}
		*field.target = id
	}
	if out.Port > 65535 {
		return out, bad("port")
	}
	if raw, ok := input["community"]; ok {
		if jsonType(raw) != "str" || json.Unmarshal(raw, &out.Community) != nil {
			return out, bad("community")
		}
	}
	if out.Community == "" || utf8.RuneCountInString(out.Community) > 255 || strings.ContainsAny(out.Community, "\r\n\x00") || strings.Contains(out.Community, "•") {
		return out, bad("community")
	}
	return out, nil
}

// ponytail: process-local admission guard; the agent also permits one scan at a
// time. Use a shared lease only if API replicas need fleet-wide admission limits.
var snmpScanLocks sync.Map

func (s *Server) scanSNMPSubnet(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	raw, err := jsonObject(c)
	if err != nil {
		return err
	}
	input, err := parseSNMPScan(raw)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	if err := hasPermOnObject(db, c, true, input.Site); err != nil {
		return err
	}
	if _, err := loadOrg(db, true, input.Site, false); err != nil {
		return err
	}
	var agents []struct {
		ID          int64
		AgentID     string
		Hostname    string
		LastSeen    *time.Time
		OfflineTime int64
	}
	query := db.Table("agents_agent").Select("id,agent_id,hostname,last_seen,offline_time").Where("site_id=?", input.Site)
	if input.ProbeAgent != 0 {
		query = query.Where("id=?", input.ProbeAgent)
	}
	if err := query.Order("CASE WHEN monitoring_type='server' THEN 0 ELSE 1 END,id").Find(&agents).Error; err != nil {
		return err
	}
	agentID, hostname := "", ""
	for _, agent := range agents {
		if agent.LastSeen != nil && agent.LastSeen.After(time.Now().Add(-time.Duration(agent.OfflineTime)*time.Minute)) {
			if err := s.hasPermOnAgent(c, agent.AgentID); err != nil {
				if input.ProbeAgent != 0 {
					return err
				}
				continue
			}
			agentID, hostname = agent.AgentID, agent.Hostname
			break
		}
	}
	if agentID == "" {
		return fiber.NewError(409, "No accessible online probe agent at the selected site.")
	}
	for _, key := range []string{"user:" + strconv.FormatInt(principal(c).User.ID, 10), "agent:" + agentID} {
		if _, busy := snmpScanLocks.LoadOrStore(key, true); busy {
			return fiber.NewError(409, "Another SNMP scan is already in progress.")
		}
		defer snmpScanLocks.Delete(key)
	}
	capability, capabilityErr := s.NATS.Request(c.Context(), agentID, map[string]any{"func": "snmp_capabilities"}, time.Second)
	caps, ok := capability.(map[string]any)
	if capabilityErr != nil || !ok || caps["snmp_scan"] != true {
		return fiber.NewError(409, "Native SNMP support could not be confirmed. Update the probe agent and check its connection.")
	}
	reply, err := s.NATS.Request(c.Context(), agentID, map[string]any{"func": "snmp_scan", "payload": map[string]string{"cidr": input.Prefix.String(), "port": strconv.FormatInt(input.Port, 10), "community": input.Community}}, 28*time.Second)
	if err != nil {
		if errors.Is(err, agentbus.ErrTimeout) {
			return fiber.NewError(504, "The probe did not respond; install an agent with native SNMP scan support.")
		}
		return fiber.NewError(503, "The probe agent cannot be reached.")
	}
	devices, err := snmpScanResponse(reply, input)
	if err != nil {
		return err
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, Agent: &hostname, AgentID: &agentID, ObjectType: "snmp_scan", Action: "scan", Message: "Native SNMP subnet scan completed", AfterValue: map[string]any{"site": input.Site, "cidr": input.Prefix.String(), "port": input.Port, "found": len(devices)}}); err != nil {
		return err
	}
	return c.JSON(devices)
}
func snmpScanResponse(reply any, input snmpScanInput) ([]fiber.Map, error) {
	bad := fiber.NewError(502, "Invalid native SNMP scan response.")
	object, ok := reply.(map[string]any)
	if !ok {
		return nil, bad
	}
	if value, ok := object["error"].(string); ok && value != "" {
		return nil, fiber.NewError(502, "Native SNMP scan failed or is busy.")
	}
	rows, ok := object["devices"].([]any)
	if !ok || len(rows) > 1024 {
		return nil, bad
	}
	out := []fiber.Map{}
	seen := map[string]bool{}
	for _, entry := range rows {
		row, ok := entry.(map[string]any)
		if !ok {
			return nil, bad
		}
		ip, ok := row["ip"].(string)
		if !ok {
			return nil, bad
		}
		address, err := netip.ParseAddr(ip)
		if err != nil || !input.Prefix.Contains(address) || seen[ip] {
			return nil, bad
		}
		seen[ip] = true
		device := fiber.Map{"ip": ip, "sys_name": nil, "sys_descr": nil, "device_type": "other"}
		for _, field := range []string{"sys_name", "sys_descr", "sys_object_id", "device_type"} {
			if raw, ok := row[field]; ok && raw != nil {
				value, ok := raw.(string)
				if !ok || len(value) > 4096 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
					return nil, bad
				}
				device[field] = strings.ReplaceAll(value, input.Community, "[redacted]")
			}
		}
		if kind := device["device_type"]; kind != "other" && kind != "switch" && kind != "printer" && kind != "ups" && kind != "firewall" && kind != "nas" && kind != "server" {
			device["device_type"] = "other"
		}
		out = append(out, device)
	}
	return out, nil
}
