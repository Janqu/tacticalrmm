package httpapi

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentWOL(app *fiber.App) {
	app.Post("/agents/:agent_id/wol/", s.authenticate, require("can_send_wol"), s.agentWOL)
}

func (s *Server) agentWOL(c fiber.Ctx) error { return s.dispatchAgentWOL(c) }

func (s *Server) dispatchAgentWOL(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	var agent struct {
		Hostname, PublicIP string
		SiteID             int64
		WMIDetail          json.RawMessage
	}
	db := s.DB.WithContext(c.Context())
	if err := db.Table("agents_agent").Select("hostname,COALESCE(public_ip,'') AS public_ip,site_id,wmi_detail").Where("agent_id=?", id).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	return s.dispatchNativeWOL(c, id, agent)
}

func (s *Server) dispatchNativeWOL(c fiber.Ctx, targetID string, target struct {
	Hostname, PublicIP string
	SiteID             int64
	WMIDetail          json.RawMessage
}) error {
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging is not configured.")
	}
	mac, err := wolMAC(target.WMIDetail)
	if err != nil {
		if err := s.auditNativeWOL(c, targetID, target.Hostname, map[string]any{"outcome": "target_inventory_missing"}); err != nil {
			return err
		}
		return wolFailure(c, 400, "wol_target_inventory_missing", "Wake-on-LAN requires a current MAC address in agent inventory.")
	}
	broadcasts := wolBroadcasts(target.WMIDetail)
	hasNetworkHints := len(broadcasts) > 0
	var relays []wolRelay
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").
		Select("agent_id,COALESCE(public_ip,'') AS public_ip,wmi_detail,remote_control,last_seen").
		Where("site_id=? AND agent_id<>? AND last_seen IS NOT NULL AND last_seen >= ? - (offline_time * interval '1 minute')", target.SiteID, targetID, time.Now().UTC()).
		Order("last_seen DESC").Limit(25).Find(&relays).Error; err != nil {
		return err
	}
	discovered := len(relays)
	relays = prioritizeWOLRelays(relays, target.PublicIP, target.WMIDetail)
	if len(relays) == 0 {
		if err := s.auditNativeWOL(c, targetID, target.Hostname, map[string]any{"outcome": "no_eligible_relay", "relays_discovered": discovered}); err != nil {
			return err
		}
		return wolFailure(c, 400, "wol_no_eligible_relay", "Wake-on-LAN requires an eligible online relay agent in the same site.")
	}
	advertised := 0
	for _, relay := range relays {
		if wolRelayCapability(relay.RemoteControl) == 2 {
			advertised++
		}
	}
	if err := s.auditNativeWOL(c, targetID, target.Hostname, map[string]any{
		"outcome": "dispatching", "relay_candidates": len(relays), "advertised_wol_relays": advertised, "target_network_hints": hasNetworkHints,
	}); err != nil {
		return err
	}
	missingLocalNetworks := 0
	for _, relay := range relays {
		reply, err := s.NATS.Request(c.Context(), relay.AgentID, map[string]any{"func": "wol_send", "payload": map[string]string{
			"mac": mac, "broadcasts": strings.Join(broadcasts, ","),
		}}, 3*time.Second)
		if wolReplyConfirmed(reply, err) {
			return c.JSON("Wake-on-LAN sent to " + target.Hostname)
		}
		if data, ok := reply.(map[string]any); err == nil && ok && data["error"] == "broadcast target required" {
			missingLocalNetworks++
		}
	}
	if s.Logger != nil {
		s.Logger.Warn("Wake-on-LAN was not confirmed", "agent_id", targetID, "relays_contacted", len(relays), "target_network_hints", hasNetworkHints)
	}
	if !hasNetworkHints {
		if missingLocalNetworks == len(relays) {
			return wolFailure(c, 400, "wol_target_network_stale", "Neither target inventory nor eligible relays provide a usable IPv4 broadcast network.")
		}
		return wolFailure(c, 502, "wol_target_network_stale", "Wake-on-LAN relays could not confirm delivery and the target network inventory is stale or missing.")
	}
	return wolFailure(c, 502, "wol_unconfirmed", "Wake-on-LAN was sent to eligible relays but none confirmed delivery.")
}

type wolRelay struct {
	AgentID, PublicIP string
	WMIDetail         json.RawMessage
	RemoteControl     json.RawMessage
	LastSeen          time.Time
}

func prioritizeWOLRelays(relays []wolRelay, publicIP string, inventory json.RawMessage) []wolRelay {
	eligible := relays[:0]
	for _, relay := range relays {
		if wolRelayCapability(relay.RemoteControl) != 0 {
			eligible = append(eligible, relay)
		}
	}
	relays = eligible
	targetPrefix, hasPrefix := wolLANPrefix(inventory)
	sort.SliceStable(relays, func(i, j int) bool {
		score := func(relay wolRelay) int {
			capability := wolRelayCapability(relay.RemoteControl) * 10
			if publicIP != "" && relay.PublicIP == publicIP {
				return capability + 2
			}
			if prefix, ok := wolLANPrefix(relay.WMIDetail); hasPrefix && ok && prefix == targetPrefix {
				return capability + 1
			}
			return capability
		}
		return score(relays[i]) > score(relays[j])
	})
	if len(relays) > 5 {
		relays = relays[:5]
	}
	return relays
}

