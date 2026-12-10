package httpapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentCommands(app *fiber.App) {
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/agents/:agent_id/ping/", s.authenticate, requireRead("can_list_agents", "can_edit_agent"), s.pingAgent)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/agents/:agent_id/health/", s.authenticate, requireRead("can_list_agents", "can_edit_agent"), s.agentHealth)
	app.Get("/agents/:agent_id/live-metrics/", s.tokenAuthentication, require("can_list_agents"), s.mcpLimitRate("agent-live-metrics", 24, time.Minute, mcpRateOwner), s.agentLiveMetrics)
	app.Get("/agents/:agent_id/network-map/", s.tokenAuthentication, require("can_list_agents"), s.mcpLimitRate("agent-network-map", 12, time.Minute, mcpRateOwner), s.agentNetworkMap)
	app.Post("/agents/:agent_id/remote-control/session/", s.tokenAuthentication, require("can_use_mesh"), s.startRemoteControlSession)
	app.Delete("/agents/:agent_id/remote-control/session/:session_id/", s.authenticate, require("can_use_mesh"), s.stopRemoteControlSession)
	app.Post("/checks/:agent_id/run/", s.authenticate, require("can_run_checks"), s.runAgentChecks)
	app.Post("/agents/:agent_id/wmi/", s.authenticate, require("can_edit_agent"), s.refreshAgentWMI)
	app.Post("/agents/:agent_id/reboot/", s.authenticate, require("can_reboot_agents"), s.agentPower)
	app.Post("/agents/:agent_id/shutdown/", s.authenticate, require("can_reboot_agents"), s.agentPower)
}

func (s *Server) agentPower(c fiber.Ctx) error {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	command := "shutdown"
	if c.Route().Path == "/agents/:agent_id/reboot/" {
		command = "rebootnow"
	}
	if err := s.sendAgentPower(c.Context(), id, command); err != nil {
		if errors.Is(err, errAgentUnreachable) {
			return c.Status(400).JSON("Unable to contact the agent")
		}
		return err
	}
	return c.JSON("ok")
}

var errAgentUnreachable = errors.New("unable to contact the agent")

// sendAgentPower sends "rebootnow" or "shutdown" to one agent. Callers check
// permission and scope first; staff and the customer portal share this path.
func (s *Server) sendAgentPower(ctx context.Context, agentID, command string) error {
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	// A lost reply cannot prove the command was not executed; never retry.
	reply, err := s.NATS.Request(ctx, agentID, map[string]any{"func": command}, 10*time.Second)
	ack, _ := reply.(string)
	if err != nil || ack != "ok" {
		return errAgentUnreachable
	}
	return nil
}

func (s *Server) refreshAgentWMI(c fiber.Ctx) error {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "sysinfo"}, 20*time.Second)
	ack, _ := reply.(string)
	if err != nil || ack != "ok" {
		return c.Status(400).JSON("Unable to contact the agent")
	}
	return c.JSON("Agent WMI data refreshed successfully")
}

func (s *Server) commandAgent(c fiber.Ctx) (string, string, error) {
	id, err := agentID(c)
	if err != nil {
		return "", "", err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return "", "", err
	}
	if c.Method() == fiber.MethodHead {
		return "", "", fiber.NewError(405, `Method "HEAD" not allowed.`)
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return "", "", err
	}
	var hostname string
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("hostname").Where("id = ?", pk).Scan(&hostname).Error; err != nil {
		return "", "", err
	}
	return id, hostname, nil
}

func (s *Server) pingAgent(c fiber.Ctx) error {
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	status, err := pingAgentStatus(c.Context(), s.NATS.Request, id)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"name": hostname, "status": status})
}

func (s *Server) agentHealth(c fiber.Ctx) error {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	status, body := agentHealthResponse(s.NATS.Request(c.Context(), id, map[string]any{"func": "health"}, 5*time.Second))
	return c.Status(status).JSON(body)
}

func agentHealthResponse(reply any, err error) (int, any) {
	if err != nil {
		return 400, "Unable to contact the agent"
	}
	body, ok := reply.(map[string]any)
	if !ok {
		return 400, "Unable to contact the agent"
	}
	return 200, body
}

func (s *Server) startRemoteControlSession(c fiber.Ctx) error {
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	p := principal(c)
	if p.Token == nil {
		return errForbidden()
	}
	ticket, ok := s.newRemoteSessionTicket(id, hostname, p.User.ID, p.User.Username, p.Token.Digest, time.Now())
	if !ok {
		return fiber.NewError(429, "Too many pending remote control sessions.")
	}
	return c.JSON(fiber.Map{"session_id": ticket.ID, "expires_at": ticket.ExpiresAt.UTC().Format(time.RFC3339)})
}

func (s *Server) stopRemoteControlSession(c fiber.Ctx) error {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	sessionID := strings.TrimSpace(c.Params("session_id"))
	if sessionID == "" || len(sessionID) > 128 || strings.ContainsRune(sessionID, 0) {
		return validationError{"session_id": {"A valid session id is required."}}
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "remote_session_stop", "payload": map[string]string{"session_id": sessionID}}, 10*time.Second)
	status, body := remoteControlSessionResponse(reply, err)
	return c.Status(status).JSON(body)
}

func remoteControlSessionResponse(reply any, err error) (int, any) {
	if errors.Is(err, agentbus.ErrTimeout) || errors.Is(err, agentbus.ErrUnavailable) {
		return 400, "Unable to contact the agent"
	}
	if err != nil {
		return 502, fiber.Map{"detail": "Invalid response from the agent."}
	}
	data, ok := reply.(map[string]any)
	if !ok {
		return 502, fiber.Map{"detail": "Invalid response from the agent."}
	}
	if failure, present := data["error"]; present {
		switch failure.(type) {
		case map[string]any, []any:
			return 502, fiber.Map{"detail": "Invalid response from the agent."}
		}
		return 400, "Remote control failed: " + pyStr(failure)
	}
	return 200, data
}

func pingAgentStatus(ctx context.Context, request func(context.Context, string, map[string]any, time.Duration) (any, error), subject string) (string, error) {
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		reply, err := request(ctx, subject, map[string]any{"func": "ping"}, 2*time.Second)
		if err == nil {
			text, ok := reply.(string)
			if !ok {
				return "offline", nil
			} // Invalid replies must not trigger another command.
			if text == "pong" {
				return "online", nil
			}
		} else if !errors.Is(err, agentbus.ErrUnavailable) && !errors.Is(err, agentbus.ErrTimeout) {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if errors.Is(err, agentbus.ErrInvalidReply) {
				return "offline", nil
			}
			return "", err
		}
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	return "offline", nil
}

func (s *Server) runAgentChecks(c fiber.Ctx) error {
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	// Never retry this mutation: a timed-out request may already have started the checks.
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "runchecks"}, 15*time.Second)
	status, body := runChecksResponse(reply, err, hostname)
	return c.Status(status).JSON(body)
}

func runChecksResponse(reply any, err error, hostname string) (int, string) {
	if err == nil {
		text, _ := reply.(string)
		switch text {
		case "busy":
			return 400, "Checks are already running on " + hostname
		case "ok":
			return 200, "Checks will now be run on " + hostname
		}
	}
	return 400, "Unable to contact the agent"
}
