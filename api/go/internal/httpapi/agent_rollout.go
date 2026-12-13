package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// One global rollout is deliberately restricted to administrators: it gates all update paths.
type agentRollout struct {
	Version         string          `json:"version"`
	Base            string          `json:"base"`
	FallbackVersion string          `json:"fallback_version"`
	FallbackBase    string          `json:"fallback_base"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason"`
	BatchSize       int             `json:"batch_size"`
	SoakMinutes     int             `json:"soak_minutes"`
	TimeoutMinutes  int             `json:"timeout_minutes"`
	Wave            int             `json:"wave"`
	Rollback        bool            `json:"rollback"`
	CreatedBy       int64           `json:"created_by"`
	UpdatedAt       time.Time       `json:"updated_at"`
	Targets         []rolloutTarget `json:"targets"`
	Events          []rolloutEvent  `json:"events"`
}
type rolloutEvent struct {
	At     time.Time `json:"at"`
	Actor  int64     `json:"actor"`
	Action string    `json:"action"`
}
type rolloutTarget struct {
	ID              int64             `json:"id"`
	AgentID         string            `json:"agent_id"`
	Hostname        string            `json:"hostname"`
	OriginalVersion string            `json:"original_version"`
	Canary          bool              `json:"canary"`
	Wave            int               `json:"wave"`
	State           string            `json:"state"`
	Package         map[string]string `json:"package"`
	Fallback        map[string]string `json:"fallback"`
	DispatchedAt    *time.Time        `json:"dispatched_at"`
	Deadline        *time.Time        `json:"deadline"`
	HealthySince    *time.Time        `json:"healthy_since"`
	PendingID       int64             `json:"pending_id"`
}
type rolloutRequest struct {
	AgentIDs        []string `json:"agent_ids"`
	CanaryIDs       []string `json:"canary_ids"`
	FallbackVersion string   `json:"fallback_version"`
	BatchSize       int      `json:"batch_size"`
	SoakMinutes     int      `json:"soak_minutes"`
	TimeoutMinutes  int      `json:"timeout_minutes"`
}

func (s *Server) registerAgentRollout(app *fiber.App) {
	app.Get("/agents/rollout/", s.authenticate, require("can_update_agents"), rolloutAdmin, s.getAgentRollout)
	app.Post("/agents/rollout/", s.authenticate, require("can_update_agents"), rolloutAdmin, s.createAgentRollout)
	app.Post("/agents/rollout/:action/", s.authenticate, require("can_update_agents"), rolloutAdmin, s.controlAgentRollout)
}
func rolloutAdmin(c fiber.Ctx) error {
	p := principal(c)
	if !p.User.IsSuperuser && (p.Role == nil || !p.Role.IsSuperuser) {
		return fiber.NewError(403, "Global agent rollouts require an administrator.")
	}
	return c.Next()
}
func loadRollout(tx *gorm.DB, lock bool) (*agentRollout, error) {
	var exists bool
	if err := tx.Raw("SELECT to_regclass('go_agent_rollout') IS NOT NULL").Scan(&exists).Error; err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	query := "SELECT state FROM go_agent_rollout WHERE id=1"
	if lock {
		query += " FOR UPDATE"
	}
	var row struct{ State *string }
	result := tx.Raw(query).Scan(&row)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, errors.New("rollout singleton missing; apply migration")
	}
	if row.State == nil {
		return nil, nil
	}
	var plan agentRollout
	if err := json.Unmarshal([]byte(*row.State), &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}
