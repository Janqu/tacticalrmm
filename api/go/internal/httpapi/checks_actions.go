package httpapi

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

var actionMethods = []string{fiber.MethodPost, fiber.MethodGet, fiber.MethodHead, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete}

// registerCheckActions ports checks.views.ResetCheck, ResetAllChecksStatus and
// bulk_run_checks. DRF checks permissions before rejecting the method.
func (s *Server) registerCheckActions(app *fiber.App) {
	app.Add(actionMethods, "/checks/:pk<regex(^[0-9]+$)>/reset/", s.authenticate, s.checkActionPerms, s.resetCheck)
	app.Add(actionMethods, "/checks/:agent_id/resetall/", s.authenticate, s.checkActionPerms, s.resetAllChecks)
	app.Add(actionMethods, "/checks/:target/:pk<regex(^[0-9]+$)>/csbulkrun/", s.authenticate, require("can_run_checks"), s.bulkRunChecks)
}

// checkActionPerms is checks.permissions.ChecksPerms.
func (s *Server) checkActionPerms(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodPatch {
		return require("can_manage_checks")(c)
	}
	if !principal(c).Can("can_list_checks") {
		return errForbidden()
	}
	if c.Params("agent_id") != "" {
		id, err := agentID(c)
		if err != nil {
			return err
		}
		if err := s.hasPermOnAgent(c, id); err != nil {
			return err
		}
	}
	return c.Next()
}

func actionMethodNotAllowed(c fiber.Ctx) error {
	return fiber.NewError(405, "Method \""+c.Method()+"\" not allowed.")
}

func (s *Server) resetCheck(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return actionMethodNotAllowed(c)
	}
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	var result struct {
		ID, AgentPK, CheckID int64
		AgentID              string
	}
	err = s.DB.WithContext(c.Context()).Table("checks_checkresult r").Joins("JOIN agents_agent a ON a.id = r.agent_id").
		Select("r.id, r.agent_id AS agent_pk, r.assigned_check_id AS check_id, a.agent_id").Where("r.id = ?", pk).Take(&result).Error
	if err != nil {
		return lookupError(err, "CheckResult")
	}
	if err := s.hasPermOnAgent(c, result.AgentID); err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// resetCheckResult serializes with check-result callbacks per check.
		agent, err := readRow(tx, "agents_agent", result.AgentPK, false)
		if err != nil {
			return lookupError(err, "Agent")
		}
		return resetCheckResult(tx, agent, result.ID, result.CheckID)
	})
	if err != nil {
		return err
	}
	return c.JSON("The check status was reset")
}

