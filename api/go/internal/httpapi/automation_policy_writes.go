package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// registerAutomationPolicyWrites ports automation.views.GetAddPolicies.post and
// GetUpdateDeletePolicy.put/delete (AutomationPolicyPerms: manage for writes).
func (s *Server) registerAutomationPolicyWrites(app *fiber.App) {
	manage := require("can_manage_automation_policies")
	app.Post("/automation/policies/", s.authenticate, manage, s.createPolicy)
	app.Put("/automation/policies/:pk<regex(^[0-9]+$)>/", s.authenticate, manage, s.updatePolicy)
	app.Delete("/automation/policies/:pk<regex(^[0-9]+$)>/", s.authenticate, manage, s.deletePolicy)
}

// m2mField is a DRF ManyRelatedField backed by a Django through table.
type m2mField struct {
	field, through, column, target string
	byName                         bool // related model Meta.ordering = ("name",)
}

func (f m2mField) ids(tx *gorm.DB, owner string, id int64) ([]int64, error) {
	query := tx.Table(f.through+" r").Where("r."+owner+" = ?", id)
	if f.byName {
		query = query.Joins("JOIN " + f.target + " t ON t.id = r." + f.column).Order("t.name, t.id")
	} else {
		query = query.Order("r." + f.column)
	}
	ids := []int64{}
	err := query.Pluck("r."+f.column, &ids).Error
	return ids, err
}

// set is RelatedManager.set: keep existing links, drop absent ones, add new ones.
func (f m2mField) set(tx *gorm.DB, owner string, id int64, ids []int64) error {
	sql, args := "DELETE FROM "+f.through+" WHERE "+owner+" = ?", []any{id}
	if len(ids) > 0 {
		sql, args = sql+" AND "+f.column+" NOT IN ?", append(args, ids)
	}
	if err := tx.Exec(sql, args...).Error; err != nil {
		return err
	}
	for _, target := range ids {
		if err := tx.Exec("INSERT INTO "+f.through+" ("+owner+", "+f.column+") VALUES (?, ?) ON CONFLICT DO NOTHING", id, target).Error; err != nil {
			return err
		}
	}
	return nil
}

// auditedM2MModel is a BaseAuditModel with a fields="__all__" ModelSerializer
// (partial=True) whose many-to-many fields DRF assigns after Model.save().
type auditedM2MModel struct {
	table, object, label, owner string
	renames                     []string // FK columns serialized without the _id suffix
	m2m                         []m2mField
	defaults                    map[string]any // model fields by column, excluding id/audit columns
}

// project is the audit serializer: model fields only (no legacy columns).
func (m auditedM2MModel) project(row map[string]any, links map[string][]int64) map[string]any {
	out := map[string]any{}
	for _, key := range append(slices.Collect(maps.Keys(m.defaults)), "id", "created_by", "created_time", "modified_by", "modified_time") {
		out[key] = row[key]
	}
	renameAlertFields(out, m.renames...)
	for _, f := range m.m2m {
		ids := links[f.field]
		if ids == nil {
			ids = []int64{}
		}
		out[f.field] = ids
	}
	return out
}

func (m auditedM2MModel) links(tx *gorm.DB, id int64) (map[string][]int64, error) {
	out := map[string][]int64{}
	for _, f := range m.m2m {
		ids, err := f.ids(tx, m.owner, id)
		if err != nil {
			return nil, err
		}
		out[f.field] = ids
	}
	return out, nil
}

func (m auditedM2MModel) parseLinks(tx *gorm.DB, input map[string]json.RawMessage, problems nestedValidation) (map[string][]int64, error) {
	out := map[string][]int64{}
	for _, f := range m.m2m {
		ids, messages, err := roleRelation(tx, input, f.field, f.target)
		if err != nil {
			return nil, err
		}
		if len(messages) > 0 {
			problems[f.field] = messages
		} else if _, ok := input[f.field]; ok {
			out[f.field] = ids
		}
	}
	return out, nil
}

func (m auditedM2MModel) parseRelations(tx *gorm.DB, input map[string]json.RawMessage, tables map[string]string, values map[string]any, problems nestedValidation) error {
	for field, table := range tables {
		raw, ok := input[field]
		if !ok {
			continue
		}
		pk, messages, err := nullableRelation(tx, raw, table)
		if err != nil {
			return err
		}
		if len(messages) > 0 {
			problems[field] = messages
		} else if pk == nil {
			values[field+"_id"] = nil
		} else {
			values[field+"_id"] = *pk
		}
	}
	return nil
}

