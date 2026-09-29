package httpapi

import (
	"strconv"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/amidaware/tacticalrmm/api/go/internal/mesh"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentMeshCentral(app *fiber.App) {
	app.Get("/agents/:agent_id/meshcentral/", s.authenticate, s.agentMeshURLs)
	app.Post("/agents/:agent_id/meshcentral/recover/", s.authenticate, s.agentMeshRecover)
}

type meshAgentRow struct {
	AgentID    string `gorm:"column:agent_id"`
	Hostname   string `gorm:"column:hostname"`
	MeshNodeID string `gorm:"column:mesh_node_id"`
	Client     string `gorm:"column:client"`
	Site       string `gorm:"column:site"`
	Status     string `gorm:"column:status"`
}

type meshCoreSettings struct {
	MeshSite         string `gorm:"column:mesh_site"`
	MeshToken        string `gorm:"column:mesh_token"`
	MeshUsername     string `gorm:"column:mesh_username"`
	SyncMeshWithTRMM bool   `gorm:"column:sync_mesh_with_trmm"`
}

func (s *Server) meshAgent(c fiber.Ctx) (meshAgentRow, error) {
	var agent meshAgentRow
	id, err := agentID(c)
	if err != nil {
		return agent, err
	}
	if !principal(c).Can("can_use_mesh") {
		return agent, errForbidden()
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return agent, err
	}
	db := s.DB.WithContext(c.Context())
	err = db.Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id = a.site_id").
		Joins("JOIN clients_client cl ON cl.id = s.client_id").
		Select("a.agent_id,a.hostname,a.mesh_node_id,cl.name AS client,s.name AS site,'' AS status").
		Where("a.agent_id = ?", id).
		Take(&agent).Error
	if err != nil {
		return agent, lookupError(err, "Agent")
	}
	if strings.TrimSpace(agent.MeshNodeID) == "" {
		return agent, fiber.NewError(400, "Missing mesh node id")
	}
	return agent, nil
}

func (s *Server) agentMeshURLs(c fiber.Ctx) error {
	agent, err := s.meshAgent(c)
	if err != nil {
		return err
	}
	var core meshCoreSettings
	if err := s.DB.WithContext(c.Context()).Table("core_coresettings").Order("id").Take(&core).Error; err != nil {
		return err
	}
	user := "user//" + strings.ToLower(core.MeshUsername)
	if core.SyncMeshWithTRMM {
		p := principal(c)
		user = "user//" + strings.ReplaceAll(strings.ToLower(p.User.Username), " ", "") + "___" + strconv.FormatInt(p.User.ID, 10)
	}
	token, err := mesh.LoginToken(user, core.MeshToken)
	if err != nil {
		return fiber.NewError(503, "MeshCentral login token could not be created.")
	}
	base := strings.TrimRight(core.MeshSite, "/")
	prefix := base + "/?login=" + token + "&gotonode=" + agent.MeshNodeID
	username := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{
		Username:   username,
		Agent:      &agent.Hostname,
		AgentID:    &agent.AgentID,
		Action:     "remote_session",
		ObjectType: "agent",
		Message:    username + " initiated a remote session to " + agent.Hostname + ".",
		DebugInfo:  map[string]any{"ip": c.IP()},
	}); err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"hostname": agent.Hostname,
		"control":  prefix + "&viewmode=11&hide=31",
		"terminal": prefix + "&viewmode=12&hide=31",
		"file":     prefix + "&viewmode=13&hide=31",
		"status":   agent.Status,
		"client":   agent.Client,
		"site":     agent.Site,
	})
}

func (s *Server) agentMeshRecover(c fiber.Ctx) error {
	agent, err := s.meshAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), agent.AgentID, map[string]any{"func": "recover", "payload": map[string]string{"mode": "mesh"}}, 90*time.Second)
	if err != nil || pyStr(reply) != "ok" {
		return fiber.NewError(400, "Unable to contact the agent")
	}
	return c.JSON("Repaired mesh agent on " + agent.Hostname)
}