func saveRollout(tx *gorm.DB, p *agentRollout, now time.Time) error {
	p.UpdatedAt = now
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	result := tx.Exec("UPDATE go_agent_rollout SET state=?::jsonb WHERE id=1", string(raw))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("apply agent rollout migration before creating a rollout")
	}
	return nil
}
func rolloutBlocksUpdates(tx *gorm.DB) (bool, error) {
	p, err := loadRollout(tx, true)
	return p != nil && p.Status != "completed", err
}
func (s *Server) getAgentRollout(c fiber.Ctx) error {
	p, err := loadRollout(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"rollout": p})
}
func validateRolloutRequest(in rolloutRequest) error {
	if len(in.AgentIDs) == 0 || len(in.AgentIDs) > 1000 || (len(in.CanaryIDs) == 0 || len(in.CanaryIDs) > 100) || in.BatchSize < 1 || in.BatchSize > 100 || in.SoakMinutes < 5 || in.SoakMinutes > 120 || in.TimeoutMinutes < in.SoakMinutes+5 || in.TimeoutMinutes > 240 {
		return fiber.NewError(400, "Select 1–1000 agents, a test group, batch size 1–100, observation 5–120 minutes and a timeout at least 5 minutes longer (maximum 240).")
	}
	seen := map[string]bool{}
	for _, id := range in.AgentIDs {
		if id == "" || seen[id] {
			return fiber.NewError(400, "Agent selection must be unique.")
		}
		seen[id] = true
	}
	canary := map[string]bool{}
	for _, id := range in.CanaryIDs {
		if !seen[id] || canary[id] {
			return fiber.NewError(400, "Test group must be a unique subset of selected agents.")
		}
		canary[id] = true
	}
	return nil
}
func rolloutPackage(hashes map[string]string, version, base, platform, arch string) (map[string]string, error) {
	name, err := publishedAgentArtifact(hashes, version, platform, arch, false)
	if err != nil {
		return nil, err
	}
	return map[string]string{"url": base + "/" + name, "version": version, "inno": name, "sha256": hashes[name], "signature": agentUpdateSignature(hashes, name)}, nil
}
func (s *Server) createAgentRollout(c fiber.Ctx) error {
	return s.createAgentRolloutWithManifest(c, loadAgentUpdateManifest)
}

func (s *Server) createAgentRolloutWithManifest(c fiber.Ctx, manifest func(context.Context, string, string) (map[string]string, error)) error {
	var in rolloutRequest
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "Invalid rollout request.")
	}
	if err := validateRolloutRequest(in); err != nil {
		return err
	}
	version := s.LatestAgentVersion
	if !agentUpdateOlder(in.FallbackVersion, version) {
		return fiber.NewError(400, "Choose a valid, older fallback release.")
	}
	base, err := installerURL(s.AgentArtifactBaseURL)
	if err != nil || !strings.HasPrefix(base, "https://") || !strings.HasSuffix(base, "/"+version) {
		return fiber.NewError(503, "Published release URL must pin the version.")
	}
	fallbackBase := strings.TrimSuffix(base, "/"+version) + "/" + in.FallbackVersion
	hashes, err := manifest(c.Context(), base, version)
	if err != nil {
		return fiber.NewError(503, "Target release manifest unavailable.")
	}
	fallbackHashes, err := manifest(c.Context(), fallbackBase, in.FallbackVersion)
	if err != nil {
		return fiber.NewError(503, "Fallback manifest unavailable on the same release server.")
	}
	now := time.Now().UTC()
	plan := &agentRollout{Version: version, Base: base, FallbackVersion: in.FallbackVersion, FallbackBase: fallbackBase, Status: "running", BatchSize: in.BatchSize, SoakMinutes: in.SoakMinutes, TimeoutMinutes: in.TimeoutMinutes, CreatedBy: principal(c).User.ID, Events: []rolloutEvent{{now, principal(c).User.ID, "created"}}}
	canaries := map[string]bool{}
	for _, id := range in.CanaryIDs {
		canaries[id] = true
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		old, err := loadRollout(tx, true)
		if err != nil {
			return err
		}
		if old != nil && old.Status != "completed" && old.Status != "rolled_back" {
			return fiber.NewError(409, "An existing rollout still protects the fleet.")
		}
		var targets []struct {
			ID                               int64
			AgentID, Version, Plat, Hostname string
			GoArch                           string `gorm:"column:goarch"`
		}
		if err := tx.Table("agents_agent").Where("agent_id IN ?", in.AgentIDs).Order("id").Select("id,agent_id,version,plat,goarch,hostname").Scan(&targets).Error; err != nil {
			return err
		}
		if len(targets) != len(in.AgentIDs) {
			return fiber.NewError(400, "Some selected agents do not exist.")
		}
		var pending int64
		if err := tx.Table("logs_pendingaction").Where("action_type='agentupdate' AND status='pending'").Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return fiber.NewError(409, "Resolve existing pending agent updates before starting a protected rollout.")
		}
		for _, a := range targets {
			if !agentUpdateOlder(a.Version, version) {
				return fiber.NewError(400, "All selected agents must run a known older version.")
			}
			pkg, err := rolloutPackage(hashes, version, base, a.Plat, a.GoArch)
			if err != nil {
				return fiber.NewError(400, "Target release lacks a selected platform package.")
			}
			fallback, err := rolloutPackage(fallbackHashes, in.FallbackVersion, fallbackBase, a.Plat, a.GoArch)
			if err != nil {
				return fiber.NewError(400, "Fallback release lacks a selected platform package.")
			}
			plan.Targets = append(plan.Targets, rolloutTarget{ID: a.ID, AgentID: a.AgentID, Hostname: a.Hostname, OriginalVersion: a.Version, Canary: canaries[a.AgentID], State: "waiting", Package: pkg, Fallback: fallback})
		}
		if err := saveRollout(tx, plan, now); err != nil {
			return err
		}
		return coreAudit(tx, c, "AgentRollout", "add", "agentrollout", version, nil, rolloutAuditValue(old), rolloutAuditValue(plan), nil)
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(plan)
}

