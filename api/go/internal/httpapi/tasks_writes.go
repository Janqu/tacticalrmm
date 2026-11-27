package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Native POST/PUT/DELETE for automated tasks (autotasks/views.py
// GetAddAutoTasks and GetEditDeleteAutoTask). Remote Windows work is never sent
// inline: the request commits TaskResult state that the durable
// sync-windows-tasks job reconciles (initial/notsynced/pendingdeletion).

func (s *Server) registerTaskWrites(app *fiber.App) {
	manage := require("can_manage_autotasks")
	pk := ":pk<regex(^[0-9]+$)>"
	app.Get("/tasks/:pk<regex(^[0-9]+$)>/remediation/", s.authenticate, requireRead("can_list_autotasks", "can_manage_autotasks"), s.readRemediationHistory)
	app.Post("/tasks/", s.authenticate, manage, s.addTask)
	// Like checks, GetAddAutoTasks.post does not accept the policy URL kwarg.
	app.Post("/automation/policies/"+pk+"/tasks/", s.authenticate, manage, djangoAliasPostError)
	app.Put("/tasks/"+pk+"/", s.authenticate, manage, s.editTask)
	app.Delete("/tasks/"+pk+"/", s.authenticate, manage, s.deleteTask)
}

var taskColumns = []string{"remediation_max_24h", "remediation_cooldown_minutes", "remediation_start_hour", "remediation_end_hour", "agent", "policy", "custom_field", "actions", "assigned_check", "name", "collector_all_output", "enabled",
	"continue_on_error", "alert_severity", "email_alert", "text_alert", "dashboard_alert", "task_type", "win_task_name", "run_time_date",
	"expire_date", "daily_interval", "run_time_bit_weekdays", "weekly_interval", "run_time_minute", "monthly_days_of_month",
	"monthly_months_of_year", "monthly_weeks_of_month", "task_repetition_duration", "task_repetition_interval", "stop_task_at_duration_end",
	"random_task_delay", "remove_if_not_scheduled", "run_asap_after_missed", "task_instance_policy", "task_supported_platforms",
	"managed_by_policy", "created_by", "modified_by"}

// FIELDS_TRIGGER_TASK_UPDATE_AGENT
var taskSyncFields = []string{"run_time_bit_weekdays", "run_time_date", "expire_date", "daily_interval", "weekly_interval", "enabled",
	"remove_if_not_scheduled", "run_asap_after_missed", "monthly_days_of_month", "monthly_months_of_year", "monthly_weeks_of_month",
	"task_repetition_duration", "task_repetition_interval", "stop_task_at_duration_end", "random_task_delay", "task_instance_policy"}

var taskRelations = map[string]string{"agent": "agents_agent", "policy": "automation_policy", "custom_field": "core_customfield", "assigned_check": "checks_check"}

func taskDefaults() map[string]any {
	return map[string]any{"remediation_max_24h": 1, "remediation_cooldown_minutes": 30, "remediation_start_hour": 0, "remediation_end_hour": 24, "id": nil, "agent": nil, "policy": nil, "custom_field": nil, "actions": []any{}, "assigned_check": nil, "name": "",
		"collector_all_output": false, "enabled": true, "continue_on_error": true, "alert_severity": "info", "email_alert": false,
		"text_alert": false, "dashboard_alert": false, "task_type": "manual", "win_task_name": nil, "run_time_date": nil, "expire_date": nil,
		"daily_interval": nil, "run_time_bit_weekdays": nil, "weekly_interval": nil, "run_time_minute": nil, "monthly_days_of_month": nil,
		"monthly_months_of_year": nil, "monthly_weeks_of_month": nil, "task_repetition_duration": nil, "task_repetition_interval": nil,
		"stop_task_at_duration_end": false, "random_task_delay": nil, "remove_if_not_scheduled": false, "run_asap_after_missed": false,
		"task_instance_policy": 1, "task_supported_platforms": []any{"windows"}, "managed_by_policy": false,
		"created_by": nil, "created_time": nil, "modified_by": nil, "modified_time": nil}
}

func dateTimeSpec(null bool) parser {
	return func(raw json.RawMessage) (any, any) {
		if jsonType(raw) == "NoneType" {
			if null {
				return nil, nil
			}
			return nil, []string{"This field may not be null."}
		}
		value, msgs := datetimeField(raw)
		if len(msgs) > 0 {
			return nil, msgs
		}
		return *datetime(value), nil // DRF representation, as stored in the audit
	}
}

func anyJSON(raw json.RawMessage) (any, any) {
	if jsonType(raw) == "NoneType" {
		return nil, []string{"This field may not be null."}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, []string{"Value must be valid JSON."}
	}
	return value, nil
}

func taskParsers() map[string]parser {
	char := func(max int) parser { return charSpec(max, true, true) }
	return map[string]parser{
		"remediation_max_24h": drfInt(false, 1, 100), "remediation_cooldown_minutes": drfInt(false, 0, 1440), "remediation_start_hour": drfInt(false, 0, 23), "remediation_end_hour": drfInt(false, 1, 24),
		"actions": anyJSON, "name": charSpec(255, false, false), "win_task_name": charSpec(255, false, true),
		"collector_all_output": nonNullBool, "enabled": nonNullBool, "continue_on_error": nonNullBool,
		"email_alert": nonNullBool, "text_alert": nonNullBool, "dashboard_alert": nonNullBool,
		"stop_task_at_duration_end": nonNullBool, "remove_if_not_scheduled": nonNullBool, "run_asap_after_missed": nonNullBool,
		"managed_by_policy": nonNullBool,
		"alert_severity":    drfChoice(false, false, "info", "warning", "error"),
		"task_type":         drfChoice(false, false, "daily", "weekly", "monthly", "monthlydow", "checkfailure", "manual", "runonce", "onboarding", "scheduled"),
		"run_time_date":     dateTimeSpec(false), "expire_date": dateTimeSpec(true),
		"daily_interval": drfInt(true, 1, 255), "weekly_interval": drfInt(true, 1, 52),
		"run_time_bit_weekdays": drfInt(true, -2147483648, 2147483647), "run_time_minute": char(5),
		"monthly_days_of_month": drfInt(true, 0, math.MaxInt64), "monthly_months_of_year": drfInt(true, 0, 2147483647),
		"monthly_weeks_of_month":   drfInt(true, 0, 32767),
		"task_repetition_duration": char(10), "task_repetition_interval": char(10), "random_task_delay": char(10),
		"task_instance_policy":     drfInt(false, 0, 32767),
		"task_supported_platforms": drfList(drfChoice(false, false, "windows", "linux", "darwin", "freebsd"), false, false),
		"created_by":               char(255), "modified_by": char(255),
	}
}

// validateTaskActions is TaskSerializer.validate_actions with Python's
// iteration and `in` semantics; pythonError means Django raised a TypeError.
func validateTaskActions(raw json.RawMessage, value any) (string, error) {
	const noType = "Each action must have a type field of either 'script' or 'cmd'"
	if !pyTruthy(value) {
		return "There must be at least one action configured", nil
	}
	var items []any
	switch v := value.(type) {
	case []any:
		items = v
	case string:
		return noType, nil // a single character never contains "type"
	case map[string]any:
		// Iterating a dict yields its first key: `"type" in key`, then key["type"].
		decoder := json.NewDecoder(bytes.NewReader(raw))
		if _, err := decoder.Token(); err != nil {
			return "", err
		}
		key, err := decoder.Token()
		if err != nil {
			return "", err
		}
		if strings.Contains(key.(string), "type") {
			return "", pythonError
		}
		return noType, nil
	default:
		return "", pythonError
	}
	for _, item := range items {
		var action map[string]any
		switch v := item.(type) {
		case map[string]any:
			action = v
		case string:
			if !strings.Contains(v, "type") {
				return noType, nil
			}
			return "", pythonError
		case []any:
			for _, element := range v {
				if element == "type" {
					return "", pythonError
				}
			}
			return noType, nil
		default:
			return "", pythonError
		}
		kind, ok := action["type"]
		if !ok {
			return noType, nil
		}
		has := func(key string) bool { _, ok := action[key]; return ok }
		switch kind {
		case "script":
			if !has("script") {
				return "A script action type must have a 'script' field with primary key of script", nil
			}
			if !has("script_args") {
				return "A script action type must have a 'script_args' field with an array of arguments", nil
			}
			if !has("timeout") {
				return "A script action type must have a 'timeout' field", nil
			}
		case "cmd":
			if !has("command") {
				return "A command action type must have a 'command' field", nil
			}
			if !has("timeout") {
				return "A command action type must have a 'timeout' field", nil
			}
		}
	}
	return "", nil
}

// validateTaskInput is field validation plus validate_actions and the
// win_task_name UniqueValidator; it returns DRF field errors.
func validateTaskInput(tx *gorm.DB, input map[string]json.RawMessage, create bool, id int64) (map[string]any, nestedValidation, error) {
	values, problems, err := validateSerializer(tx, input, taskParsers(), taskRelations)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := input["name"]; create && !ok {
		problems["name"] = []string{"This field is required."}
	}
	if actions, ok := values["actions"]; ok {
		message, err := validateTaskActions(input["actions"], actions)
		if err != nil {
			return nil, nil, err
		}
		if message != "" {
			problems["actions"] = []string{message}
			delete(values, "actions")
		}
	}
	if name, ok := values["win_task_name"]; ok {
		var n int64
		if err := tx.Table("autotasks_automatedtask").Where("win_task_name = ? AND id <> ?", name, id).Count(&n).Error; err != nil {
			return nil, nil, err
		}
		if n > 0 {
			problems["win_task_name"] = []string{"automated task with this win task name already exists."}
		}
	}
	return values, problems, nil
}

// validateTaskObject is TaskSerializer.validate.
func validateTaskObject(values map[string]any, update bool, now time.Time) error {
	if _, ok := values["task_type"]; update && !ok {
		for _, field := range []string{"run_time_date", "expire_date", "daily_interval", "weekly_interval", "run_time_bit_weekdays",
			"monthly_months_of_year", "monthly_days_of_month", "monthly_weeks_of_month", "assigned_check"} {
			delete(values, field)
		}
		return nil
	}
	invalid := func(msg string) error { return validationError{"non_field_errors": {msg}} }
	if text, ok := values["expire_date"].(string); ok {
		expires, err := time.Parse(time.RFC3339Nano, text)
		if err != nil {
			return err
		}
		if now.After(expires) {
			return invalid("Expires date/time is in the past")
		}
	}
	kind, ok := values["task_type"].(string)
	if !ok {
		return pythonError // KeyError
	}
	switch kind {
	case "runonce", "daily", "weekly", "monthly", "monthlydow":
		if _, ok := values["run_time_date"]; !ok {
			return pythonError // a present run_time_date is never null, hence truthy
		}
	}
	required := map[string][]string{"daily": {"daily_interval"}, "weekly": {"weekly_interval", "run_time_bit_weekdays"},
		"monthly": {"monthly_months_of_year", "monthly_days_of_month"}, "monthlydow": {"monthly_months_of_year", "monthly_weeks_of_month", "run_time_bit_weekdays"},
		"checkfailure": {"assigned_check"}}
	for _, field := range required[kind] {
		if !valueTruthy(values[field]) && !(field == "assigned_check" && values[field] != nil) {
			return invalid(field + " is required for task_type '" + kind + "'")
		}
	}
	return nil
}

func taskProjection(row map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(row))
	for k, v := range row {
		out[k] = v
	}
	renameAlertFields(out, "agent", "policy", "custom_field", "assigned_check")
	return out, taskDateFields(out, "run_time_date", "expire_date")
}

