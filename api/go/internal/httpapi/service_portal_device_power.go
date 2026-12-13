package httpapi

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Power on the customer floor plan: estimated draw of agent devices, the PoE
// total a switch reports, and reboot/shutdown/wake for contacts QDT allowed.

func portalDevicePower(contact serviceContact) bool {
	return portalCustomerAdmin(contact) && contact.DevicePower
}

// ponytail: typical draw of a switched-on device per class, a rough heuristic for
// orientation only, never a measurement. Replace with metered data once available.
var estimatedWatts = map[string]int{"laptop": 15, "tablet": 8, "desktop": 60, "server": 150}

// agentPowerClass reads Win32_ComputerSystem.PCSystemType where the agent reports it.
// compSys is the decoded wmi_detail["comp_sys"] value.
func agentPowerClass(monitoringType string, compSys any) string {
	for _, system := range reportWMIRecords(compSys) {
		switch checkResultInt(system["PCSystemType"]) {
		case 2:
			return "laptop"
		case 8:
			return "tablet"
		case 4, 5, 7:
			return "server"
		}
	}
	if monitoringType == "server" {
		return "server"
	}
	return "desktop"
}

// estimateAgentWatts: a device that is offline counts as switched off.
func estimateAgentWatts(class string, online bool) int {
	if !online {
		return 0
	}
	return estimatedWatts[class]
}

// poeTotalWatts sums the per-group PoE consumption a switch reports.
func poeTotalWatts(raw json.RawMessage) *int {
	var groups any
	if len(raw) == 0 || json.Unmarshal(raw, &groups) != nil {
		return nil
	}
	rows := reportWMIRecords(groups)
	if len(rows) == 0 {
		return nil
	}
	total := 0
	for _, group := range rows {
		total += checkResultInt(group["watts"])
	}
	return &total
}

// portalDeviceSourceColumns feeds portalFloorplanDevice's internal fields; the
// joins are LEFT so devices without a source keep appearing.
const portalDeviceSourceColumns = `a.id, a.name, a.category, g.monitoring_type, g.last_seen, g.offline_time, g.wmi_detail->'comp_sys' AS comp_sys, ` + portalPowerLockedSQL + ` AS power_locked,
 CASE WHEN d.device_type='switch' THEN d.switch_snapshot->'poe_power' END AS poe_power, CASE WHEN d.device_type='printer' THEN d.id END AS printer_id`

func portalDeviceSources(q *gorm.DB) *gorm.DB {
	return q.Joins("LEFT JOIN agents_agent g ON g.id=a.agent_id LEFT JOIN qdt_snmp_snmpdevice d ON d.id=a.snmp_device_id").Select(portalDeviceSourceColumns)
}

func (d *portalFloorplanDevice) fillPower(now time.Time) {
	if d.MonitoringType != nil {
		online := agentStatus(&agentListRow{LastSeen: d.LastSeen, OfflineTime: d.OfflineTime}, now) == "online"
		var compSys any
		_ = json.Unmarshal(d.CompSys, &compSys)
		watts := estimateAgentWatts(agentPowerClass(*d.MonitoringType, compSys), online)
		d.Online, d.Watts, d.Estimated = &online, &watts, true
	}
	d.PoEWatts = poeTotalWatts(d.PoEPower)
}

// portalPowerLockedSQL: staff may lock any agent; servers are always locked. A server
// is what agentPowerClass calls one (PCSystemType 4, 5, 7 or monitoring type server)
// or any agent whose operating system name contains "server".
const portalPowerLockedSQL = `COALESCE(g.portal_power_locked OR g.monitoring_type='server' OR g.operating_system ILIKE '%server%'
 OR EXISTS (SELECT 1 FROM jsonb_path_query(g.wmi_detail, '$.comp_sys.**.PCSystemType') t WHERE t #>> '{}' IN ('4','5','7')), false)`

const portalPowerLockedMessage = "Dieses Gerät ist für Schaltaktionen aus dem Portal gesperrt."

