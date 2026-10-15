package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// bulkAgentRecovery is agents.views.bulk_agent_recovery. Django's Celery task
// restarted every agent in the installation; this queues scoped recoveries for
// agents the caller may see, processed by RunAgentRecoveries.
func (s *Server) bulkAgentRecovery(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet {
		return methodNotAllowed(c)
	}
	if !s.AgentRecoveriesEnabled {
		return fiber.NewError(503, "Agent recovery worker is disabled.")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging is not configured.")
	}
	count := int64(0)
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var agents []struct {
			ID               int64
			MeshNodeID, Plat string
		}
		if err := agentScope(tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id"), c).
			Select("a.id,a.mesh_node_id,a.plat").Find(&agents).Error; err != nil {
			return err
		}
		for _, agent := range agents {
			if agent.Plat != "windows" && agent.Plat != "linux" && agent.Plat != "darwin" {
				continue
			}
			result := tx.Exec("INSERT INTO qdt_agent_recovery_queue(agent_id,mode) VALUES(?,?) ON CONFLICT DO NOTHING", agent.ID, "tacagent")
			if result.Error != nil {
				return result.Error
			}
			count += result.RowsAffected
		}
		user := principal(c).User.Username
		return audit.Write(tx, audit.Entry{
			Username: user, ObjectType: "agent", Action: "bulk_recovery",
			Message:   user + " queued recovery for permitted agents",
			DebugInfo: map[string]any{"ip": c.IP(), "queued_commands": count},
		})
	})
	if err != nil {
		return err
	}
	return c.JSON("Agents will now be recovered")
}

func (s *Server) RunAgentRecoveries(ctx context.Context) error {
	if !s.AgentRecoveriesEnabled {
		return nil
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.processAgentRecovery(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("Agent recovery queue processing failed")
			}
		}
	}
}

func (s *Server) processAgentRecovery(ctx context.Context) error {
	var claim struct {
		ID            int64
		AgentID, Mode string
		ExpiresAt     time.Time
	}
	ready := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Attempts are bounded to 60s plus a 5s completion write. Never replay
		// abandoned attempts; release their slot for a new explicit request.
		if err := tx.Exec(`UPDATE qdt_agent_recovery_queue SET state='failed',completed_at=now(),last_error='Worker stopped after claim; execution unknown, not retried.' WHERE state='sending' AND attempted_at < now()-interval '2 minutes'`).Error; err != nil {
			return err
		}
		result := tx.Raw(`SELECT q.id,q.mode,q.expires_at,a.agent_id FROM qdt_agent_recovery_queue q JOIN agents_agent a ON a.id=q.agent_id WHERE q.state='pending' ORDER BY q.id LIMIT 1 FOR UPDATE OF q SKIP LOCKED`).Scan(&claim)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		queue := tx.Table("qdt_agent_recovery_queue").Where("id=?", claim.ID)
		if time.Now().After(claim.ExpiresAt) {
			return queue.Updates(map[string]any{"state": "expired", "completed_at": time.Now().UTC(), "last_error": "Recovery expired; no backlog replay."}).Error
		}
		if err := queue.Updates(map[string]any{"state": "sending", "attempted_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		ready = true
		return nil
	})
	if err != nil || !ready {
		return err
	}
	attempt, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	recoveryErr := errAgentRecoveryOffline
	if s.NATS != nil {
		recoveryErr = s.requestAgentRestart(attempt, claim.AgentID)
	}
	state, problem := "sent", ""
	if recoveryErr != nil {
		state, problem = "failed", "Recovery not confirmed; not retried (outcome may be ambiguous)."
		if errors.Is(recoveryErr, errAgentRecoveryOffline) {
			problem = "offline_requires_reinstall"
		}
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	return s.DB.WithContext(finishCtx).Table("qdt_agent_recovery_queue").Where("id=? AND state='sending'", claim.ID).Updates(map[string]any{"state": state, "completed_at": time.Now().UTC(), "last_error": problem}).Error
}
