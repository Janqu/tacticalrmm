package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"gorm.io/gorm"
)

type flowWork struct {
	ID, FlowID, ActorID, PublisherID      int64
	Version                               int
	AgentID, CurrentNode, Trigger, Status string
	Graph, Scope, Pinned, Context         json.RawMessage
	Enabled, DebugStep                    bool
}

func (s *Server) RunAutomationFlows(ctx context.Context) {
	triggerTick := time.NewTicker(10 * time.Second)
	defer triggerTick.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-triggerTick.C:
				if err := s.scanFlowTriggers(ctx, now); err != nil && ctx.Err() == nil {
					s.Logger.Error("Flow trigger processing failed", "error", err)
				}
				if err := s.flowHousekeeping(ctx); err != nil && ctx.Err() == nil {
					s.Logger.Error("Flow housekeeping failed", "error", err)
				}
			}
		}
	}()
	for ctx.Err() == nil {
		processed, err := s.processFlowStep(ctx)
		if err != nil && ctx.Err() == nil {
			s.Logger.Error("Flow step processing failed", "error", err)
		}
		if !processed || err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// flowWaitLimit bounds a queue wait, a technician step and a debug pause.
const flowWaitLimit = 24 * time.Hour

func (s *Server) flowHousekeeping(ctx context.Context) error {
	db, limit := s.DB.WithContext(ctx), flowWaitLimit.Seconds()
	err := errors.Join(
		db.Exec("UPDATE go_automation_flow_run SET status='suspended',message='Wartezeit abgelaufen. Auf dem Gerät lief zu lange ein anderer Flow.',updated_at=now() WHERE status='pending' AND created_at<now()-make_interval(secs=>?)", limit).Error,
		db.Exec("UPDATE go_automation_flow_run SET status='aborted',message='Pause nach 24 Stunden abgelaufen.',updated_at=now() WHERE status='paused' AND updated_at<now()-make_interval(secs=>?)", limit).Error)
	var agents []string
	if e := db.Raw(`SELECT DISTINCT p.agent_id FROM go_automation_flow_run p WHERE p.status='pending' AND NOT EXISTS
 (SELECT 1 FROM go_automation_flow_run b WHERE b.agent_id=p.agent_id AND b.status IN ('queued','running','waiting','paused','aborting'))`).Scan(&agents).Error; e != nil {
		return errors.Join(err, e)
	}
	// One small transaction per device under the same agents_agent lock as flowEnqueue: the busy check
	// then sees every committed run, and a failure on one device cannot block promotion on the others.
	for _, agent := range agents {
		err = errors.Join(err, db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT 1 FROM agents_agent WHERE agent_id=? FOR UPDATE", agent).Error; err != nil {
				return err
			}
			return tx.Exec(`UPDATE go_automation_flow_run SET status='queued',message='',due_at=now(),updated_at=now()
 WHERE id=(SELECT min(id) FROM go_automation_flow_run WHERE agent_id=? AND status='pending') AND NOT EXISTS
 (SELECT 1 FROM go_automation_flow_run WHERE agent_id=? AND status IN ('queued','running','waiting','paused','aborting'))`, agent, agent).Error
		}))
	}
	return err
}

func flowStop(tx *gorm.DB, w flowWork, status, message string) error {
	return tx.Exec("UPDATE go_automation_flow_run SET status=?,message=?,pause_requested=false,updated_at=now() WHERE id=?", status, message, w.ID).Error
}

