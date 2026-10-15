package httpapi

import (
	"os"

	"github.com/gofiber/fiber/v3"
)

// /ws/trmmcli/ (core.consumers.TerminalConsumer) gave the user an interactive
// /bin/bash on the API host. The Go API deliberately does not: its Alpine
// image has no bash, and a shell in the API container would expose the
// database, NATS and signing secrets from its environment. Django's
// enablement and permission checks run first so callers get the same denials;
// a request passing them is rejected explicitly instead of spawning anything.
// Dashboard info already reports web_terminal_enabled=false.
func (s *Server) registerTrmmCLIWS(app *fiber.App) {
	app.Get("/ws/trmmcli/", s.wsAuthenticate, s.trmmCLIWS)
}

func (s *Server) trmmCLIWS(c fiber.Ctx) error {
	if os.Getenv("HOSTED") == "true" || os.Getenv("TRMM_DISABLE_WEB_TERMINAL") == "true" {
		return fiber.NewError(404, "Not found.") // Django does not route it.
	}
	var enabled bool
	if err := s.DB.WithContext(c.Context()).Table("core_coresettings").Select("enable_server_webterminal").Order("id").Limit(1).Scan(&enabled).Error; err != nil {
		return err
	}
	if !enabled || !principal(c).Can("can_use_webterm") {
		return errForbidden()
	}
	return fiber.NewError(501, "The server web terminal is not available in the Go API.")
}
