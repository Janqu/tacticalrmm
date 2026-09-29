package httpapi

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// enqueueCheckTasks is called only on the first failing result of an episode.
// The caller holds the agent result lock and supplies one stable episode key.
func (s *Server) enqueueCheckTasks(tx *gorm.DB, agentPK, checkPK int64, episodeKey string) error {
	if !s.TaskDispatchEnabled {
		return nil
	}
	if len(episodeKey) == 0 || len(episodeKey) > 50 {
		return errors.New("invalid remediation episode key")
	}
	agent, err := readRow(tx, "agents_agent", agentPK, false)
	if err != nil {
		return err
	}
	if agent["maintenance_mode"] == true {
		return nil
	}
	agentID := checkResultText(agent["agent_id"])
	checks, err := effectiveRunnableChecks(tx, agentPK, agentID)
	if err != nil {
		return err
	}
	if !slices.Contains(checks, checkPK) {
		return nil
	}
	var tasks []int64
	if err := tx.Table("autotasks_automatedtask").Where("assigned_check_id=? AND enabled=true", checkPK).Order("id").Pluck("id", &tasks).Error; err != nil {
		return err
	}
	for _, taskPK := range tasks {
		if _, err := effectiveAgentTask(tx, agentPK, taskPK, agentID, false); err != nil {
			// Other agents may have remediation attached to the same inherited check.
			if taskDispatchNotFound(err) {
				continue
			}
			return err
		}
		if err := tx.Exec(`INSERT INTO qdt_task_dispatch(agent_id,check_id,task_id,episode_key) VALUES(?,?,?,?) ON CONFLICT(agent_id,check_id,task_id,episode_key) DO NOTHING`, agentPK, checkPK, taskPK, episodeKey).Error; err != nil {
			return err
		}
	}
	return nil
}

// cancelCheckTasks prevents recovered episodes from dispatching later.
func (s *Server) cancelCheckTasks(tx *gorm.DB, agentPK, checkPK int64) error {
	if !s.TaskDispatchEnabled {
		var exists bool
		if err := tx.Raw("SELECT to_regclass('qdt_task_dispatch') IS NOT NULL").Scan(&exists).Error; err != nil {
			return err
		}
		if !exists {
			return nil
		}
	}
	return tx.Table("qdt_task_dispatch").Where("agent_id=? AND check_id=? AND state='pending'", agentPK, checkPK).Updates(map[string]any{"state": "cancelled", "finished_at": time.Now().UTC(), "last_error": "Check recovered before dispatch."}).Error
}

type taskDispatchClaim struct {
	ID, AgentID, CheckID, TaskID int64
	AgentSubject                 string
	Attempts                     int
	ExpiresAt                    time.Time
}