func flowFinish(tx *gorm.DB, w flowWork, g FlowGraph, port string, output map[string]any, message string) error {
	state := "succeeded"
	if port == "error" {
		state = "failed"
	} else if port == "unknown" {
		state = "unknown"
	}
	if output == nil {
		output = map[string]any{}
	}
	raw, err := json.Marshal(output)
	if err != nil {
		return err
	}
	if err = tx.Exec("UPDATE go_automation_flow_step SET status=?,output=?::jsonb,message=?,finished_at=now() WHERE run_id=? AND node_id=?", state, string(raw), message, w.ID, w.CurrentNode).Error; err != nil {
		return err
	}
	if w.Status == "aborting" {
		if port == "unknown" {
			return flowStop(tx, w, "aborted", "Abgebrochen. Das Ergebnis des letzten Schritts ist unklar.")
		}
		return flowStop(tx, w, "aborted", "Abgebrochen. Das Ergebnis des letzten Schritts wurde gespeichert.")
	}
	next := g.Next(w.CurrentNode, port)
	if next == "" || port == "unknown" {
		return flowStop(tx, w, state, message)
	}
	if w.DebugStep {
		return tx.Exec("UPDATE go_automation_flow_run SET status='paused',pause_requested=false,current_node=?,message='Schritt abgeschlossen. Nächster Schritt wartet auf Freigabe.',updated_at=now() WHERE id=?", next, w.ID).Error
	}
	return tx.Exec(`UPDATE go_automation_flow_run SET status=CASE WHEN pause_requested THEN 'paused' ELSE 'queued' END,
 current_node=?,message=CASE WHEN pause_requested THEN 'Durch Techniker pausiert.' ELSE '' END,
 pause_requested=false,updated_at=now(),due_at=now() WHERE id=?`, next, w.ID).Error
}

// needsOnline: only steps that talk to the device require it to be reachable.
func flowStillAuthorized(tx *gorm.DB, w flowWork, g FlowGraph, expected map[string]flowCheckSpec, needsOnline bool) (string, error) {
	ids, err := flowTargetIDs(w.Scope)
	if err != nil {
		return "", err
	}
	if !slices.Contains(ids, w.AgentID) || (!w.Enabled && w.Trigger != "manual") {
		return "Die Freigabe ist nicht mehr aktiv.", nil
	}
	for _, id := range []int64{w.PublisherID, w.ActorID} {
		actor, err := flowActor(tx, id)
		if err != nil || (id == w.PublisherID && !actor.Can("can_manage_autotasks")) {
			return "Die Freigabe oder das Techniker-Konto ist nicht mehr gültig.", nil
		}
		targets := []string{w.AgentID}
		if id == w.PublisherID {
			targets = ids
		}
		if err = flowAuthorizeTargets(tx, actor, targets, w.Graph); err != nil {
			return "Die Berechtigung für diesen Flow fehlt.", nil
		}
	}
	var device struct {
		ID                  int64
		Online, Maintenance bool
	}
	q := tx.Raw("SELECT id,maintenance_mode AS maintenance,COALESCE(last_seen>=now()-offline_time*interval '1 minute',false) AS online FROM agents_agent WHERE agent_id=? FOR UPDATE", w.AgentID).Scan(&device)
	if q.Error != nil {
		return "", q.Error
	}
	switch {
	case q.RowsAffected != 1:
		return "Gerät wurde entfernt.", nil
	case device.Maintenance:
		return "Gerät im Wartungsmodus. Bei Bedarf neu starten.", nil
	case needsOnline && !device.Online:
		return "Gerät offline. Bei Bedarf neu starten.", nil
	}
	actual, err := flowCheckSnapshots(tx, []string{w.AgentID}, g)
	if err != nil || !maps.Equal(actual[w.AgentID], expected) {
		return "Prüfung oder Aufgabe hat sich seit der Freigabe geändert.", nil
	}
	for _, spec := range expected {
		if spec.ID == 0 {
			continue
		}
		var busy bool
		if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM qdt_task_dispatch WHERE agent_id=? AND check_id=? AND (state IN ('claimed','executing','verifying','uncertain') OR (state='published' AND expires_at>now())))", device.ID, spec.ID).Scan(&busy).Error; err != nil {
			return "", err
		}
		if busy {
			return "Für diese Prüfung läuft bereits eine Problembehebung.", nil
		}
	}
	return "", nil
}

