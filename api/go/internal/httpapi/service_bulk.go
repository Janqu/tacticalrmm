package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

const serviceBulkMax = 200

type serviceBulkResult struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (s *Server) registerServiceBulk(app *fiber.App) {
	// Same rule as the agent bulk actions: ticket write access plus can_run_bulk.
	app.Post("/service_desk/tickets/bulk/", s.authenticate, ticketWritePermission, require("can_run_bulk"), s.serviceBulk)
}

// serviceBulk applies actions or a macro to up to 200 tickets, each in its own transaction: one failure
// does not block the others. No version check (last write wins on purpose); the row lock from
// serviceLoadID prevents torn writes. Customer replies are refused: a bulk mail-out is too easy to
// trigger by accident. serviceRunActions writes the audit entry per changed ticket.
func (s *Server) serviceBulk(c fiber.Ctx) error {
	var input struct {
		IDs     []int64         `json:"ids"`
		Actions []serviceAction `json:"actions"`
		MacroID int64           `json:"macro_id"`
	}
	if len(c.Body()) > 256*1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Massenänderung prüfen.")
	}
	ids, seen := []int64{}, map[int64]bool{}
	for _, id := range input.IDs {
		if id < 1 {
			return fiber.NewError(400, "Ungültige Ticketnummer.")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > serviceBulkMax {
		return fiber.NewError(400, fmt.Sprintf("1–%d Tickets auswählen.", serviceBulkMax))
	}
	if (input.MacroID > 0) == (len(input.Actions) > 0) {
		return fiber.NewError(400, "Entweder Aktionen oder ein Makro angeben.")
	}
	db := s.DB.WithContext(c.Context())
	actions, label := input.Actions, "Massenänderung"
	if input.MacroID > 0 {
		var m serviceMacro
		if err := serviceMacroQuery(db, c).Where("id=?", input.MacroID).Take(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Makro nicht gefunden.")
			}
			return err
		}
		if json.Unmarshal(m.Actions, &actions) != nil {
			return fiber.NewError(400, "Makro ist ungültig.")
		}
		label = "Massenänderung: " + m.Name
	}
	for _, a := range actions {
		if a.Type == "reply" {
			return fiber.NewError(400, "Kundenantworten sind in Massenänderungen nicht möglich.")
		}
	}
	dummy := serviceRecord{Kind: "tickets", Status: "open", Priority: "normal"}
	if _, _, err := serviceActionFields(&dummy, actions); err != nil {
		return err
	}
	cfg, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	results := make([]serviceBulkResult, 0, len(ids))
	for _, id := range ids {
		err := db.Transaction(func(tx *gorm.DB) error {
			r, err := serviceLoadID(tx, c, "tickets", id, true)
			if err != nil {
				return err
			}
			return serviceRunActions(tx, c, cfg, r, actions, label)
		})
		result := serviceBulkResult{ID: id, OK: err == nil}
		var fe *fiber.Error
		switch {
		case err == nil:
		case errors.As(err, &fe) && fe.Code == 404:
			result.Error = "Nicht gefunden" // out of scope and missing look the same
		case errors.As(err, &fe) && fe.Code < 500:
			result.Error = fe.Message
		default:
			// Never echo SQL errors: they can include data.
			s.Logger.Error("service bulk ticket failed", "ticket", id, "error_type", fmt.Sprintf("%T", err))
			result.Error = "Interner Fehler"
		}
		results = append(results, result)
	}
	return c.JSON(fiber.Map{"results": results})
}