// write inserts (id == 0) or updates one row through jsonb_populate_record so
// array and JSON columns round-trip exactly; columns are quoted ("desc").
func (m auditedM2MModel) write(tx *gorm.DB, id int64, row map[string]any) (int64, error) {
	columns := append(slices.Sorted(maps.Keys(m.defaults)), "created_by", "modified_by", "modified_time")
	if id == 0 {
		columns = append(columns, "created_time")
	}
	payload, err := json.Marshal(row)
	if err != nil {
		return 0, err
	}
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = `"` + column + `"`
	}
	if id == 0 {
		names := strings.Join(quoted, ",")
		err := tx.Raw("INSERT INTO "+m.table+" ("+names+") SELECT "+names+" FROM jsonb_populate_record(NULL::"+m.table+", ?::jsonb) RETURNING id", string(payload)).Scan(&id).Error
		return id, err
	}
	sets := make([]string, len(quoted))
	for i, column := range quoted {
		sets[i] = column + " = data." + column
	}
	return id, tx.Exec("UPDATE "+m.table+" SET "+strings.Join(sets, ",")+" FROM jsonb_populate_record(NULL::"+m.table+", ?::jsonb) data WHERE "+m.table+".id = ?", string(payload), id).Error
}

// save applies validated values like BaseAuditModel.save plus DRF's later
// m2m assignment. It returns the stored row before/after (nil before on create).
func (m auditedM2MModel) save(tx *gorm.DB, c fiber.Ctx, view string, id int64, values map[string]any, links map[string][]int64, name func(map[string]any) (string, error)) (int64, map[string]any, map[string]any, error) {
	create := id == 0
	var before map[string]any
	current := map[string][]int64{}
	after := maps.Clone(m.defaults)
	after["id"], after["created_by"], after["created_time"], after["modified_by"], after["modified_time"] = nil, nil, nil, nil, nil
	if !create {
		var err error
		if before, err = readRow(tx, m.table, id, true); err != nil {
			return 0, nil, nil, lookupError(err, m.label)
		}
		if current, err = m.links(tx, id); err != nil {
			return 0, nil, nil, err
		}
		maps.Copy(after, before)
	}
	maps.Copy(after, values)
	label, err := name(after)
	if err != nil {
		return 0, nil, nil, err
	}
	// Model.save serializes before DRF assigns m2m values: an unsaved instance
	// has none, and an update still serializes the stored relations.
	afterProjection := m.project(after, current)
	if create {
		if err := coreAudit(tx, c, view, "add", m.object, label, nil, nil, afterProjection, nil); err != nil {
			return 0, nil, nil, err
		}
	} else if beforeProjection := m.project(before, current); !jsonEqual(beforeProjection, afterProjection) {
		if err := coreAudit(tx, c, view, "modify", m.object, label, &id, beforeProjection, afterProjection, nil); err != nil {
			return 0, nil, nil, err
		}
	}
	actor, now := principal(c).User.Username, time.Now().UTC().Truncate(time.Microsecond)
	if text, _ := after["created_by"].(string); text == "" {
		after["created_by"] = actor
	}
	after["modified_by"], after["modified_time"] = actor, now
	if create {
		after["created_time"] = now
	}
	if id, err = m.write(tx, id, after); err != nil {
		return 0, nil, nil, err
	}
	for _, f := range m.m2m {
		if ids, ok := links[f.field]; ok {
			if err := f.set(tx, m.owner, id, ids); err != nil {
				return 0, nil, nil, err
			}
		}
	}
	return id, before, after, nil
}

// audit for Model.delete: the collector has cleared pk, so id is None and the
// relations serialize as empty lists.
func (m auditedM2MModel) deleted(tx *gorm.DB, c fiber.Ctx, view string, id int64, before map[string]any, label string) error {
	row := maps.Clone(before)
	row["id"] = nil
	return coreAudit(tx, c, view, "delete", m.object, label, &id, m.project(row, nil), nil, nil)
}

