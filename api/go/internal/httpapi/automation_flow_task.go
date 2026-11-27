package httpapi

import (
	"encoding/json"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) flowImportTask(c fiber.Ctx) error {
	var input struct {
		TaskID int64 `json:"task_id"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	if input.TaskID < 1 {
		return fiber.NewError(400, "Eine vorhandene Aufgabe ist erforderlich.")
	}
	var f automationFlow
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var task struct {
			Name     string
			AgentID  *string
			PolicyID *int64
		}
		query := tx.Table("autotasks_automatedtask t").Joins("LEFT JOIN agents_agent a ON a.id=t.agent_id").
			Select("t.name,a.agent_id,t.policy_id").Where("t.id=?", input.TaskID).
			Where("t.agent_id IS NULL OR a.agent_id IN (?)", flowScopedAgents(tx, principal(c)))
		if err := query.Take(&task).Error; err != nil {
			return err
		}
		targets := []string{}
		if task.AgentID != nil {
			targets = append(targets, *task.AgentID)
		} else if task.PolicyID == nil {
			return fiber.NewError(400, "Die Aufgabe muss einem Gerät oder einer Richtlinie zugeordnet sein.")
		}
		graph := FlowGraph{SchemaVersion: 1, Nodes: []FlowNode{
			{ID: "start", Type: "start", Config: map[string]any{"trigger": "manual"}},
			{ID: "task", Type: "manual_task", Config: map[string]any{"task_id": input.TaskID}},
		}, Edges: []FlowEdge{{Source: "start", Port: "success", Target: "task"}}}
		raw, err := json.Marshal(graph)
		if err != nil {
			return err
		}
		agents, err := json.Marshal(targets)
		if err != nil {
			return err
		}
		name := []rune("Aufgabe · " + task.Name)
		f = automationFlow{Name: string(name[:min(len(name), 160)]), OwnerID: principal(c).User.ID, Graph: raw, Layout: json.RawMessage(`{}`), AgentIDs: agents, DraftRevision: 1}
		return tx.Create(&f).Error
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(f)
}

func (s *Server) flowConfirmTask(c fiber.Ctx) error {
	var input struct {
		NodeID  string `json:"node_id"`
		Outcome string `json:"outcome"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	if input.NodeID == "" || input.Outcome != "success" && input.Outcome != "error" {
		return fiber.NewError(400, "Schritt und Ergebnis sind erforderlich.")
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		var w flowWork
		q := tx.Raw(`SELECT r.id,r.flow_id,r.version,r.trigger,r.agent_id,r.actor_id,r.current_node,r.status,r.debug_step,
  v.publisher_id,v.agent_ids AS scope,v.graph,v.check_snapshots AS pinned,(f.enabled AND f.version=r.version) AS enabled
  FROM go_automation_flow_run r JOIN go_automation_flow_version v USING(flow_id,version)
  JOIN go_automation_flow f ON f.id=r.flow_id WHERE r.id=? AND r.agent_id IN (?) FOR UPDATE OF r`, id, flowScopedAgents(tx, principal(c))).Scan(&w)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if w.Status != "waiting" || w.CurrentNode != input.NodeID {
			return fiber.NewError(409, "Der Lauf wartet nicht auf diesen Schritt.")
		}
		graph, err := parseFlowGraph(w.Graph)
		if err != nil {
			return err
		}
		node, ok := graph.Node(input.NodeID)
		if !ok || node.Type != "manual_task" {
			return fiber.NewError(409, "Der Schritt erfordert keine manuelle Bestätigung.")
		}
		if err = flowAuthorizeTargets(tx, principal(c), []string{w.AgentID}, w.Graph); err != nil {
			return err
		}
		var manual bool
		if err = tx.Raw("SELECT EXISTS(SELECT 1 FROM go_automation_flow_step WHERE run_id=? AND node_id=? AND status='manual')", w.ID, w.CurrentNode).Scan(&manual).Error; err != nil {
			return err
		}
		if !manual {
			return fiber.NewError(409, "Der Schritt ist bereits bestätigt.")
		}
		pinned := map[string]map[string]flowCheckSpec{}
		if err = json.Unmarshal(w.Pinned, &pinned); err != nil {
			return err
		}
		reason, err := flowStillAuthorized(tx, w, graph, pinned[w.AgentID], false)
		if err != nil {
			return err
		}
		if reason != "" {
			return flowStop(tx, w, "suspended", reason)
		}
		outcome := map[string]any{"outcome": input.Outcome, "confirmed_by": principal(c).User.ID, "task_id": node.Config["task_id"]}
		if err = coreAudit(tx, c, "AutomationFlowTaskConfirm", "modify", "flow_run", w.CurrentNode, &w.ID, nil, outcome, nil); err != nil {
			return err
		}
		return flowFinish(tx, w, graph, input.Outcome, outcome, "Techniker bestätigt.")
	})
	if err != nil {
		return err
	}
	return s.flowRunDetail(c)
}
