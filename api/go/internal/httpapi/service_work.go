package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"
)

type serviceWorkInput struct {
	Minutes         int    `json:"minutes"`
	Status          string `json:"status"`
	ExpectedVersion int64  `json:"expected_version"`
}

func (w serviceWorkInput) requested() bool { return w.Minutes != 0 || w.Status != "" }

func (w serviceWorkInput) validate() error {
	if w.Minutes < 0 || w.Minutes > 1440 || w.ExpectedVersion < 0 || (w.requested() && w.ExpectedVersion < 1) {
		return fiber.NewError(400, "Arbeitszeit (0–1440 Minuten) und Ticketversion prüfen.")
	}
	switch w.Status {
	case "", "open", "progress", "waiting", "closed":
		return nil
	}
	return fiber.NewError(400, "Ungültiger Ticketstatus.")
}

func (w serviceWorkInput) updates(r serviceRecord, at time.Time) (map[string]any, error) {
	if w.ExpectedVersion > 0 && w.ExpectedVersion != r.Version {
		return nil, fiber.NewError(409, "Das Ticket wurde zwischenzeitlich geändert. Bitte neu laden; Ihre Eingaben bleiben erhalten.")
	}
	values := map[string]any{"version": r.Version + 1, "updated_at": at}
	if w.Status != "" {
		values["status"] = w.Status
	}
	return values, nil
}
