package httpapi

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

var agentSecurityFeatures = []string{
	"packet_capture", "outbound_alerts", "process_attribution", "snort_rules",
	"authentication_logs", "http_access_logs", "siem_export",
}

type agentSecurityPolicyUpdate struct {
	DNSDomains       *[]string `json:"dns_domains,omitempty"`
	Revision         string    `json:"revision"`
	Enabled          *bool     `json:"enabled"`
	DetectionLevel   *int      `json:"detection_level"`
	BlockingLevel    *int      `json:"blocking_level"`
	DisabledFeatures *[]string `json:"disabled_features"`
}

type agentSecurityPolicy struct {
	DNSDomains         *[]string `json:"dns_domains,omitempty"`
	Revision           string    `json:"revision"`
	Enabled            bool      `json:"enabled"`
	DetectionLevel     int       `json:"detection_level"`
	BlockingLevel      int       `json:"blocking_level"`
	DisabledFeatures   []string  `json:"disabled_features"`
	SupportedFeatures  []string  `json:"supported_features"`
	SnortConfigured    bool      `json:"snort_configured"`
	HTTPLogsConfigured bool      `json:"http_logs_configured"`
	FirewallError      string    `json:"firewall_error,omitempty"`
	CanEdit            bool      `json:"can_edit"`
}

func (s *Server) registerAgentSecurityPolicy(app *fiber.App) {
	app.Get("/ids-policy/:agentid/dns-filter/:scope/", s.authenticateAgentCallback, s.dnsFilterForResolver)
	app.Add([]string{fiber.MethodGet, fiber.MethodPut}, "/agents/:agent_id/dns-filter/:scope/", s.authenticate, s.dnsFilter)
	app.Get("/ids-policy/:agentid/allowlist/", s.authenticateAgentCallback, s.idsAgentAllowlist)
	app.Add([]string{fiber.MethodGet, fiber.MethodPost, fiber.MethodDelete}, "/agents/:agent_id/ids-exceptions/", s.authenticate, s.idsExceptions)
	app.Get("/agents/:agent_id/security-policy/", s.authenticate, s.agentSecurityPolicy)
	app.Put("/agents/:agent_id/security-policy/", s.authenticate, s.agentSecurityPolicy)
}

func agentSecurityPolicyAllowed(p *accounts.Principal, write bool) bool {
	if p == nil || p.User.AgentID != nil || p.User.IsInstallerUser || !p.Can("can_list_agents") || !p.Can("can_list_alerts") {
		return false
	}
	return !write || (p.Can("can_edit_agent") && p.Can("can_manage_alerts"))
}

func (s *Server) agentSecurityPolicy(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	write := c.Method() == fiber.MethodPut
	if !agentSecurityPolicyAllowed(p, write) {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var agent struct{ Hostname, Version string }
	if err := db.Table("agents_agent").Select("hostname, version").Where("agent_id = ?", id).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	// qdt20 and earlier do not implement ids_policy. Probe unrecognized build versions.
	if agentUpdateOlder(agent.Version, "2.11.1-qdt21") {
		return c.Status(fiber.StatusUnprocessableEntity).JSON(fiber.Map{
			"code": "agent_update_required", "version": agent.Version,
			"detail": "This agent version does not support security policies.",
		})
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging is not configured.")
	}
	request := map[string]any{"func": "ids_policy"}
	timeout := 8 * time.Second
	if write {
		timeout = 16 * time.Second
		update, err := parseAgentSecurityPolicy(c.Body())
		if err != nil {
			return err
		}
		data, err := json.Marshal(update)
		if err != nil {
			return err
		}
		if err := audit.Write(db, audit.Entry{
			Username: p.User.Username, Agent: &agent.Hostname, AgentID: &id, ObjectType: "agent", Action: "security_policy",
			Message: p.User.Username + " requested a security policy change on " + agent.Hostname + ".",
			AfterValue: map[string]any{
				"enabled": *update.Enabled, "detection_level": *update.DetectionLevel,
				"dns_domains": update.DNSDomains, "blocking_level": *update.BlockingLevel, "disabled_features": *update.DisabledFeatures,
			}, DebugInfo: map[string]any{"ip": clientIP(c)},
		}); err != nil {
			return err
		}
		request["payload"] = map[string]string{"policy": string(data)}
	}

	reply, err := s.NATS.Request(c.Context(), id, request, timeout)
	if errors.Is(err, agentbus.ErrTimeout) {
		if write {
			return fiber.NewError(504, "No confirmation from agent. Reload the policy before retrying.")
		}
		return fiber.NewError(503, "Agent unavailable or security policy unsupported by this version.")
	}
	if err != nil {
		return fiber.NewError(502, "Could not read the agent security policy.")
	}
	policy, err := decodeAgentSecurityPolicy(reply)
	if err != nil {
		return err
	}
	policy.CanEdit = agentSecurityPolicyAllowed(p, true)
	return c.JSON(policy)
}

func parseAgentSecurityPolicy(body []byte) (agentSecurityPolicyUpdate, error) {
	var update agentSecurityPolicyUpdate
	var fields map[string]json.RawMessage
	if len(body) > 4096 || json.Unmarshal(body, &fields) != nil || (len(fields) != 5 && !(len(fields) == 6 && updateHasDomains(fields))) || json.Unmarshal(body, &update) != nil ||
		!validAgentSecurityRevision(update.Revision) || update.Enabled == nil || update.DetectionLevel == nil ||
		update.BlockingLevel == nil || update.DisabledFeatures == nil {
		return update, fiber.NewError(400, "Incomplete or invalid security policy.")
	}
	if *update.DetectionLevel < 0 || *update.DetectionLevel > 3 || *update.BlockingLevel < 0 ||
		*update.BlockingLevel > *update.DetectionLevel || (*update.Enabled && *update.DetectionLevel == 0) {
		return update, fiber.NewError(400, "Invalid detection or blocking level.")
	}
	for i, feature := range *update.DisabledFeatures {
		if !slices.Contains(agentSecurityFeatures, feature) || slices.Contains((*update.DisabledFeatures)[:i], feature) {
			return update, fiber.NewError(400, "Unknown or duplicate security feature.")
		}
	}
	return update, nil
}

func updateHasDomains(fields map[string]json.RawMessage) bool {
	data, ok := fields["dns_domains"]
	return ok && string(data) != "null"
}

func validAgentSecurityRevision(revision string) bool {
	if len(revision) != 64 {
		return false
	}
	_, err := hex.DecodeString(revision)
	return err == nil
}

func decodeAgentSecurityPolicy(reply any) (agentSecurityPolicy, error) {
	var policy agentSecurityPolicy
	data, err := json.Marshal(reply)
	if err != nil || len(data) > 16384 {
		return policy, fiber.NewError(502, "Invalid agent security policy reply.")
	}
	var result struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(data, &result) == nil {
		switch result.Code {
		case "policy_conflict":
			return policy, fiber.NewError(409, "Security policy changed. Reload before saving.")
		case "invalid_policy":
			return policy, fiber.NewError(400, "Agent rejected the security policy.")
		case "store_failed":
			return policy, fiber.NewError(502, "Agent could not persist the security policy.")
		}
	}
	if json.Unmarshal(data, &policy) != nil || !validAgentSecurityRevision(policy.Revision) ||
		policy.DisabledFeatures == nil || policy.SupportedFeatures == nil || policy.DetectionLevel < 0 ||
		policy.DetectionLevel > 3 || policy.BlockingLevel < 0 || policy.BlockingLevel > policy.DetectionLevel {
		return policy, fiber.NewError(502, "Invalid agent security policy reply.")
	}
	return policy, nil
}
