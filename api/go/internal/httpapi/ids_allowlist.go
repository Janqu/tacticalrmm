package httpapi

import (
	"net/netip"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type idsException struct {
	Scope string `json:"scope"`
	IP    string `json:"ip"`
}

const idsRulesSQL = `SELECT CASE WHEN r.site_id IS NULL THEN 'device' ELSE 'site' END AS scope, host(r.ip) AS ip
 FROM agents_agent a JOIN go_ids_allowlist r ON r.agent_id=a.id OR r.site_id=a.site_id WHERE a.id=? ORDER BY scope,r.ip`

func (s *Server) idsExceptions(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	write := c.Method() != fiber.MethodGet
	if !agentSecurityPolicyAllowed(p, write) {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	var device struct {
		ID, SiteID int64
		Hostname   string
	}
	db := s.DB.WithContext(c.Context())
	base := agentScopeFor(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Where("a.agent_id=?", id), p)
	if err := base.Select("a.id,a.site_id,a.hostname").Take(&device).Error; err != nil {
		return lookupError(err, "Agent")
	}
	if !write {
		rules := []idsException{}
		if err := db.Raw(idsRulesSQL, device.ID).Scan(&rules).Error; err != nil {
			return err
		}
		blocks, applied, err := s.NATS.IDSBlocks(c.Context(), id)
		return c.JSON(fiber.Map{"rules": rules, "blocks": blocks, "online_report": err == nil, "applied": applied, "can_edit": agentSecurityPolicyAllowed(p, true), "can_edit_site": agentSecurityPolicyAllowed(p, true) && p.Can("can_manage_sites"), "site_id": device.SiteID})
	}
	var input struct {
		Scope, IP string
		SiteID    int64 `json:"site_id"`
	}
	if err := c.Bind().JSON(&input); err != nil {
		return fiber.ErrBadRequest
	}
	addr, err := netip.ParseAddr(input.IP)
	if err != nil || addr.Zone() != "" || addr.IsMulticast() || addr.IsUnspecified() {
		return fiber.ErrBadRequest
	}
	column, scopeID := "agent_id", device.ID
	switch input.Scope {
	case "device":
	case "site":
		if !p.Can("can_manage_sites") {
			return errForbidden()
		}
		if input.SiteID != device.SiteID {
			return fiber.ErrConflict
		}
		column, scopeID = "site_id", device.SiteID
	default:
		return fiber.ErrBadRequest
	}
	ip := addr.Unmap().String()
	err = db.Transaction(func(tx *gorm.DB) error {
		var current struct{ SiteID int64 }
		if err := tx.Table("agents_agent").Select("site_id").Where("id=?", device.ID).Clauses(clause.Locking{Strength: "SHARE"}).Take(&current).Error; err != nil {
			return err
		}
		if current.SiteID != device.SiteID {
			return fiber.ErrConflict
		}
		var result *gorm.DB
		if c.Method() == fiber.MethodDelete {
			result = tx.Exec("DELETE FROM go_ids_allowlist WHERE "+column+"=? AND ip=?::inet", scopeID, ip)
		} else {
			result = tx.Exec("INSERT INTO go_ids_allowlist ("+column+",ip) VALUES (?,?::inet) ON CONFLICT DO NOTHING", scopeID, ip)
		}
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, Agent: &device.Hostname, AgentID: &id, ObjectType: "agent", Action: "security_policy", Message: "IPS allowlist " + c.Method(), AfterValue: map[string]any{"scope": input.Scope, "scope_id": scopeID, "ip": ip}})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (s *Server) idsAgentAllowlist(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	var rules []idsException
	if err = s.DB.WithContext(c.Context()).Raw(idsRulesSQL, id).Scan(&rules).Error; err != nil {
		return err
	}
	ips := make([]string, 0, len(rules))
	for _, rule := range rules {
		ips = append(ips, rule.IP)
	}
	return c.JSON(fiber.Map{"ids_allowlist": ips})
}
