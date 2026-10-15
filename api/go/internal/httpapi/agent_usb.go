package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentUSB(app *fiber.App) {
	methods := []string{fiber.MethodGet, fiber.MethodHead}
	app.Add(methods, "/agents/:agent_id/usb/", s.authenticate, require("can_manage_usb"), s.listAgentUSB)
	app.Add(methods, "/agents/:agent_id/usb/events/", s.authenticate, require("can_manage_usb"), s.listAgentUSBEvents)
	app.Post("/agents/:agent_id/usb/", s.authenticate, require("can_manage_usb"), s.writeAgentUSB)
}

func (s *Server) listAgentUSB(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, requestErr := s.NATS.Request(c.Context(), id, map[string]any{"func": "usb_list"}, 20*time.Second)
	status, reply, err := usbReadResponse(reply, requestErr)
	if err != nil {
		return err
	}
	if status != 200 {
		// The agent is unreachable: answer the last reported snapshot so the
		// UI can still show what was plugged in, marked as stale.
		var stored map[string]any
		var snapshot string
		if err := s.DB.WithContext(c.Context()).Raw("SELECT COALESCE(usb_snapshot::text,'') FROM agents_agent WHERE id = ?", pk).Scan(&snapshot).Error; err != nil {
			return err
		}
		if snapshot == "" || json.Unmarshal([]byte(snapshot), &stored) != nil {
			return c.Status(status).JSON(reply)
		}
		stored["offline"] = true
		return c.JSON(stored)
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		return fiber.NewError(502, "Invalid agent reply.")
	}
	return c.Type("json").Send(encoded)
}

func (s *Server) writeAgentUSB(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	var agent struct {
		Platform string
		Hostname string
	}
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("plat AS platform, hostname").Where("id = ?", pk).Take(&agent).Error; err != nil {
		return err
	}
	if !strings.EqualFold(agent.Platform, "windows") && !strings.EqualFold(agent.Platform, "linux") {
		return c.Status(400).JSON("USB control is only supported on Windows and Linux agents.")
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	raw, exists := input["action"]
	if !exists {
		return validationError{"action": {"This field is required."}}
	}
	action, messages := choiceField(raw, "enable", "disable", "enable_all", "disable_all", "enforce", "set_policy", "set_write_protect", "allow_device", "remove_allowed_device", "block_device", "remove_blocked_device", "allow_port", "remove_allowed_port")
	if len(messages) != 0 {
		return validationError{"action": messages}
	}
	if action == "set_write_protect" && !strings.EqualFold(agent.Platform, "windows") {
		return c.Status(400).JSON("USB write protection is only supported on Windows agents.")
	}
	var instanceID string
	if raw, ok := input["instance_id"]; ok {
		if err := json.Unmarshal(raw, &instanceID); err != nil {
			return validationError{"instance_id": {"Must be a string."}}
		}
	}
	var portKey string
	if raw, ok := input["port_key"]; ok {
		if err := json.Unmarshal(raw, &portKey); err != nil {
			return validationError{"port_key": {"Must be a string."}}
		}
	}
	scope := "storage"
	if raw, ok := input["scope"]; ok {
		if err := json.Unmarshal(raw, &scope); err != nil {
			return validationError{"scope": {"Must be a string."}}
		}
	}
	if scope == "" {
		scope = "storage"
	}
	if scope != "storage" && scope != "all" {
		return validationError{"scope": {"Must be one of: storage, all."}}
	}
	// set_policy and set_write_protect carry their boolean in instance_id,
	// which is the only value field the agent protocol has.
	if action == "set_policy" {
		defaultAllowed := true
		if raw, ok := input["default_allowed"]; ok {
			if err := json.Unmarshal(raw, &defaultAllowed); err != nil {
				return validationError{"default_allowed": {"Must be a boolean."}}
			}
		}
		instanceID = strconv.FormatBool(defaultAllowed)
	}
	if action == "set_write_protect" {
		raw, ok := input["enabled"]
		if !ok {
			raw, ok = input["write_protect"]
		}
		if !ok {
			return validationError{"enabled": {"This field is required."}}
		}
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err != nil {
			return validationError{"enabled": {"Must be a boolean."}}
		}
		instanceID = strconv.FormatBool(enabled)
	}
	if action == "allow_port" || action == "remove_allowed_port" {
		if strings.TrimSpace(portKey) == "" {
			portKey = instanceID
		}
		if strings.TrimSpace(portKey) == "" {
			return validationError{"port_key": {"This field is required."}}
		}
		instanceID = strings.TrimSpace(portKey)
	}
	switch action {
	case "enable", "disable", "allow_device", "remove_allowed_device", "block_device", "remove_blocked_device":
		if err := validateUSBRule("instance_id", instanceID); err != nil {
			return err
		}
	case "allow_port", "remove_allowed_port":
		if err := validateUSBRule("port_key", instanceID); err != nil {
			return err
		}
	}
	actor := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{
		Username: actor, Agent: &agent.Hostname, AgentID: &id, ObjectType: "agent", Action: "usb_action",
		AfterValue: map[string]any{"action": action, "instance_id": strings.TrimSpace(instanceID), "port_key": strings.TrimSpace(portKey), "scope": scope},
		Message:    actor + " requested USB " + action + " on " + agent.Hostname + ".",
		DebugInfo:  map[string]any{"ip": c.IP()},
	}); err != nil {
		return err
	}
	status, body, err := executeUSBWrite(c.Context(), s.NATS.Request, id, action, strings.TrimSpace(instanceID), scope)
	if err != nil {
		return err
	}
	return c.Status(status).JSON(body)
}

