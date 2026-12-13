package httpapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentWOL(app *fiber.App) {
	app.Post("/agents/:agent_id/wol/", s.authenticate, require("can_send_wol"), s.agentWOL)
}

func (s *Server) agentWOL(c fiber.Ctx) error { return s.dispatchAgentWOL(c) }

type wolAgent struct {
	Hostname, PublicIP string
	SiteID             int64
	WMIDetail          json.RawMessage `gorm:"column:wmi_detail"`
}

const wolAgentColumns = "hostname,COALESCE(public_ip,'') AS public_ip,site_id,wmi_detail"

func (s *Server) dispatchAgentWOL(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	var agent wolAgent
	db := s.DB.WithContext(c.Context())
	if err := db.Table("agents_agent").Select(wolAgentColumns).Where("agent_id=?", id).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	return s.dispatchNativeWOL(c, principal(c).User.Username, id, agent)
}

// dispatchNativeWOL is shared by staff and the customer portal; actor names the
// requester in the audit log. Callers check permission and scope first.
func (s *Server) dispatchNativeWOL(c fiber.Ctx, actor, targetID string, target wolAgent) error {
	r, err := s.nativeWOL(c.Context(), clientIP(c), actor, targetID, target)
	if err != nil {
		return err
	}
	if r.status != 200 {
		return wolFailure(c, r.status, r.code, r.detail)
	}
	if c.Query("observe") == "1" {
		return c.JSON(fiber.Map{"message": r.message, "sent_after": r.sentAfter})
	}
	return c.JSON(r.message)
}

// wolResult is a Wake-on-LAN outcome: status 200 with message, or a failure code.
type wolResult struct {
	status                int
	code, detail, message string
	sentAfter             time.Time
}

// nativeWOL needs no request context, so portal group actions can wake devices in the background.
func (s *Server) nativeWOL(ctx context.Context, ip, actor, targetID string, target wolAgent) (wolResult, error) {
	if s.NATS == nil {
		return wolResult{}, fiber.NewError(503, "Agent messaging is not configured.")
	}
	auditWOL := func(debug map[string]any) error {
		return s.auditNativeWOL(ctx, ip, actor, targetID, target.Hostname, debug)
	}
	targets := wolTargets(target.WMIDetail)
	if len(targets) == 0 {
		if err := auditWOL(map[string]any{"outcome": "target_inventory_missing"}); err != nil {
			return wolResult{}, err
		}
		return wolResult{status: 400, code: "wol_target_inventory_missing", detail: "Wake-on-LAN requires a current MAC address in agent inventory."}, nil
	}
	hasNetworkHints := false
	for _, target := range targets {
		hasNetworkHints = hasNetworkHints || len(target.Broadcasts) > 0
	}
	var relays []wolRelay
	if err := s.DB.WithContext(ctx).Table("agents_agent").
		Select("agent_id,COALESCE(public_ip,'') AS public_ip,wmi_detail,remote_control,last_seen").
		Where("site_id=? AND agent_id<>? AND last_seen IS NOT NULL AND last_seen >= CAST(? AS timestamptz) - (offline_time * interval '1 minute')", target.SiteID, targetID, time.Now().UTC()).
		Order("last_seen DESC, agent_id").Find(&relays).Error; err != nil {
		return wolResult{}, err
	}
	discovered := len(relays)
	relays = prioritizeWOLRelays(relays, target.PublicIP, target.WMIDetail)
	if len(relays) == 0 {
		if err := auditWOL(map[string]any{"outcome": "no_eligible_relay", "relays_discovered": discovered}); err != nil {
			return wolResult{}, err
		}
		return wolResult{status: 400, code: "wol_no_eligible_relay", detail: "Wake-on-LAN requires an eligible online relay agent in the same site."}, nil
	}
	advertised := 0
	for _, relay := range relays {
		if wolRelayCapability(relay.RemoteControl) == 2 {
			advertised++
		}
	}
	if err := auditWOL(map[string]any{
		"outcome": "dispatching", "relay_candidates": len(relays), "advertised_wol_relays": advertised, "target_network_hints": hasNetworkHints,
	}); err != nil {
		return wolResult{}, err
	}
	dispatchedAfter := time.Now().UTC()
	confirmed, missingLocalNetworks := dispatchWOLRequests(ctx, relays, targets, s.NATS.Request)
	if confirmed > 0 {
		return wolResult{status: 200, message: "Wake-on-LAN sent to " + target.Hostname, sentAfter: dispatchedAfter}, nil
	}
	if s.Logger != nil {
		s.Logger.Warn("Wake-on-LAN was not confirmed", "agent_id", targetID, "relays_contacted", len(relays), "target_network_hints", hasNetworkHints)
	}
	if !hasNetworkHints {
		if missingLocalNetworks == len(relays)*len(targets) {
			return wolResult{status: 400, code: "wol_target_network_stale", detail: "Neither target inventory nor eligible relays provide a usable IPv4 broadcast network."}, nil
		}
		return wolResult{status: 502, code: "wol_target_network_stale", detail: "Wake-on-LAN relays could not confirm delivery and the target network inventory is stale or missing."}, nil
	}
	return wolResult{status: 502, code: "wol_unconfirmed", detail: "Wake-on-LAN was sent to eligible relays but none confirmed delivery."}, nil
}

