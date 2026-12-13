package httpapi

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Agent token rotation (migration 150). Every authenticated agent callback answers with
// X-QDT-Token-Rotate: 1 when the token should be replaced: an admin asked for it, the agent
// version changed since the last rotation, or the token is older than AgentTokenRotation.
// The agent then calls POST /api/v3/token/rotate/, stores the new token and uses it; the
// first request with the new token promotes it and the old one expires after the grace window.
const agentTokenRotateHeader = "X-QDT-Token-Rotate"

// A rotation that was handed out but never used is offered again after this time.
const agentTokenPendingRetry = 10 * time.Minute

// AgentTokenRotationFromEnv reads QDT_AGENT_TOKEN_ROTATION_DAYS (default 30, 0 disables
// the age rule; admin requests and version changes still rotate).
func AgentTokenRotationFromEnv(getenv func(string) string) (time.Duration, error) {
	text := strings.TrimSpace(getenv("QDT_AGENT_TOKEN_ROTATION_DAYS"))
	if text == "" {
		return 30 * 24 * time.Hour, nil
	}
	days, err := strconv.Atoi(text)
	if err != nil || days < 0 || days > 3650 {
		return 0, fmt.Errorf("QDT_AGENT_TOKEN_ROTATION_DAYS must be 0..3650")
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

func agentTokenRotationDue(p *accounts.AgentTokenPrincipal, maxAge time.Duration, now time.Time) bool {
	if p.Match != "current" || p.AgentID == nil {
		return false
	}
	if p.PendingCreated != nil && now.Sub(*p.PendingCreated) < agentTokenPendingRetry {
		return false
	}
	return p.RotationRequired || p.VersionChanged || (maxAge > 0 && now.Sub(p.TokenCreated) > maxAge)
}

func (s *Server) registerAgentTokenRotation(app *fiber.App) {
	app.Post("/api/v3/token/rotate/", s.authenticateAgentCallback, s.rotateAgentToken)
	app.Post("/api/v3/token/rotate/confirm/", s.authenticateAgentCallback, s.confirmAgentToken)
	app.Post("/agents/tokens/rotate/", s.authenticate, s.requestAgentTokenRotation)
}

// rotateAgentToken issues a pending token. Only the current token may ask; a repeated call
// replaces an unused pending token (the agent may have lost the response).
func (s *Server) rotateAgentToken(c fiber.Ctx) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil || user.Match != "current" {
		return fiber.NewError(403, forbiddenMessage)
	}
	token, _, hash, natsHash, err := accounts.NewAgentToken()
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE authtoken_token SET pending_key_hash=?, pending_nats_password_hash=?, pending_created=now() WHERE user_id=?`, hash, natsHash, user.UserID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(409, "Token changed concurrently.")
		}
		return s.auditAgentToken(tx, user.UserID, "Rotated agent token issued (pending until first use)")
	})
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"token": token})
}

// auditAgentToken records issue and promotion of an agent token, never the token itself.
func (s *Server) auditAgentToken(db *gorm.DB, userID int64, message string) error {
	var who struct {
		Username          string
		Hostname, AgentID *string
	}
	if err := db.Table("accounts_user u").Joins("LEFT JOIN agents_agent a ON a.id=u.agent_id").
		Select("u.username,a.hostname,a.agent_id").Where("u.id=?", userID).Take(&who).Error; err != nil {
		return err
	}
	return audit.Write(db, audit.Entry{Username: who.Username, Agent: who.Hostname, AgentID: who.AgentID, Action: "agent_token_rotation",
		ObjectType: "agent", Message: message, EntryTime: time.Now().UTC()})
}

// confirmAgentToken lets the agent verify its new token right after storing it; the
// authentication middleware has already promoted it.
func (s *Server) confirmAgentToken(c fiber.Ctx) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.Match == "previous" {
		return fiber.NewError(409, "Token was already replaced.")
	}
	return c.JSON(fiber.Map{"rotated": true})
}

// requestAgentTokenRotation marks agent tokens for rotation at their next callback.
// Body: {"platform": "windows"} (or "linux", "darwin", "all"). Superusers only.
func (s *Server) requestAgentTokenRotation(c fiber.Ctx) error {
	p := principal(c)
	if !p.User.IsSuperuser && (p.Role == nil || !p.Role.IsSuperuser) {
		return fiber.NewError(403, forbiddenMessage)
	}
	var input struct {
		Platform string `json:"platform"`
	}
	if err := c.Bind().JSON(&input); err != nil || !strings.Contains("|windows|linux|darwin|all|", "|"+input.Platform+"|") || input.Platform == "" {
		return validationError{"platform": {"Expected windows, linux, darwin or all."}}
	}
	var count int64
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE authtoken_token t SET rotation_required=true FROM accounts_user u JOIN agents_agent a ON a.id=u.agent_id
 WHERE u.id=t.user_id AND (?='all' OR a.plat=?)`, input.Platform, input.Platform)
		if result.Error != nil {
			return result.Error
		}
		count = result.RowsAffected
		return audit.Write(tx, audit.Entry{Username: p.User.Username, Action: "agent_token_rotation", ObjectType: "agent",
			Message: fmt.Sprintf("Token rotation requested for %d %s agents", count, input.Platform), EntryTime: time.Now().UTC()})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"marked": count})
}