func (s *Server) claimTaskDispatch(ctx context.Context) (*taskDispatchClaim, error) {
	var claimed *taskDispatchClaim
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// A crashed worker may have published already. Never reclaim that command.
		if err := tx.Exec(`UPDATE qdt_task_dispatch SET state='uncertain',finished_at=now(),last_error='Worker stopped after durable claim; execution unknown, automatic retry prohibited.' WHERE state='claimed' AND claimed_at<now()-interval '1 minute'`).Error; err != nil {
			return err
		}
		var rows []taskDispatchClaim
		if err := tx.Raw(`SELECT id,agent_id,check_id,task_id,attempts,expires_at FROM qdt_task_dispatch WHERE state='pending' AND next_attempt_at<=now() ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		row := rows[0]
		cancel := func(state, reason string) error {
			return tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"state": state, "last_error": reason, "finished_at": time.Now().UTC()}).Error
		}
		if time.Now().After(row.ExpiresAt) {
			return cancel("failed", "Remediation expired after two minutes; no backlog execution.")
		}
		agent, err := readRow(tx, "agents_agent", row.AgentID, false)
		if err != nil {
			return err
		}
		row.AgentSubject = checkResultText(agent["agent_id"])
		if agent["maintenance_mode"] == true {
			return cancel("cancelled", "Agent is in maintenance.")
		}
		if !slices.Contains([]string{"windows", "linux", "darwin"}, checkResultText(agent["plat"])) {
			return cancel("cancelled", "Agent platform cannot run tasks.")
		}
		var authorized bool
		if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM accounts_user u JOIN authtoken_token t ON t.user_id=u.id WHERE u.agent_id=? AND u.username=? AND u.is_active AND NOT u.is_staff AND NOT u.is_superuser AND NOT u.is_installer_user AND length(t.key)>0)`, row.AgentID, row.AgentSubject).Scan(&authorized).Error; err != nil {
			return err
		}
		if !authorized {
			return cancel("cancelled", "Agent credentials are inactive or missing.")
		}
		seen, err := time.Parse(time.RFC3339Nano, checkResultText(agent["last_seen"]))
		if err != nil || time.Since(seen) > time.Duration(max(checkResultInt(agent["offline_time"]), 1))*time.Minute {
			return cancel("cancelled", "Agent is offline; remediation is not replayed on reconnect.")
		}
		checks, err := effectiveRunnableChecks(tx, row.AgentID, row.AgentSubject)
		if err != nil {
			return err
		}
		if !slices.Contains(checks, row.CheckID) {
			return cancel("cancelled", "Check is no longer effective for this agent.")
		}
		task, err := effectiveAgentTask(tx, row.AgentID, row.TaskID, row.AgentSubject, false)
		if err != nil {
			if taskDispatchNotFound(err) {
				return cancel("cancelled", "Task is no longer assigned.")
			}
			return err
		}
		if task["enabled"] != true || int64(checkResultInt(task["assigned_check_id"])) != row.CheckID {
			return cancel("cancelled", "Task disabled or check assignment changed.")
		}
		var failing int64
		if err := tx.Table("checks_checkresult").Where("agent_id=? AND assigned_check_id=? AND status='failing'", row.AgentID, row.CheckID).Count(&failing).Error; err != nil {
			return err
		}
		if failing != 1 {
			return cancel("cancelled", "Check is no longer failing.")
		}
		if _, err := s.taskRunnerActions(tx, row.AgentID, task["actions"]); err != nil {
			return cancel("failed", "Task actions are invalid or script expansion failed.")
		}
		row.Attempts++
		if err := tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"state": "claimed", "claimed_at": time.Now().UTC(), "attempts": row.Attempts}).Error; err != nil {
			return err
		}
		claimed = &row
		return nil
	})
	return claimed, err
}

func (s *Server) dispatchOneTask(ctx context.Context) error {
	if !s.TaskDispatchEnabled {
		return nil
	}
	claimed, err := s.claimTaskDispatch(ctx)
	if err != nil || claimed == nil {
		return err
	}
	// Commit the claim before publishing. Agent runtask has no idempotency key or
	// execution acknowledgement, so ambiguous publication must never be retried.
	err = s.NATS.Publish(ctx, claimed.AgentSubject, map[string]any{"func": "runtask", "taskpk": claimed.TaskID}, 5*time.Second)
	changes := map[string]any{"state": "published", "last_error": "Broker accepted command; agent execution/result not confirmed.", "finished_at": time.Now().UTC()}
	if err != nil {
		changes["state"], changes["last_error"] = "uncertain", "Publication may have occurred; execution unknown, automatic retry prohibited."
		var publishErr *agentbus.PublishError
		if errors.As(err, &publishErr) && !publishErr.Ambiguous {
			changes["state"], changes["last_error"] = "failed", "Command was not published; connection/setup failed."
			if claimed.Attempts < 3 && time.Now().Before(claimed.ExpiresAt) {
				changes["state"] = "pending"
				changes["finished_at"] = nil
				changes["next_attempt_at"] = time.Now().Add(10 * time.Second)
			}
		}
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return s.DB.WithContext(finishCtx).Table("qdt_task_dispatch").Where("id=? AND state='claimed'", claimed.ID).Updates(changes).Error
}

func (s *Server) RunTaskDispatch(ctx context.Context) error {
	if !s.TaskDispatchEnabled {
		return nil
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.dispatchOneTask(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("Task dispatch worker failed")
			}
		}
	}
}

func taskDispatchNotFound(err error) bool {
	var httpErr *fiber.Error
	return errors.Is(err, gorm.ErrRecordNotFound) || (errors.As(err, &httpErr) && httpErr.Code == 404)
}
