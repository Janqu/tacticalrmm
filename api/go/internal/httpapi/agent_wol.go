package httpapi

import (
	"context"
	"encoding/hex"
	"net/url"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/amidaware/tacticalrmm/api/go/internal/mesh"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentWOL(app *fiber.App) {
	app.Post("/agents/:agent_id/wol/", s.authenticate, require("can_send_wol"), s.agentWOL)
}

func (s *Server) agentWOL(c fiber.Ctx) error { return s.dispatchAgentWOL(c, mesh.WakeNode) }

func (s *Server) dispatchAgentWOL(c fiber.Ctx, wake func(context.Context, string, string, string, string) error) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	var agent struct{ Hostname, MeshNodeID string }
	db := s.DB.WithContext(c.Context())
	if err := db.Table("agents_agent").Select("hostname,mesh_node_id").Where("agent_id=?", id).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	decoded, err := hex.DecodeString(agent.MeshNodeID)
	if err != nil || len(decoded) != 48 {
		return fiber.NewError(400, "Wake-on-LAN requires a valid MeshCentral node for this agent.")
	}
	var core struct{ MeshSite, MeshUsername, MeshToken string }
	if err := db.Table("core_coresettings").Select("mesh_site,mesh_username,mesh_token").Order("id").Take(&core).Error; err != nil {
		return err
	}
	base, err := url.Parse(core.MeshSite)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || core.MeshUsername == "" || core.MeshToken == "" {
		return fiber.NewError(503, "MeshCentral Wake-on-LAN is not configured.")
	}
	// Audit the request before sending: an audit failure must not leave an
	// unrecorded network action. Never retry an ambiguous transport failure.
	actor := principal(c).User.Username
	if err := audit.Write(db, audit.Entry{
		Username: actor, Agent: &agent.Hostname, AgentID: &id, ObjectType: "agent", Action: "wake_on_lan",
		Message: actor + " requested Wake-on-LAN for " + agent.Hostname + ".", DebugInfo: map[string]any{"ip": c.IP()},
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Context(), 15*time.Second)
	defer cancel()
	if err := wake(ctx, core.MeshSite, core.MeshUsername, core.MeshToken, agent.MeshNodeID); err != nil {
		return fiber.NewError(502, "Wake-on-LAN could not be confirmed by MeshCentral.")
	}
	return c.JSON("Wake-on-LAN sent to " + agent.Hostname)
}
