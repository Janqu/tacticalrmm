package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"gorm.io/gorm"
)

type flowCheckSpec struct {
	ID                               int64
	CheckType, Disk, Service         string
	ErrorThreshold, WarningThreshold int
	PassMissing, PassPending         bool
	TaskDigest                       string
}

func flowCheckSnapshots(tx *gorm.DB, ids []string, graph FlowGraph) (map[string]map[string]flowCheckSpec, error) {
	pinned := map[string]map[string]flowCheckSpec{}
	for _, node := range graph.Nodes {
		isAlarm := node.Type == "start" && node.Config["trigger"] == "alarm"
		if !isAlarm && node.Type != "recheck" && node.Type != "service" && node.Type != "manual_task" {
			continue
		}
		for _, id := range ids {
			var device struct {
				ID   int64
				Plat string
			}
			if err := tx.Table("agents_agent").Select("id,plat").Where("agent_id=?", id).Take(&device).Error; err != nil {
				return nil, err
			}
			if node.Type == "manual_task" {
				task, err := effectiveAgentTask(tx, device.ID, int64(checkResultInt(node.Config["task_id"])), id, false)
				if err != nil {
					return nil, err
				}
				actions, err := (&Server{}).taskRunnerActions(tx, device.ID, task["actions"])
				if err != nil {
					return nil, err
				}
				if pinned[id] == nil {
					pinned[id] = map[string]flowCheckSpec{}
				}
				pinned[id][node.ID] = flowCheckSpec{TaskDigest: remediationDigest(actions)}
				continue
			}
			effective, err := effectiveRunnableChecks(tx, device.ID, id)
			if err != nil {
				return nil, err
			}
			q := tx.Table("checks_check").Select("id,check_type,disk,svc_name AS service,error_threshold,warning_threshold,pass_if_svc_not_exist AS pass_missing,pass_if_start_pending AS pass_pending").Where("id IN ?", effective)
			if node.Type == "service" {
				q = q.Where("check_type='winsvc' AND svc_name=?", node.Config["name"])
			} else {
				q = q.Where("id=?", checkResultInt(node.Config["check_id"]))
			}
			var specs []flowCheckSpec
			if err = q.Limit(2).Find(&specs).Error; err != nil {
				return nil, err
			}
			if len(specs) != 1 {
				return nil, validationError{"graph": {"Die gewählte Prüfung muss dem Zielgerät eindeutig zugewiesen sein."}}
			}
			spec := specs[0]
			if !isAlarm && (!slices.Contains([]string{"winsvc", "diskspace"}, spec.CheckType) || (spec.CheckType == "winsvc" && device.Plat != "windows")) {
				return nil, validationError{"graph": {"Die Nachprüfung unterstützt lokale Laufwerke und Windows-Dienste."}}
			}
			if pinned[id] == nil {
				pinned[id] = map[string]flowCheckSpec{}
			}
			pinned[id][node.ID] = spec
		}
	}
	return pinned, nil
}

func (s *Server) flowDeviceRequest(ctx context.Context, id, method, step string, data map[string]string, timeout time.Duration) (map[string]any, error) {
	if s.NATS == nil {
		return nil, errors.New("Agentenverbindung fehlt.")
	}
	data["agent_id"], data["protocol"], data["step_id"] = id, "1", step
	raw, err := s.NATS.Request(ctx, id, map[string]any{"func": method, "payload": data}, timeout)
	if err != nil {
		return nil, err
	}
	reply, ok := raw.(map[string]any)
	if !ok || reply["agent_id"] != id || reply["protocol"] != "1" || reply["step_id"] != step {
		return nil, errors.New("Unbestätigte Agentenantwort.")
	}
	return reply, nil
}