// Health is an observed new version plus fresh check-ins throughout the observation interval.
func rolloutHealthy(a scheduledAgent, want string, after time.Time, now time.Time) bool {
	return a.Version == want && a.LastSeen != nil && a.LastSeen.After(after) && !a.LastSeen.After(now.Add(time.Minute)) && now.Sub(*a.LastSeen) <= 5*time.Minute
}
func observeRollout(p *agentRollout, agents map[int64]scheduledAgent, now time.Time) {
	if p.Status != "running" {
		return
	}
	for i := range p.Targets {
		t := &p.Targets[i]
		if t.State == "waiting" || t.State == "excluded" {
			continue
		}
		a, exists := agents[t.ID]
		if !exists {
			p.Status = "paused"
			p.Reason = "Agent removed: " + t.AgentID
			return
		}
		want := p.Version
		if p.Rollback {
			want = p.FallbackVersion
		}
		healthy := t.DispatchedAt != nil && rolloutHealthy(a, want, *t.DispatchedAt, now)
		if healthy {
			if t.HealthySince == nil {
				at := now
				t.HealthySince = &at
			}
			if now.Sub(*t.HealthySince) >= time.Duration(p.SoakMinutes)*time.Minute && !a.LastSeen.Before(t.HealthySince.Add(time.Duration(p.SoakMinutes)*time.Minute)) {
				t.State = "healthy"
			}
		} else {
			t.HealthySince = nil
			if t.State == "healthy" {
				p.Status = "paused"
				p.Reason = "Health regression: " + t.AgentID
				return
			}
		}
		if t.State != "healthy" && t.Deadline != nil && !now.Before(*t.Deadline) {
			p.Status = "paused"
			p.Reason = "Update/health timeout: " + t.AgentID
			return
		}
	}
}
func nextRolloutBatch(p *agentRollout) []int {
	if p.Status != "running" {
		return nil
	}
	for _, t := range p.Targets {
		if t.State != "waiting" && t.State != "healthy" && t.State != "excluded" {
			return nil
		}
	}
	selected := []int{}
	for i, t := range p.Targets {
		if t.State == "waiting" && (p.Wave > 0 || t.Canary || p.Rollback) {
			selected = append(selected, i)
			if p.Wave > 0 && len(selected) >= p.BatchSize {
				break
			}
		}
	}
	return selected
}

