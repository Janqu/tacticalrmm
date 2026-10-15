package httpapi

// Callers: cmd/scheduled-jobs (remove-orphaned-tasks), server_maintenance.go
// (rm_orphaned_tasks). No prior Go orphan-sweep file (only sync-windows pendingdeletion).
// Uses agents_agent / autotasks_automatedtask; NATS listschedtasks/delschedtask only.
// User instruction: "perfekt weiter"

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"gorm.io/gorm"
)

// Matches Python's ORPHANED_WIN_TASK_LOCK ownership for the fleet name sweep.
const orphanedWinTaskLock int64 = 0x54524d4d4f5250 // TRMMORP

type OrphanedWinTaskStats struct {
	Job            string `json:"job"`
	AlreadyRunning bool   `json:"already_running"`
	Agents         int    `json:"agents"`
	Listed         int    `json:"listed"`
	Orphans        int    `json:"orphans"`
	Published      int    `json:"published"`
	Failed         int    `json:"failed"`
	Timeouts       int    `json:"timeouts"`
	DryRun         bool   `json:"dry_run"`
}

type orphanTaskBus interface {
	Request(ctx context.Context, subject string, payload map[string]any, timeout time.Duration) (any, error)
	Publish(ctx context.Context, subject string, payload map[string]any, timeout time.Duration) error
}

// RemoveOrphanedWinTasks lists Windows scheduled tasks on online agents and
// publishes delschedtask for TacticalRMM_* names that are no longer in the
// effective agent/policy set. Same name-only semantics as Django; ambiguous
// publishes are counted and not retried.
func (s *Server) RemoveOrphanedWinTasks(ctx context.Context, now time.Time, dryRun bool) (OrphanedWinTaskStats, error) {
	stats := OrphanedWinTaskStats{Job: "remove-orphaned-tasks", DryRun: dryRun}
	hasBus := s.NATS != nil && strings.TrimSpace(s.NATS.URL) != ""
	if !dryRun && !hasBus {
		return stats, agentbus.ErrUnavailable
	}
	err := s.DB.WithContext(ctx).Connection(func(db *gorm.DB) (runErr error) {
		var acquired bool
		if err := db.Raw("SELECT pg_try_advisory_lock(?)", orphanedWinTaskLock).Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			stats.AlreadyRunning = true
			return nil
		}
		defer func() {
			unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := db.WithContext(unlockCtx).Exec("SELECT pg_advisory_unlock(?)", orphanedWinTaskLock).Error; err != nil {
				if conn, ok := db.Statement.ConnPool.(*sql.Conn); ok {
					_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				}
				runErr = errors.Join(runErr, fmt.Errorf("unlock orphaned Windows tasks: %w", err))
			}
		}()
		worker := *s
		worker.DB = db
		var bus orphanTaskBus
		if hasBus {
			bus = s.NATS
		}
		var err error
		stats, err = worker.removeOrphanedWinTasks(ctx, now, dryRun, bus)
		return err
	})
	return stats, err
}

func (s *Server) removeOrphanedWinTasks(ctx context.Context, now time.Time, dryRun bool, bus orphanTaskBus) (OrphanedWinTaskStats, error) {
	stats := OrphanedWinTaskStats{Job: "remove-orphaned-tasks", DryRun: dryRun}
	var agents []struct {
		ID                       int64
		AgentID                  string
		LastSeen                 *time.Time
		OfflineTime, OverdueTime int64
	}
	if err := s.DB.WithContext(ctx).Table("agents_agent").
		Select("id,agent_id,last_seen,offline_time,overdue_time").
		Where("plat = ?", "windows").Order("id").Find(&agents).Error; err != nil {
		return stats, err
	}
	for _, agent := range agents {
		if agentStatus(&agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime, OverdueTime: agent.OverdueTime}, now) != "online" {
			continue
		}
		expected, err := s.expectedWindowsTaskNames(ctx, agent.AgentID)
		if err != nil {
			return stats, err
		}
		stats.Agents++
		if bus == nil {
			continue
		}
		reply, err := bus.Request(ctx, agent.AgentID, map[string]any{"func": "listschedtasks"}, 5*time.Second)
		if errors.Is(err, agentbus.ErrTimeout) {
			stats.Timeouts++
			continue
		}
		if err != nil {
			stats.Failed++
			continue
		}
		names, ok := parseSchedTaskNames(reply)
		if !ok {
			stats.Failed++
			continue
		}
		stats.Listed++
		for _, name := range names {
			if !isOrphanedWinTaskName(name, expected) {
				continue
			}
			stats.Orphans++
			if dryRun {
				continue
			}
			payload := map[string]any{"func": "delschedtask", "schedtaskpayload": map[string]any{"name": name}}
			if err := bus.Publish(ctx, agent.AgentID, payload, 5*time.Second); err != nil {
				stats.Failed++
				continue
			}
			stats.Published++
		}
	}
	return stats, nil
}

func (s *Server) expectedWindowsTaskNames(ctx context.Context, agentID string) (map[string]struct{}, error) {
	agent, err := resolveAgentPolicies(s.DB.WithContext(ctx), agentID)
	if err != nil {
		return nil, err
	}
	var policies []int64
	for _, p := range agent.Policies {
		policies = append(policies, p.ID)
	}
	query := s.DB.WithContext(ctx).Table("autotasks_automatedtask").Select("win_task_name").Where("agent_id=?", agent.ID)
	if len(policies) > 0 {
		query = query.Or("policy_id IN ? AND 'windows'=ANY(task_supported_platforms)", policies)
	}
	var names []string
	if err := query.Pluck("win_task_name", &names).Error; err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		if name != "" {
			out[name] = struct{}{}
		}
	}
	return out, nil
}

func parseSchedTaskNames(reply any) ([]string, bool) {
	switch v := reply.(type) {
	case []string:
		return v, true
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			name, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, name)
		}
		return out, true
	default:
		return nil, false
	}
}

func isOrphanedWinTaskName(name string, expected map[string]struct{}) bool {
	if strings.HasPrefix(name, "TacticalRMM_SchedReboot") {
		return false
	}
	if !strings.HasPrefix(name, "TacticalRMM_") {
		return false
	}
	_, ok := expected[name]
	return !ok
}
