package httpapi

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerPushTokens(app *fiber.App) {
	app.Add([]string{fiber.MethodPost, fiber.MethodDelete}, "/agents/push-token/", s.authenticate, s.pushToken)
}

func (s *Server) pushToken(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	token := ""
	if raw, ok := input["token"]; ok && jsonType(raw) != "NoneType" {
		token, err = pushTokenString(raw, "token", 255)
		if err != nil {
			return err
		}
	}
	if c.Method() == fiber.MethodDelete {
		if token != "" {
			if err := s.DB.WithContext(c.Context()).Exec(
				"DELETE FROM agents_pushtoken WHERE token = ? AND user_id = ?", token, principal(c).User.ID,
			).Error; err != nil {
				return err
			}
		}
		return c.JSON("ok")
	}
	if token == "" {
		return c.Status(400).JSON("token is required")
	}
	platform := ""
	if raw, ok := input["platform"]; ok {
		platform, err = pushTokenString(raw, "platform", 10)
		if err != nil {
			return err
		}
	}
	// One atomic upsert also handles concurrent registration/account handover.
	// Preserve the original creation timestamp, as Django update_or_create does.
	if err := s.DB.WithContext(c.Context()).Exec(`INSERT INTO agents_pushtoken (token,user_id,platform,created_at)
		VALUES (?,?,?,CURRENT_TIMESTAMP) ON CONFLICT (token)
		DO UPDATE SET user_id = EXCLUDED.user_id, platform = EXCLUDED.platform`, token, principal(c).User.ID, platform).Error; err != nil {
		return err
	}
	return c.JSON("ok")
}

// Unlike serializer charField, the Django view stores strings without trimming.
func pushTokenString(raw json.RawMessage, field string, limit int) (string, error) {
	var value string
	if jsonType(raw) != "str" || json.Unmarshal(raw, &value) != nil {
		return "", validationError{field: {"Not a valid string."}}
	}
	if utf8.RuneCountInString(value) > limit || strings.ContainsRune(value, 0) {
		return "", validationError{field: {"Invalid length or null character."}}
	}
	return value, nil
}