func (s *Server) controlAgentRollout(c fiber.Ctx) error {
	action := c.Params("action")
	if action != "pause" && action != "resume" && action != "rollback" {
		return fiber.NewError(400, "Unknown rollout action.")
	}
	var result *agentRollout
	now := time.Now().UTC()
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		p, err := loadRollout(tx, true)
		if err != nil {
			return err
		}
		if p == nil {
			return fiber.NewError(404, "No rollout configured.")
		}
		before := rolloutAuditValue(p)
		switch action {
		case "pause":
			if p.Status != "running" {
				return fiber.NewError(409, "Rollout is not running.")
			}
			p.Status = "paused"
			p.Reason = "Paused by operator"
		case "resume":
			if p.Status != "paused" {
				return fiber.NewError(409, "Rollout is not paused.")
			}
			p.Status = "running"
			p.Reason = ""
			for i := range p.Targets {
				t := &p.Targets[i]
				if t.DispatchedAt != nil {
					deadline := now.Add(time.Duration(p.TimeoutMinutes) * time.Minute)
					t.Deadline = &deadline
					t.HealthySince = nil
					t.State = "observing"
				}
			}
		case "rollback":
			if p.Rollback {
				return fiber.NewError(409, "Fallback rollout already selected.")
			}
			// Never send a downgrade while an earlier update may still be in flight.
			for i := range p.Targets {
				t := &p.Targets[i]
				if t.DispatchedAt == nil {
					t.State = "excluded"
					continue
				}
				var a scheduledAgent
				if err := tx.Table("agents_agent").Select(scheduledAgentColumns).Where("id=?", t.ID).Take(&a).Error; err != nil {
					return err
				}
				if !rolloutHealthy(a, p.Version, *t.DispatchedAt, now) {
					return fiber.NewError(409, "Fallback requires every dispatched agent to confirm the new version and a fresh check-in first.")
				}
				if err := tx.Exec("UPDATE logs_pendingaction SET status='completed' WHERE id=? AND action_type='agentupdate' AND status='pending'", t.PendingID).Error; err != nil {
					return err
				}
				t.State = "waiting"
				t.DispatchedAt = nil
				t.HealthySince = nil
				t.Deadline = nil
				t.PendingID = 0
			}
			p.Rollback = true
			p.Wave = 1
			p.Status = "running"
			p.Reason = ""
		}
		p.Events = append(p.Events, rolloutEvent{now, principal(c).User.ID, action})
		if len(p.Events) > 1000 {
			return fiber.NewError(409, "Rollout audit event limit reached.")
		}
		result = p
		if err := saveRollout(tx, p, now); err != nil {
			return err
		}
		return coreAudit(tx, c, "AgentRollout", "modify", "agentrollout", action, nil, before, rolloutAuditValue(p), nil)
	})
	if err != nil {
		return err
	}
	return c.JSON(result)
}

