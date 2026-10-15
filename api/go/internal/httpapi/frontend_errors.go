package httpapi

import (
	"encoding/json"
	"regexp"
	"slices"

	"github.com/gofiber/fiber/v3"
)

var frontendAsset = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}\.js$`)

func (s *Server) registerFrontendErrors(app *fiber.App, origins []string) {
	app.Post("/frontend-errors/", func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if c.Get("Origin") == "" || !slices.Contains(origins, c.Get("Origin")) {
			return fiber.ErrForbidden
		}
		if len(c.Body()) > 1024 {
			return fiber.ErrRequestEntityTooLarge
		}
		var event struct {
			Kind   string `json:"kind"`
			Name   string `json:"name"`
			Asset  string `json:"asset"`
			Line   int    `json:"line"`
			Column int    `json:"column"`
		}
		if json.Unmarshal(c.Body(), &event) != nil {
			return fiber.ErrBadRequest
		}
		if !slices.Contains([]string{"error", "unhandledrejection"}, event.Kind) ||
			!slices.Contains([]string{"Error", "TypeError", "ReferenceError", "SyntaxError", "RangeError", "Unknown"}, event.Name) ||
			(event.Asset != "" && !frontendAsset.MatchString(event.Asset)) ||
			event.Line < 0 || event.Line > 10000000 || event.Column < 0 || event.Column > 10000000 {
			return fiber.ErrBadRequest
		}
		// Never accept exception messages, stacks, page URLs, user IDs or request bodies.
		s.Logger.Error("frontend runtime error", "kind", event.Kind, "name", event.Name,
			"asset", event.Asset, "line", event.Line, "column", event.Column)
		return c.SendStatus(204)
	})
}
