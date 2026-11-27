package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/mesh"
	"github.com/gofiber/fiber/v3"
)

var allMethods = []string{fiber.MethodPost, fiber.MethodGet, fiber.MethodHead, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete}

func (s *Server) registerAgentRecovery(app *fiber.App) {
	// AllowAny in Django: the FreeBSD install script calls it unauthenticated.
	app.Add(allMethods, "/agents/freebsd-agent/:goarch/", s.freebsdAgentDownload)
	app.Add(allMethods, "/agents/bulkrecovery/", s.authenticate, require("can_recover_agents"), s.bulkAgentRecovery)
	app.Add(allMethods, "/agents/:agent_id/recover/", s.authenticate, require("can_recover_agents"), func(c fiber.Ctx) error {
		return s.recoverAgent(c, nil)
	})
	app.Add(allMethods, "/agents/:agent_id/:port/webvnc/", s.authenticate, require("can_use_mesh"), func(c fiber.Ctx) error {
		return s.agentWebVNC(c, mesh.Cookie)
	})
}

func methodNotAllowed(c fiber.Ctx) error {
	return fiber.NewError(405, "Method \""+c.Method()+"\" not allowed.")
}

type meshCredentials struct{ MeshSite, MeshUsername, MeshToken string }

// meshCredentials follows the Go WOL convention: MeshCentral is reached via
// the configured HTTPS site, authenticated as core.mesh_api_superuser.
func (s *Server) meshCredentials(c fiber.Ctx) (meshCredentials, error) {
	var core meshCredentials
	if err := s.DB.WithContext(c.Context()).Table("core_coresettings").Select("mesh_site,mesh_username,mesh_token").Order("id").Take(&core).Error; err != nil {
		return core, err
	}
	base, err := url.Parse(core.MeshSite)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || core.MeshUsername == "" || core.MeshToken == "" {
		return core, fiber.NewError(503, "MeshCentral is not configured.")
	}
	return core, nil
}

// freebsdAgentDownload is FreebsdAgentDownload. Django additionally checks the
// token against the external code-signing service and serves a FreeBSD build
// via X-Accel-Redirect. The QDT stack publishes no FreeBSD artifact, so after
// the same token gate the request is rejected explicitly; nothing is served.
func (s *Server) freebsdAgentDownload(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead {
		return methodNotAllowed(c)
	}
	var tokens []string
	if err := s.DB.WithContext(c.Context()).Table("core_codesigntoken").Order("id").Limit(1).Pluck("token", &tokens).Error; err != nil {
		return err
	}
	given, _ := lastQuery(c, "token")
	if len(tokens) == 0 || tokens[0] == "" || subtle.ConstantTimeCompare([]byte(given), []byte(tokens[0])) != 1 {
		return errForbidden()
	}
	return fiber.NewError(501, "No QDT FreeBSD agent artifact is available.")
}

type runMeshCommand func(ctx context.Context, site, username, key, node, cmd string, shell int) error

// recoverAgent is agents.views.recover with Agent.recover.
func (s *Server) recoverAgent(c fiber.Ctx, run runMeshCommand) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if c.Method() != fiber.MethodPost {
		return methodNotAllowed(c)
	}
	var agent struct{ Hostname, Plat string }
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("hostname,plat").Where("agent_id = ?", id).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var mode string
	if jsonType(input["mode"]) != "str" || json.Unmarshal(input["mode"], &mode) != nil {
		return validationError{"mode": {"A string is required."}}
	}
	switch mode {
	case "tacagent":
		if agent.Plat != "linux" && agent.Plat != "darwin" && agent.Plat != "windows" {
			// Django sends the Windows PowerShell installer to FreeBSD agents.
			return fiber.NewError(501, "Agent recovery is not supported for "+agent.Plat+".")
		}
		return s.recoverAgentbus(c, id, "tacagent")
	case "mesh":
		return s.recoverAgentbus(c, id, "mesh")
	}
	return c.JSON("Successfully completed recovery")
}

