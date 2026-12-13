package httpapi

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// registerSoftwareUninstall ports software.views.UninstallSoftware.
func (s *Server) registerSoftwareUninstall(app *fiber.App) {
	app.Add(actionMethods, "/software/:agent_id/uninstall/", s.authenticate, require("can_manage_software"), require("can_send_cmd"), s.uninstallSoftware)
}

func (s *Server) uninstallSoftware(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if c.Method() != fiber.MethodPost {
		return actionMethodNotAllowed(c)
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	// Befehle und Skripte fragen am Gerät nicht nach: gesperrt, solange eine Einwilligung verlangt ist.
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var agent struct{ Hostname, Plat string }
	if err := db.Table("agents_agent").Select("hostname, plat").Where("id = ?", pk).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	if agent.Plat == "linux" || agent.Plat == "darwin" {
		return c.Status(400).JSON("Not available for " + agent.Plat)
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	// Django reads these keys unvalidated; Go rejects bad values before any side effect.
	var name, command string
	var runAsUser bool
	for key, target := range map[string]*string{"name": &name, "command": &command} {
		if jsonType(input[key]) != "str" || json.Unmarshal(input[key], target) != nil {
			return validationError{key: {"A string is required."}}
		}
	}
	lower := strings.ToLower(command)
	if strings.Contains(lower, "tacticalagent") && strings.Contains(lower, "unins") {
		return c.Status(400).JSON("The Tactical RMM Agent cannot be uninstalled from here.")
	}
	timeout, err := actionTimeout(input["timeout"], 0)
	if err != nil {
		return err
	}
	if jsonType(input["run_as_user"]) != "bool" || json.Unmarshal(input["run_as_user"], &runAsUser) != nil {
		return validationError{"run_as_user": {"A boolean is required."}}
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	username := principal(c).User.Username
	shortUser := []rune(username)
	if len(shortUser) > 50 {
		shortUser = shortUser[:50]
	}
	var historyID int64
	// History and audit commit before publishing: the result callback may arrive first.
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw("INSERT INTO agents_agenthistory (agent_id,time,type,command,username,collector_all_output,save_to_agent_note) VALUES (?, ?, 'cmd_run', ?, ?, false, false) RETURNING id",
			pk, time.Now().UTC(), command, string(shortUser)).Scan(&historyID).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: username, Agent: &agent.Hostname, AgentID: &id, Action: "execute_command", ObjectType: "agent",
			AfterValue: command, Message: username + " issued cmd command on " + agent.Hostname + ".", DebugInfo: map[string]any{"ip": clientIP(c)}})
	})
	if err != nil {
		return err
	}
	payload := map[string]any{"func": "rawcmd", "timeout": timeout, "payload": map[string]any{"command": command, "shell": "cmd"}, "run_as_user": runAsUser, "id": historyID}
	// Django ignores publish failures; Go reports them and never resends.
	if err := s.NATS.Publish(c.Context(), id, payload, 10*time.Second); err != nil {
		var failure *agentbus.PublishError
		if errors.As(err, &failure) && failure.Ambiguous {
			return c.Status(502).JSON("The uninstall request may have been sent; delivery could not be confirmed.")
		}
		return c.Status(503).JSON("Unable to publish the uninstall request.")
	}
	return c.JSON(name + " will now be uninstalled on " + agent.Hostname + ".")
}
