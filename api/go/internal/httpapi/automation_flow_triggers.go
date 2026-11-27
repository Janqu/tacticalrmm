package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func flowFailureThreshold(updates map[string]any, prior, threshold int) bool {
	threshold = max(1, threshold)
	return updates["status"] == "failing" && prior < threshold && checkResultInt(updates["fail_count"]) >= threshold
}

// A callback already owns the device row. Record only the event so run creation
// can acquire flow and device locks in the same order as a manual start.
func recordFlowAlarm(tx *gorm.DB, agentPK int64, agentID string, checkID int64, now time.Time) error {
	return tx.Exec(`INSERT INTO go_automation_flow_alarm(flow_id,version,agent_id,check_id,episode_started_at,alert_id)
 SELECT f.id,f.version,?,r.assigned_check_id,r.flow_episode_started_at,a.id
 FROM checks_checkresult r
 JOIN go_automation_flow f ON f.enabled AND f.activated_at <= r.flow_episode_started_at
 JOIN go_automation_flow_version v ON v.flow_id=f.id AND v.version=f.version
 LEFT JOIN LATERAL (SELECT id,snoozed FROM alerts_alert WHERE agent_id=r.agent_id AND assigned_check_id=r.assigned_check_id
   AND NOT resolved AND alert_time<=? ORDER BY id DESC LIMIT 1) a ON true
 WHERE r.agent_id=? AND r.assigned_check_id=? AND NOT COALESCE(a.snoozed,false)
 AND v.agent_ids @> jsonb_build_array(?::text)
 AND v.graph->'nodes' @> jsonb_build_array(jsonb_build_object('type','start','config',jsonb_build_object('trigger','alarm','check_id',?::bigint)))
 ON CONFLICT DO NOTHING`, agentID, now, agentPK, checkID, agentID, checkID).Error
}

type flowTriggerVersion struct {
	VersionRow     flowVersion `gorm:"embedded"`
	ActivatedAt    time.Time
	NextScheduleAt *time.Time
}

func loadFlowTrigger(tx *gorm.DB, id int64) (v flowTriggerVersion, found bool, err error) {
	result := tx.Raw(`SELECT v.flow_id,v.version,v.graph,v.agent_ids,v.publisher_id,f.activated_at,f.next_schedule_at
 FROM go_automation_flow f JOIN go_automation_flow_version v ON v.flow_id=f.id AND v.version=f.version
 WHERE f.id=? AND f.enabled AND f.activated_at IS NOT NULL FOR UPDATE OF f`, id).Scan(&v)
	return v, result.RowsAffected == 1, result.Error
}

func (s *Server) flowAutomaticRun(tx *gorm.DB, v flowTriggerVersion, trigger, key, agentID, startID string, data json.RawMessage) error {
	actor, err := flowActor(tx, v.VersionRow.PublisherID)
	if err == nil {
		if !actor.Can("can_manage_autotasks") {
			err = fiber.NewError(403, "publisher lacks can_manage_autotasks")
		} else {
			err = flowAuthorizeTargets(tx, actor, []string{agentID}, v.VersionRow.Graph)
		}
	}
	if err != nil {
		var denied *fiber.Error
		if errors.As(err, &denied) && denied.Code == 403 {
			// The publisher lost access; skip, but never silently.
			s.Logger.Warn("Automatic flow run skipped", "flow_id", v.VersionRow.FlowID, "version", v.VersionRow.Version,
				"trigger", trigger, "agent_id", agentID, "reason", denied.Message)
			return nil
		}
		return err
	}
	_, err = flowEnqueue(tx, v.VersionRow.FlowID, v.VersionRow.Version, v.VersionRow.PublisherID, trigger, key, agentID, startID, data)
	return err
}

func flowScheduleTick(config map[string]any, enabled time.Time, now time.Time) (due bool, next time.Time, err error) {
	schedule, err := FlowSchedule(config)
	if err != nil {
		return false, time.Time{}, err
	}
	minute := now.UTC().Truncate(time.Minute)
	// Discard missed minutes; a stopped worker must never replay device actions.
	after := minute
	if !enabled.After(minute) {
		after = minute.Add(-time.Nanosecond)
	}
	next, err = nextFlowOccurrence(schedule, after)
	if err != nil || !next.Equal(minute) {
		return false, next, err
	}
	next, err = nextFlowOccurrence(schedule, minute)
	return true, next, err
}

