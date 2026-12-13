package httpapi

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) registerAgentCallbacks(app *fiber.App) {
	app.Get("/api/v3/:agentid/checkrunner/", s.authenticateAgentCallback, s.agentCheckRunner)
	app.Get("/api/v3/:agentid/runchecks/", s.authenticateAgentCallback, s.agentCheckRunner)
	app.Get("/api/v3/:agentid/checkinterval/", s.authenticateAgentCallback, s.agentCheckInterval)
	app.Get("/api/v3/:agentid/config/", s.authenticateAgentCallback, s.agentStatusConfig)
	app.Post("/api/v3/checkin/", s.authenticateAgentCallback, s.agentStartup)
	app.Post("/api/v3/software/", s.authenticateAgentCallback, s.agentSoftwareReport)
	app.Add([]string{fiber.MethodPatch, fiber.MethodGet, fiber.MethodHead, fiber.MethodPost, fiber.MethodPut, fiber.MethodDelete}, "/api/v4/:agentid/:pk<regex(^[0-9]+$)>/chocoresult/", s.authenticateAgentCallback, s.chocoResultCallback)
}

type agentCallbackPrincipalKey struct{}

func (s *Server) authenticateAgentCallback(c fiber.Ctx) error {
	user, err := accounts.AuthenticateAgentToken(c.Context(), s.DB, c.Get("Authorization"))
	var expired *accounts.ExpiredAgentTokenError
	if errors.As(err, &expired) && s.Logger != nil {
		s.Logger.Warn("agent used its replaced token after the grace window; the token may have been copied, check the agent and rotate it",
			"user_id", expired.UserID, "ip", c.IP())
	}
	if err != nil {
		return err
	}
	if user.Promoted {
		// Die Übernahme ist schon gespeichert; ein fehlender Audit-Eintrag soll den Agenten nicht aussperren.
		if err := s.auditAgentToken(s.DB.WithContext(c.Context()), user.UserID, "Rotated agent token promoted at first use"); err != nil && s.Logger != nil {
			s.Logger.Warn("agent token promotion not audited", "user_id", user.UserID)
		}
	}
	c.Locals(agentCallbackPrincipalKey{}, user)
	if agentTokenRotationDue(user, s.AgentTokenRotation, time.Now()) {
		c.Set(agentTokenRotateHeader, "1")
	}
	return c.Next()
}

func (s *Server) chocoResultCallback(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPatch {
		return fiber.NewError(405, "Method \""+c.Method()+"\" not allowed.")
	}
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	id, err := url.PathUnescape(c.Params("agentid"))
	if err != nil || strings.Contains(id, "/") {
		return fiber.NewError(404, "Not found.")
	}
	var agent struct{ AgentID string }
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("agent_id").Where("id = ?", *user.AgentID).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	// Django ignores this URL parameter; bind it to the authenticated agent.
	if id != agent.AgentID {
		return agentNotFound()
	}
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	if pk == 0 {
		return lookupError(gorm.ErrRecordNotFound, "PendingAction")
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		row, err := readRow(tx, "logs_pendingaction", pk, true)
		if err != nil {
			return lookupError(err, "PendingAction")
		}
		if pyStr(row["agent_id"]) != pyStr(*user.AgentID) || row["action_type"] != "chocoinstall" {
			return lookupError(gorm.ErrRecordNotFound, "PendingAction")
		}
		if row["status"] == "completed" {
			return nil
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		var results string
		if jsonType(input["results"]) != "str" || json.Unmarshal(input["results"], &results) != nil {
			return validationError{"results": {"A string is required."}}
		}
		details, ok := row["details"].(map[string]any)
		if !ok {
			return validationError{"details": {"A package name is required."}}
		}
		name, ok := details["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			return validationError{"details": {"A package name is required."}}
		}
		details["output"], details["installed"] = results, chocoInstallSucceeded(name, results)
		if err := applyChocoEvidence(details, input); err != nil {
			return err
		}
		encoded, err := json.Marshal(details)
		if err != nil {
			return err
		}
		return tx.Exec("UPDATE logs_pendingaction SET details = ?::jsonb,status = 'completed' WHERE id = ?", string(encoded), pk).Error
	})
	if err != nil {
		return err
	}
	return c.JSON("ok")
}

func chocoInstallSucceeded(name, output string) bool {
	name, output = strings.ToLower(name), strings.ToLower(output)
	for _, words := range [][]string{{"install", "of", name, "was", "successful", "installed"}, {name, "already", "installed", "--force", "reinstall"}} {
		all := true
		for _, word := range words {
			if !strings.Contains(output, word) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

func applyChocoEvidence(details map[string]any, input map[string]json.RawMessage) error {
	details["verified"] = false
	raw, present := input["verified"]
	if !present {
		details["detection_status"] = "legacy_unverified"
		return nil
	}
	var verified, installed bool
	var version, rule string
	if jsonType(raw) != "bool" || json.Unmarshal(raw, &verified) != nil || jsonType(input["installed"]) != "bool" || json.Unmarshal(input["installed"], &installed) != nil || json.Unmarshal(input["installed_version"], &version) != nil || json.Unmarshal(input["detection_rule"], &rule) != nil || rule != "chocolatey-local-package" || verified != installed || (verified && !softwarePackageVersion.MatchString(version)) || (!verified && version != "") {
		return validationError{"verified": {"Invalid package detection evidence."}}
	}
	details["installed"], details["verified"], details["installed_version"], details["detection_rule"] = installed, verified, version, rule
	details["detection_status"] = "failed"
	if verified {
		details["detection_status"] = "verified"
	}
	return nil
}