func (s *Server) recoverAgentbus(c fiber.Ctx, id, mode string) error {
	if s.NATS == nil {
		return offlineRecoveryResponse(c)
	}
	err := s.requestAgentRestart(c.Context(), id)
	if errors.Is(err, errAgentRecoveryOffline) {
		return offlineRecoveryResponse(c)
	}
	if err != nil {
		return c.Status(502).JSON(fiber.Map{"status": "recovery_not_confirmed"})
	}
	if mode == "tacagent" {
		return c.JSON("Recovery will be attempted shortly")
	}
	return c.JSON("Successfully completed recovery")
}

func offlineRecoveryResponse(c fiber.Ctx) error {
	return c.Status(fiber.StatusConflict).JSON(fiber.Map{
		"status": "offline_requires_reinstall", "code": "offline_requires_reinstall",
		"detail": "The agent is offline and requires a manual reinstall.",
	})
}

var errAgentRecoveryOffline = errors.New("agent is offline")

func (s *Server) requestAgentRestart(ctx context.Context, id string) error {
	reply, err := s.NATS.Request(ctx, id, map[string]any{"func": "agent_recovery", "payload": map[string]string{"action": "status"}}, 10*time.Second)
	if errors.Is(err, agentbus.ErrUnavailable) || errors.Is(err, agentbus.ErrTimeout) {
		return errAgentRecoveryOffline
	}
	status, ok := reply.(map[string]any)
	if err != nil || !ok || status["status"] != "ok" || status["health"] == nil {
		return errors.New("invalid recovery status")
	}
	reply, err = s.NATS.Request(ctx, id, map[string]any{"func": "agent_recovery", "payload": map[string]string{"action": "restart"}}, 10*time.Second)
	restart, ok := reply.(map[string]any)
	if err != nil || !ok || !validAgentRecoveryReply(restart, "restarting") {
		return errors.New("restart not confirmed")
	}
	return nil
}

func validAgentRecoveryReply(reply any, status string) bool {
	data, ok := reply.(map[string]any)
	return ok && data["status"] == status
}

type meshCookieFunc func(ctx context.Context, site, username, key, node string, port int) (string, error)

// agentWebVNC is WebVNC.get.
func (s *Server) agentWebVNC(c fiber.Ctx, cookie meshCookieFunc) error {
	if !remoteProxyPermissions(principal(c), "vnc") {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead {
		return methodNotAllowed(c)
	}
	var agent struct{ Hostname, MeshNodeID, Client, Site string }
	err = s.DB.WithContext(c.Context()).Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id = a.site_id").
		Joins("JOIN clients_client cl ON cl.id = s.client_id").
		Select("a.hostname,COALESCE(a.mesh_node_id,'') AS mesh_node_id,cl.name AS client,s.name AS site").
		Where("a.agent_id = ?", id).Take(&agent).Error
	if err != nil {
		return lookupError(err, "Agent")
	}
	if _, err := mesh.NodeID(agent.MeshNodeID); err != nil {
		return c.JSON(fiber.Map{
			"hostname":        agent.Hostname,
			"vnc":             "",
			"client":          agent.Client,
			"site":            agent.Site,
			"vnc_available":   false,
			"remote_provider": "go_agent",
		})
	}
	port, err := strconv.Atoi(strings.TrimSpace(c.Params("port")))
	if err != nil {
		return c.Status(400).JSON("Invalid port")
	}
	core, err := s.meshCredentials(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
	defer cancel()
	value, err := cookie(ctx, core.MeshSite, core.MeshUsername, core.MeshToken, agent.MeshNodeID, port)
	if err != nil {
		return c.Status(502).JSON("MeshCentral did not return a VNC session cookie.")
	}
	site, _ := url.Parse(core.MeshSite)
	vnc := core.MeshSite + "/novnc/vnc.html?ws=wss%3A%2F%2F" + site.Host + "%2F" + "meshrelay.ashx%3Fauth%3D" + value +
		"&show_dot=1&l=en&resize=scale&name=" + agent.Hostname
	return c.JSON(fiber.Map{"hostname": agent.Hostname, "vnc": vnc, "client": agent.Client, "site": agent.Site, "vnc_available": true, "remote_provider": "meshcentral"})
}