func (s *Server) scanFlowSchedule(ctx context.Context, id int64, now time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		v, found, err := loadFlowTrigger(tx, id)
		if err != nil || !found {
			return err
		}
		if v.NextScheduleAt != nil && v.NextScheduleAt.After(now) {
			return nil
		}
		// An invalid graph or schedule never heals by itself; back off hourly so it
		// cannot starve healthy schedules at the head of the queue.
		backoff := func(err error) error {
			s.Logger.Warn("Flow schedule invalid, retrying in 1h", "flow_id", id, "version", v.VersionRow.Version, "error", err)
			return tx.Exec("UPDATE go_automation_flow SET next_schedule_at=? WHERE id=?", now.Add(time.Hour), id).Error
		}
		g, err := parseFlowGraph(v.VersionRow.Graph)
		if err != nil {
			return backoff(err)
		}
		start := g.Start()
		if start.Config["trigger"] != "schedule" {
			return nil
		}
		due, next, err := flowScheduleTick(start.Config, v.ActivatedAt, now)
		if err != nil {
			return backoff(err)
		}
		if due {
			ids, err := flowTargetIDs(v.VersionRow.AgentIDs)
			if err != nil {
				return err
			}
			key := now.UTC().Truncate(time.Minute).Format(time.RFC3339)
			for _, agentID := range flowLockAgents(ids) {
				if err := s.flowAutomaticRun(tx, v, "schedule", key, agentID, start.ID, json.RawMessage(`{"input":{}}`)); err != nil {
					return err
				}
			}
		}
		return tx.Exec("UPDATE go_automation_flow SET next_schedule_at=? WHERE id=?", next, id).Error
	})
}

type flowAlarmEvent struct {
	ID, FlowID, CheckID int64
	Version             int
	AgentID             string
	AlertID             *int64
	EpisodeStartedAt    time.Time
}

func (s *Server) consumeFlowAlarm(ctx context.Context, id int64) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event flowAlarmEvent
		// Deletion and enqueue commit together. A crash leaves the event pending.
		row := tx.Raw("DELETE FROM go_automation_flow_alarm WHERE id=? RETURNING *", id).Scan(&event)
		if row.Error != nil || row.RowsAffected == 0 {
			return row.Error
		}
		v, found, err := loadFlowTrigger(tx, event.FlowID)
		if err != nil || !found || v.VersionRow.Version != event.Version || event.EpisodeStartedAt.Before(v.ActivatedAt) {
			return err
		}
		ids, err := flowTargetIDs(v.VersionRow.AgentIDs)
		if err != nil || !slices.Contains(ids, event.AgentID) {
			return err
		}
		var current bool
		// A recovered/superseded or newly snoozed episode should never start remediation.
		if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM checks_checkresult r JOIN agents_agent a ON a.id=r.agent_id
   WHERE a.agent_id=? AND r.assigned_check_id=? AND r.status='failing' AND r.flow_episode_started_at=?
   AND NOT EXISTS (SELECT 1 FROM alerts_alert WHERE id=? AND (snoozed OR resolved)))`,
			event.AgentID, event.CheckID, event.EpisodeStartedAt, event.AlertID).Scan(&current).Error; err != nil || !current {
			return err
		}
		g, err := parseFlowGraph(v.VersionRow.Graph)
		if err != nil {
			// Commit the DELETE: a retry cannot succeed and would starve newer alarms.
			s.Logger.Warn("Flow alarm dropped, graph invalid", "flow_id", event.FlowID, "version", event.Version, "agent_id", event.AgentID, "error", err)
			return nil
		}
		start := g.Start()
		if start.Config["trigger"] != "alarm" || checkResultInt(start.Config["check_id"]) != int(event.CheckID) {
			return nil
		}
		data := map[string]any{"input": map[string]any{}, "check_id": event.CheckID}
		if event.AlertID != nil {
			data["alert_id"] = *event.AlertID
		}
		contextJSON, err := json.Marshal(data)
		if err != nil {
			return err
		}
		return s.flowAutomaticRun(tx, v, "alarm", strconv.FormatInt(event.ID, 10), event.AgentID, start.ID, contextJSON)
	})
}

func (s *Server) scanFlowTriggers(ctx context.Context, now time.Time) error {
	if !s.AutomationFlowsEnabled {
		return nil
	}
	db := s.DB.WithContext(ctx)
	var schedules, alarms []int64
	err := db.Raw(`SELECT f.id FROM go_automation_flow f JOIN go_automation_flow_version v ON f.id=v.flow_id AND f.version=v.version
 WHERE f.enabled AND f.activated_at IS NOT NULL AND (f.next_schedule_at IS NULL OR f.next_schedule_at<=?)
 AND v.graph->'nodes' @> '[{"type":"start","config":{"trigger":"schedule"}}]'::jsonb
 ORDER BY f.next_schedule_at NULLS FIRST,f.id LIMIT 100`, now).Scan(&schedules).Error
	if err != nil {
		return err
	}
	var firstErr error
	for _, id := range schedules {
		if err := s.scanFlowSchedule(ctx, id, now); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("flow schedule %d: %w", id, err)
		}
	}
	if err := db.Table("go_automation_flow_alarm").Order("id").Limit(100).Pluck("id", &alarms).Error; err != nil {
		return err
	}
	for _, id := range alarms {
		if err := s.consumeFlowAlarm(ctx, id); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("flow alarm %d: %w", id, err)
		}
	}
	return firstErr
}
