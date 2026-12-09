package httpapi

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type dnsFilterPolicy struct {
	Domains  string `json:"domains"`
	Revision int64  `json:"revision"`
}

func normalizeFilterDomains(raw string) (string, error) {
	if len(raw) > 16384 {
		return "", fiber.ErrBadRequest
	}
	domains := strings.Fields(raw)
	if len(domains) > 64 {
		return "", fiber.ErrBadRequest
	}
	for i, s := range domains {
		d := strings.TrimSuffix(strings.ToLower(s), ".")
		if _, err := netip.ParseAddr(d); err == nil || len(d) > 253 || !strings.Contains(d, ".") || strings.HasPrefix(d[strings.LastIndexByte(d, '.')+1:], "rpz-") {
			return "", fiber.ErrBadRequest
		}
		for _, l := range strings.Split(d, ".") {
			if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
				return "", fiber.ErrBadRequest
			}
		}
		domains[i] = d
	}
	slices.Sort(domains)
	return strings.Join(slices.Compact(domains), "\n"), nil
}

func (s *Server) dnsFilter(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	write := c.Method() == fiber.MethodPut
	scope := c.Params("scope")
	if scope != "device" && scope != "site" {
		return fiber.ErrBadRequest
	}
	if !agentSecurityPolicyAllowed(p, write) || (write && scope == "site" && !p.Can("can_manage_sites")) {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	var update struct {
		Domains  *string `json:"domains"`
		Revision *int64  `json:"revision"`
		SiteID   int64   `json:"site_id"`
	}
	if write {
		if len(c.Body()) > 32768 || c.Bind().JSON(&update) != nil || update.Domains == nil || update.Revision == nil || *update.Revision < 0 {
			return fiber.ErrBadRequest
		}
		normalized, err := normalizeFilterDomains(*update.Domains)
		if err != nil {
			return err
		}
		update.Domains = &normalized
	}
	var device struct {
		ID, SiteID int64
		Hostname   string
	}
	var policy dnsFilterPolicy
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		query := agentScopeFor(tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Where("a.agent_id=?", id), p)
		if write {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "a"}})
		}
		if err := query.Select("a.id,a.site_id,a.hostname").Take(&device).Error; err != nil {
			return lookupError(err, "Agent")
		}
		col, target := "agent_id", device.ID
		if scope == "site" {
			col, target = "site_id", device.SiteID
			if write && update.SiteID != target {
				return fiber.ErrConflict
			}
		}
		if !write {
			return tx.Raw("SELECT domains,revision FROM go_dns_filter WHERE "+col+"=?", target).Scan(&policy).Error
		}
		var result *gorm.DB
		if *update.Revision == 0 {
			result = tx.Exec("INSERT INTO go_dns_filter ("+col+",domains,revision) VALUES (?,?,1) ON CONFLICT DO NOTHING", target, *update.Domains)
		} else {
			result = tx.Exec("UPDATE go_dns_filter SET domains=?,revision=revision+1 WHERE "+col+"=? AND revision=?", *update.Domains, target, *update.Revision)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.ErrConflict
		}
		policy = dnsFilterPolicy{Domains: *update.Domains, Revision: *update.Revision + 1}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, Agent: &device.Hostname, AgentID: &id, ObjectType: "agent", Action: "security_policy", Message: "DNS filter updated", AfterValue: map[string]any{"scope": scope, "target": target, "domains": policy.Domains, "revision": policy.Revision}})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"policy": policy, "site_id": device.SiteID, "can_edit": agentSecurityPolicyAllowed(p, true) && (scope != "site" || p.Can("can_manage_sites"))})
}

func (s *Server) dnsFilterForResolver(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	var policy dnsFilterPolicy
	join := "f.agent_id=a.id"
	switch c.Params("scope") {
	case "device":
	case "site":
		join = "f.site_id=a.site_id"
	default:
		return fiber.ErrBadRequest
	}
	err = s.DB.WithContext(c.Context()).Raw("SELECT COALESCE(f.domains,'') AS domains, COALESCE(f.revision,0) AS revision FROM agents_agent a LEFT JOIN go_dns_filter f ON "+join+" WHERE a.id=?", id).Scan(&policy).Error
	if err != nil {
		return err
	}
	return c.JSON(policy)
}