// validateUSBRule guards the identifiers and wildcard rules the agent stores.
// The agent splits rule lists on commas, semicolons and newlines, so a rule
// must not contain them, and nothing reaches a shell or registry unchecked.
func validateUSBRule(field, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return validationError{field: {"This field is required."}}
	}
	if len(value) > 255 {
		return validationError{field: {"Must be at most 255 characters."}}
	}
	if strings.ContainsAny(value, ",;\n\r") {
		return validationError{field: {"Must not contain a comma, semicolon or line break."}}
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return validationError{field: {"Must not contain control characters."}}
		}
	}
	return nil
}

// usbBulkKind maps a bulk usbAction onto the agent action and says whether it
// carries a device rule or is the Windows-only write-protect switch.
func usbBulkKind(usbAction string) (agentAction string, deviceRule, writeProtect, known bool) {
	switch usbAction {
	case "disable_all", "enable_all", "enforce":
		return usbAction, false, false, true
	case "allow_device", "block_device", "remove_allowed_device", "remove_blocked_device", "allow_port", "remove_allowed_port":
		return usbAction, true, false, true
	case "write_protect_on", "write_protect_off":
		return "set_write_protect", false, true, true
	}
	return "", false, false, false
}

func executeUSBWrite(ctx context.Context, request func(context.Context, string, map[string]any, time.Duration) (any, error), id, action, instanceID, scope string) (int, string, error) {
	payload := map[string]any{
		"func": "usb_action",
		"payload": map[string]any{
			"action":      action,
			"instance_id": instanceID,
			"scope":       scope,
		},
	}
	reply, err := request(ctx, id, payload, 60*time.Second)
	ok, failure, err := serviceWriteAck(reply, err, false)
	if err != nil {
		return 0, "", err
	}
	if !ok {
		return 400, failure, nil
	}
	switch action {
	case "enable":
		return 200, "USB device was enabled successfully", nil
	case "disable":
		return 200, "USB device was disabled successfully", nil
	case "allow_device":
		return 200, "USB device was allowed successfully", nil
	case "remove_allowed_device":
		return 200, "USB device exception was removed successfully", nil
	case "block_device":
		return 200, "USB device was blocked successfully", nil
	case "remove_blocked_device":
		return 200, "USB device block was removed successfully", nil
	case "allow_port":
		return 200, "USB port was allowed successfully", nil
	case "remove_allowed_port":
		return 200, "USB port exception was removed successfully", nil
	case "set_policy":
		return 200, "USB policy was updated successfully", nil
	case "set_write_protect":
		return 200, "USB write protection was updated successfully", nil
	case "enable_all":
		return 200, "USB devices were enabled successfully", nil
	case "enforce":
		return 200, "USB storage policy was enforced successfully", nil
	default:
		return 200, "USB devices were disabled successfully", nil
	}
}

func usbReadResponse(reply any, err error) (int, any, error) {
	if err != nil {
		switch {
		case errors.Is(err, agentbus.ErrTimeout), errors.Is(err, agentbus.ErrUnavailable):
			return 400, "Unable to contact the agent", nil
		case errors.Is(err, agentbus.ErrInvalidReply):
			return 0, nil, fiber.NewError(502, "Invalid agent reply.")
		default:
			return 0, nil, err
		}
	}
	if text, ok := reply.(string); ok && (text == "timeout" || text == "natsdown") {
		return 400, "Unable to contact the agent", nil
	}
	return 200, reply, nil
}
