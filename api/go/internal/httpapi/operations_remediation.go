package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) remediationOperations(c fiber.Ctx, pk int64, limit int, now time.Time) ([]operation, error) {
	db := s.DB.WithContext(c.Context())
	var exists bool
	if err := db.Raw("SELECT to_regclass('qdt_task_dispatch') IS NOT NULL").Scan(&exists).Error; err != nil || !exists {
		return nil, err
	}
	var rows []struct {
		ID, TaskID, CheckID                                        int64
		AgentID, Hostname, State, TaskName, LastError, CheckStatus string
		CreatedAt, ExpiresAt                                       time.Time
		ClaimedAt, FinishedAt, CheckLastRun                        *time.Time
		StartedAt, TaskFinishedAt, VerifiedAt, ExecutionDeadline   *time.Time
		TaskRetcode                                                *int64
		VerificationStatus                                         string
	}
	q := agentScope(db.Table("qdt_task_dispatch d").
		Joins("JOIN agents_agent a ON a.id=d.agent_id JOIN clients_site s ON s.id=a.site_id").
		Joins("JOIN autotasks_automatedtask t ON t.id=d.task_id").
		Joins("LEFT JOIN checks_checkresult cr ON cr.agent_id=d.agent_id AND cr.assigned_check_id=d.check_id"), c)
	if pk > 0 {
		q = q.Where("d.id=?", pk)
	}
	if err := q.Select("d.id,d.task_id,d.check_id,a.agent_id,a.hostname,d.state,t.name AS task_name,d.last_error,d.created_at,d.expires_at,d.claimed_at,d.finished_at,d.started_at,d.task_finished_at,d.task_retcode,d.verified_at,d.verification_status,d.execution_deadline,cr.status AS check_status,cr.last_run AS check_last_run").
		Order("d.created_at DESC,d.id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make([]operation, 0, len(rows))
	for _, r := range rows {
		o := operation{Kind: "remediation", SourceID: r.ID, AgentID: r.AgentID, Hostname: r.Hostname, Status: r.State,
			CreatedAt: r.CreatedAt, UpdatedAt: r.FinishedAt, Deadline: r.ExpiresAt,
			TaskID: r.TaskID, CheckID: r.CheckID, CheckStatus: r.CheckStatus, CheckLastRun: r.CheckLastRun,
			StartedAt: r.StartedAt, TaskFinishedAt: r.TaskFinishedAt, TaskRetcode: r.TaskRetcode, VerifiedAt: r.VerifiedAt, VerificationStatus: r.VerificationStatus,
			Message: r.TaskName}
		if r.LastError != "" {
			o.Message += ": " + r.LastError
		}
		switch r.State {
		case "claimed":
			o.Status = "queued"
			o.UpdatedAt = r.ClaimedAt
		case "published":
			o.Status = "unverified"
		case "cancelled":
			o.Status = "canceled"
		case "executing":
			o.Status = "running"
		case "succeeded":
			o.Status = "success"
		}
		if r.ClaimedAt != nil {
			o.Deadline = r.ClaimedAt.Add(30 * time.Minute)
		}
		if r.StartedAt != nil {
			o.UpdatedAt = r.StartedAt
		}
		if r.TaskFinishedAt != nil {
			o.UpdatedAt = r.TaskFinishedAt
		}
		if r.VerifiedAt != nil {
			o.UpdatedAt = r.VerifiedAt
		}
		if r.ExecutionDeadline != nil {
			o.Deadline = *r.ExecutionDeadline
		}
		finishOperation(&o, now)
		result = append(result, o)
	}
	return result, nil
}