// portalWOLMessage replaces nativeWOL's staff failure codes with customer text.
func portalWOLMessage(code string) string {
	switch code {
	case "wol_target_inventory_missing":
		return "Für dieses Gerät ist keine Netzwerkadresse bekannt. Bitte wenden Sie sich an QDT."
	case "wol_no_eligible_relay":
		return "Im Netzwerk ist gerade kein anderes Gerät online, das das Startsignal senden kann."
	case "wol_target_network_stale":
		return "Das Netzwerk des Geräts ist nicht bekannt. Bitte wenden Sie sich an QDT."
	}
	return "Das Startsignal konnte nicht bestätigt werden. Bitte später erneut versuchen."
}

var portalPowerCommands = map[string]struct{ command, label string }{
	"reboot":   {"rebootnow", "Neustart"},
	"shutdown": {"shutdown", "Herunterfahren"},
	"wake":     {"", "Starten"},
}

// portalDevicePowerAction reboots, shuts down or wakes one agent device placed on
// a shared plan. Scope is the photo scope (plan shared with the contact's client,
// asset placed on it) plus an agent inside the client's sites.
func (s *Server) portalDevicePowerAction(c fiber.Ctx) error {
	contact := portalContact(c)
	if !portalDevicePower(contact) {
		return fiber.NewError(403, "Für Geräteaktionen fehlt die Berechtigung. Bitte wenden Sie sich an QDT.")
	}
	var input struct {
		Action string `json:"action"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || portalPowerCommands[input.Action].label == "" {
		return fiber.NewError(400, "Ungültige Aktion.")
	}
	db := s.DB.WithContext(c.Context())
	asset, err := portalPhotoAsset(db, c, false)
	if err != nil {
		return err
	}
	var agent struct {
		wolAgent
		AgentID     string
		LastSeen    *time.Time
		OfflineTime int64
		Locked      bool
	}
	err = portalFloorplanAssets(db, contact).Joins("JOIN agents_agent g ON g.id=a.agent_id").Where("a.id=?", asset).
		Select("g.agent_id, g.last_seen, g.offline_time, g.hostname, COALESCE(g.public_ip,'') AS public_ip, g.site_id, g.wmi_detail, " + portalPowerLockedSQL + " AS locked").Take(&agent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Dieses Gerät kann nicht ferngesteuert werden.")
	}
	if err != nil {
		return err
	}
	if agent.Locked {
		return fiber.NewError(403, portalPowerLockedMessage)
	}
	online := agentStatus(&agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime}, time.Now()) == "online"
	if input.Action == "wake" && online {
		return fiber.NewError(409, "Das Gerät ist bereits eingeschaltet.")
	}
	if input.Action != "wake" && !online {
		return fiber.NewError(409, "Das Gerät ist offline. Neustarten und Herunterfahren gehen nur bei eingeschalteten Geräten.")
	}
	command := portalPowerCommands[input.Action]
	debug := portalAuditInfo(c, contact)
	debug["asset_id"] = asset
	if err := audit.Write(db, audit.Entry{Username: contact.Email, Agent: &agent.Hostname, AgentID: &agent.AgentID, ObjectType: "agent", Action: "agent_power",
		AfterValue: map[string]any{"action": input.Action}, Message: "Customer portal " + input.Action + " requested by " + contact.Email, DebugInfo: debug}); err != nil {
		return err
	}
	if input.Action == "wake" {
		if s.NATS == nil {
			return fiber.NewError(503, "Gerätesteuerung ist derzeit nicht verfügbar.")
		}
		result, err := s.nativeWOL(c.Context(), clientIP(c), contact.Email, agent.AgentID, agent.wolAgent)
		if err != nil {
			return err
		}
		if result.status != 200 {
			return fiber.NewError(result.status, portalWOLMessage(result.code))
		}
		// The staff answer names the hostname; the portal shows only its own text.
		return c.JSON(fiber.Map{"detail": "Startsignal wurde gesendet. Das Gerät braucht einige Minuten, bis es online ist."})
	}
	if err := s.sendAgentPower(c.Context(), agent.AgentID, command.command); err != nil {
		if errors.Is(err, errAgentUnreachable) {
			return fiber.NewError(502, "Das Gerät hat nicht geantwortet. Bitte später erneut versuchen.")
		}
		return err
	}
	return c.JSON(fiber.Map{"detail": command.label + " wurde an das Gerät gesendet."})
}