func readTaskForWrite(tx *gorm.DB, id int64) (map[string]any, error) {
	row, err := readRow(tx, "autotasks_automatedtask", id, true)
	if err != nil {
		return nil, lookupError(err, "AutomatedTask")
	}
	return taskProjection(row)
}

func taskPayload(task map[string]any) (string, error) {
	row := map[string]any{}
	for k, v := range task {
		row[k] = v
	}
	for _, field := range []string{"agent", "policy", "custom_field", "assigned_check"} {
		row[field+"_id"] = row[field]
		delete(row, field)
	}
	payload, err := json.Marshal(row)
	return string(payload), err
}

func taskDBColumns(extra ...string) []string {
	out := []string{}
	for _, column := range taskColumns {
		if _, ok := taskRelations[column]; ok {
			column += "_id"
		}
		out = append(out, column)
	}
	return append(out, extra...)
}

func generateTaskName() (string, error) {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	name := []byte("TacticalRMM_")
	for range 35 {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			return "", err
		}
		name = append(name, letters[n.Int64()])
	}
	return string(name), nil
}

func taskCachePatterns(task map[string]any) []string {
	if task["policy"] != nil {
		return []string{":1:site_*_tasks", ":1:agent_*_tasks"}
	}
	return nil
}

func (s *Server) addTask(c fiber.Ctx) error {
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		input, err := requestObject(c)
		if err != nil {
			return err
		}
		if raw, ok := input["agent"]; ok {
			pk, version, err := s.lookupRequestAgent(tx, c, raw)
			if err != nil {
				return err
			}
			kind, ok := input["task_type"]
			if !ok {
				return pythonError
			}
			if string(bytes.TrimSpace(kind)) == `"onboarding"` {
				supported, valid := versionAtLeast(version, []int64{2, 6, 0})
				if !valid {
					return pythonError // packaging.version.InvalidVersion
				}
				if !supported {
					return notifyError("Onboarding tasks require agent >= 2.6.0")
				}
			}
			input["agent"] = json.RawMessage(strconv.FormatInt(pk, 10))
		}
		values, problems, err := validateTaskInput(tx, input, true, 0)
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return problems
		}
		if err := validateTaskObject(values, false, time.Now()); err != nil {
			return err
		}
		task := taskDefaults()
		for k, v := range values {
			task[k] = v
		}
		if task["win_task_name"] == nil {
			if task["win_task_name"], err = generateTaskName(); err != nil {
				return err
			}
		}
		if err := s.clearCachePatterns(c.Context(), taskCachePatterns(task)...); err != nil {
			return err
		}
		name, _ := task["name"].(string)
		if err := coreAudit(tx, c, "GetAddAutoTasks", "add", "automatedtask", name, nil, nil, task, nil); err != nil {
			return err
		}
		stampAudit(task, principal(c).User.Username, time.Now().UTC(), true)
		payload, err := taskPayload(task)
		if err != nil {
			return err
		}
		names := strings.Join(taskDBColumns("created_time", "modified_time"), ",")
		var id int64
		if err := tx.Raw("INSERT INTO autotasks_automatedtask ("+names+") SELECT "+names+" FROM jsonb_populate_record(NULL::autotasks_automatedtask, ?::jsonb) RETURNING id", payload).Scan(&id).Error; err != nil {
			return err
		}
		if task["agent"] != nil {
			// create_win_task_schedule: POSIX results are synced at once; Windows
			// stays initial until sync-windows-tasks installs it on the agent.
			if err := tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status)
 SELECT a.id,?,'0.0000','pending',CASE WHEN a.plat IN ('linux','darwin') THEN 'synced' ELSE 'initial' END FROM agents_agent a WHERE a.id=?
 ON CONFLICT(agent_id,task_id) DO NOTHING`, id, task["agent"]).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		var message notifyError
		if errors.As(err, &message) {
			return c.Status(400).JSON(string(message))
		}
		return coreError(c, err)
	}
	return c.JSON("The task has been created. It will show up on the agent on next checkin")
}

func (s *Server) editTask(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readTaskForWrite(tx, id)
		if err != nil {
			return err
		}
		if err := s.hasPermOnAgentPK(tx, c, before["agent"]); err != nil {
			return err
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		values, problems, err := validateTaskInput(tx, input, false, id)
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return problems
		}
		if err := validateTaskObject(values, true, time.Now()); err != nil {
			return err
		}
		after := map[string]any{}
		for k, v := range before {
			after[k] = v
		}
		for k, v := range values {
			after[k] = v
		}
		// Safer than Django: an edit cannot move a task to an agent outside scope.
		if !jsonEqual(before["agent"], after["agent"]) {
			if err := s.hasPermOnAgentPK(tx, c, after["agent"]); err != nil {
				return err
			}
		}
		// AutomatedTask.save clears policy caches before auditing.
		if err := s.clearCachePatterns(c.Context(), taskCachePatterns(after)...); err != nil {
			return err
		}
		if !jsonEqual(before, after) {
			name, _ := after["name"].(string)
			if err := coreAudit(tx, c, "GetEditDeleteAutoTask", "modify", "automatedtask", name, &id, before, after, nil); err != nil {
				return err
			}
		}
		stampAudit(after, principal(c).User.Username, time.Now().UTC(), false)
		payload, err := taskPayload(after)
		if err != nil {
			return err
		}
		columns := taskDBColumns("modified_time")
		sets := make([]string, len(columns))
		for i, column := range columns {
			sets[i] = column + " = data." + column
		}
		if err := tx.Exec("UPDATE autotasks_automatedtask SET "+strings.Join(sets, ",")+" FROM jsonb_populate_record(NULL::autotasks_automatedtask, ?::jsonb) data WHERE autotasks_automatedtask.id = ?", payload, id).Error; err != nil {
			return err
		}
		for _, field := range taskSyncFields {
			if jsonEqual(before[field], after[field]) {
				continue
			}
			// AutomatedTask.save: rearm Windows results for sync-windows-tasks.
			// Go-only in-flight/uncertain claims and pending deletions are kept;
			// the sync job detects config changes on in-flight claims itself.
			query := tx.Table("autotasks_taskresult r").
				Where("r.agent_id IN (SELECT id FROM agents_agent WHERE plat = 'windows')").
				Where("r.sync_status NOT IN ('syncing','syncuncertain','pendingdeletion')")
			if after["policy"] != nil {
				query = query.Where("r.sync_status <> 'initial' AND r.task_id IN (SELECT id FROM autotasks_automatedtask WHERE policy_id = ?)", after["policy"])
			} else {
				query = query.Where("r.task_id = ? AND r.agent_id = ?", id, after["agent"])
			}
			if err := query.Update("sync_status", "notsynced").Error; err != nil {
				return err
			}
			break
		}
		return nil
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON("The task was updated")
}

// deleteTaskRows is Django's collector for an AutomatedTask: alerts and
// results cascade; dispatch/sync claims cascade in PostgreSQL.
func deleteTaskRows(tx *gorm.DB, id int64) error {
	var alerts []int64
	if err := tx.Raw("SELECT id FROM alerts_alert WHERE assigned_task_id = ? ORDER BY id FOR UPDATE", id).Scan(&alerts).Error; err != nil {
		return err
	}
	if _, err := database.DeleteAlerts(tx, alerts); err != nil {
		return err
	}
	if err := tx.Exec("DELETE FROM autotasks_taskresult WHERE task_id = ?", id).Error; err != nil {
		return err
	}
	return tx.Exec("DELETE FROM autotasks_automatedtask WHERE id = ?", id).Error
}

func (s *Server) deleteTask(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var name string
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readTaskForWrite(tx, id)
		if err != nil {
			return err
		}
		if err := s.hasPermOnAgentPK(tx, c, before["agent"]); err != nil {
			return err
		}
		name, _ = before["name"].(string)
		if before["agent"] != nil {
			// delete_win_task_schedule runs in Celery without a request user, so
			// Django writes no audit entry for agent-task removal.
			var plat string
			if err := tx.Table("agents_agent").Where("id = ?", before["agent"]).Pluck("plat", &plat).Error; err != nil {
				return err
			}
			if plat == "linux" || plat == "darwin" {
				return deleteTaskRows(tx, id)
			}
			// Windows: sync-windows-tasks sends delschedtask by the task's own
			// win_task_name and deletes the row after the agent acknowledges.
			return tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status)
 VALUES(?,?,'0.0000','pending','pendingdeletion')
 ON CONFLICT(agent_id,task_id) DO UPDATE SET sync_status='pendingdeletion'`, before["agent"], id).Error
		}
		if err := s.clearCachePatterns(c.Context(), taskCachePatterns(before)...); err != nil {
			return err
		}
		if err := deleteTaskRows(tx, id); err != nil {
			return err
		}
		// Django queues remove_orphaned_win_tasks after policy-task deletes.
		// Fleet sweep: scheduled-jobs --job remove-orphaned-tasks (or UI maintenance).
		before["id"] = nil
		return coreAudit(tx, c, "GetEditDeleteAutoTask", "delete", "automatedtask", name, &id, before, nil, nil)
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(name + " will be deleted shortly")
}
