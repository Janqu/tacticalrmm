package httpapi

import (
	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) emailTest(c fiber.Ctx) error {
	row, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	settings := coreMailSettings(row)
	if !settings.Configured() || len(settings.Recipients) == 0 {
		return c.Status(400).JSON("There needs to be at least one email recipient configured")
	}
	if err := mailer.Send(c.Context(), settings, mailer.Message{Subject: "Test from Tactical RMM", Body: "This is a test message"}); err != nil {
		// SMTP error replies can contain credentials or recipient data. Keep
		// transport details out of both the response and application logs.
		if s.Logger != nil {
			s.Logger.Warn("SMTP test failed")
		}
		return c.Status(400).JSON("SMTP delivery failed. Check server configuration and connectivity.")
	}
	return c.JSON("Email test ok!")
}

func coreMailSettings(row map[string]any) mailer.Settings {
	settings := mailer.Settings{
		Host: checkResultText(row["smtp_host"]), Port: int(checkResultInt(row["smtp_port"])),
		Username: checkResultText(row["smtp_host_user"]), Password: checkResultText(row["smtp_host_password"]),
		From: checkResultText(row["smtp_from_email"]), FromName: checkResultText(row["smtp_from_name"]),
		RequiresAuth: row["smtp_requires_auth"] == true,
	}
	recipients, _ := row["email_alert_recipients"].([]any)
	for _, recipient := range recipients {
		settings.Recipients = append(settings.Recipients, checkResultText(recipient))
	}
	return settings
}
