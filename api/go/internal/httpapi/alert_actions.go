package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

func alertActionPrefix(recovery bool) string {
	if recovery {
		return "resolved_action"
	}
	return "action"
}

func alertActionAllowed(m alertMailContext, recovery bool) bool {
	prefix := alertActionPrefix(recovery)
	if m.agent == nil || m.prefix == "snmp" || m.agent["maintenance_mode"] == true || m.alert["snoozed"] == true || m.alert["resolved"] != recovery || m.alert[prefix+"_run"] != nil || m.template[m.prefix+"_script_actions"] != true {
		return false
	}
	switch m.template[prefix+"_type"] {
	case "script", "server":
		return checkResultInt(m.template[prefix+"_id"]) > 0
	case "rest":
		severity := checkResultText(m.alert["severity"])
		return checkResultInt(m.template[prefix+"_rest_id"]) > 0 && !(severity == "info" && m.core["notify_on_info_alerts"] != true) && !(severity == "warning" && m.core["notify_on_warning_alerts"] != true)
	}
	return false
}

func (s *Server) enqueueAlertAction(tx *gorm.DB, alertID int64, recovery bool) error {
	if !s.AlertActionsEnabled {
		return nil
	}
	m, err := loadAlertMail(tx, alertID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !alertActionAllowed(m, recovery) {
		return nil
	}
	return tx.Exec("INSERT INTO qdt_alert_action_queue(alert_id,recovery) VALUES(?,?) ON CONFLICT DO NOTHING", alertID, recovery).Error
}

type alertActionClaim struct {
	AlertID                    int64
	Recovery                   bool
	Kind, Subject, Code, Shell string
	Args, Env                  []string
	Timeout                    int
	HistoryID                  int64
	Payload                    map[string]any
	REST                       map[string]any
	ServerEnabled              bool
}

// Only explicit alert scalar fields are accessible; relation lookups remain
// scoped to the alert's own agent via the existing resolver.
func alertActionResolver(tx *gorm.DB, m alertMailContext) ScriptValueResolver {
	agent := newScriptValueResolver(tx, "agent", int64(checkResultInt(m.agent["id"])))
	fields := scriptFieldSet("id alert_type message severity alert_time resolved resolved_on snoozed snooze_until hidden")
	return func(expression string) (any, error) {
		if field, ok := strings.CutPrefix(strings.TrimSpace(expression), "alert."); ok {
			if !fields[field] {
				return nil, ErrUnsupportedScriptExpansion
			}
			return m.alert[field], nil
		}
		return agent(expression)
	}
}

func (s *Server) claimAlertAction(ctx context.Context) (*alertActionClaim, error) {
	var claim *alertActionClaim
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// A stopped worker may already have executed the action. Never reclaim.
		if err := tx.Exec("UPDATE qdt_alert_action_queue SET state='uncertain',completed_at=now(),last_error='Worker stopped after claim; execution unknown, not retried.' WHERE state='claimed' AND claimed_at<now()-interval '2 hours'").Error; err != nil {
			return err
		}
		var rows []struct {
			AlertID   int64
			Recovery  bool
			CreatedAt time.Time
		}
		if err := tx.Raw("SELECT alert_id,recovery,created_at FROM qdt_alert_action_queue WHERE state='pending' ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED").Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		row := rows[0]
		cancel := func(state, reason string) error {
			return tx.Table("qdt_alert_action_queue").Where("alert_id=? AND recovery=?", row.AlertID, row.Recovery).Updates(map[string]any{"state": state, "completed_at": time.Now().UTC(), "last_error": reason}).Error
		}
		m, err := loadAlertMail(tx, row.AlertID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cancel("cancelled", "Alert source no longer exists.")
		}
		if err != nil {
			return err
		}
		if time.Since(row.CreatedAt) > 10*time.Minute || !alertActionAllowed(m, row.Recovery) {
			return cancel("cancelled", "Alert changed or action expired before dispatch.")
		}
		prefix := alertActionPrefix(row.Recovery)
		c := &alertActionClaim{AlertID: row.AlertID, Recovery: row.Recovery, Kind: checkResultText(m.template[prefix+"_type"]), Subject: checkResultText(m.agent["agent_id"]), Timeout: checkResultInt(m.template[prefix+"_timeout"]), ServerEnabled: m.core["enable_server_scripts"] == true && !s.ServerScriptsDisabled}
		resolve := alertActionResolver(tx, m)
		if c.Kind == "rest" {
			c.REST, err = readRow(tx, "core_urlaction", int64(checkResultInt(m.template[prefix+"_rest_id"])), false)
			if err != nil {
				return err
			}
			for _, field := range []string{"pattern", "rest_body", "rest_headers"} {
				template := checkResultText(c.REST[field])
				c.REST[field], err = expandAlertActionText(template, resolve, alertActionEncoder(field, template))
				if err != nil {
					return cancel("failed", "REST action template could not be resolved.")
				}
			}
		} else {
			if c.Timeout < 1 || c.Timeout > 3600 {
				return cancel("failed", "Action timeout must be between 1 and 3600 seconds.")
			}
			if c.Kind == "script" {
				if s.NATS == nil {
					return cancel("failed", "Agent messaging is not configured.")
				}
				var active bool
				if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM accounts_user u JOIN authtoken_token t ON t.user_id=u.id WHERE u.agent_id=? AND u.username=? AND u.is_active AND NOT u.is_superuser AND NOT u.is_staff AND NOT u.is_installer_user)`, m.agent["id"], c.Subject).Scan(&active).Error; err != nil {
					return err
				}
				if !active {
					return cancel("cancelled", "Agent credentials are inactive.")
				}
			}
			scriptID := int64(checkResultInt(m.template[prefix+"_id"]))
			script, err := readRow(tx, "scripts_script", scriptID, false)
			if err != nil {
				return err
			}
			c.Shell = checkResultText(script["shell"])
			c.Code, err = expandScriptSnippets(checkResultText(script["script_body"]), func(name string) (string, bool, error) {
				var snippet struct{ Code string }
				err := tx.Table("scripts_scriptsnippet").Select("code").Where("name=?", name).Take(&snippet).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return "", false, nil
				}
				return snippet.Code, err == nil, err
			})
			if err != nil {
				return cancel("failed", "Script snippets could not be resolved.")
			}
			textList := func(value any) []string {
				out := []string{}
				for _, v := range checkResultArray(value) {
					out = append(out, checkResultText(v))
				}
				return out
			}
			c.Args, err = expandScriptArgs(textList(m.template[prefix+"_args"]), c.Shell, resolve)
			if err != nil {
				return cancel("failed", "Script arguments could not be resolved.")
			}
			c.Env, err = expandScriptEnv(textList(m.template[prefix+"_env_vars"]), c.Shell, resolve)
			if err != nil {
				return cancel("failed", "Script environment could not be resolved.")
			}
			if c.Kind == "script" {
				username := "alert-action-failure"
				if row.Recovery {
					username = "alert-action-resolved"
				}
				if err := tx.Raw("INSERT INTO agents_agenthistory(agent_id,time,type,command,username,script_id,collector_all_output,save_to_agent_note) VALUES(?,now(),'script_run','',?,?,false,false) RETURNING id", m.agent["id"], username, scriptID).Scan(&c.HistoryID).Error; err != nil {
					return err
				}
				c.Payload = map[string]any{"func": "runscriptfull", "timeout": c.Timeout + 3, "script_args": c.Args, "payload": map[string]any{"code": c.Code, "shell": c.Shell}, "id": c.HistoryID, "run_as_user": false, "env_vars": c.Env, "nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": s.DenoDefaultPermissions}
			}
		}
		if err := tx.Table("qdt_alert_action_queue").Where("alert_id=? AND recovery=?", row.AlertID, row.Recovery).Updates(map[string]any{"state": "claimed", "claimed_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		claim = c
		return nil
	})
	return claim, err
}

func (s *Server) dispatchOneAlertAction(ctx context.Context) error {
	if !s.AlertActionsEnabled {
		return nil
	}
	c, err := s.claimAlertAction(ctx)
	if err != nil || c == nil {
		return err
	}
	var result taskRunnerOutput
	switch c.Kind {
	case "rest":
		result, err = runAlertREST(ctx, c.REST)
	case "server":
		result, err = runAlertServerScript(ctx, c)
	case "script":
		var reply any
		reply, err = s.NATS.Request(ctx, c.Subject, c.Payload, time.Duration(c.Timeout+3)*time.Second)
		if err == nil {
			var encoded []byte
			encoded, err = json.Marshal(reply)
			if err == nil {
				var raw map[string]json.RawMessage
				err = json.Unmarshal(encoded, &raw)
				if err == nil {
					// The agent includes a history ID; only our claimed ID is authoritative.
					delete(raw, "id")
					result, err = parseTaskRunnerOutput(raw)
				}
			}
		}
	}
	// Preserve the durable claim even if the initiating process/context stops.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.DB.WithContext(finish).Transaction(func(tx *gorm.DB) error {
		state, reason := "completed", ""
		if err != nil {
			state, reason = "uncertain", "Execution or result could not be confirmed; not retried."
		} else {
			prefix := alertActionPrefix(c.Recovery)
			if saveErr := tx.Table("alerts_alert").Where("id=?", c.AlertID).Updates(map[string]any{prefix + "_run": time.Now().UTC(), prefix + "_stdout": result.Stdout, prefix + "_stderr": result.Stderr, prefix + "_retcode": result.Retcode, prefix + "_execution_time": fmt.Sprintf("%.4f", result.ExecutionTime)}).Error; saveErr != nil {
				return saveErr
			}
			if c.HistoryID > 0 {
				raw, saveErr := json.Marshal(result)
				if saveErr != nil {
					return saveErr
				}
				if saveErr = tx.Table("agents_agenthistory").Where("id=?", c.HistoryID).Update("script_results", gorm.Expr("?::jsonb", string(raw))).Error; saveErr != nil {
					return saveErr
				}
			}
		}
		return tx.Table("qdt_alert_action_queue").Where("alert_id=? AND recovery=? AND state='claimed'", c.AlertID, c.Recovery).Updates(map[string]any{"state": state, "completed_at": time.Now().UTC(), "last_error": reason}).Error
	})
}

func (s *Server) RunAlertActions(ctx context.Context) error {
	if !s.AlertActionsEnabled {
		return nil
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.dispatchOneAlertAction(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Error("Alert action dispatch failed")
			}
		}
	}
}
