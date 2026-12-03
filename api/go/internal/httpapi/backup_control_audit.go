package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
)

// auditBackupControl records who changed what before and after the request.
// Bodies and answers may hold passwords or tokens and are never recorded.
func (s *Server) auditBackupControl(operation string) fiber.Handler {
	return func(c fiber.Ctx) error {
		entry := map[string]any{"operation": operation, "state": "requested"}
		for _, name := range []string{"site_id", "profile_id", "run_id", "agent_id", "token_id", "plan_id", "rule_id", "version"} {
			value := c.Params(name)
			if len(value) > 128 {
				return fiber.ErrNotFound
			}
			if value != "" {
				entry[name] = value
			}
		}
		if client := c.Query("client"); client != "" && len(client) <= 20 {
			entry["client_id"] = client
		}
		write := func() error {
			return coreAudit(s.DB.WithContext(c.Context()), c, "BackupControlOperation", "modify", "backup", "control "+operation, nil, nil, entry, nil)
		}
		if err := write(); err != nil {
			return err
		}
		err := c.Next()
		status := c.Response().StatusCode()
		if err != nil {
			status = 500
			var httpError *fiber.Error
			if errors.As(err, &httpError) {
				status = httpError.Code
			}
		}
		entry["state"], entry["http_status"] = "response", status
		if id, ok := c.Locals("backup_control_token").(string); ok {
			entry["token_id"] = id
		}
		if id, ok := c.Locals("backup_control_plan").(string); ok {
			entry["plan_id"] = id
		}
		if state, ok := c.Locals("backup_control_result").(string); ok {
			entry["result"] = state
		}
		if details, ok := c.Locals("backup_control_details").(map[string]any); ok {
			entry["details"] = details
		}
		if write() != nil {
			// The requested event remains evidence even if the response audit fails.
			return fiber.NewError(500, "Backup-Anfrage wurde verarbeitet; Ergebnisprotokoll konnte nicht gespeichert werden. Status vor erneutem Versuch prüfen.")
		}
		return err
	}
}
