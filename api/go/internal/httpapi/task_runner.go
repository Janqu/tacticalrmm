package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerTaskRunner(app *fiber.App) {
	path := "/api/v3/:pk<regex(^[0-9]+$)>/:agentid/taskrunner/"
	app.Get(path, s.authenticateAgentCallback, s.taskRunnerRead)
	app.Patch(path, s.authenticateAgentCallback, s.taskRunnerResult)
	base := "/api/v3/:agentid/remediation/:pk<regex(^[0-9]+$)>"
	app.Post(base+"/start/", s.authenticateAgentCallback, s.startRemediation)
	app.Post(base+"/check/", s.authenticateAgentCallback, s.remediationCheck)
}

func effectiveAgentTask(db *gorm.DB, agentPK, taskPK int64, agentID string, lock bool) (map[string]any, error) {
	if taskPK <= 0 {
		return nil, lookupError(gorm.ErrRecordNotFound, "Task")
	}
	task, err := readRow(db, "autotasks_automatedtask", taskPK, lock)
	if err != nil {
		return nil, lookupError(err, "Task")
	}
	if owner := int64(checkResultInt(task["agent_id"])); owner != 0 {
		if owner != agentPK {
			return nil, lookupError(gorm.ErrRecordNotFound, "Task")
		}
		return task, nil
	}
	context, err := resolveAgentPolicies(db, agentID)
	if err != nil {
		return nil, err
	}
	if context.ID != agentPK {
		return nil, agentNotFound()
	}
	policy := int64(checkResultInt(task["policy_id"]))
	for _, p := range context.Policies {
		if p.ID != policy {
			continue
		}
		for _, platform := range checkResultArray(task["task_supported_platforms"]) {
			if platform == context.Platform {
				return task, nil
			}
		}
	}
	return nil, lookupError(gorm.ErrRecordNotFound, "Task")
}

func (s *Server) taskRunnerRead(c fiber.Ctx) error {
	agent, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	task, err := effectiveAgentTask(db, agent, id, c.Params("agentid"), false)
	if err != nil {
		return err
	}
	if task["enabled"] != true {
		return fiber.NewError(409, "Task is disabled.")
	}
	actions, err := s.taskRunnerActions(db, agent, task["actions"])
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": id, "enabled": true, "continue_on_error": task["continue_on_error"], "task_actions": actions})
}

func (s *Server) taskRunnerActions(db *gorm.DB, agent int64, value any) ([]map[string]any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var actions []struct {
		Type    string   `json:"type"`
		Command string   `json:"command"`
		Shell   string   `json:"shell"`
		Timeout int      `json:"timeout"`
		Script  int64    `json:"script"`
		Args    []string `json:"script_args"`
		Env     []string `json:"env_vars"`
	}
	if len(raw) > 1<<20 || json.Unmarshal(raw, &actions) != nil || len(actions) == 0 || len(actions) > 100 {
		return nil, fiber.NewError(409, "Task actions are invalid.")
	}
	out := make([]map[string]any, 0, len(actions))
	resolve := newScriptValueResolver(db, "agent", agent)
	for _, a := range actions {
		if a.Timeout < 1 || a.Timeout > 86400 {
			return nil, fiber.NewError(409, "Task action timeout must be between 1 and 86400 seconds.")
		}
		switch a.Type {
		case "cmd":
			if a.Shell == "" || a.Command == "" || strings.ContainsRune(a.Command, 0) {
				return nil, fiber.NewError(409, "Task command is invalid.")
			}
			command, err := expandScriptArgs([]string{a.Command}, a.Shell, resolve)
			if err != nil {
				return nil, scriptExpansionFailure(err)
			}
			out = append(out, fiber.Map{"type": "cmd", "shell": a.Shell, "command": command[0], "timeout": a.Timeout})
		case "script":
			if a.Script <= 0 {
				return nil, fiber.NewError(409, "Task script is invalid.")
			}
			payload, err := json.Marshal(map[string]any{"script_id": a.Script, "check_type": "script", "script_args": a.Args, "env_vars": a.Env})
			if err != nil {
				return nil, err
			}
			expanded, err := runnerCheckPayload(db, agent, payload)
			if err != nil {
				return nil, err
			}
			script := expanded["script"].(fiber.Map)
			var name string
			if err := db.Table("scripts_script").Select("name").Where("id=?", a.Script).Scan(&name).Error; err != nil {
				return nil, err
			}
			out = append(out, fiber.Map{"type": "script", "script_name": name, "code": script["code"], "shell": script["shell"], "run_as_user": script["run_as_user"], "script_args": expanded["script_args"], "env_vars": expanded["env_vars"], "timeout": a.Timeout, "nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": s.DenoDefaultPermissions})
		default:
			return nil, fiber.NewError(409, "Unsupported task action type.")
		}
	}
	return out, nil
}

type taskRunnerOutput struct {
	Stdout        string  `json:"stdout"`
	Stderr        string  `json:"stderr"`
	Retcode       int64   `json:"retcode"`
	ExecutionTime float64 `json:"execution_time"`
}

