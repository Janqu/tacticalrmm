package httpapi

import (
	"errors"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// registerAutomationPolicyTasks ports automation.views.PolicyAutoTask.post,
// which Django maps to both the run/ and status/ URLs.
func (s *Server) registerAutomationPolicyTasks(app *fiber.App) {
	for _, suffix := range []string{"run/", "status/"} {
		app.Post("/automation/tasks/:pk<regex(^[0-9]+$)>/"+suffix, s.authenticate, require("can_manage_automation_policies"), s.runPolicyTask)
	}
}

// policyRelatedAgents is Policy.related_agents() for the task's policy.
const policyRelatedAgents = `SELECT a.id, a.agent_id FROM autotasks_automatedtask task
 JOIN automation_policy p ON p.id = task.policy_id
 JOIN LATERAL (SELECT a.id, a.agent_id FROM agents_agent a
 JOIN clients_site t ON t.id=a.site_id JOIN clients_client cl ON cl.id=t.client_id
 WHERE ` + automationRelatedAgentsWhere + `) a ON true
 WHERE task.id = ? ORDER BY a.id`

// runPolicyTask performs automation.tasks.run_win_policy_autotasks_task inline
// instead of through Celery: run_win_task's TaskResult rows commit first, then
// one batch publish that is never resent. Django always answers success; Go
// reports missing messaging and failed publication explicitly.
func (s *Server) runPolicyTask(c fiber.Ctx) error {
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	const success = "Affected agent tasks will run shortly"
	db := s.DB.WithContext(c.Context())
	var agents []struct {
		ID      int64
		AgentID string
	}
	// A missing or non-policy task joins nothing; Celery returns silently.
	if err := db.Raw(policyRelatedAgents, pk).Scan(&agents).Error; err != nil {
		return err
	}
	if len(agents) == 0 {
		return c.JSON(success)
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	messages := make([]agentbus.Message, len(agents))
	err = db.Transaction(func(tx *gorm.DB) error {
		for i, agent := range agents {
			if err := tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status)
			VALUES(?,?,'0.0000','pending','initial') ON CONFLICT(agent_id,task_id) DO NOTHING`, agent.ID, pk).Error; err != nil {
				return err
			}
			messages[i] = agentbus.Message{Subject: agent.AgentID, Payload: map[string]any{"func": "runtask", "taskpk": pk}}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.NATS.PublishMany(c.Context(), messages, 30*time.Second); err != nil {
		var failure *agentbus.PublishError
		if errors.As(err, &failure) && failure.Ambiguous {
			return c.Status(502).JSON("The task requests may have been sent; delivery could not be confirmed.")
		}
		return c.Status(503).JSON("Unable to publish the task run requests.")
	}
	return c.JSON(success)
}
