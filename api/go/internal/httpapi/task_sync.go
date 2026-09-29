package httpapi

import (
	"context"

	"gorm.io/gorm"
)

type TaskSyncStats struct {
	Agents  int   `json:"agents"`
	Created int64 `json:"created"`
}

// SyncPOSIXTasks implements the Linux/macOS branch of sync_scheduled_tasks.
// It creates scheduler state only; Windows installation and task execution are
// separate jobs. Disabled tasks and offline/maintenance agents match Django.
func (s *Server) SyncPOSIXTasks(ctx context.Context, dryRun bool) (TaskSyncStats, error) {
	stats := TaskSyncStats{}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var agents []string
		if err := tx.Table("agents_agent").Where("plat IN ?", []string{"linux", "darwin"}).Order("id").Pluck("agent_id", &agents).Error; err != nil {
			return err
		}
		for _, id := range agents {
			agent, err := resolveAgentPolicies(tx, id)
			if err != nil {
				return err
			}
			policies := []int64{}
			for _, policy := range agent.Policies {
				policies = append(policies, policy.ID)
			}
			query := tx.Table("autotasks_automatedtask t").Where("t.agent_id = ?", agent.ID)
			if len(policies) > 0 {
				query = query.Or("t.policy_id IN ? AND ? = ANY(t.task_supported_platforms)", policies, agent.Platform)
			}
			var tasks []int64
			if err := query.Order("t.id").Pluck("t.id", &tasks).Error; err != nil {
				return err
			}
			stats.Agents++
			if len(tasks) == 0 {
				continue
			}
			if dryRun {
				var existing int64
				if err := tx.Table("autotasks_taskresult").Where("agent_id=? AND task_id IN ?", agent.ID, tasks).Count(&existing).Error; err != nil {
					return err
				}
				stats.Created += int64(len(tasks)) - existing
				continue
			}
			result := tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status)
 SELECT ?,id,'0.0000','pending','synced' FROM autotasks_automatedtask WHERE id IN ?
 ON CONFLICT(agent_id,task_id) DO NOTHING`, agent.ID, tasks)
			if result.Error != nil {
				return result.Error
			}
			stats.Created += result.RowsAffected
		}
		return nil
	})
	if err != nil {
		return TaskSyncStats{}, err
	}
	return stats, nil
}