// RunAgentRollout is called by the scheduler, never by a browser poll.
func (s *Server) RunAgentRollout(ctx context.Context, bus JobPublisher, now time.Time, dryRun bool) (PublishJobStats, error) {
	stats := PublishJobStats{Job: "agent-rollout", DryRun: dryRun}
	if bus == nil && !dryRun {
		return stats, errors.New("agent messaging is not configured")
	}
	var dispatch []rolloutTarget
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p, err := loadRollout(tx, true)
		if err != nil {
			return err
		}
		if p == nil || p.Status != "running" {
			stats.Disabled = true
			return nil
		}
		ids := []int64{}
		for _, t := range p.Targets {
			ids = append(ids, t.ID)
		}
		var rows []scheduledAgent
		if err := tx.Table("agents_agent").Select(scheduledAgentColumns).Where("id IN ?", ids).Find(&rows).Error; err != nil {
			return err
		}
		agents := map[int64]scheduledAgent{}
		for _, a := range rows {
			agents[a.ID] = a
		}
		before := p.Status
		beforeValue := rolloutAuditValue(p)
		observeRollout(p, agents, now)
		if before != p.Status {
			p.Events = append(p.Events, rolloutEvent{now, 0, p.Reason})
		}
		stats.Selected = len(p.Targets)
		batch := nextRolloutBatch(p)

		for _, i := range batch {
			t := p.Targets[i]
			a, ok := agents[t.ID]
			if !ok || !rolloutHealthy(a, a.Version, now.Add(-6*time.Minute), now) {
				p.Status = "paused"
				p.Reason = "Next wave contains an offline or missing agent: " + t.AgentID
				break
			}
			expected := t.OriginalVersion
			if p.Rollback {
				expected = p.Version
			}
			if a.Version != expected {
				p.Status = "paused"
				p.Reason = "Agent version changed outside rollout: " + t.AgentID
				break
			}
			var pending bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM logs_pendingaction WHERE agent_id=? AND action_type='agentupdate' AND status='pending')", t.ID).Scan(&pending).Error; err != nil {
				return err
			}
			if pending {
				p.Status = "paused"
				p.Reason = "Conflicting pending update: " + t.AgentID
				break
			}
		}
		if p.Status != "running" {
			batch = nil
		}
		if len(batch) > 0 {
			p.Wave++
		}
		for _, i := range batch {
			t := &p.Targets[i]
			if p.Rollback {
				t.Package = t.Fallback
			}
			// Take the same agent row lock as legacy manual and automatic dispatch.
			if _, err := readRow(tx, "agents_agent", t.ID, true); err != nil {
				return err
			}
			var pending bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM logs_pendingaction WHERE agent_id=? AND action_type='agentupdate' AND status='pending')", t.ID).Scan(&pending).Error; err != nil {
				return err
			}
			if pending {
				p.Status = "paused"
				p.Reason = "Conflicting pending update: " + t.AgentID
				break
			}
			details, err := json.Marshal(t.Package)
			if err != nil {
				return err
			}
			if !dryRun {
				if err := tx.Raw("INSERT INTO logs_pendingaction(agent_id,entry_time,action_type,status,details) VALUES(?,?,'agentupdate','pending',?::jsonb) RETURNING id", t.ID, now, string(details)).Scan(&t.PendingID).Error; err != nil {
					return err
				}
			}
			at := now
			deadline := now.Add(time.Duration(p.TimeoutMinutes) * time.Minute)
			t.DispatchedAt = &at
			t.Deadline = &deadline
			t.State = "observing"
			t.Wave = p.Wave
			dispatch = append(dispatch, *t)
			stats.Due++
		}
		if p.Status == "running" && len(batch) == 0 {
			complete := true
			for _, t := range p.Targets {
				if t.State != "healthy" && t.State != "excluded" {
					complete = false
				}
			}
			if complete {
				p.Status = "completed"
				if p.Rollback {
					p.Status = "rolled_back"
				}
				p.Events = append(p.Events, rolloutEvent{now, 0, p.Status})
			}
		}
		if dryRun {
			return nil
		}
		for _, t := range p.Targets {
			if t.State == "healthy" {
				if err := tx.Exec("UPDATE logs_pendingaction SET status='completed' WHERE id=? AND action_type='agentupdate' AND status='pending'", t.PendingID).Error; err != nil {
					return err
				}
			}
		}
		if err := saveRollout(tx, p, now); err != nil {
			return err
		}
		if len(dispatch) > 0 || before != p.Status {
			return audit.Write(tx, audit.Entry{Username: "system:agent-rollout", Action: "modify", ObjectType: "agentrollout", BeforeValue: beforeValue, AfterValue: rolloutAuditValue(p), Message: "Agent rollout wave/health transition", DebugInfo: map[string]any{}})
		}
		return nil
	})
	if err != nil || dryRun {
		return stats, err
	}
	for _, t := range dispatch {
		if err := bus.Publish(ctx, t.AgentID, map[string]any{"func": "agentupdate", "payload": t.Package}, 10*time.Second); err != nil {
			stats.Uncertain++
			pauseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			pauseErr := s.DB.WithContext(pauseCtx).Transaction(func(tx *gorm.DB) error {
				p, err := loadRollout(tx, true)
				if err != nil {
					return err
				}
				if p == nil {
					return errors.New("rollout disappeared")
				}
				beforeValue := rolloutAuditValue(p)
				p.Status = "paused"
				p.Reason = "Delivery uncertain: " + t.AgentID
				p.Events = append(p.Events, rolloutEvent{now, 0, p.Reason})
				if err := saveRollout(tx, p, now); err != nil {
					return err
				}
				return audit.Write(tx, audit.Entry{Username: "system:agent-rollout", Action: "modify", ObjectType: "agentrollout", BeforeValue: beforeValue, AfterValue: rolloutAuditValue(p), Message: p.Reason, DebugInfo: map[string]any{}})
			})
			cancel()
			return stats, errors.Join(fmt.Errorf("delivery uncertain for %s; no automatic retry", t.AgentID), pauseErr)
		}
		stats.Published++
	}
	return stats, nil
}

func rolloutAuditValue(p *agentRollout) map[string]any {
	if p == nil {
		return nil
	}
	targets := make([]map[string]any, 0, len(p.Targets))
	for _, t := range p.Targets {
		targets = append(targets, map[string]any{"agent_id": t.AgentID, "state": t.State, "wave": t.Wave, "canary": t.Canary, "original_version": t.OriginalVersion})
	}
	return map[string]any{"version": p.Version, "fallback_version": p.FallbackVersion, "status": p.Status, "rollback": p.Rollback, "reason": p.Reason, "batch_size": p.BatchSize, "soak_minutes": p.SoakMinutes, "timeout_minutes": p.TimeoutMinutes, "targets": targets, "events": p.Events}
}