func parseTaskRunnerOutput(input map[string]json.RawMessage) (taskRunnerOutput, error) {
	var out taskRunnerOutput
	for _, key := range []string{"stdout", "stderr", "retcode", "execution_time"} {
		if _, ok := input[key]; !ok {
			return out, validationError{key: {"This field is required."}}
		}
	}
	for key := range input {
		if key != "stdout" && key != "stderr" && key != "retcode" && key != "execution_time" {
			return out, validationError{key: {"This field is not writable."}}
		}
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return out, err
	}
	if jsonType(input["stdout"]) != "str" || jsonType(input["stderr"]) != "str" || jsonType(input["retcode"]) != "int" || (jsonType(input["execution_time"]) != "int" && jsonType(input["execution_time"]) != "float") || json.Unmarshal(raw, &out) != nil {
		return out, validationError{"results": {"Invalid task result types."}}
	}
	if len(out.Stdout)+len(out.Stderr) > 2<<20 || strings.ContainsRune(out.Stdout, 0) || strings.ContainsRune(out.Stderr, 0) || math.IsNaN(out.ExecutionTime) || math.IsInf(out.ExecutionTime, 0) || out.ExecutionTime < 0 || len(strconv.FormatFloat(out.ExecutionTime, 'f', -1, 64)) > 100 {
		return out, validationError{"results": {"Task output exceeds limits or contains invalid data."}}
	}
	return out, nil
}