func (s *Server) resetAllChecks(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if c.Method() != fiber.MethodPost {
		return actionMethodNotAllowed(c)
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		agent, err := readRow(tx, "agents_agent", pk, false)
		if err != nil {
			return lookupError(err, "Agent")
		}
		// Agent.get_checks_with_policies(): every direct check, including those
		// overridden by policy, followed by the inherited policy checks.
		var ids []int64
		if err := tx.Table("checks_check").Where("agent_id = ?", pk).Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
		effective, err := effectiveRunnableChecks(tx, pk, id)
		if err != nil {
			return err
		}
		for _, checkID := range effective {
			if !slices.Contains(ids, checkID) {
				ids = append(ids, checkID)
			}
		}
		for _, checkID := range ids {
			var resultID int64
			if err := tx.Table("checks_checkresult").Select("id").Where("agent_id = ? AND assigned_check_id = ?", pk, checkID).Scan(&resultID).Error; err != nil {
				return err
			}
			if resultID == 0 {
				continue // the check has not run yet
			}
			if err := resetCheckResult(tx, agent, resultID, checkID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON("All checks status were reset")
}

// resetCheckResult is CheckResult.save() with status passing, followed by
// Alert.create_or_return_check_alert(skip_create=True) and Alert.resolve().
// Alert.resolve sends no notifications, so none are queued here either.
func resetCheckResult(tx *gorm.DB, agent map[string]any, resultID, checkID int64) error {
	if err := lockCheckResult(tx, int64(checkResultInt(agent["id"])), checkID); err != nil {
		return err
	}
	check, err := readRow(tx, "checks_check", checkID, false)
	if err != nil {
		return lookupError(err, "Check")
	}
	severityTypes := []string{"memory", "cpuload", "diskspace", "script"}
	checkType := checkResultText(check["check_type"])
	if err := tx.Exec(`UPDATE checks_checkresult SET status = 'passing',
		alert_severity = CASE WHEN COALESCE(alert_severity, '') = '' AND ? THEN 'warning' ELSE alert_severity END WHERE id = ?`,
		slices.Contains(severityTypes, checkType), resultID).Error; err != nil {
		return err
	}
	if agent["maintenance_mode"] == true {
		return nil
	}
	agentPK := int64(checkResultInt(agent["id"]))
	now := time.Now().UTC()
	resolved := tx.Table("alerts_alert").Where("agent_id = ? AND assigned_check_id = ? AND NOT resolved", agentPK, checkID).
		Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil})
	if resolved.Error != nil || resolved.RowsAffected > 0 {
		return resolved.Error
	}
	// QDT fork: with enabled direct agent Matrix channels, skip_create still
	// creates a hidden alert, which the caller immediately resolves.
	var matrix bool
	if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM agents_agent_matrix_channels r JOIN alerts_matrixchannel m ON m.id = r.matrixchannel_id
		WHERE r.agent_id = ? AND m.enabled)`, agentPK).Scan(&matrix).Error; err != nil || !matrix {
		return err
	}
	// Django inserts severity NULL for these types (or a NULL check severity) and
	// the NOT NULL constraint rejects it. ResetAllChecksStatus swallows that;
	// ResetCheck answers 500 after saving the status. Both keep no alert.
	if slices.Contains(severityTypes, checkType) || check["alert_severity"] == nil {
		return nil
	}
	desc, err := checkDescription(check, nil)
	if err != nil {
		return err
	}
	return tx.Table("alerts_alert").Create(map[string]any{
		"agent_id": agentPK, "assigned_check_id": checkID, "alert_type": "check",
		"message":    fmt.Sprintf("%s has a %s check: %s that failed.", agent["hostname"], checkType, desc),
		"alert_time": now, "snoozed": false, "resolved": true, "resolved_on": now,
		"severity": check["alert_severity"], "hidden": true,
	}).Error
}

func (s *Server) bulkRunChecks(c fiber.Ctx) error {
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	target := c.Params("target")
	if target != "client" && target != "site" {
		return errForbidden()
	}
	if err := hasPermOnObject(db, c, target == "site", pk); err != nil {
		return err
	}
	if c.Method() != fiber.MethodPost {
		return actionMethodNotAllowed(c)
	}
	column := map[string]string{"client": "s.client_id", "site": "a.site_id"}[target]
	// Deliberate safety difference: Django targets every agent of the client or
	// site; Go only targets agents inside the user's site/client scope.
	var agents []string
	query := db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id").Where(column+" = ?", pk)
	if err := agentScope(query, c).Order("a.id").Pluck("a.agent_id", &agents).Error; err != nil {
		return err
	}
	if len(agents) == 0 {
		return c.Status(400).JSON("No agents matched query")
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	// Fire and forget, once per agent. Stop at the first failure and never resend.
	for i, agent := range agents {
		err := s.NATS.Publish(c.Context(), agent, map[string]any{"func": "runchecks"}, 5*time.Second)
		if err == nil {
			continue
		}
		var failure *agentbus.PublishError
		if i == 0 && !(errors.As(err, &failure) && failure.Ambiguous) {
			return c.Status(400).JSON("Unable to connect to NATS")
		}
		return c.Status(502).JSON(fmt.Sprintf("Checks were requested on %d of %d agents; delivery to the remaining agents could not be confirmed.", i, len(agents)))
	}
	return c.JSON(fmt.Sprintf("Checks will now be run on %d agents", len(agents)))
}