// A successful UDP write confirms sending only, so every selected relay is tried.
func dispatchWOLRequests(ctx context.Context, relays []wolRelay, targets []wolTarget, request func(context.Context, string, map[string]any, time.Duration) (any, error)) (confirmed, missingNetworks int) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, relay := range relays {
		wg.Go(func() {
			for _, target := range targets {
				if ctx.Err() != nil {
					return
				}
				reply, err := request(ctx, relay.AgentID, map[string]any{"func": "wol_send", "payload": map[string]string{
					"mac": target.MAC, "broadcasts": strings.Join(target.Broadcasts, ","),
				}}, 3*time.Second)
				mu.Lock()
				if wolReplyConfirmed(reply, err) {
					confirmed++
				}
				if data, ok := reply.(map[string]any); err == nil && ok && data["error"] == "broadcast target required" {
					missingNetworks++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return
}

type wolRelay struct {
	AgentID, PublicIP string
	WMIDetail         json.RawMessage `gorm:"column:wmi_detail"`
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
	targetPrefixes := wolLANPrefixes(inventory)
	scores := make(map[string]int, len(relays))
	score := func(relay wolRelay) int {
		capability := wolRelayCapability(relay.RemoteControl)
		for _, prefix := range wolLANPrefixes(relay.WMIDetail) {
			for _, targetPrefix := range targetPrefixes {
				if prefix == targetPrefix {
					return capability + 100
				}
			}
		}
		if publicIP != "" && relay.PublicIP == publicIP {
			return capability + 10
		}
		return capability
	}
	for _, relay := range relays {
		scores[relay.AgentID] = score(relay)
	}
	sort.SliceStable(relays, func(i, j int) bool {
		return scores[relays[i].AgentID] > scores[relays[j].AgentID]
	})
	if len(relays) > 5 {
		relays = relays[:5]
	}
	return relays
}

// 2 explicitly supports relay WOL, 1 is a compatibility fallback, and 0
// advertises an available remote-control capability list without wol_relay.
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

func (s *Server) auditNativeWOL(ctx context.Context, ip, actor, agentID, hostname string, debug map[string]any) error {
	debug["ip"] = ip
	return audit.Write(s.DB.WithContext(ctx), audit.Entry{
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

type wolTarget struct {
	MAC        string
	Broadcasts []string
}

func wolTargets(raw json.RawMessage) []wolTarget {
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		return nil
	}
	var targets []wolTarget
	seen := make(map[string]int)
	for _, record := range reportWMIRecords(data["network_config"]) {
		mac, err := net.ParseMAC(strings.TrimSpace(pyStr(record["MACAddress"])))
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
			continue
		}
		inventory, _ := json.Marshal(map[string]any{"network_config": []any{record}})
		broadcasts := wolBroadcasts(inventory)
		key := strings.ToUpper(mac.String())
		if index, ok := seen[key]; ok {
			for _, broadcast := range broadcasts {
				found := false
				for _, existing := range targets[index].Broadcasts {
					found = found || existing == broadcast
				}
				if !found {
					targets[index].Broadcasts = append(targets[index].Broadcasts, broadcast)
				}
			}
			continue
		}
		seen[key] = len(targets)
		targets = append(targets, wolTarget{MAC: key, Broadcasts: broadcasts})
	}
	return targets
}

func wolLANPrefixes(raw json.RawMessage) []netip.Prefix {
	var data map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &data) != nil {
		return nil
	}
	var prefixes []netip.Prefix
	for _, record := range reportWMIRecords(data["network_config"]) {
		ips := wolStringList(record["IPAddress"])
		subnets := wolStringList(record["IPSubnet"])
		for i, ip := range ips {
			if i >= len(subnets) {
				continue
			}
			addr, err := netip.ParseAddr(strings.TrimSpace(ip))
			if err != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
				continue
			}
			bits, ok := wolIPv4MaskBits(strings.TrimSpace(subnets[i]))
			if !ok {
				continue
			}
			prefixes = append(prefixes, netip.PrefixFrom(addr, bits).Masked())
		}
	}
	return prefixes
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
			if err != nil || !addr.Is4() || !ok || addr.IsUnspecified() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() {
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
			out = append(out, strings.TrimSpace(pyStr(item)))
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
	if bits == 0 || bits >= 31 {
		return 0, false
	}
	return bits, true
}