func (s *Server) taskRunnerResult(c fiber.Ctx) error {
	agentPK, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	taskPK, err := identifier(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	output, err := parseTaskRunnerOutput(input)
	if err != nil {
		return err
	}
	limited := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout='5s'").Error; err != nil {
			return err
		}
		agent, err := readRow(tx, "agents_agent", agentPK, true)
		if err != nil {
			return err
		}
		if agent["agent_id"] != c.Params("agentid") {
			return agentNotFound()
		}
		preserveLatest := false
		if run := c.Get(remediationHeader); run != "" {
			duplicate, err := completeRemediationTask(tx, agentPK, taskPK, run, output)
			if err != nil || duplicate {
				return err
			}
			// Buffered evidence must not replace another result received after this run started.
			if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM autotasks_taskresult t JOIN qdt_task_dispatch d ON d.agent_id=t.agent_id AND d.task_id=t.task_id WHERE d.id=? AND d.agent_id=? AND t.last_run>d.started_at)`, run, agentPK).Scan(&preserveLatest).Error; err != nil {
				return err
			}
		}
		task, err := effectiveAgentTask(tx, agentPK, taskPK, c.Params("agentid"), true)
		if err != nil {
			return err
		}
		status := "passing"
		if output.Retcode != 0 {
			status = "failing"
		}
		if field := int64(checkResultInt(task["custom_field_id"])); field > 0 && !preserveLatest {
			status = "failing"
			if output.Stderr == "" {
				collector, err := loadScriptCollector(tx, agentPK, field, true)
				if err != nil {
					return err
				}
				value, err := scriptCollectorValue(output.Stdout, task["collector_all_output"] == true)
				if err != nil {
					return err
				}
				if err := saveScriptCollector(tx, agentPK, collector, value); err != nil {
					return err
				}
				status = "passing"
			}
		}
		now := time.Now().UTC()
		if !preserveLatest {
			if err := tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,stdout,stderr,retcode,execution_time,last_run,status,sync_status,run_status)
 VALUES(?,?,?,?,?,?,?,?, 'initial','completed') ON CONFLICT(agent_id,task_id) DO UPDATE SET stdout=EXCLUDED.stdout,stderr=EXCLUDED.stderr,retcode=EXCLUDED.retcode,execution_time=EXCLUDED.execution_time,last_run=EXCLUDED.last_run,status=EXCLUDED.status,run_status='completed',locked_at=NULL`, agentPK, taskPK, output.Stdout, output.Stderr, output.Retcode, strconv.FormatFloat(output.ExecutionTime, 'f', -1, 64), now, status).Error; err != nil {
				return err
			}
		}
		raw, err := json.Marshal(output)
		if err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO agents_agenthistory(agent_id,time,type,command,username,script_results,collector_all_output,save_to_agent_note) VALUES(?,?,'task_run',?,'',?::jsonb,false,false)`, agentPK, now, checkResultText(task["name"]), string(raw)).Error; err != nil {
			return err
		}
		if preserveLatest {
			return nil
		}
		limited, err = s.taskRunnerAlerts(tx, agent, task, status, now)
		return err
	})
	if err != nil {
		return err
	}
	if limited {
		c.Set("X-QDT-Migration-Limitations", "task-notification-and-action-dispatch")
	}
	return c.JSON("ok")
}

func (s *Server) taskRunnerAlerts(tx *gorm.DB, agent, task map[string]any, status string, now time.Time) (bool, error) {
	if agent["maintenance_mode"] == true {
		return false, nil
	}
	template, err := effectiveCheckAlertTemplate(tx, agent)
	if err != nil {
		return false, err
	}
	flag := func(k string) bool { return template[k] == true }
	agentID, taskID := checkResultInt(agent["id"]), checkResultInt(task["id"])
	var matrix bool
	if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM agents_agent_matrix_channels r JOIN alerts_matrixchannel m ON m.id=r.matrixchannel_id WHERE r.agent_id=? AND m.enabled) OR EXISTS(SELECT 1 FROM alerts_alerttemplate_matrix_channels r JOIN alerts_matrixchannel m ON m.id=r.matrixchannel_id WHERE r.alerttemplate_id=? AND m.enabled)`, agentID, checkResultInt(template["id"])).Scan(&matrix).Error; err != nil {
		return false, err
	}
	external := matrix || task["email_alert"] == true || task["text_alert"] == true || flag("task_always_email") || flag("task_always_text") || flag("task_script_actions") || flag("task_email_on_resolved") || flag("task_text_on_resolved") || flag("task_create_ticket")
	var open []int64
	if err := tx.Table("alerts_alert").Where("agent_id=? AND assigned_task_id=? AND resolved=false", agentID, taskID).Order("id").Pluck("id", &open).Error; err != nil {
		return false, err
	}
	transition := false
	if status == "passing" && len(open) > 0 {
		if err := tx.Table("alerts_alert").Where("id IN ?", open).Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil}).Error; err != nil {
			return false, err
		}
		transition = true
		for _, id := range open {
			if err := syncServiceRMMTicket(tx, id, agent, template, "task", now); err != nil {
				return false, err
			}
			if err := s.enqueueEmailAlert(tx, id, true); err != nil {
				return false, err
			}
			if err := s.enqueueMatrixAlert(tx, id, true); err != nil {
				return false, err
			}
			if err := s.enqueueSMSAlert(tx, id, true); err != nil {
				return false, err
			}
			if err := s.enqueueAlertAction(tx, id, true); err != nil {
				return false, err
			}
		}
	} else if status == "failing" {
		var matrixTransitions []int64
		dashboard := task["dashboard_alert"] == true || flag("task_always_alert")
		severity := checkResultText(task["alert_severity"])
		if severity == "" {
			severity = "warning"
		}
		visible := dashboard
		if levels := checkResultArray(template["task_dashboard_alert_severity"]); len(levels) > 0 {
			visible = false
			for _, v := range levels {
				if v == severity {
					visible = dashboard
				}
			}
		}
		if len(open) == 0 && (dashboard || external) {
			row := map[string]any{"agent_id": agentID, "assigned_task_id": taskID, "alert_type": "task", "message": fmt.Sprintf("%s has task: %s that failed.", agent["hostname"], task["name"]), "severity": severity, "alert_time": now, "resolved": false, "snoozed": false, "hidden": !visible}
			if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
				return false, err
			}
			if err := s.enqueuePushAlert(tx, int64(checkResultInt(row["id"]))); err != nil {
				return false, err
			}
			transition = true
			matrixTransitions = append(matrixTransitions, int64(checkResultInt(row["id"])))
			open = append(open, int64(checkResultInt(row["id"])))
		} else if len(open) > 0 {
			if err := tx.Table("alerts_alert").Where("id IN ? AND severity IS DISTINCT FROM ?", open, severity).Pluck("id", &matrixTransitions).Error; err != nil {
				return false, err
			}
			if err := tx.Table("alerts_alert").Where("id IN ?", open).Updates(map[string]any{"severity": severity, "hidden": !visible}).Error; err != nil {
				return false, err
			}
		}
		for _, id := range matrixTransitions {
			if err := s.enqueueMatrixAlert(tx, id, false); err != nil {
				return false, err
			}
		}
		for _, id := range open {
			if err := syncServiceRMMTicket(tx, id, agent, template, "task", now); err != nil {
				return false, err
			}
			if err := s.enqueueEmailAlert(tx, id, false); err != nil {
				return false, err
			}
			if err := s.enqueueSMSAlert(tx, id, false); err != nil {
				return false, err
			}
			if err := s.enqueueAlertAction(tx, id, false); err != nil {
				return false, err
			}
		}
	}
	unavailable := (matrix && !s.MatrixDeliveriesEnabled) || ((task["email_alert"] == true || flag("task_always_email") || flag("task_email_on_resolved")) && !s.EmailDeliveriesEnabled) || ((task["text_alert"] == true || flag("task_always_text")) && !s.SMSDeliveriesEnabled) || (flag("task_script_actions") && !s.AlertActionsEnabled) || (flag("task_text_on_resolved") && !s.SMSDeliveriesEnabled)
	if unavailable && transition {
		if err := tx.Table("logs_debuglog").Create(map[string]any{"agent_id": agentID, "entry_time": now, "log_level": "warning", "log_type": "system_issues", "message": fmt.Sprintf("QDT Go migration: task %d result stored; configured external notifications/actions were not dispatched.", taskID)}).Error; err != nil {
			return false, err
		}
	}
	return unavailable, nil
}
