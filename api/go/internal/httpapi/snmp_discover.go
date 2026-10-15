package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const snmpDiscoverTimeout = 125 * time.Second

var snmpProbeUnlock = redis.NewScript(`if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) end return 0`)

func (s *Server) registerSNMPDiscover(app *fiber.App) {
	app.Post("/qdt_snmp/discover/", s.authenticate, require("can_manage_sites"), require("can_run_scripts"), s.discoverSNMPDevice)
}

type snmpDiscoverConnection struct {
	Site, Port, ProbeAgent int64
	Community              string
}

func parseSNMPDiscoverConnection(input map[string]json.RawMessage) (snmpDiscoverConnection, error) {
	out := snmpDiscoverConnection{Port: 161, Community: "public"}
	problems := validationError{}
	for _, field := range []string{"site", "port", "probe_agent"} {
		raw, exists := input[field]
		if !exists {
			if field == "site" {
				problems[field] = []string{"This field is required."}
			}
			continue
		}
		if field == "probe_agent" && jsonType(raw) == "NoneType" {
			continue
		}
		number, messages := positiveIntegerField(raw)
		if len(messages) == 0 && number < 1 || len(messages) > 0 && messages[0] == "Ensure this value is greater than or equal to 0." {
			messages = []string{"Ensure this value is greater than or equal to 1."}
		}
		if len(messages) == 0 && field == "port" && number > 65535 {
			messages = []string{"Ensure this value is less than or equal to 65535."}
		}
		if len(messages) > 0 {
			problems[field] = messages
			continue
		}
		switch field {
		case "site":
			out.Site = number
		case "port":
			out.Port = number
		case "probe_agent":
			out.ProbeAgent = number
		}
	}
	if raw, exists := input["community"]; exists {
		value, problem := charSpec(255, false, false)(raw)
		if problem != nil {
			problems["community"] = problem.([]string)
		} else {
			out.Community = value.(string)
		}
	}
	if _, invalid := problems["community"]; !invalid {
		if err := validateSNMPDiscoverCommunity(out.Community); err != nil {
			problems["community"] = []string{err.Error()}
		}
	}
	if len(problems) > 0 {
		return out, problems
	}
	return out, nil
}

func validateSNMPDiscoverCommunity(value string) error {
	if strings.HasPrefix(value, "-") || strings.Contains(value, "{{") || strings.Contains(value, "}}") || strings.ContainsAny(value, "\n\r\x00") {
		return errors.New("Community contains unsupported argument/template syntax.")
	}
	if value == "" || utf8.RuneCountInString(value) > 255 || !utf8.ValidString(value) {
		return errors.New("Community must contain 1–255 characters.")
	}
	return nil
}

func snmpDiscoverHost(raw json.RawMessage) (string, error) {
	value := ""
	var decoded any
	if len(raw) > 0 && json.Unmarshal(raw, &decoded) == nil && jsonTruthy(decoded) {
		switch v := decoded.(type) {
		case string:
			value = v
		case bool:
			value = "True"
		case float64:
			value = string(raw)
			if strings.ContainsAny(value, ".eE") {
				value = snmpFloat(v)
			}
		default:
			value = string(raw)
		}
	}

	value = strings.TrimSpace(value)
	if value == "" {
		return "", alertActionError("site and ip are required")
	}
	if _, err := netip.ParseAddr(value); err == nil {
		return value, nil
	}
	length := len(value)
	if strings.HasSuffix(value, ".") {
		length--
	}
	if length > 253 || !snmpHostname.MatchString(value) {
		return "", alertActionError("ip must be an ip address or a hostname")
	}
	return value, nil
}

func (s *Server) discoverSNMPDevice(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	connection, err := parseSNMPDiscoverConnection(input)
	if err != nil {
		return err
	}
	host, err := snmpDiscoverHost(input["ip"])
	if problem, ok := err.(alertActionError); ok {
		return c.Status(400).JSON(string(problem))
	}
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	if err := hasPermOnObject(db, c, true, connection.Site); err != nil {
		return err
	}
	if strings.Contains(connection.Community, "•") && len(input["device"]) > 0 && jsonType(input["device"]) != "NoneType" && string(input["device"]) != "0" && string(input["device"]) != "false" && string(input["device"]) != `""` {
		id, messages := relatedID(input["device"])
		if len(messages) > 0 {
			return validationError{"device": messages}
		}
		var row struct{ Community string }
		if err := db.Table("qdt_snmp_snmpdevice").Select("community").Where("id=? AND site_id=?", id, connection.Site).Take(&row).Error; err != nil {
			return lookupError(err, "SnmpDevice")
		}
		connection.Community = row.Community
	}
	// Stored masked values are untrusted too; validate after resolving the secret.
	if err := validateSNMPDiscoverCommunity(connection.Community); err != nil {
		return validationError{"community": {err.Error()}}
	}
	agent, err := pickSNMPDiscoveryAgent(db, connection.Site, connection.ProbeAgent, time.Now())
	if err != nil {
		return err
	}
	if agent.ID == 0 {
		return c.Status(400).JSON("no online agent at this site to probe from")
	}
	if err := s.hasPermOnAgent(c, agent.AgentID); err != nil {
		return err
	}
	return s.runSNMPDiscovery(c, agent, host, connection)
}

