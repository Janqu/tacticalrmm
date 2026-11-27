package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// registerAlertTemplateWrites ports alerts.views.GetAddAlertTemplates.post and
// GetUpdateDeleteAlertTemplate.put/delete.
func (s *Server) registerAlertTemplateWrites(app *fiber.App) {
	manage := require("can_manage_alerttemplates")
	pk := "/alerts/templates/:pk<regex(^[0-9]+$)>/"
	app.Post("/alerts/templates/", s.authenticate, manage, s.saveAlertTemplate)
	app.Put(pk, s.authenticate, manage, s.saveAlertTemplate)
	app.Delete(pk, s.authenticate, manage, s.deleteAlertTemplate)
}

var alertTemplateModel = auditedM2MModel{
	table: "alerts_alerttemplate", object: "alerttemplate", label: "AlertTemplate", owner: "alerttemplate_id",
	renames: []string{"action", "action_rest", "resolved_action", "resolved_action_rest"},
	m2m: []m2mField{
		{"matrix_channels", "alerts_alerttemplate_matrix_channels", "matrixchannel_id", "alerts_matrixchannel", false},
		{"excluded_sites", "alerts_alerttemplate_excluded_sites", "site_id", "clients_site", true},
		{"excluded_clients", "alerts_alerttemplate_excluded_clients", "client_id", "clients_client", true},
		{"excluded_agents", "alerts_alerttemplate_excluded_agents", "agent_id", "agents_agent", false},
	},
	defaults: map[string]any{
		"agent_create_ticket": false, "check_create_ticket": false, "task_create_ticket": false,
		"name": "", "is_active": true, "action_type": "script", "action_id": nil, "action_rest_id": nil, "action_args": []any{}, "action_env_vars": []any{},
		"action_timeout": 15, "resolved_action_type": "script", "resolved_action_id": nil, "resolved_action_rest_id": nil, "resolved_action_args": []any{},
		"resolved_action_env_vars": []any{}, "resolved_action_timeout": 15, "email_recipients": []any{}, "text_recipients": []any{}, "email_from": nil,
		"agent_email_on_resolved": false, "agent_text_on_resolved": false, "agent_always_email": nil, "agent_always_text": nil, "agent_always_alert": nil,
		"agent_periodic_alert_days": 0, "agent_script_actions": true,
		"check_email_alert_severity": []any{}, "check_text_alert_severity": []any{}, "check_dashboard_alert_severity": []any{},
		"check_email_on_resolved": false, "check_text_on_resolved": false, "check_always_email": nil, "check_always_text": nil, "check_always_alert": nil,
		"check_periodic_alert_days": 0, "check_script_actions": true,
		"task_email_alert_severity": []any{}, "task_text_alert_severity": []any{}, "task_dashboard_alert_severity": []any{},
		"task_email_on_resolved": false, "task_text_on_resolved": false, "task_always_email": nil, "task_always_text": nil, "task_always_alert": nil,
		"task_periodic_alert_days": 0, "task_script_actions": true, "exclude_workstations": false, "exclude_servers": false,
	},
}

// itemListSpec is a DRF ListField; item validates one child value.
func itemListSpec(nullable bool, item func(json.RawMessage) (any, []string)) parser {
	return func(raw json.RawMessage) (any, any) {
		kind := jsonType(raw)
		if kind == "NoneType" {
			if nullable {
				return nil, nil
			}
			return nil, []string{"This field may not be null."}
		}
		var items []json.RawMessage
		if kind != "list" || json.Unmarshal(raw, &items) != nil {
			return nil, []string{fmt.Sprintf("Expected a list of items but got type \"%s\".", kind)}
		}
		values, problems := make([]any, len(items)), map[string][]string{}
		for i, entry := range items {
			value, messages := item(entry)
			if len(messages) > 0 {
				problems[strconv.Itoa(i)] = messages
			}
			values[i] = value
		}
		if len(problems) > 0 {
			return nil, problems
		}
		return values, nil
	}
}

func charItem(max int, nullable bool) func(json.RawMessage) (any, []string) {
	return func(raw json.RawMessage) (any, []string) {
		value, messages := charField(raw, max, nullable, true)
		if len(messages) > 0 || value == nil {
			return nil, messages
		}
		return *value, nil
	}
}

func severityItem(raw json.RawMessage) (any, []string) {
	value, messages := choiceField(raw, "", "info", "warning", "error")
	return value, messages
}

func nullableSpec(parse parser) parser {
	return func(raw json.RawMessage) (any, any) {
		if jsonType(raw) == "NoneType" {
			return nil, nil
		}
		return parse(raw)
	}
}

func emailSpec(raw json.RawMessage) (any, any) {
	value, messages := charField(raw, 254, true, true)
	if len(messages) > 0 {
		return nil, messages
	}
	if value == nil {
		return nil, nil
	}
	if !validEmail(*value) {
		return nil, []string{"Enter a valid email address."}
	}
	return *value, nil
}

