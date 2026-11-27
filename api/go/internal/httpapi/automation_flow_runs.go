package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type automationFlowRun struct {
	ID             int64     `json:"id"`
	FlowID         int64     `json:"flow_id"`
	Version        int       `json:"version"`
	AgentID        string    `json:"agent_id"`
	ActorID        int64     `json:"-"`
	Trigger        string    `json:"trigger"`
	Status         string    `json:"status"`
	CurrentNode    string    `json:"current_node"`
	Message        string    `json:"message"`
	DebugStep      bool      `json:"debug_step"`
	PauseRequested bool      `json:"pause_requested"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (automationFlowRun) TableName() string { return "go_automation_flow_run" }

type automationFlowStep struct {
	NodeID     string          `json:"node_id"`
	Status     string          `json:"status"`
	Output     json.RawMessage `json:"output" gorm:"type:jsonb"`
	Message    string          `json:"message"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
}

func flowEnqueue(tx *gorm.DB, flowID int64, version int, actorID int64, trigger, key, agentID, startID string, contextJSON json.RawMessage) (int64, error) {
	if key != "" {
		var existing automationFlowRun
		query := tx.Where("flow_id=? AND trigger=? AND event_key=?", flowID, trigger, key)
		if trigger != "webhook" {
			query = query.Where("agent_id=? AND version=?", agentID, version)
		}
		if err := query.Take(&existing).Error; err == nil {
			if existing.AgentID != agentID {
				return 0, fiber.NewError(409, "Dieser Ereignisschlüssel gehört zu einem anderen Gerät.")
			}
			if trigger == "webhook" {
				var same bool
				if err := tx.Raw("SELECT context=?::jsonb FROM go_automation_flow_run WHERE id=?", string(contextJSON), existing.ID).Scan(&same).Error; err != nil {
					return 0, err
				}
				if !same {
					return 0, fiber.NewError(409, "Dieser Ereignisschlüssel wurde mit anderen Eingaben verwendet.")
				}
			}
			return existing.ID, nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, err
		}
	}
	// Online is checked by the worker before device steps; the row lock serializes enqueues per device.
	var state struct{ MaintenanceMode bool }
	result := tx.Raw(`SELECT maintenance_mode FROM agents_agent WHERE agent_id=? FOR UPDATE`, agentID).Scan(&state)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	status, message := "queued", ""
	if state.MaintenanceMode {
		status, message = "suspended", "Gerät im Wartungsmodus."
	} else {
		var busy bool
		if err := tx.Raw("SELECT EXISTS (SELECT 1 FROM go_automation_flow_run WHERE agent_id=? AND status IN ('pending','queued','running','waiting','paused','aborting'))", agentID).Scan(&busy).Error; err != nil {
			return 0, err
		}
		if busy {
			// The worker promotes the oldest pending run once the device is free.
			status, message = "pending", "Wartet, bis der laufende Flow auf diesem Gerät beendet ist."
		}
	}
	var id int64
	err := tx.Raw(`INSERT INTO go_automation_flow_run(flow_id,version,actor_id,trigger,event_key,agent_id,current_node,context,status,message)
 VALUES(?,?,?,?,NULLIF(?,''),?,?,?::jsonb,?,?) RETURNING id`, flowID, version, actorID, trigger, key, agentID, startID, string(contextJSON), status, message).Scan(&id).Error
	return id, err
}

func flowRunContext(start FlowNode, input map[string]any) (json.RawMessage, error) {
	if start.Config["trigger"] == "webhook" {
		if err := ValidateFlowWebhookInput(start, input); err != nil {
			return nil, fiber.NewError(400, err.Error())
		}
	} else if len(input) > 0 {
		return nil, fiber.NewError(400, "Dieser Auslöser hat keine Eingabefelder.")
	}
	if input == nil {
		input = map[string]any{}
	}
	return json.Marshal(map[string]any{"input": input})
}