var policyModel = auditedM2MModel{
	table: "automation_policy", object: "policy", label: "Policy", owner: "policy_id",
	renames: []string{"alert_template"},
	m2m: []m2mField{
		{"excluded_sites", "automation_policy_excluded_sites", "site_id", "clients_site", true},
		{"excluded_clients", "automation_policy_excluded_clients", "client_id", "clients_client", true},
		{"excluded_agents", "automation_policy_excluded_agents", "agent_id", "agents_agent", false},
	},
	defaults: map[string]any{"name": "", "desc": nil, "active": false, "enforced": false, "alert_template_id": nil},
}

// validatePolicy is PolicySerializer(partial=True).is_valid.
func validatePolicy(tx *gorm.DB, input map[string]json.RawMessage, id int64) (map[string]any, map[string][]int64, error) {
	values, err := parseFields(input, map[string]parser{
		"created_by": charSpec(255, true, true), "modified_by": charSpec(255, true, true),
		"name": charSpec(255, false, false), "desc": charSpec(255, true, true),
		"active": boolSpec, "enforced": boolSpec,
	})
	problems := nestedValidation{}
	if err != nil {
		if !errors.As(err, &problems) {
			return nil, nil, err
		}
		values = map[string]any{}
	}
	if name, ok := values["name"]; ok {
		var n int64
		if err := tx.Table("automation_policy").Where("name = ? AND id <> ?", name, id).Count(&n).Error; err != nil {
			return nil, nil, err
		}
		if n > 0 {
			problems["name"] = []string{"policy with this name already exists."}
		}
	}
	if err := policyModel.parseRelations(tx, input, map[string]string{"alert_template": "alerts_alerttemplate"}, values, problems); err != nil {
		return nil, nil, err
	}
	links, err := policyModel.parseLinks(tx, input, problems)
	if err != nil {
		return nil, nil, err
	}
	if len(problems) > 0 {
		return nil, nil, problems
	}
	return values, links, nil
}

func policyName(row map[string]any) (string, error) { return fmt.Sprint(row["name"]), nil }

func (s *Server) createPolicy(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		values, links, err := validatePolicy(tx, input, 0)
		if err != nil {
			return err
		}
		id, _, after, err := policyModel.save(tx, c, "GetAddPolicies", 0, values, links, policyName)
		if err != nil {
			return err
		}
		raw, ok := input["copyId"]
		if !ok {
			return nil
		}
		// Django raises an unhandled DoesNotExist/ValueError (500) after the new
		// policy was already committed; Go rejects the request and keeps nothing.
		source, messages := relatedID(raw)
		if len(messages) == 0 {
			var n int64
			if err := tx.Table("automation_policy").Where("id = ?", source).Count(&n).Error; err != nil {
				return err
			}
			if n == 0 {
				messages = []string{fmt.Sprintf("Invalid pk \"%d\" - object does not exist.", source)}
			}
		}
		if len(messages) > 0 {
			return nestedValidation{"copyId": messages}
		}
		return s.copyPolicyItems(tx, c, source, id, fmt.Sprint(after["name"]))
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON("ok")
}