func (s *Server) processFlowStep(ctx context.Context) (bool, error) {
	var w flowWork
	var graph FlowGraph
	var node FlowNode
	var spec flowCheckSpec
	var deliver func(context.Context) error
	external, processed := false, false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Raw(`SELECT r.id,r.flow_id,r.version,r.trigger,r.agent_id,r.actor_id,r.context,r.current_node,r.status,r.debug_step,
    v.publisher_id,v.agent_ids AS scope,v.graph,v.check_snapshots AS pinned,(f.enabled AND f.version=r.version) AS enabled
    FROM go_automation_flow_run r JOIN go_automation_flow_version v USING(flow_id,version)
    JOIN go_automation_flow f ON f.id=r.flow_id WHERE r.status IN ('queued','running','waiting','aborting')
    AND r.due_at<=now() ORDER BY r.due_at,r.id LIMIT 1 FOR UPDATE OF r SKIP LOCKED`).Scan(&w)
		if q.Error != nil || q.RowsAffected != 1 {
			return q.Error
		}
		processed = true
		var err error
		graph, err = parseFlowGraph(w.Graph)
		if err != nil {
			return flowStop(tx, w, "failed", "Die veröffentlichte Version ist ungültig.")
		}
		var ok bool
		node, ok = graph.Node(w.CurrentNode)
		if !ok {
			return flowStop(tx, w, "failed", "Schritt fehlt.")
		}
		if w.Status == "queued" && node.Type == "start" {
			var approval struct {
				Until time.Time `json:"mcp_approval_until"`
			}
			if err := json.Unmarshal(w.Context, &approval); err != nil {
				return err
			}
			if !approval.Until.IsZero() && !time.Now().Before(approval.Until) {
				return flowStop(tx, w, "suspended", "Das Zeitfenster für den freigegebenen MCP-Start ist abgelaufen.")
			}
		}
		pinned := map[string]map[string]flowCheckSpec{}
		if err = json.Unmarshal(w.Pinned, &pinned); err != nil {
			return err
		}
		if w.Status == "running" || w.Status == "aborting" {
			if node.Type == "recheck" || node.Type == "service" {
				port, output, message := s.flowDeviceReceipt(ctx, w.ID, w.AgentID, node, pinned[w.AgentID][node.ID])
				return flowFinish(tx, w, graph, port, output, message)
			}
			return flowFinish(tx, w, graph, "unknown", nil, "Schritt nach Unterbrechung unbestätigt. Der Schritt wird nicht wiederholt.")
		}
		reason, err := flowStillAuthorized(tx, w, graph, pinned[w.AgentID], node.Type == "recheck" || node.Type == "service")
		if err != nil {
			return err
		}
		if reason != "" {
			return flowStop(tx, w, "suspended", reason)
		}
		if w.Status == "waiting" {
			if node.Type == "manual_task" {
				return flowFinish(tx, w, graph, "error", nil, "Technikerschritt wurde nicht innerhalb von 24 Stunden bestätigt.")
			}
			return flowFinish(tx, w, graph, "success", nil, "")
		}
		if err := tx.Exec("INSERT INTO go_automation_flow_step(run_id,node_id,status) VALUES(?,?,'running')", w.ID, node.ID).Error; err != nil {
			return err
		}
		port := "success"
		output := map[string]any{}
		switch node.Type {
		case "start":
			if err = s.flowPreflight(ctx, w.AgentID, graph, pinned[w.AgentID]); err != nil {
				if err2 := flowFinish(tx, w, graph, "error", nil, err.Error()); err2 != nil {
					return err2
				}
				return flowStop(tx, w, "suspended", err.Error())
			}
			var event struct {
				Input map[string]any `json:"input"`
			}
			if err = json.Unmarshal(w.Context, &event); err != nil {
				return err
			}
			output = event.Input
		case "wait", "manual_task":
			due := any(time.Now().UTC().Add(time.Duration(checkResultInt(node.Config["seconds"])) * time.Second))
			state := "waiting"
			if node.Type == "manual_task" {
				due = time.Now().UTC().Add(flowWaitLimit)
				state = "manual"
			}
			if err = tx.Exec("UPDATE go_automation_flow_step SET status=? WHERE run_id=? AND node_id=?", state, w.ID, node.ID).Error; err != nil {
				return err
			}
			return tx.Exec("UPDATE go_automation_flow_run SET status='waiting',due_at=?,updated_at=now() WHERE id=?", due, w.ID).Error
		case "condition":
			var data struct{ Output json.RawMessage }
			if err = tx.Table("go_automation_flow_step").Select("output").Where("run_id=? AND node_id=? AND status='succeeded'", w.ID, node.Config["source"]).Take(&data).Error; err != nil {
				return flowFinish(tx, w, graph, "error", nil, "Vorheriges Ergebnis fehlt.")
			}
			value := map[string]any{}
			if err = json.Unmarshal(data.Output, &value); err != nil {
				return err
			}
			truth, err := EvaluateFlowCondition(node, map[string]map[string]any{flowText(node.Config, "source"): value})
			if err != nil {
				return flowFinish(tx, w, graph, "error", nil, err.Error())
			}
			port = fmt.Sprint(truth)
			output["matches"] = truth
		case "sensors":
			if output, err = flowSensorStep(tx, w.AgentID, node.Config); err != nil {
				return err
			}
		case "ticket":
			var ticket int64
			// A constraint error must not prevent recording the failed step.
			err = tx.Transaction(func(save *gorm.DB) error { var e error; ticket, e = flowTicket(save, w, node); return e })
			if err != nil {
				return flowFinish(tx, w, graph, "error", nil, "Ticket konnte nicht angelegt oder zugeordnet werden.")
			}
			output["ticket_id"] = ticket
		case "notify", "recheck", "service":
			if node.Type == "notify" {
				deliver, err = s.flowNotification(tx, w, node)
				if err != nil {
					return flowFinish(tx, w, graph, "error", nil, err.Error())
				}
			} else {
				spec = pinned[w.AgentID][node.ID]
			}
			external = true
			// Commit before a device or provider can receive the request. A crashed worker never resends it.
			return tx.Exec("UPDATE go_automation_flow_run SET status='running',due_at=now()+interval '3 minutes',updated_at=now() WHERE id=?", w.ID).Error
		default:
			return flowFinish(tx, w, graph, "error", nil, "Unbekannter Schritt.")
		}
		return flowFinish(tx, w, graph, port, output, "")
	})
	if err != nil && w.ID != 0 && ctx.Err() == nil {
		// Push a persistently failing run back so it cannot block every other run.
		if err2 := s.DB.Exec("UPDATE go_automation_flow_run SET due_at=GREATEST(due_at,now()+interval '1 minute') WHERE id=?", w.ID).Error; err2 != nil {
			s.Logger.Error("Flow step backoff failed", "error", err2)
		}
	}
	if err != nil || !external {
		return processed, err
	}
	port, message := "success", ""
	var output map[string]any
	if deliver != nil {
		if err = deliver(ctx); err != nil {
			port, message = "unknown", "Übergabe an den Benachrichtigungsdienst unbestätigt."
		}
	} else {
		port, output, message = s.flowDeviceStep(ctx, w.ID, w.AgentID, node, spec)
	}
	if ctx.Err() != nil {
		// Shutdown, not a real outcome: stay 'running' so the recovery branch reconciles the receipt after restart.
		return processed, nil
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err = s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
		var state struct{ Status, CurrentNode string }
		if err := tx.Raw("SELECT status,current_node FROM go_automation_flow_run WHERE id=? FOR UPDATE", w.ID).Scan(&state).Error; err != nil {
			return err
		}
		if state.CurrentNode != node.ID || !slices.Contains([]string{"running", "aborting"}, state.Status) {
			return nil
		}
		w.Status = state.Status
		return flowFinish(tx, w, graph, port, output, message)
	})
	return processed, err
}
