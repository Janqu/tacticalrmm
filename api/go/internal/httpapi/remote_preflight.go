package httpapi

import (
	"context"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) remotePreflight(c fiber.Ctx) error {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	mode := c.Query("desktop_mode", "auto")
	if !validRemoteDesktopMode(mode) {
		return validationError{"desktop_mode": {"Must be auto, user or private."}}
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging is not configured.")
	}
	ctx, cancel := context.WithTimeout(c.Context(), 8*time.Second)
	defer cancel()
	reply, err := s.NATS.Request(ctx, id, map[string]any{"func": "remote_preflight", "payload": map[string]string{"desktop_mode": mode}}, 5*time.Second)
	// Older agents silently ignore unknown RPCs; distinguish them from offline agents.
	if err != nil {
		health, healthErr := s.NATS.Request(ctx, id, map[string]any{"func": "health"}, 2*time.Second)
		if healthErr == nil && legacyWindowsPreflight(health, mode) {
			reply, err = health, nil
		} else {
			pong, pingErr := s.NATS.Request(ctx, id, map[string]any{"func": "ping"}, time.Second)
			if pingErr == nil && pong == "pong" {
				reply, err = "unsupported", nil
			}
		}
	}
	body := remotePreflightResponse(reply, err)
	p := principal(c)
	body["permissions"] = fiber.Map{"view": p.Can("can_use_mesh"), "control": p.Can("can_remote_input"), "input": p.Can("can_remote_input"), "clipboard": p.Can("can_remote_clipboard"), "files": p.Can("can_use_mesh"), "file_write": p.Can("can_use_mesh") && p.Can("can_send_cmd"), "terminal": p.Can("can_use_terminal")}
	body["checked_at"] = time.Now().UTC().Format(time.RFC3339)
	return c.JSON(body)
}

func legacyWindowsPreflight(reply any, mode string) bool {
	if mode != "auto" {
		return false
	}
	body := remotePreflightResponse(reply, nil)
	if body["platform"] != "windows" || body["ready"] != true {
		return false
	}
	rc := body["remote_control"].(fiber.Map)
	capabilities, _ := rc["capabilities"].([]string)
	for _, required := range []string{"session_lifecycle", "desktop_frames", "desktop_input", "windows_sessions"} {
		found := false
		for _, capability := range capabilities {
			found = found || capability == required
		}
		if !found {
			return false
		}
	}
	return true
}

func remoteProxyPermissions(p *accounts.Principal, protocol string) bool {
	return p != nil && p.Can("can_use_mesh") && p.Can("can_remote_input") && (protocol == "rdp" || p.Can("can_remote_clipboard"))
}

// remotePrivateDesktop reports whether an agent "ready" frame belongs to the
// private maintenance desktop, which runs a root terminal (Linux x11_private,
// also as fallback of mode auto) and therefore needs can_use_terminal.
func remotePrivateDesktop(frame fiber.Map) bool {
	return frame != nil && frame["action"] == "ready" && (frame["desktop_mode"] == "private" || frame["desktop_backend"] == "x11_private")
}

const remoteTerminalRequiredMessage = "The private desktop includes a root terminal and requires terminal permission."

func validRemoteDesktopMode(mode string) bool {
	return mode == "auto" || mode == "user" || mode == "private"
}

func remotePreflightAllowsMode(reply any, mode string) bool {
	body := remotePreflightResponse(reply, nil)
	if body["ready"] != true {
		return false
	}
	rc := body["remote_control"].(fiber.Map)
	modes, _ := rc["session_modes"].([]string)
	for _, supported := range modes {
		if supported == mode {
			return true
		}
	}
	return false
}

// Only bounded diagnostic fields cross the agent-to-browser trust boundary.
func remotePreflightResponse(reply any, err error) fiber.Map {
	out := fiber.Map{"reachable": false, "ready": false, "version": "", "platform": "", "remote_control": fiber.Map{}, "issues": []fiber.Map{}}
	issue := func(code, message string) fiber.Map {
		out["issues"] = append(out["issues"].([]fiber.Map), fiber.Map{"code": code, "message": message})
		return out
	}
	if err != nil {
		return issue("agent_unreachable", "The agent did not answer the remote connection check.")
	}
	out["reachable"] = true
	input, ok := reply.(map[string]any)
	if !ok {
		return issue("preflight_unsupported", "Update the agent to enable remote connection diagnostics.")
	}
	raw, ok := input["remote_control"].(map[string]any)
	if !ok {
		return issue("preflight_unsupported", "Update the agent to enable remote connection diagnostics.")
	}
	for _, key := range []string{"version", "platform"} {
		value, valid := remoteSessionText(input[key], 128)
		if !valid {
			return issue("invalid_diagnostics", "The agent returned invalid remote diagnostics.")
		}
		out[key] = value
	}
	rc := fiber.Map{}
	available, valid := raw["available"].(bool)
	if !valid {
		return issue("invalid_diagnostics", "The agent returned invalid remote diagnostics.")
	}
	rc["available"] = available
	for _, key := range []string{"mode", "transport", "interactive_session", "desktop_backend", "desktop_issue", "fallback"} {
		if value, exists := raw[key]; exists {
			text, valid := remoteSessionText(value, 1024)
			if !valid {
				return issue("invalid_diagnostics", "The agent returned invalid remote diagnostics.")
			}
			rc[key] = text
		}
	}
	for _, key := range []string{"capabilities", "session_modes"} {
		if value, exists := raw[key]; exists {
			items, ok := value.([]any)
			if !ok || len(items) > 64 {
				return issue("invalid_diagnostics", "The agent returned invalid remote diagnostics.")
			}
			values := make([]string, 0, len(items))
			for _, item := range items {
				text, valid := remoteSessionText(item, 64)
				if !valid {
					return issue("invalid_diagnostics", "The agent returned invalid remote diagnostics.")
				}
				values = append(values, text)
			}
			rc[key] = values
		}
	}
	if value, exists := raw["active_sessions"]; exists {
		count, valid := remoteNumber(value, 0, 4096)
		if !valid {
			return issue("invalid_diagnostics", "The agent returned invalid remote diagnostics.")
		}
		rc["active_sessions"] = count
		if count > 0 {
			issue("session_active", "Another remote session is already active on this agent.")
		}
	}
	out["remote_control"] = rc
	out["ready"] = available
	if !available {
		issue("desktop_unavailable", "The agent has no available remote desktop backend.")
	}
	if text, _ := rc["desktop_issue"].(string); text != "" {
		issue("desktop_issue", text)
	}
	return out
}