func (s *Server) flowManual(c fiber.Ctx) error {
	var input struct {
		AgentIDs  json.RawMessage `json:"agent_ids"`
		Input     map[string]any  `json:"input"`
		DebugStep bool            `json:"debug_step"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	ids, err := flowTargetIDs(input.AgentIDs)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return fiber.NewError(400, "Bitte mindestens ein Gerät auswählen.")
	}
	if input.DebugStep && len(ids) != 1 {
		return fiber.NewError(400, "Der schrittweise Testlauf benötigt genau ein Gerät.")
	}
	runs := []int64{}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		f, err := flowLoad(tx, c, true)
		if err != nil {
			return err
		}
		v, err := flowPublished(tx, f)
		if err != nil {
			return err
		}
		allowed, err := flowTargetIDs(v.AgentIDs)
		if err != nil {
			return err
		}
		if err = flowAuthorizeTargets(tx, principal(c), ids, v.Graph); err != nil {
			return err
		}
		graph, err := parseFlowGraph(v.Graph)
		if err != nil {
			return err
		}
		start := graph.Start()
		context, err := flowRunContext(start, input.Input)
		if err != nil {
			return err
		}
		for _, id := range flowLockAgents(ids) {
			if !slices.Contains(allowed, id) {
				return errForbidden()
			}
			run, err := flowEnqueue(tx, f.ID, v.Version, principal(c).User.ID, "manual", "", id, start.ID, context)
			if err != nil {
				return err
			}
			if input.DebugStep {
				if err = tx.Exec("UPDATE go_automation_flow_run SET debug_step=true WHERE id=?", run).Error; err != nil {
					return err
				}
			}
			runs = append(runs, run)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.Status(202).JSON(fiber.Map{"run_ids": runs})
}

func (s *Server) flowWebhook(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	authorization := strings.Fields(c.Get("Authorization"))
	if len(authorization) != 2 || !strings.EqualFold(authorization[0], "Bearer") || len(authorization[1]) != 43 {
		return fiber.ErrUnauthorized
	}
	key := c.Get("Idempotency-Key")
	if key == "" || len(key) > 128 || strings.IndexFunc(key, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return fiber.NewError(400, "Ein gültiger Idempotency-Key ist erforderlich.")
	}
	if len(c.Body()) > 24*1024 {
		return fiber.ErrRequestEntityTooLarge
	}
	var input struct {
		AgentID string         `json:"agent_id"`
		Input   map[string]any `json:"input"`
	}
	if err = flowDecode(c.Body(), &input); err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(authorization[1]))
	var run int64
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var f automationFlow
		// Tokens are high-entropy. Filter by digest before taking the flow lock so
		// unauthenticated callers cannot hold the lock for a known flow ID.
		q := tx.Raw("SELECT * FROM go_automation_flow WHERE id=? AND enabled AND webhook_hash=? FOR UPDATE", id, digest[:]).Scan(&f)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 || subtle.ConstantTimeCompare(f.WebhookHash, digest[:]) != 1 {
			return fiber.ErrUnauthorized
		}
		v, err := flowPublished(tx, f)
		if err != nil {
			return err
		}
		graph, err := parseFlowGraph(v.Graph)
		if err != nil {
			return err
		}
		start := graph.Start()
		if start.Config["trigger"] != "webhook" {
			return fiber.ErrUnauthorized
		}
		allowed, err := flowTargetIDs(v.AgentIDs)
		if err != nil {
			return err
		}
		if !slices.Contains(allowed, input.AgentID) {
			return errForbidden()
		}
		p, err := flowActor(tx, v.PublisherID)
		if err != nil {
			return err
		}
		if !p.Can("can_manage_autotasks") {
			return errForbidden()
		}
		if err = flowAuthorizeTargets(tx, p, []string{input.AgentID}, v.Graph); err != nil {
			return err
		}
		context, err := flowRunContext(start, input.Input)
		if err != nil {
			return err
		}
		run, err = flowEnqueue(tx, f.ID, v.Version, p.User.ID, "webhook", key, input.AgentID, start.ID, context)
		return err
	})
	if err != nil {
		return err
	}
	return c.Status(202).JSON(fiber.Map{"run_ids": []int64{run}})
}

func flowVisibleRun(tx *gorm.DB, c fiber.Ctx) (automationFlowRun, error) {
	var r automationFlowRun
	id, err := identifier(c)
	if err != nil {
		return r, err
	}
	err = tx.Where("id=? AND agent_id IN (?)", id, flowScopedAgents(tx, principal(c))).Take(&r).Error
	return r, err
}

func (s *Server) flowHistory(c fiber.Ctx) error {
	tx := s.DB.WithContext(c.Context())
	f, err := flowLoad(tx, c, false)
	if err != nil {
		return err
	}
	runs := []automationFlowRun{}
	err = tx.Where("flow_id=? AND agent_id IN (?)", f.ID, flowScopedAgents(tx, principal(c))).Order("id DESC").Limit(100).Find(&runs).Error
	if err != nil {
		return err
	}
	return c.JSON(runs)
}

func (s *Server) flowRunDetail(c fiber.Ctx) error {
	tx := s.DB.WithContext(c.Context())
	r, err := flowVisibleRun(tx, c)
	if err != nil {
		return err
	}
	var version flowVersion
	if err = tx.Select("graph").Where("flow_id=? AND version=?", r.FlowID, r.Version).Take(&version).Error; err != nil {
		return err
	}
	steps := []automationFlowStep{}
	if err = tx.Table("go_automation_flow_step").Where("run_id=?", r.ID).Order("started_at,node_id").Find(&steps).Error; err != nil {
		return err
	}
	return c.JSON(struct {
		automationFlowRun
		Steps []automationFlowStep `json:"steps"`
		Graph json.RawMessage      `json:"graph"`
	}{r, steps, version.Graph})
}

func (s *Server) flowContinue(c fiber.Ctx) error {
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := flowVisibleRun(tx, c)
		if err != nil {
			return err
		}
		if principal(c).User.ID != r.ActorID && !principal(c).Can("can_manage_autotasks") {
			return errForbidden()
		}
		result := tx.Exec("UPDATE go_automation_flow_run SET status='queued',message='',due_at=now(),updated_at=now() WHERE id=? AND status='paused'", r.ID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(409, "Der Lauf ist nicht pausiert.")
		}
		return coreAudit(tx, c, "AutomationFlowContinue", "modify", "flow_run", r.CurrentNode, &r.ID, nil, map[string]any{"status": "queued"}, nil)
	})
	if err != nil {
		return err
	}
	return s.flowRunDetail(c)
}

func (s *Server) flowPause(c fiber.Ctx) error {
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := flowVisibleRun(tx, c)
		if err != nil {
			return err
		}
		if principal(c).User.ID != r.ActorID && !principal(c).Can("can_manage_autotasks") {
			return errForbidden()
		}
		result := tx.Exec(`UPDATE go_automation_flow_run SET
 status=CASE WHEN status='queued' THEN 'paused' ELSE status END,
 pause_requested=CASE WHEN status='running' THEN true ELSE false END,
 message=CASE WHEN status='running' THEN 'Pause nach dem laufenden Schritt angefordert.' ELSE 'Durch Techniker pausiert.' END,
 updated_at=now() WHERE id=? AND status IN ('queued','running')`, r.ID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(409, "Dieser Lauf kann derzeit nicht pausiert werden.")
		}
		status := "paused"
		if r.Status == "running" {
			status = "running"
		}
		return coreAudit(tx, c, "AutomationFlowPause", "modify", "flow_run", r.CurrentNode, &r.ID, nil, map[string]any{"status": status, "pause_requested": r.Status == "running"}, nil)
	})
	if err != nil {
		return err
	}
	return s.flowRunDetail(c)
}

func (s *Server) flowAbort(c fiber.Ctx) error {
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := flowVisibleRun(tx, c)
		if err != nil {
			return err
		}
		if principal(c).User.ID != r.ActorID && !principal(c).Can("can_manage_autotasks") {
			return errForbidden()
		}
		var state string
		result := tx.Raw(`UPDATE go_automation_flow_run SET
   status=CASE WHEN status='running' THEN 'aborting' ELSE 'aborted' END,
   message=CASE WHEN status='running' THEN 'Abbruch angefordert. Rückmeldung zum laufenden Schritt steht aus.' ELSE 'Durch Techniker abgebrochen.' END,
   pause_requested=false,
   updated_at=now() WHERE id=? AND status IN ('pending','queued','running','waiting','paused') RETURNING status`, r.ID).Scan(&state)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 0 {
			return coreAudit(tx, c, "AutomationFlowAbort", "modify", "flow_run", r.CurrentNode, &r.ID, nil, map[string]any{"status": state}, nil)
		}
		current, err := flowVisibleRun(tx, c)
		if err != nil {
			return err
		}
		if current.Status != "aborted" && current.Status != "aborting" {
			return fiber.NewError(409, "Der Lauf wurde bereits beendet.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.flowRunDetail(c)
}