func (s *Server) flowPreflight(ctx context.Context, id string, graph FlowGraph, pinned map[string]flowCheckSpec) error {
	var required []string
	for _, n := range graph.Nodes {
		if n.Type == "recheck" || n.Type == "service" {
			spec, ok := pinned[n.ID]
			if !ok {
				return errors.New("Freigegebene Prüfung fehlt.")
			}
			required = append(required, spec.CheckType)
		}
	}
	if len(required) == 0 {
		return nil
	}
	reply, err := s.flowDeviceRequest(ctx, id, "flow_capabilities", "", map[string]string{}, 3*time.Second)
	if err != nil || reply["status"] != "ok" {
		return errors.New("Gerät offline oder Flow-Protokoll 1 fehlt.")
	}
	for _, k := range required {
		if reply[k] != true {
			return errors.New("Gerät unterstützt diesen Flow-Schritt nicht.")
		}
	}
	return nil
}

func (s *Server) flowDeviceStep(ctx context.Context, run int64, agent string, node FlowNode, spec flowCheckSpec) (string, map[string]any, string) {
	key := remediationDigest([]any{"flow/v1", agent, run, node.ID})
	data := map[string]string{"operation": spec.CheckType, "disk": spec.Disk, "service": spec.Service, "pass_missing": strconv.FormatBool(spec.PassMissing), "pass_pending": strconv.FormatBool(spec.PassPending), "expires": strconv.FormatInt(time.Now().Add(90*time.Second).Unix(), 10)}
	if node.Type == "service" {
		data["operation"] = "service"
		data["action"] = checkResultText(node.Config["action"])
	}
	reply, err := s.flowDeviceRequest(ctx, agent, "flow_step", key, data, 68*time.Second)
	if err != nil {
		// Reconcile the local receipt. Only the initial request is allowed to execute.
		return s.flowDeviceReceipt(ctx, run, agent, node, spec)
	}
	return flowDeviceOutcome(reply, node, spec)
}

func (s *Server) flowDeviceReceipt(ctx context.Context, run int64, agent string, node FlowNode, spec flowCheckSpec) (string, map[string]any, string) {
	key := remediationDigest([]any{"flow/v1", agent, run, node.ID})
	reply, err := s.flowDeviceRequest(ctx, agent, "flow_result", key, map[string]string{}, 6*time.Second)
	if err != nil || reply["status"] == "refused" {
		return "unknown", nil, "Agent hat kein eindeutiges Ergebnis bestätigt."
	}
	return flowDeviceOutcome(reply, node, spec)
}

func flowDeviceOutcome(reply map[string]any, node FlowNode, spec flowCheckSpec) (string, map[string]any, string) {
	switch reply["status"] {
	case "refused", "failed":
		return "error", nil, "Der Agent hat den Schritt abgelehnt oder einen Fehler bestätigt."
	case "ok":
	default:
		return "unknown", nil, "Ausführung auf dem Gerät ist unklar."
	}
	if node.Type == "service" {
		return "success", nil, ""
	}
	raw, err := json.Marshal(reply["result"])
	var sample map[string]json.RawMessage
	if err != nil || len(raw) > 16384 || json.Unmarshal(raw, &sample) != nil {
		return "error", nil, "Ungültiges Prüfergebnis."
	}
	eval, err := evaluateCheckResult(checkEvaluationConfig{Type: spec.CheckType, Disk: spec.Disk, ErrorThreshold: spec.ErrorThreshold, WarningThreshold: spec.WarningThreshold}, checkEvaluationState{}, sample)
	if err != nil {
		return "error", nil, "Prüfergebnis konnte nicht ausgewertet werden."
	}
	passing := eval.Updates["status"] == "passing"
	detail := serviceRMMText(fmt.Sprint(eval.Updates["more_info"]), 512)
	// The existing agent reports an explicit Windows service state when it could query SCM.
	confirmed := spec.CheckType == "winsvc" && !passing && (detail == "Status: stopped" || detail == "Status: paused")
	return "success", map[string]any{"passing": passing, "confirmed_problem": confirmed, "detail": detail}, ""
}
