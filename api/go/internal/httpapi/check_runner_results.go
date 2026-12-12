package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerCheckResults(app *fiber.App) {
	app.Patch("/api/v3/checkrunner/", s.authenticateAgentCallback, s.checkRunnerResult)
}

func (s *Server) checkRunnerResult(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var agentID string
	if json.Unmarshal(input["agent_id"], &agentID) != nil || agentID == "" {
		return validationError{"agent_id": {"A valid agent ID is required."}}
	}
	checkID, problems := relatedID(input["id"])
	if len(problems) > 0 || checkID <= 0 {
		return validationError{"id": {"A positive check ID is required."}}
	}
	principal := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if principal.AgentID == nil {
		return agentNotFound()
	}
	limited, warn := false, false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// Serialize result writers for this agent check (initial insert, fail count, alerts)
		// without locking agents_agent: check-ins update that row constantly.
		if err := lockCheckResult(tx, *principal.AgentID, checkID); err != nil {
			return err
		}
		agent, err := resultAgent(tx, *principal.AgentID, false)
		if err != nil {
			return lookupError(err, "Agent")
		}
		if agent["agent_id"] != agentID {
			return agentNotFound()
		}
		if run := c.Get(remediationHeader); run != "" {
			replayed, err := replayedRemediationCheck(tx, *principal.AgentID, checkID, run, remediationDigest(input))
			if err != nil || replayed {
				return err
			}
		}
		checks, err := effectiveRunnableChecks(tx, *principal.AgentID, agentID)
		if err != nil {
			return err
		}
		if !slices.Contains(checks, checkID) {
			return lookupError(gorm.ErrRecordNotFound, "Check")
		}
		// Read only. Policy checks are shared by every agent, so a row lock here
		// serialized all agents' results for the same check.
		check, err := readRow(tx, "checks_check", checkID, false)
		if err != nil {
			return lookupError(err, "Check")
		}
		var resultID int64
		if err := tx.Table("checks_checkresult").Select("id").Where("agent_id=? AND assigned_check_id=?", *principal.AgentID, checkID).Scan(&resultID).Error; err != nil {
			return err
		}
		prior := checkEvaluationState{Severity: checkResultText(check["alert_severity"])}
		if prior.Severity == "" || slices.Contains([]string{"memory", "cpuload", "diskspace", "script", "hardware"}, checkResultText(check["check_type"])) {
			prior.Severity = "warning"
		}
		if resultID != 0 {
			result, err := readRow(tx, "checks_checkresult", resultID, true)
			if err != nil {
				return err
			}
			prior.FailCount = checkResultInt(result["fail_count"])
			if extra, ok := result["extra_details"].(map[string]any); ok {
				raw, _ := json.Marshal(extra["hardware"])
				_ = json.Unmarshal(raw, &prior.Hardware)
			}
			if severity := checkResultText(result["alert_severity"]); severity != "" {
				prior.Severity = severity
			}
			for _, v := range checkResultArray(result["history"]) {
				prior.History = append(prior.History, checkResultInt(v))
			}
		}
		config := checkEvaluationConfig{Type: checkResultText(check["check_type"]), Disk: checkResultText(check["disk"]), ErrorThreshold: checkResultInt(check["error_threshold"]), WarningThreshold: checkResultInt(check["warning_threshold"]), FailWhen: checkResultText(check["fail_when"]), NumberOfEvents: checkResultInt(check["number_of_events_b4_alert"])}
		for _, v := range checkResultArray(check["info_return_codes"]) {
			config.InfoReturnCodes = append(config.InfoReturnCodes, int64(checkResultInt(v)))
		}
		for _, v := range checkResultArray(check["warning_return_codes"]) {
			config.WarningReturnCodes = append(config.WarningReturnCodes, int64(checkResultInt(v)))
		}
		for _, v := range checkResultArray(check["success_return_codes"]) {
			config.SuccessReturnCodes = append(config.SuccessReturnCodes, int64(checkResultInt(v)))
		}
		if config.Type == "hardware" {
			config.Hardware, err = hardwareConfigFrom(check["hardware_config"])
			if err != nil {
				return err
			}
		}
		evaluation, err := evaluateCheckResult(config, prior, input)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		updates := evaluation.Updates
		if run := c.Get(remediationHeader); run != "" {
			if err := finishRemediationCheck(tx, *principal.AgentID, checkID, run, checkResultText(updates["status"]), remediationDigest(input), now); err != nil {
				return err
			}
		}
		if s.AutomationFlowsEnabled {
			switch {
			case updates["status"] == "passing" || c.Get(remediationHeader) != "" || agent["maintenance_mode"] == true:
				updates["flow_episode_started_at"] = nil
			case prior.FailCount == 0 && updates["status"] == "failing":
				updates["flow_episode_started_at"] = now
			}
		}
		updates["last_run"] = now
		if history, ok := updates["history"]; ok {
			raw, err := json.Marshal(history)
			if err != nil {
				return err
			}
			updates["history"] = gorm.Expr("ARRAY(SELECT jsonb_array_elements_text(?::jsonb)::integer)", string(raw))
		}
		if details, ok := updates["extra_details"]; ok {
			raw, err := json.Marshal(details)
			if err != nil {
				return err
			}
			updates["extra_details"] = gorm.Expr("?::jsonb", string(raw))
		}
		if resultID == 0 {
			updates["agent_id"], updates["assigned_check_id"] = *principal.AgentID, checkID
			err = tx.Table("checks_checkresult").Create(updates).Error
		} else {
			err = tx.Table("checks_checkresult").Where("id=?", resultID).Updates(updates).Error
		}
		if err != nil {
			return err
		}
		if evaluation.HistoryValue != nil {
			raw, err := json.Marshal(evaluation.HistoryDetails)
			if err != nil {
				return err
			}
			if err := tx.Exec("INSERT INTO checks_checkhistory(check_id,agent_id,x,y,results) VALUES(?,?,?,?,?::jsonb)", checkID, agentID, now, int(*evaluation.HistoryValue), string(raw)).Error; err != nil {
				return err
			}
		}
		if updates["status"] == "failing" && prior.FailCount == 0 && c.Get(remediationHeader) == "" {
			if err := s.enqueueCheckTasks(tx, *principal.AgentID, checkID, now.Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		if updates["status"] == "passing" {
			if err := s.cancelCheckTasks(tx, *principal.AgentID, checkID); err != nil {
				return err
			}
		}
		limited, warn, err = s.checkResultAlerts(tx, agent, check, updates, prior.FailCount, now)
		if err != nil {
			return err
		}
		if s.AutomationFlowsEnabled && c.Get(remediationHeader) == "" && agent["maintenance_mode"] != true &&
			flowFailureThreshold(updates, prior.FailCount, checkResultInt(check["fails_b4_alert"])) {
			return recordFlowAlarm(tx, *principal.AgentID, agentID, checkID, now)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if limited {
		c.Set("X-QDT-Migration-Limitations", "check-notification-and-remediation-dispatch")
	}
	if warn && s.Logger != nil {
		s.Logger.Warn("Check result stored; configured external actions are not yet dispatched", "check_id", checkID)
	}
	return c.JSON("ok")
}

// lockCheckResult serializes writers of one agent's result for one check.
// Taken before any result or dispatch row lock.
// resultAgent reads the agent fields check/task result handling and alerting
// use (checkResultAlerts, taskRunnerAlerts, effectiveCheckAlertTemplate,
// syncServiceRMMTicket), not the whole row: wmi_detail, services and disks
// are tens of KB and this runs for every result.
func resultAgent(tx *gorm.DB, id int64, lock bool) (map[string]any, error) {
	var raw []byte
	query := `SELECT jsonb_build_object('id',id,'agent_id',agent_id,'hostname',hostname,'site_id',site_id,
 'monitoring_type',monitoring_type,'policy_id',policy_id,'maintenance_mode',maintenance_mode) FROM agents_agent WHERE id=?`
	if lock {
		query += " FOR UPDATE"
	}
	row := tx.Raw(query, id).Row()
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, err
	}
	return decodeRow(raw)
}

func lockCheckResult(tx *gorm.DB, agentPK, checkID int64) error {
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("checkresult:%d:%d", agentPK, checkID)).Error; err != nil {
		return fmt.Errorf("lock check result %d/%d: %w", agentPK, checkID, err)
	}
	return nil
}

func checkResultInt(v any) int { n, _ := strconv.Atoi(fmt.Sprint(v)); return n }
func checkResultText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func checkResultArray(v any) []any { a, _ := v.([]any); return a }

func (s *Server) checkResultAlerts(tx *gorm.DB, agent, check, updates map[string]any, priorFailures int, now time.Time) (bool, bool, error) {
	agentPK, checkID := checkResultInt(agent["id"]), checkResultInt(check["id"])
	status := checkResultText(updates["status"])
	failures, threshold := checkResultInt(updates["fail_count"]), checkResultInt(check["fails_b4_alert"])
	var tasks int64
	if status == "failing" {
		if err := tx.Table("autotasks_automatedtask").Where("assigned_check_id=? AND enabled=true", checkID).Count(&tasks).Error; err != nil {
			return false, false, err
		}
	}
	limited, warn := tasks > 0 && !s.TaskDispatchEnabled, tasks > 0 && !s.TaskDispatchEnabled && priorFailures == 0
	if agent["maintenance_mode"] != true && (status == "passing" || failures >= threshold) {
		template, err := effectiveCheckAlertTemplate(tx, agent)
		if err != nil {
			return false, false, err
		}

		var matrix bool
		if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM agents_agent_matrix_channels r JOIN alerts_matrixchannel m ON m.id=r.matrixchannel_id WHERE r.agent_id=? AND m.enabled)
   OR EXISTS(SELECT 1 FROM alerts_alerttemplate_matrix_channels r JOIN alerts_matrixchannel m ON m.id=r.matrixchannel_id WHERE r.alerttemplate_id=? AND m.enabled)`, agentPK, checkResultInt(template["id"])).Scan(&matrix).Error; err != nil {
			return false, false, err
		}
		flag := func(key string) bool { return template[key] == true }
		actions := flag("check_script_actions") && (template["action_id"] != nil || template["action_rest_id"] != nil)
		resolvedActions := flag("check_script_actions") && (template["resolved_action_id"] != nil || template["resolved_action_rest_id"] != nil)
		var open []int64
		if err := tx.Table("alerts_alert").Where("agent_id=? AND assigned_check_id=? AND resolved=false", agentPK, checkID).Order("id").Pluck("id", &open).Error; err != nil {
			return false, false, err
		}
		if status == "passing" && len(open) > 0 {
			if check["check_type"] == "hardware" {
				if err := tx.Table("alerts_alert").Where("id IN ?", open).Update("message", fmt.Sprintf("%s · %s", agent["hostname"], updates["more_info"])).Error; err != nil {
					return false, false, err
				}
			}
			if err := tx.Table("alerts_alert").Where("id IN ?", open).Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil}).Error; err != nil {
				return false, false, err
			}
			for _, id := range open {
				if err := syncServiceRMMTicket(tx, id, agent, template, "check", now); err != nil {
					return false, false, err
				}
				if err := s.enqueueEmailAlert(tx, id, true); err != nil {
					return false, false, err
				}
				if err := s.enqueueMatrixAlert(tx, id, true); err != nil {
					return false, false, err
				}
				if err := s.enqueueSMSAlert(tx, id, true); err != nil {
					return false, false, err
				}
				if err := s.enqueueAlertAction(tx, id, true); err != nil {
					return false, false, err
				}
			}
			external := (matrix && !s.MatrixDeliveriesEnabled) || (flag("check_email_on_resolved") && !s.EmailDeliveriesEnabled) || (flag("check_text_on_resolved") && !s.SMSDeliveriesEnabled) || (resolvedActions && !s.AlertActionsEnabled)
			limited, warn = limited || external, warn || external
		} else if status == "failing" {
			var matrixTransitions []int64
			dashboard := check["dashboard_alert"] == true || flag("check_always_alert")
			external := matrix || check["email_alert"] == true || check["text_alert"] == true || flag("check_always_email") || flag("check_always_text") || actions || flag("check_create_ticket")
			severity := checkResultText(updates["alert_severity"])
			if !slices.Contains([]string{"memory", "cpuload", "diskspace", "script", "hardware"}, checkResultText(check["check_type"])) {
				severity = checkResultText(check["alert_severity"])
			}
			if severity == "" {
				severity = "warning"
			}
			visible := dashboard
			if allowed := checkResultArray(template["check_dashboard_alert_severity"]); len(allowed) > 0 {
				visible = false
				for _, v := range allowed {
					if v == severity {
						visible = dashboard
					}
				}
			}
			if len(open) == 0 && (dashboard || external) {
				var scriptName *string
				if scriptID := checkResultInt(check["script_id"]); scriptID > 0 {
					var name string
					if err := tx.Table("scripts_script").Select("name").Where("id=?", scriptID).Scan(&name).Error; err != nil {
						return false, false, err
					}
					scriptName = &name
				}
				desc, err := checkDescription(check, scriptName)
				if err != nil {
					return false, false, err
				}
				row := map[string]any{"agent_id": agentPK, "assigned_check_id": checkID, "alert_type": "check", "message": fmt.Sprintf("%s has a %s check: %s that failed.", agent["hostname"], check["check_type"], desc), "alert_time": now, "snoozed": false, "resolved": false, "severity": severity, "hidden": !visible}
				if check["check_type"] == "hardware" {
					row["message"] = fmt.Sprintf("%s · %s", agent["hostname"], updates["more_info"])
				}
				if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
					return false, false, err
				}
				if err := s.enqueuePushAlert(tx, int64(checkResultInt(row["id"]))); err != nil {
					return false, false, err
				}
				matrixTransitions = append(matrixTransitions, int64(checkResultInt(row["id"])))
				open = append(open, int64(checkResultInt(row["id"])))
			} else if len(open) > 0 {
				if err := tx.Table("alerts_alert").Where("id IN ? AND severity IS DISTINCT FROM ?", open, severity).Pluck("id", &matrixTransitions).Error; err != nil {
					return false, false, err
				}
				changes := map[string]any{"severity": severity}
				if check["check_type"] == "hardware" {
					changes["message"] = fmt.Sprintf("%s · %s", agent["hostname"], updates["more_info"])
				}
				if visible {
					changes["hidden"] = false
				}
				if err := tx.Table("alerts_alert").Where("id IN ?", open).Updates(changes).Error; err != nil {
					return false, false, err
				}
			}
			for _, id := range matrixTransitions {
				if err := s.enqueueMatrixAlert(tx, id, false); err != nil {
					return false, false, err
				}
			}
			for _, id := range open {
				if err := syncServiceRMMTicket(tx, id, agent, template, "check", now); err != nil {
					return false, false, err
				}
				if err := s.enqueueEmailAlert(tx, id, false); err != nil {
					return false, false, err
				}
				if err := s.enqueueSMSAlert(tx, id, false); err != nil {
					return false, false, err
				}
				if err := s.enqueueAlertAction(tx, id, false); err != nil {
					return false, false, err
				}
			}
			unavailable := (matrix && !s.MatrixDeliveriesEnabled) || ((check["email_alert"] == true || flag("check_always_email")) && !s.EmailDeliveriesEnabled) || ((check["text_alert"] == true || flag("check_always_text")) && !s.SMSDeliveriesEnabled) || (actions && !s.AlertActionsEnabled)
			limited = limited || unavailable
			warn = warn || (unavailable && (priorFailures < threshold || priorFailures == 0))
		}
	}
	if warn {
		message := fmt.Sprintf("QDT Go migration: check %d result %s stored; configured email/SMS/Matrix, alert actions or assigned remediation tasks were not dispatched.", checkID, status)
		if err := tx.Table("logs_debuglog").Create(map[string]any{"entry_time": now, "agent_id": agentPK, "log_level": "warning", "log_type": "system_issues", "message": message}).Error; err != nil {
			return false, false, err
		}
	}
	return limited, warn, nil
}

// Python materializes this inherited FK on model saves. Resolve it from current
// policy/site/client/default settings because new Go agents have no Django save hook.
func effectiveCheckAlertTemplate(tx *gorm.DB, agent map[string]any) (map[string]any, error) {
	context, err := resolveAgentPolicies(tx, checkResultText(agent["agent_id"]))
	if err != nil {
		return nil, err
	}
	site, err := readRow(tx, "clients_site", int64(checkResultInt(agent["site_id"])), false)
	if err != nil {
		return nil, err
	}
	client, err := readRow(tx, "clients_client", int64(checkResultInt(site["client_id"])), false)
	if err != nil {
		return nil, err
	}
	core, err := readRow(tx, "core_coresettings", 0, false)
	if err != nil {
		return nil, err
	}
	available := map[int64]bool{}
	for _, policy := range context.Policies {
		available[policy.ID] = true
	}
	policyTemplate := func(value any) (any, error) {
		id := int64(checkResultInt(value))
		if !available[id] {
			return nil, nil
		}
		policy, err := readRow(tx, "automation_policy", id, false)
		if err != nil {
			return nil, err
		}
		return policy["alert_template_id"], nil
	}
	kind := checkResultText(agent["monitoring_type"]) + "_policy_id"
	candidates := []any{}
	for _, entry := range []struct {
		policy, template any
		templateFirst    bool
	}{
		{agent["policy_id"], nil, false}, {site[kind], site["alert_template_id"], false},
		{client[kind], client["alert_template_id"], false}, {core[kind], core["alert_template_id"], true},
	} {
		policy, err := policyTemplate(entry.policy)
		if err != nil {
			return nil, err
		}
		if entry.templateFirst {
			candidates = append(candidates, entry.template, policy)
		} else {
			candidates = append(candidates, policy, entry.template)
		}
	}
	for _, candidate := range candidates {
		id := checkResultInt(candidate)
		if id == 0 {
			continue
		}
		var allowed bool
		err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM alerts_alerttemplate t WHERE t.id=? AND t.is_active
   AND NOT (?='workstation' AND COALESCE(t.exclude_workstations,false))
   AND NOT (?='server' AND COALESCE(t.exclude_servers,false))
   AND NOT EXISTS(SELECT 1 FROM alerts_alerttemplate_excluded_agents e WHERE e.alerttemplate_id=t.id AND e.agent_id=?)
   AND NOT EXISTS(SELECT 1 FROM alerts_alerttemplate_excluded_sites e WHERE e.alerttemplate_id=t.id AND e.site_id=?)
   AND NOT EXISTS(SELECT 1 FROM alerts_alerttemplate_excluded_clients e WHERE e.alerttemplate_id=t.id AND e.client_id=?))`, id, agent["monitoring_type"], agent["monitoring_type"], agent["id"], site["id"], client["id"]).Scan(&allowed).Error
		if err != nil {
			return nil, err
		}
		if allowed {
			return readRow(tx, "alerts_alerttemplate", int64(id), false)
		}
	}
	return nil, nil
}