func pickSNMPDiscoveryAgent(db *gorm.DB, siteID, selected int64, now time.Time) (snmpProvisionAgent, error) {
	query := db.Table("agents_agent").Select("id,site_id,agent_id,hostname,monitoring_type,last_seen,offline_time,overdue_time").Where("site_id=?", siteID)
	var agent snmpProvisionAgent
	if selected != 0 {
		err := query.Where("id=?", selected).Take(&agent).Error
		return agent, lookupError(err, "Agent")
	}
	var configured int64
	if err := db.Table("autotasks_automatedtask t").Joins("JOIN agents_agent a ON a.id=t.agent_id").Where("t.name=? AND a.site_id=?", "QDT SNMP Poller", siteID).Select("t.agent_id").Order("t.id").Limit(1).Scan(&configured).Error; err != nil {
		return agent, err
	}
	if configured != 0 {
		if err := query.Where("id=?", configured).Take(&agent).Error; err != nil {
			return agent, err
		}
		if !agent.online(now) {
			return snmpProvisionAgent{}, nil
		}
		return agent, nil
	}
	var agents []snmpProvisionAgent
	if err := query.Order("monitoring_type,id").Find(&agents).Error; err != nil {
		return agent, err
	}
	for _, candidate := range agents {
		if candidate.online(now) {
			return candidate, nil
		}
	}
	return agent, nil
}

func (s *Server) runSNMPDiscovery(c fiber.Ctx, agent snmpProvisionAgent, host string, connection snmpDiscoverConnection) error {
	if s.Cache == nil {
		return fiber.NewError(503, "Probe concurrency control is unavailable.")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Probe transport is unavailable.")
	}
	key := fmt.Sprintf(":1:qdt-snmp-probe-lock-%d", principal(c).User.ID)
	token := rand.Text()
	locked, err := s.Cache.SetNX(c.Context(), key, token, 130*time.Second).Result()
	if err != nil {
		return fiber.NewError(503, "Probe concurrency control is unavailable.")
	}
	if !locked {
		return c.Status(400).JSON("another probe run is still in flight, wait for it")
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = snmpProbeUnlock.Run(ctx, s.Cache, []string{key}, token).Err()
	}()
	payload := map[string]any{"func": "snmp_dump", "payload": map[string]any{"host": host, "port": strconv.FormatInt(connection.Port, 10), "community": connection.Community}}
	ctx, cancel := context.WithTimeout(c.Context(), snmpDiscoverTimeout)
	reply, requestErr := requestNativeSNMPDump(ctx, agent.AgentID, payload, s.NATS.Request)
	cancel()
	var capabilityError *fiber.Error
	if errors.As(requestErr, &capabilityError) {
		return capabilityError
	}
	switch {
	case errors.Is(requestErr, agentbus.ErrTimeout):
		reply = "timeout"
	case errors.Is(requestErr, agentbus.ErrUnavailable):
		reply = "natsdown"
	case requestErr != nil:
		reply = "invalid-agent-reply"
	}
	sanitized, _ := redactSNMPDiscovery(reply, connection.Community, 0)
	// Sanitize the complete audit projection; communities can also appear in
	// hostnames, keys and values returned by a faulty probe.
	safePayload, _ := redactSNMPDiscovery(payload, connection.Community, 0)
	redactText := func(value string) string {
		safe, _ := redactSNMPDiscovery(value, connection.Community, 0)
		return safe.(string)
	}
	username := redactText(principal(c).User.Username)
	hostname := redactText(agent.Hostname)
	agentID := redactText(agent.AgentID)
	auditCtx, cancelAudit := context.WithTimeout(context.Background(), 5*time.Second)
	err = audit.Write(s.DB.WithContext(auditCtx), audit.Entry{Username: username, Agent: &hostname, AgentID: &agentID, Action: "discover", ObjectType: "snmp_discovery", BeforeValue: safePayload.(map[string]any), AfterValue: sanitized, Message: username + " requested native SNMP discovery on " + hostname, DebugInfo: map[string]any{"ip": redactText(c.IP())}})
	cancelAudit()
	if err != nil {
		return err
	}
	status, value := snmpDiscoveryResponse(reply, agent.Hostname, connection.Community)
	value, _ = redactSNMPDiscovery(value, connection.Community, 0)
	return c.Status(status).JSON(value)
}

