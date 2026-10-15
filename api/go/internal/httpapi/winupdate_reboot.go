package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type updateRebootClaim struct {
	AgentPK    int64
	AgentID    string
	Generation int64
}

// claimUpdateReboot runs inside the completion transaction with the agent row
// locked. The completion PUT carries no execution identity, so the boundary is
// the agent's boot session: once a rebootnow may have been sent, retries are
// suppressed until boot_time changes. Only a definitely unsent claim is retried.
// ponytail: boot_time from Windows jitters by ~1s; 120s tolerance. A reboot
// within 120s of the previous boot is treated as the same session (no reboot).
func claimUpdateReboot(tx *gorm.DB, pk int64) (*updateRebootClaim, error) {
	var agent struct {
		AgentID, Hostname string
		BootTime          *float64
	}
	if err := tx.Table("agents_agent").Select("agent_id,hostname,boot_time").Where("id = ?", pk).Take(&agent).Error; err != nil {
		return nil, lookupError(err, "Agent")
	}
	var generations []int64
	if err := tx.Raw(`INSERT INTO qdt_winupdate_reboot (agent_id,boot_time,state) VALUES (?,?,'claimed')
 ON CONFLICT (agent_id) DO UPDATE SET boot_time=EXCLUDED.boot_time,state='claimed',generation=qdt_winupdate_reboot.generation+1,claimed_at=now(),finished_at=NULL,last_error=''
 WHERE qdt_winupdate_reboot.state='failed'
  OR (qdt_winupdate_reboot.boot_time IS NULL AND EXCLUDED.boot_time IS NOT NULL)
  OR abs(qdt_winupdate_reboot.boot_time-EXCLUDED.boot_time) > 120
 RETURNING generation`, pk, agent.BootTime).Scan(&generations).Error; err != nil {
		return nil, err
	}
	if len(generations) == 0 {
		return nil, nil
	}
	// DebugLog.info: written only at info level, as in Django.
	if err := writeDebugLog(tx, []string{"info"}, pk, "info", "win_updates", agent.Hostname+" is rebooting after updates were installed.", time.Now().UTC()); err != nil {
		return nil, err
	}
	return &updateRebootClaim{AgentPK: pk, AgentID: agent.AgentID, Generation: generations[0]}, nil
}

// publishUpdateReboot sends after commit and records an operator-visible outcome.
func (s *Server) publishUpdateReboot(c fiber.Ctx, claim *updateRebootClaim) error {
	sendErr := s.NATS.Publish(c.Context(), claim.AgentID, map[string]any{"func": "rebootnow"}, 10*time.Second)
	state, status, body, problem := "published", 200, "ok", ""
	if sendErr != nil {
		var failure *agentbus.PublishError
		if errors.As(sendErr, &failure) && failure.Ambiguous {
			state, status, body, problem = "uncertain", 502, "The reboot request may have been sent; delivery could not be confirmed.", "Publish outcome ambiguous; never resent."
		} else {
			state, status, body, problem = "failed", 503, "Unable to publish the reboot request.", "Publish failed before sending."
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 5*time.Second)
	defer cancel()
	if err := s.DB.WithContext(ctx).Exec(`UPDATE qdt_winupdate_reboot SET state=?,finished_at=now(),last_error=? WHERE agent_id=? AND generation=? AND state='claimed'`,
		state, problem, claim.AgentPK, claim.Generation).Error; err != nil {
		return err // The claim stays 'claimed', which keeps suppressing retries.
	}
	return c.Status(status).JSON(body)
}
