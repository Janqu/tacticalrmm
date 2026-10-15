package httpapi

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// registerTaskRun ports autotasks.views.RunAutoTask.
func (s *Server) registerTaskRun(app *fiber.App) {
	app.Add(actionMethods, "/tasks/:pk<regex(^[0-9]+$)>/run/", s.authenticate, require("can_run_autotasks"), s.runAutoTask)
}

// runAutoTask performs autotasks.tasks.run_win_task inline instead of through
// Celery: the TaskResult commits before one publish, which is never resent.
// Django always answers success; Go reports a failed publish explicitly.
func (s *Server) runAutoTask(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return actionMethodNotAllowed(c)
	}
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var task struct {
		Name     string
		AgentPK  *int64
		PolicyID *int64
		AgentID  *string
	}
	err = db.Table("autotasks_automatedtask t").Joins("LEFT JOIN agents_agent a ON a.id = t.agent_id").
		Select("t.name, t.agent_id AS agent_pk, t.policy_id, a.agent_id").Where("t.id = ?", pk).Take(&task).Error
	if err != nil {
		return lookupError(err, "AutomatedTask")
	}
	if task.AgentID != nil {
		if err := s.hasPermOnAgent(c, *task.AgentID); err != nil {
			return err
		}
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	// run_win_task: a truthy agent_id must name an existing agent (else the
	// Celery task silently does nothing); policy tasks need one, agent tasks
	// always run on their own agent. Non-string values never match an agent.
	var target string
	raw, present := input["agent_id"]
	requested := string(raw)
	if present {
		if jsonType(raw) == "str" && json.Unmarshal(raw, &requested) != nil {
			return fiber.NewError(400, "JSON parse error - Invalid JSON.")
		}
		if err := s.hasPermOnAgent(c, requested); err != nil {
			return err
		}
	}
	var value any
	if present && json.Unmarshal(raw, &value) == nil && jsonTruthy(value) {
		var exists int64
		if err := db.Table("agents_agent").Where("agent_id = ?", requested).Count(&exists).Error; err != nil {
			return err
		}
		if exists > 0 && task.PolicyID != nil {
			target = requested
		} else if exists > 0 && task.AgentID != nil {
			target = *task.AgentID
		}
	} else if task.PolicyID == nil && task.AgentID != nil {
		target = *task.AgentID
	}
	success := task.Name + " will now be run."
	if target == "" {
		return c.JSON(success)
	}
	var agentPK int64
	if res := db.Table("agents_agent").Select("id").Where("agent_id = ?", target).Limit(1).Scan(&agentPK); res.Error != nil || res.RowsAffected == 0 {
		return c.JSON(success)
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status)
			VALUES(?,?,'0.0000','pending','initial') ON CONFLICT(agent_id,task_id) DO NOTHING`, agentPK, pk).Error
	})
	if err != nil {
		return err
	}
	if err := s.NATS.Publish(c.Context(), target, map[string]any{"func": "runtask", "taskpk": pk}, 10*time.Second); err != nil {
		var failure *agentbus.PublishError
		if errors.As(err, &failure) && failure.Ambiguous {
			return c.Status(502).JSON("The task request may have been sent; delivery could not be confirmed.")
		}
		return c.Status(503).JSON("Unable to publish the task run request.")
	}
	return c.JSON(success)
}