func requestNativeSNMPDump(ctx context.Context, agentID string, payload map[string]any, request func(context.Context, string, map[string]any, time.Duration) (any, error)) (any, error) {
	capability, err := request(ctx, agentID, map[string]any{"func": "snmp_capabilities"}, time.Second)
	caps, ok := capability.(map[string]any)
	if err != nil || !ok || caps["snmp_dump"] != true {
		return nil, fiber.NewError(409, "Native SNMP discovery is unavailable. Update the probe agent and install its Go SNMP binary.")
	}
	return request(ctx, agentID, payload, snmpDiscoverTimeout)
}

// Agent output can contain JSON inside strings (stdout), escaped secrets, and
// secret-bearing keys. Sanitize every level, with a recursion bound independent
// of the wire decoder; never modify the original reply before parsing stdout.
func redactSNMPDiscovery(value any, secret string, depth int) (any, bool) {
	if secret == "" {
		return value, false
	}
	if depth > 64 {
		return "[redacted]", true
	}
	switch v := value.(type) {
	case string:
		decoded, parseErr := decodeSNMPDiscoveryJSON(v)
		if parseErr == nil {
			safe, changed := redactSNMPDiscovery(decoded, secret, depth+1)
			if changed {
				if raw, err := json.Marshal(safe); err == nil {
					return string(raw), true
				}
			}
		}
		safe := strings.ReplaceAll(v, secret, "[redacted]")
		return safe, safe != v
	case []string:
		out := make([]string, len(v))
		changed := false
		for i, item := range v {
			safe, change := redactSNMPDiscovery(item, secret, depth+1)
			out[i] = safe.(string)
			changed = changed || change
		}
		return out, changed
	case []any:
		out := make([]any, len(v))
		changed := false
		for i, item := range v {
			safe, change := redactSNMPDiscovery(item, secret, depth+1)
			out[i] = safe
			changed = changed || change
		}
		return out, changed
	case map[string]any:
		out := make(map[string]any, len(v))
		changed := false
		for key, item := range v {
			safeKey := strings.ReplaceAll(key, secret, "[redacted]")
			safe, change := redactSNMPDiscovery(item, secret, depth+1)
			out[safeKey] = safe
			changed = changed || change || safeKey != key
		}
		return out, changed
	default:
		return value, false
	}
}

func snmpDiscoveryResponse(reply any, hostname, secret string) (int, any) {
	if text, ok := reply.(string); ok {
		if text == "timeout" {
			return 400, "the probe agent " + hostname + " did not answer in time"
		}
		if text == "natsdown" {
			return 400, "the agent cannot be reached right now"
		}
	}
	result, ok := reply.(map[string]any)
	if !ok {
		return 400, "unexpected answer from the probe agent"
	}
	if snmpDiscoverTruthy(result["retcode"]) {
		detail := result["stderr"]
		if !snmpDiscoverTruthy(detail) {
			detail = result["stdout"]
		}
		if !snmpDiscoverTruthy(detail) {
			detail = "unknown error"
		}
		text, ok := detail.(string)
		if !ok {
			return 400, "unexpected answer from the probe agent"
		}
		safe, _ := redactSNMPDiscovery(strings.TrimSpace(text), secret, 0)
		return 400, "the probe failed on " + hostname + ": " + safe.(string)
	}
	stdout, ok := result["stdout"].(string)
	if !ok {
		return 400, "the probe did not return json"
	}
	decoded, parseErr := decodeSNMPDiscoveryJSON(stdout)
	if parseErr != nil {
		return 400, "the probe did not return json"
	}
	safe, _ := redactSNMPDiscovery(decoded, secret, 0)
	return 200, safe
}

func snmpDiscoverTruthy(value any) bool {
	switch n := value.(type) {
	case int64:
		return n != 0
	case uint64:
		return n != 0
	case int:
		return n != 0
	case float64:
		return n != 0
	case float32:
		return n != 0
	default:
		return pyTruthy(value)
	}
}

func decodeSNMPDiscoveryJSON(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("invalid probe JSON")
	}
	return value, nil
}