func alertTemplateParsers() map[string]parser {
	actions := choiceSpec("script", "server", "rest")
	p := map[string]parser{
		"created_by": charSpec(255, true, true), "modified_by": charSpec(255, true, true), "name": charSpec(100, false, false),
		"is_active": boolSpec, "action_type": actions, "resolved_action_type": actions, "email_from": emailSpec,
		"action_timeout": posIntSpec, "resolved_action_timeout": posIntSpec,
		"action_args": itemListSpec(true, charItem(255, true)), "resolved_action_args": itemListSpec(true, charItem(255, true)),
		"action_env_vars": itemListSpec(true, charItem(unlimited, true)), "resolved_action_env_vars": itemListSpec(true, charItem(unlimited, true)),
		"email_recipients": itemListSpec(true, charItem(100, false)), "text_recipients": itemListSpec(true, charItem(100, false)),
		"exclude_workstations": nullableSpec(boolSpec), "exclude_servers": nullableSpec(boolSpec),
	}
	for _, kind := range []string{"agent", "check", "task"} {
		p[kind+"_create_ticket"] = boolSpec
		for _, suffix := range []string{"email_on_resolved", "text_on_resolved", "always_email", "always_text", "always_alert", "script_actions"} {
			p[kind+"_"+suffix] = nullableSpec(boolSpec)
		}
		p[kind+"_periodic_alert_days"] = nullableSpec(posIntSpec)
		if kind != "agent" {
			for _, suffix := range []string{"email_alert_severity", "text_alert_severity", "dashboard_alert_severity"} {
				p[kind+"_"+suffix] = itemListSpec(false, severityItem)
			}
		}
	}
	return p
}

func isServerAction(raw json.RawMessage, ok bool) bool {
	var value string
	return ok && json.Unmarshal(raw, &value) == nil && jsonType(raw) == "str" && value == "server"
}

func (s *Server) saveAlertTemplate(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	// AlertTemplatePerms: server-side actions also need can_run_server_scripts.
	canRunServer := principal(c).Can("can_run_server_scripts")
	action, hasAction := input["action_type"]
	resolved, hasResolved := input["resolved_action_type"]
	if (isServerAction(action, hasAction) || isServerAction(resolved, hasResolved)) && !canRunServer {
		return errForbidden()
	}
	var id int64
	if c.Method() == fiber.MethodPut {
		if id, err = identifier(c); err != nil {
			return err
		}
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		view := "GetAddAlertTemplates"
		if id != 0 {
			view = "GetUpdateDeleteAlertTemplate"
			stored, err := readRow(tx, "alerts_alerttemplate", id, true)
			if err != nil {
				return lookupError(err, "AlertTemplate")
			}
			// Unlike Django's `action_type == (SERVER or resolved...)`, which only tests
			// action_type, both slots count: re-pointing a stored server action is server RCE.
			effective := hasAction && isServerAction(action, true) || !hasAction && stored["action_type"] == "server" ||
				hasResolved && isServerAction(resolved, true) || !hasResolved && stored["resolved_action_type"] == "server"
			if effective && !canRunServer {
				return errForbidden()
			}
		}
		values, err := parseFields(input, alertTemplateParsers())
		problems := nestedValidation{}
		if err != nil {
			if !errors.As(err, &problems) {
				return err
			}
			values = map[string]any{}
		}
		relations := map[string]string{"action": "scripts_script", "resolved_action": "scripts_script", "action_rest": "core_urlaction", "resolved_action_rest": "core_urlaction"}
		if err := alertTemplateModel.parseRelations(tx, input, relations, values, problems); err != nil {
			return err
		}
		links, err := alertTemplateModel.parseLinks(tx, input, problems)
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return problems
		}
		if _, _, _, err := alertTemplateModel.save(tx, c, view, id, values, links, policyName); err != nil {
			return err
		}
		return enqueuePolicySync(tx)
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON("ok")
}

func (s *Server) deleteAlertTemplate(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readRow(tx, "alerts_alerttemplate", id, true)
		if err != nil {
			return lookupError(err, "AlertTemplate")
		}
		for _, query := range []string{
			"UPDATE clients_client SET alert_template_id = NULL WHERE alert_template_id = ?",
			"UPDATE clients_site SET alert_template_id = NULL WHERE alert_template_id = ?",
			"UPDATE agents_agent SET alert_template_id = NULL WHERE alert_template_id = ?",
			"UPDATE core_coresettings SET alert_template_id = NULL WHERE alert_template_id = ?",
			"UPDATE automation_policy SET alert_template_id = NULL WHERE alert_template_id = ?",
			"DELETE FROM alerts_alerttemplate_matrix_channels WHERE alerttemplate_id = ?",
			"DELETE FROM alerts_alerttemplate_excluded_sites WHERE alerttemplate_id = ?",
			"DELETE FROM alerts_alerttemplate_excluded_clients WHERE alerttemplate_id = ?",
			"DELETE FROM alerts_alerttemplate_excluded_agents WHERE alerttemplate_id = ?",
			"DELETE FROM alerts_alerttemplate WHERE id = ?",
		} {
			if err := tx.Exec(query, id).Error; err != nil {
				return err
			}
		}
		if err := alertTemplateModel.deleted(tx, c, "GetUpdateDeleteAlertTemplate", id, before, fmt.Sprint(before["name"])); err != nil {
			return err
		}
		return enqueuePolicySync(tx)
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON("ok")
}