func (s *Server) updatePolicy(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := readRow(tx, "automation_policy", id, true); err != nil {
			return lookupError(err, "Policy")
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		values, links, err := validatePolicy(tx, input, id)
		if err != nil {
			return err
		}
		_, before, after, err := policyModel.save(tx, c, "GetUpdateDeletePolicy", id, values, links, policyName)
		if err != nil {
			return err
		}
		// Policy.save: Celery cache_agents_alert_template runs here inline after
		// the m2m update, inside the same transaction.
		templateChanged := !jsonEqual(before["alert_template_id"], after["alert_template_id"])
		activeChanged := before["active"] != after["active"]
		if templateChanged || (after["alert_template_id"] != nil && activeChanged) {
			if err := enqueuePolicySync(tx); err != nil {
				return err
			}
		}
		if activeChanged || before["enforced"] != after["enforced"] {
			return s.deleteDjangoCache(c.Context(), policyCachePatterns...)
		}
		return nil
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON("ok")
}

// Policy.save/delete: CORESETTINGS_CACHE_KEY plus the policy-derived patterns.
var policyCachePatterns = []string{"core_settings", "site_workstation_*", "site_server_*", "agent_*"}

func (s *Server) deletePolicy(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readRow(tx, "automation_policy", id, true)
		if err != nil {
			return lookupError(err, "Policy")
		}
		if err := s.deleteDjangoCache(c.Context(), policyCachePatterns...); err != nil {
			return err
		}
		// Django's collector: policy checks/tasks cascade with their results and
		// alerts; assignments and patch policies follow their on_delete rules.
		// Agent-side Windows schedules are not removed here, as in Django: the
		// scheduled sync removes tasks that are no longer assigned.
		checks := "SELECT id FROM checks_check WHERE policy_id = ?"
		tasks := "SELECT id FROM autotasks_automatedtask WHERE policy_id = ?"
		var alerts []int64
		if err := tx.Raw("SELECT id FROM alerts_alert WHERE assigned_check_id IN ("+checks+") OR assigned_task_id IN ("+tasks+") ORDER BY id FOR UPDATE", id, id).Scan(&alerts).Error; err != nil {
			return err
		}
		if _, err := database.DeleteAlerts(tx, alerts); err != nil {
			return err
		}
		for _, query := range []string{
			"DELETE FROM checks_checkresult WHERE assigned_check_id IN (" + checks + ")",
			"DELETE FROM autotasks_taskresult WHERE task_id IN (" + tasks + ")",
			"UPDATE autotasks_automatedtask SET assigned_check_id = NULL WHERE assigned_check_id IN (" + checks + ")",
			"DELETE FROM autotasks_automatedtask WHERE policy_id = ?",
			"DELETE FROM checks_check WHERE policy_id = ?",
			"DELETE FROM winupdate_winupdatepolicy WHERE policy_id = ?",
			"UPDATE clients_client SET workstation_policy_id = NULL WHERE workstation_policy_id = ?",
			"UPDATE clients_client SET server_policy_id = NULL WHERE server_policy_id = ?",
			"UPDATE clients_site SET workstation_policy_id = NULL WHERE workstation_policy_id = ?",
			"UPDATE clients_site SET server_policy_id = NULL WHERE server_policy_id = ?",
			"UPDATE agents_agent SET policy_id = NULL WHERE policy_id = ?",
			"UPDATE core_coresettings SET workstation_policy_id = NULL WHERE workstation_policy_id = ?",
			"UPDATE core_coresettings SET server_policy_id = NULL WHERE server_policy_id = ?",
			"DELETE FROM automation_policy_excluded_sites WHERE policy_id = ?",
			"DELETE FROM automation_policy_excluded_clients WHERE policy_id = ?",
			"DELETE FROM automation_policy_excluded_agents WHERE policy_id = ?",
			"DELETE FROM automation_policy WHERE id = ?",
		} {
			if err := tx.Exec(query, id).Error; err != nil {
				return err
			}
		}
		return policyModel.deleted(tx, c, "GetUpdateDeletePolicy", id, before, fmt.Sprint(before["name"]))
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON("ok")
}

// deleteDjangoCache is TacticalRedisCache.delete/delete_many_pattern (version 1).
func (s *Server) deleteDjangoCache(ctx context.Context, patterns ...string) error {
	if s.Cache == nil {
		return errors.New("django cache is not configured")
	}
	return s.deleteDjangoCachePatterns(ctx, patterns...)
}

// cacheAgentsAlertTemplate remains for tests/tools that need a synchronous
// pass. Request paths enqueue via enqueuePolicySync; scheduled-jobs
// --job sync-policy-cache runs ProcessPolicySync.
func cacheAgentsAlertTemplate(tx *gorm.DB) error {
	var agents []map[string]any
	if err := tx.Table("agents_agent").Select("id, agent_id, site_id, monitoring_type, policy_id, alert_template_id").Order("id").Find(&agents).Error; err != nil {
		return err
	}
	for _, agent := range agents {
		template, err := effectiveCheckAlertTemplate(tx, agent)
		if err != nil {
			return err
		}
		var value any
		if template != nil {
			value = checkResultInt(template["id"])
		}
		if err := tx.Exec("UPDATE agents_agent SET alert_template_id = ?::integer WHERE id = ? AND alert_template_id IS DISTINCT FROM ?::integer", value, agent["id"], value).Error; err != nil {
			return err
		}
	}
	return nil
}

// POLICY_CHECK_FIELDS_TO_COPY / POLICY_TASK_FIELDS_TO_COPY as columns.
var (
	policyCheckCopyFields = []string{"check_type", "warning_threshold", "error_threshold", "alert_severity", "name", "run_interval", "disk", "fails_b4_alert", "ip", "script_id", "script_args", "success_return_codes", "info_return_codes", "warning_return_codes", "timeout", "svc_name", "svc_display_name", "svc_policy_mode", "pass_if_start_pending", "pass_if_svc_not_exist", "restart_if_stopped", "log_name", "event_id", "event_id_is_wildcard", "event_type", "event_source", "event_message", "fail_when", "search_last_days", "number_of_events_b4_alert", "email_alert", "text_alert", "dashboard_alert"}
	policyTaskCopyFields  = []string{"alert_severity", "email_alert", "text_alert", "dashboard_alert", "name", "actions", "run_time_bit_weekdays", "run_time_date", "expire_date", "daily_interval", "weekly_interval", "task_type", "enabled", "remove_if_not_scheduled", "run_asap_after_missed", "custom_field_id", "collector_all_output", "monthly_days_of_month", "monthly_months_of_year", "monthly_weeks_of_month", "task_repetition_duration", "task_repetition_interval", "stop_task_at_duration_end", "random_task_delay", "task_instance_policy", "continue_on_error", "task_supported_platforms"}
	checkModel            = auditedM2MModel{table: "checks_check", object: "check", label: "Check", renames: []string{"agent", "policy", "script"}, defaults: map[string]any{
		"overridden_by_policy": false, "name": nil, "check_type": "diskspace", "email_alert": false, "text_alert": false, "dashboard_alert": false,
		"fails_b4_alert": 1, "run_interval": 0, "alert_severity": "warning", "error_threshold": 0, "warning_threshold": 0, "disk": nil, "ip": nil,
		"script_args": []any{}, "env_vars": []any{}, "info_return_codes": []any{}, "warning_return_codes": []any{}, "success_return_codes": []any{},
		"timeout": nil, "svc_name": nil, "svc_display_name": nil, "pass_if_start_pending": nil, "pass_if_svc_not_exist": false, "restart_if_stopped": nil,
		"svc_policy_mode": nil, "log_name": nil, "event_id": nil, "event_id_is_wildcard": false, "event_type": nil, "event_source": nil, "event_message": nil,
		"fail_when": nil, "search_last_days": nil, "number_of_events_b4_alert": 1, "managed_by_policy": false, "agent_id": nil, "policy_id": nil, "script_id": nil,
	}}
	taskModel = auditedM2MModel{table: "autotasks_automatedtask", object: "automatedtask", label: "AutomatedTask", renames: []string{"agent", "policy", "custom_field", "assigned_check"}, defaults: map[string]any{
		"actions": []any{}, "name": "", "collector_all_output": false, "enabled": true, "continue_on_error": true, "alert_severity": "info",
		"email_alert": false, "text_alert": false, "dashboard_alert": false, "task_type": "manual", "win_task_name": "", "run_time_date": nil, "expire_date": nil,
		"daily_interval": nil, "run_time_bit_weekdays": nil, "weekly_interval": nil, "run_time_minute": nil, "monthly_days_of_month": nil,
		"monthly_months_of_year": nil, "monthly_weeks_of_month": nil, "task_repetition_duration": nil, "task_repetition_interval": nil,
		"stop_task_at_duration_end": false, "random_task_delay": nil, "remove_if_not_scheduled": false, "run_asap_after_missed": false,
		"task_instance_policy": 1, "task_supported_platforms": []any{"windows"}, "managed_by_policy": false, "agent_id": nil, "policy_id": nil,
		"custom_field_id": nil, "assigned_check_id": nil,
	}}
)

// copyPolicyItems is the copyId branch: Check.create_policy_check for every
// source check (with its assigned tasks), then create_policy_task for the
// unassigned tasks. Each model write audits like the Django save sequence.
func (s *Server) copyPolicyItems(tx *gorm.DB, c fiber.Ctx, source, policy int64, policyName string) error {
	var checks, tasks []int64
	if err := tx.Table("checks_check").Where("policy_id = ?", source).Order("id").Pluck("id", &checks).Error; err != nil {
		return err
	}
	if err := tx.Table("autotasks_automatedtask").Where("policy_id = ? AND assigned_check_id IS NULL", source).Order("id").Pluck("id", &tasks).Error; err != nil {
		return err
	}
	checkLabel := func(row map[string]any) (string, error) {
		var script *string
		if row["script_id"] != nil {
			var name string
			if err := tx.Table("scripts_script").Select("name").Where("id = ?", row["script_id"]).Scan(&name).Error; err != nil {
				return "", err
			}
			script = &name
		}
		desc, err := checkDescription(row, script)
		return policyName + " - " + desc, err
	}
	for _, src := range checks {
		row, err := readRow(tx, "checks_check", src, false)
		if err != nil {
			return err
		}
		_, err = copyPolicyRow(tx, c, checkModel, map[string]any{"policy_id": policy}, row, policyCheckCopyFields, checkLabel, func(id int64) error {
			var assigned []int64
			if err := tx.Table("autotasks_automatedtask").Where("assigned_check_id = ?", src).Order("id").Pluck("id", &assigned).Error; err != nil {
				return err
			}
			for _, task := range assigned {
				if err := copyPolicyTask(tx, c, task, policy, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, task := range tasks {
		if err := copyPolicyTask(tx, c, task, policy, nil); err != nil {
			return err
		}
	}
	var patterns []string
	if len(checks) > 0 {
		patterns = append(patterns, "site_*_checks", "agent_*_checks")
	}
	if len(tasks) > 0 || len(checks) > 0 {
		patterns = append(patterns, "site_*_tasks", "agent_*_tasks")
	}
	if len(patterns) == 0 {
		return nil
	}
	return s.deleteDjangoCache(c.Context(), patterns...)
}

func copyPolicyTask(tx *gorm.DB, c fiber.Ctx, src, policy int64, check any) error {
	row, err := readRow(tx, "autotasks_automatedtask", src, false)
	if err != nil {
		return err
	}
	name, err := newPolicyTaskName()
	if err != nil {
		return err
	}
	initial := map[string]any{"policy_id": policy, "assigned_check_id": check, "win_task_name": name}
	_, err = copyPolicyRow(tx, c, taskModel, initial, row, policyTaskCopyFields, func(r map[string]any) (string, error) { return fmt.Sprint(r["name"]), nil }, nil)
	return err
}

// copyPolicyRow is Model.objects.create(**initial) (an "add" audit of the
// defaults), an optional hook, then copying fields and save() (a "modify" audit).
func copyPolicyRow(tx *gorm.DB, c fiber.Ctx, m auditedM2MModel, initial, source map[string]any, fields []string, label func(map[string]any) (string, error), created func(int64) error) (int64, error) {
	id, _, _, err := m.save(tx, c, "GetAddPolicies", 0, initial, nil, label)
	if err != nil {
		return 0, err
	}
	if created != nil {
		if err := created(id); err != nil {
			return 0, err
		}
	}
	before, err := readRow(tx, m.table, id, true)
	if err != nil {
		return 0, err
	}
	after := maps.Clone(before)
	for _, field := range fields {
		after[field] = source[field]
	}
	normalizeTaskDates(before)
	normalizeTaskDates(after)
	name, err := label(after)
	if err != nil {
		return 0, err
	}
	if old, current := m.project(before, nil), m.project(after, nil); !jsonEqual(old, current) {
		if err := coreAudit(tx, c, "GetAddPolicies", "modify", m.object, name, nil, old, current, nil); err != nil {
			return 0, err
		}
	}
	after["modified_time"] = time.Now().UTC().Truncate(time.Microsecond)
	if _, err := m.write(tx, id, after); err != nil {
		return 0, err
	}
	return id, nil
}

// normalizeTaskDates formats to_jsonb timestamps like DRF DateTimeField.
func normalizeTaskDates(row map[string]any) {
	for _, field := range []string{"run_time_date", "expire_date"} {
		if text, ok := row[field].(string); ok {
			if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
				row[field] = *datetime(&parsed)
			}
		}
	}
}

// newPolicyTaskName is autotasks.models.generate_task_name (copy semantics).
func newPolicyTaskName() (string, error) {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	suffix := make([]byte, 35)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	for i := range suffix {
		suffix[i] = letters[int(suffix[i])%len(letters)]
	}
	return "TacticalRMM_" + string(suffix), nil
}
