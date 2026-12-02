package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

func validRemoteProxyTarget(protocol string, port int) bool {
	return protocol == "vnc" && port == 5900 || protocol == "rdp" && port == 3389
}

func validRDPCredential(value string, maximum int, required bool) bool {
	if !utf8.ValidString(value) || len(value) > maximum || required && value == "" || strings.IndexByte(value, 0) >= 0 {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func (s *Server) registerRemoteProxy(app *fiber.App) {
	app.Get("/agents/:agent_id/remote-control/preflight/", s.authenticate, require("can_use_mesh"), s.remotePreflight)
	app.Get("/core/remote-proxy/status/", s.authenticate, require("can_use_mesh"), s.remoteProxyStatus)
	if !s.RemoteProxyEnabled {
		return
	}
	app.Post("/agents/:agent_id/remote-proxy/session/", s.tokenAuthentication, require("can_use_mesh"), s.startRemoteProxySession)
}

func (s *Server) remoteProxyStatus(c fiber.Ctx) error {
	response := fiber.Map{"enabled": s.RemoteProxyEnabled, "guacd_available": false}
	if !s.RemoteProxyEnabled || s.Guacd == nil || !ValidRemoteTunnelBind(s.RemoteTunnelBind) {
		return c.JSON(response)
	}
	ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
	defer cancel()
	response["guacd_available"] = s.Guacd.Health(ctx) == nil
	return c.JSON(response)
}

func (s *Server) startRemoteProxySession(c fiber.Ctx) error {
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var protocol string
	var port int
	if json.Unmarshal(input["protocol"], &protocol) != nil {
		return validationError{"protocol": {"Must be vnc or rdp."}}
	}
	if json.Unmarshal(input["port"], &port) != nil || !validRemoteProxyTarget(protocol, port) {
		return validationError{"port": {"Port must match the selected protocol."}}
	}
	credentials := rdpCredentials{}
	if protocol == "rdp" {
		allowed := map[string]bool{"protocol": true, "port": true, "username": true, "password": true, "domain": true, "clipboard": true, "file_transfer": true, "drive": true, "audio": true}
		unknown := false
		for key := range input {
			unknown = unknown || !allowed[key]
		}
		disabled := true
		for _, key := range []string{"clipboard", "file_transfer", "drive", "audio"} {
			var value bool
			disabled = disabled && input[key] != nil && json.Unmarshal(input[key], &value) == nil && !value
		}
		if unknown || len(input) < 8 || len(input) > 9 || !disabled || json.Unmarshal(input["username"], &credentials.Username) != nil || json.Unmarshal(input["password"], &credentials.Password) != nil || input["domain"] != nil && json.Unmarshal(input["domain"], &credentials.Domain) != nil || !validRDPCredential(credentials.Username, 256, true) || !validRDPCredential(credentials.Password, 1024, true) || !validRDPCredential(credentials.Domain, 256, false) {
			return validationError{"credentials": {"Valid RDP credentials are required."}}
		}
	} else if len(input) != 2 {
		return validationError{"non_field_errors": {"Only protocol and port are accepted."}}
	}
	if protocol == "rdp" {
		if s.Guacd == nil || !ValidRemoteTunnelBind(s.RemoteTunnelBind) {
			return fiber.NewError(503, "RDP gateway is not configured.")
		}
	}
	p := principal(c)
	if !remoteProxyPermissions(p, protocol) {
		return errForbidden()
	}
	if p.Token == nil {
		return errForbidden()
	}
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	ticket, ok := s.newRemoteProxyTicketWithCredentials(id, hostname, p.User.ID, p.User.Username, p.Token.Digest, protocol, port, credentials, time.Now())
	if !ok {
		return fiber.NewError(429, "Too many pending remote proxy sessions.")
	}
	c.Set("Cache-Control", "no-store")
	c.Set("Pragma", "no-cache")
	return c.JSON(fiber.Map{"session_id": ticket.ID, "protocol": ticket.Protocol, "port": ticket.Port, "expires_at": ticket.ExpiresAt.UTC().Format(time.RFC3339)})
}
