package httpapi

import (
	"errors"
	"fmt"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) registerSnmpProbeDevices(app *fiber.App) {
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_snmp/probe/:agentid/devices/", s.authenticateSNMPProbe, s.snmpProbeDevices)
	app.Post("/qdt_snmp/probe/:agentid/devices/", s.authenticateSNMPProbe, s.ingestSNMPProbe)
}

// Polling credentials are separate from dashboard/agent tokens. Ignore the
// Authorization header: only the site's dedicated X-API-KEY grants this route.
func (s *Server) authenticateSNMPProbe(c fiber.Ctx) error {
	p, err := s.Auth.Authenticate(c.Context(), "", c.Get("X-API-KEY"), false)
	if err != nil {
		var auth *accounts.AuthError
		if errors.As(err, &auth) {
			return fiber.NewError(403, auth.Detail)
		}
		return err
	}
	c.Locals("principal", p)
	return c.Next()
}

type snmpProbeAgent struct{ ID, SiteID int64 }

func (s *Server) snmpProbeScope(c fiber.Ctx) (snmpProbeAgent, error) {
	var agent snmpProbeAgent
	p := principal(c)
	if !p.Can("can_list_sites") {
		return agent, errForbidden()
	}
	db := s.DB.WithContext(c.Context())
	if err := db.Table("agents_agent").Select("id,site_id").Where("agent_id=?", c.Params("agentid")).Take(&agent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return agent, fiber.NewError(404, "No Agent matches the given query.")
		}
		return agent, err
	}
	identity := fmt.Sprintf("snmp-probe-%d", agent.SiteID)
	if p.User.Username != identity {
		return agent, fiber.NewError(403, "A dedicated API key for this site's probe is required.")
	}
	var matching int64
	if err := db.Table("accounts_apikey").Where("name=? AND key=? AND user_id=?", identity, accounts.HashAPIKey(c.Get("X-API-KEY")), p.User.ID).Count(&matching).Error; err != nil {
		return agent, err
	}
	if matching != 1 {
		return agent, fiber.NewError(403, "A dedicated API key for this site's probe is required.")
	}
	if err := s.hasPermOnAgent(c, c.Params("agentid")); err != nil {
		return agent, err
	}
	return agent, nil
}

func (s *Server) snmpProbeDevices(c fiber.Ctx) error {
	agent, err := s.snmpProbeScope(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	// The first site task owns unassigned devices even if its schedule is disabled;
	// this is the same stable assignment contract used by the installed poller.
	var raw []byte
	err = db.Raw(`SELECT COALESCE(jsonb_agg(jsonb_build_object('id',d.id,'name',d.name,'device_type',d.device_type,'ip',d.ip,'port',d.port,'community',d.community,'metric_map',d.metric_map) ORDER BY d.name,d.id),'[]'::jsonb)
 FROM qdt_snmp_snmpdevice d WHERE d.enabled AND d.site_id=? AND (d.probe_agent_id=? OR (d.probe_agent_id IS NULL AND ?=(SELECT t.agent_id FROM autotasks_automatedtask t JOIN agents_agent a ON a.id=t.agent_id WHERE t.name='QDT SNMP Poller' AND a.site_id=? ORDER BY t.id LIMIT 1)))`, agent.SiteID, agent.ID, agent.ID, agent.SiteID).Row().Scan(&raw)
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	c.Type("json")
	return c.Send(raw)
}
