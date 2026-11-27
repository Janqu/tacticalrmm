package httpapi

import (
	"encoding/json"
	"errors"
	"github.com/gofiber/fiber/v3"
	"strconv"
)

// Record intent before dispatch; never persist request/response bodies containing keys.
func (s *Server) auditBackupOperation(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var input struct {
		Operation string `json:"operation"`
		Target    string `json:"target_agent"`
	}
	if len(c.Body()) > 0 {
		if err := json.Unmarshal(c.Body(), &input); err != nil {
			return fiber.NewError(400, "Invalid JSON.")
		}
	}
	if len(input.Target) > 200 || len(input.Operation) > 32 {
		return fiber.NewError(400, "Invalid backup operation.")
	}
	switch input.Operation {
	case "", "download", "change_password", "setup", "export", "copy", "import", "list", "content":
	default:
		input.Operation = "invalid"
	}
	entry := map[string]any{"operation": input.Operation, "target_agent": input.Target, "state": "requested"}
	if err := coreAudit(s.DB.WithContext(c.Context()), c, "BackupOperation", "modify", "backup", strconv.FormatInt(id, 10), &id, nil, entry, nil); err != nil {
		return err
	}
	err = c.Next()
	if target, ok := c.Locals("backup_audit_target").(string); ok {
		entry["resolved_target_agent"] = target
	}
	status := c.Response().StatusCode()
	if err != nil {
		status = 500
		var httpError *fiber.Error
		if errors.As(err, &httpError) {
			status = httpError.Code
		}
	}
	entry["state"], entry["http_status"] = "response", status
	if auditErr := coreAudit(s.DB.WithContext(c.Context()), c, "BackupOperation", "modify", "backup", strconv.FormatInt(id, 10), &id, nil, entry, nil); auditErr != nil {
		// The requested event remains evidence even if the response audit fails.
		return fiber.NewError(500, "Backup-Anfrage wurde verarbeitet; Ergebnisprotokoll konnte nicht gespeichert werden. Status vor erneutem Versuch prüfen.")
	}
	return err
}