// 2 explicitly supports relay WOL, 1 is a compatibility fallback, 0 is
// explicitly unavailable or advertises a capability list without wol_relay.
func wolRelayCapability(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 1
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return 1
	}
	available, hasAvailable := value["available"].(bool)
	capabilities, hasCapabilities := value["capabilities"].([]any)
	if !hasAvailable || !available || !hasCapabilities {
		return 1
	}
	for _, capability := range capabilities {
		if capability == "wol_relay" {
			return 2
		}
	}
	return 0
}

func (s *Server) auditNativeWOL(c fiber.Ctx, agentID, hostname string, debug map[string]any) error {
	actor := principal(c).User.Username
	debug["ip"] = c.IP()
	return audit.Write(s.DB.WithContext(c.Context()), audit.Entry{
		Username: actor, Agent: &hostname, AgentID: &agentID, ObjectType: "agent", Action: "wake_on_lan",
		Message: actor + " requested Wake-on-LAN for " + hostname + ".", DebugInfo: debug,
	})
}

func wolFailure(c fiber.Ctx, status int, code, detail string) error {
	return c.Status(status).JSON(fiber.Map{"code": code, "detail": detail})
}

func wolReplyConfirmed(reply any, err error) bool {
	if err != nil {
		return false
	}
	data, ok := reply.(map[string]any)
	if !ok || data["status"] != "ok" && data["status"] != "partial" {
		return false
	}
	sent, ok := wireInt64(data["sent"])
	return ok && sent > 0
}

var wolMACPattern = regexp.MustCompile(`(?i)^[0-9a-f]{2}([-:][0-9a-f]{2}){5}$`)

func wolMAC(raw json.RawMessage) (string, error) {
	var data map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &data) != nil {
		return "", errors.New("missing inventory")
	}
	records := reportWMIRecords(data["network_config"])
	for _, record := range records {
		mac := strings.TrimSpace(pyStr(record["MACAddress"]))
		if wolMACPattern.MatchString(mac) {
			return mac, nil
		}
	}
	return "", errors.New("missing mac")
}

func wolLANPrefix(raw json.RawMessage) (string, bool) {
	var data map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &data) != nil {
		return "", false
	}
	for _, record := range reportWMIRecords(data["network_config"]) {
		ips := wolStringList(record["IPAddress"])
		subnets := wolStringList(record["IPSubnet"])
		for i, ip := range ips {
			if i >= len(subnets) {
				continue
			}
			addr, err := netip.ParseAddr(strings.TrimSpace(ip))
			if err != nil || !addr.Is4() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
				continue
			}
			bits, ok := wolIPv4MaskBits(strings.TrimSpace(subnets[i]))
			if !ok {
				continue
			}
			return netip.PrefixFrom(addr, bits).Masked().String(), true
		}
	}
	return "", false
}

func wolBroadcasts(raw json.RawMessage) []string {
	var data map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &data) != nil {
		return nil
	}
	seen := make(map[string]bool)
	var broadcasts []string
	for _, record := range reportWMIRecords(data["network_config"]) {
		ips, subnets := wolStringList(record["IPAddress"]), wolStringList(record["IPSubnet"])
		for i, ip := range ips {
			if i >= len(subnets) {
				continue
			}
			addr, err := netip.ParseAddr(strings.TrimSpace(ip))
			bits, ok := wolIPv4MaskBits(strings.TrimSpace(subnets[i]))
			if err != nil || !addr.Is4() || !ok {
				continue
			}
			bytes := addr.As4()
			value := binary.BigEndian.Uint32(bytes[:])
			mask := ^uint32(0) << uint(32-bits)
			binary.BigEndian.PutUint32(bytes[:], value|^mask)
			broadcast := netip.AddrFrom4(bytes).String()
			if !seen[broadcast] {
				seen[broadcast] = true
				broadcasts = append(broadcasts, broadcast)
				if len(broadcasts) == 8 {
					return broadcasts
				}
			}
		}
	}
	return broadcasts
}

func wolStringList(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if text := strings.TrimSpace(pyStr(item)); text != "" && text != "None" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func wolIPv4MaskBits(mask string) (int, bool) {
	addr, err := netip.ParseAddr(mask)
	if err != nil || !addr.Is4() {
		return 0, false
	}
	bytes := addr.As4()
	bits, seenZero := 0, false
	for _, b := range bytes {
		for i := 7; i >= 0; i-- {
			if b&(1<<uint(i)) != 0 {
				if seenZero {
					return 0, false
				}
				bits++
			} else {
				seenZero = true
			}
		}
	}
	if bits == 0 || bits == 32 {
		return 0, false
	}
	return bits, true
}
