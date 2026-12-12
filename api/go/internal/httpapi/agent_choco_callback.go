package httpapi

import (
	"encoding/json"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerAgentChocoCallback(app *fiber.App) {
	app.Post("/api/v3/choco/", s.authenticateAgentCallback, s.agentChocoInstalled)
}

// djangoBoolean is models.BooleanField.to_python for a decoded JSON value.
func djangoBoolean(raw json.RawMessage) (bool, bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return false, false
	}
	switch v {
	case true, float64(1), "t", "True", "1":
		return true, true
	case false, float64(0), "f", "False", "0":
		return false, true
	}
	return false, false
}

// agentChocoInstalled is apiv3.views.Choco, bound to the authenticated agent;
// the agent_id the agent also sends is ignored, as in Django.
func (s *Server) agentChocoInstalled(c fiber.Ctx) error {
	pk, err := callbackAgentPK(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	raw, ok := input["installed"]
	if !ok {
		return validationError{"installed": {"This field is required."}}
	}
	installed, ok := djangoBoolean(raw)
	if !ok {
		return validationError{"installed": {"Must be a valid boolean."}}
	}
	result := s.DB.WithContext(c.Context()).Exec("UPDATE agents_agent SET choco_installed = ? WHERE id = ?", installed, pk)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return agentNotFound()
	}
	return c.JSON("ok")
}

// callbackAgentPK is the agent pk behind an authenticated agent callback.
func callbackAgentPK(c fiber.Ctx) (int64, error) {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return 0, agentNotFound()
	}
	return *user.AgentID, nil
}
