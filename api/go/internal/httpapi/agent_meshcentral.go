package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/mesh"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentMeshCentral(app *fiber.App) {
	app.Get("/agents/:agent_id/meshcentral/", s.authenticate, s.agentMeshURLs)
	app.Post("/agents/:agent_id/meshcentral/recover/", s.authenticate, s.agentMeshRecover)
	// agents/urls.py maps both paths to AgentMeshCentral (GET urls, POST recover).
	app.Post("/agents/:agent_id/meshcentral/", s.authenticate, s.agentMeshRecover)
	app.Get("/agents/:agent_id/meshcentral/recover/", s.authenticate, s.agentMeshURLs)
}

type meshAgentRow struct {
	AgentID    string          `gorm:"column:agent_id"`
	Hostname   string          `gorm:"column:hostname"`
	MeshNodeID string          `gorm:"column:mesh_node_id"`
	Plat       string          `gorm:"column:plat"`
	Client     string          `gorm:"column:client"`
	Site       string          `gorm:"column:site"`
	Status     string          `gorm:"column:status"`
	MeshHealth json.RawMessage `gorm:"column:mesh_health"`
	RemoteCtrl json.RawMessage `gorm:"column:remote_control"`
}

type meshCoreSettings struct {
	MeshSite         string `gorm:"column:mesh_site"`
	MeshToken        string `gorm:"column:mesh_token"`
	MeshUsername     string `gorm:"column:mesh_username"`
	SyncMeshWithTRMM bool   `gorm:"column:sync_mesh_with_trmm"`
}

func (s *Server) meshAgent(c fiber.Ctx, requireNode bool) (meshAgentRow, error) {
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
		Select("a.agent_id,a.hostname,a.mesh_node_id,COALESCE(a.plat,'') AS plat,cl.name AS client,s.name AS site,'' AS status,a.mesh_health,a.remote_control").
		Where("a.agent_id = ?", id).
		Take(&agent).Error
	if err != nil {
		return agent, lookupError(err, "Agent")
	}
	if requireNode && strings.TrimSpace(agent.MeshNodeID) == "" {
		return agent, fiber.NewError(400, "Missing mesh node id")
	}
	return agent, nil
}

func (s *Server) agentMeshURLs(c fiber.Ctx) error {
	agent, err := s.meshAgent(c, false)
	if err != nil {
		return err
	}
	node, nodeErr := mesh.NodeID(agent.MeshNodeID)
	resp := fiber.Map{
		"hostname":        agent.Hostname,
		"control":         "",
		"terminal":        "",
		"file":            "",
		"status":          agent.Status,
		"client":          agent.Client,
		"site":            agent.Site,
		"plat":            agent.Plat,
		"mesh_available":  nodeErr == nil,
		"remote_provider": "go_agent",
	}
	if len(agent.MeshHealth) > 0 {
		resp["mesh_health"] = agent.MeshHealth
	}
	if len(agent.RemoteCtrl) > 0 {
		resp["remote_control"] = agent.RemoteCtrl
	}
	if nodeErr != nil || !remoteProxyPermissions(principal(c), "vnc") {
		return c.JSON(resp)
	}
	// Der Login-Token öffnet MeshCentral samt Desktop; ob dort eine Einwilligung gilt, kann das RMM nicht nachweisen.
	consent, err := s.remoteConsentFor(c.Context(), agent.AgentID)
	if err != nil {
		return err
	}
	if consent.Mode != "off" {
		resp["consent_required"], resp["mesh_blocked_reason"] = true, remoteConsentBlocked
		return c.JSON(resp)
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
	prefix := base + "/?login=" + token + "&gotonode=" + node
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
	resp["control"] = prefix + "&viewmode=11&hide=31"
	resp["terminal"] = prefix + "&viewmode=12&hide=31"
	resp["file"] = prefix + "&viewmode=13&hide=31"
	resp["remote_provider"] = "meshcentral"
	return c.JSON(resp)
}

func (s *Server) agentMeshRecover(c fiber.Ctx) error {
	agent, err := s.meshAgent(c, false)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return offlineRecoveryResponse(c)
	}
	err = s.requestAgentRestart(c.Context(), agent.AgentID)
	if errors.Is(err, errAgentRecoveryOffline) {
		return offlineRecoveryResponse(c)
	}
	if err != nil {
		return c.Status(502).JSON(fiber.Map{"status": "recovery_not_confirmed"})
	}
	return c.JSON("Restarted agent on " + agent.Hostname)
}
