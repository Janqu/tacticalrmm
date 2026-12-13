package httpapi

// Native EE report data sources: ee/reporting/utils.py build_queryset, which runs
// getattr(queryset, op)(**values) on Django models. This port translates the
// documented operations to parameterized SQL instead. Deliberate deviations
// (user decision 2026-10-03): every source is filtered by the requesting user's
// client/site scope, secret columns are not selectable, AuditLog/DebugLog need
// their view permission, and Python @property fields are rejected.

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"gorm.io/gorm"
)

// Column kinds: "" scalar, "t" timestamptz, "a" array, "j" jsonb.
type eeDSLModel struct {
	name, table, scope, perm string
	columns                  map[string]string
	order                    []string
	relations                map[string]eeDSLRelation
}

type eeDSLRelation struct{ column, model string }

// Allowlists come from migrations/000_initial.sql. Columns added later are not
// exposed until reviewed here. Removed as secrets: GlobalKVStore.value,
// Check.env_vars, AutomatedTask.actions (script env vars).
var eeDSLModels = func() map[string]*eeDSLModel {
	audit := "created_by created_time:t modified_by modified_time:t "
	custom := "string_value bool_value multiple_value:a"
	specs := []struct{ name, table, scope, perm, columns, relations string }{
		{"Agent", "agents_agent", "agent", "", "id " + audit + "version operating_system plat goarch hostname agent_id last_seen:t services:j public_ip total_ram disks:j boot_time logged_in_username last_logged_in_user monitoring_type description mesh_node_id overdue_email_alert overdue_text_alert overdue_dashboard_alert offline_time overdue_time check_interval needs_reboot choco_installed wmi_detail:j patches_last_installed:t time_zone maintenance_mode block_policy_inheritance alert_template_id site_id policy_id default_shell default_shell_custom", "site:Site policy:Policy"},
		{"Note", "agents_note", "agent_fk", "", "id agent_id user_id note entry_time:t", "agent:Agent"},
		{"AgentCustomField", "agents_agentcustomfield", "agent_fk", "", "id agent_id field_id " + custom, "agent:Agent"},
		{"AgentHistory", "agents_agenthistory", "agent_fk", "", "id agent_id time:t type command username results script_id script_results:j custom_field_id collector_all_output save_to_agent_note", "agent:Agent"},
		{"Alert", "alerts_alert", "alert", "", "id agent_id assigned_check_id assigned_task_id alert_type message alert_time:t snoozed snooze_until:t resolved resolved_on:t severity email_sent:t resolved_email_sent:t sms_sent:t resolved_sms_sent:t hidden action_run:t action_stdout action_stderr action_retcode action_execution_time resolved_action_run:t resolved_action_stdout resolved_action_stderr resolved_action_retcode resolved_action_execution_time", "agent:Agent assigned_check:Check assigned_task:AutomatedTask"},
		{"Policy", "automation_policy", "", "", "id " + audit + "name desc active enforced alert_template_id", ""},
		{"AutomatedTask", "autotasks_automatedtask", "agent_fk_null", "", "id " + audit + "agent_id policy_id custom_field_id assigned_check_id name collector_all_output enabled continue_on_error alert_severity email_alert text_alert dashboard_alert task_type win_task_name run_time_date:t expire_date:t daily_interval run_time_bit_weekdays weekly_interval run_time_minute monthly_days_of_month monthly_months_of_year monthly_weeks_of_month task_repetition_duration task_repetition_interval stop_task_at_duration_end random_task_delay remove_if_not_scheduled run_asap_after_missed task_instance_policy task_supported_platforms:a", "agent:Agent policy:Policy assigned_check:Check"},
		{"TaskResult", "autotasks_taskresult", "agent_fk", "", "id agent_id task_id retcode stdout stderr execution_time last_run:t status sync_status locked_at:t run_status", "agent:Agent task:AutomatedTask"},
		{"Check", "checks_check", "agent_fk_null", "", "id " + audit + "agent_id policy_id overridden_by_policy name check_type email_alert text_alert dashboard_alert fails_b4_alert run_interval alert_severity error_threshold warning_threshold disk ip script_id script_args:a info_return_codes:a warning_return_codes:a success_return_codes:a timeout svc_name svc_display_name pass_if_start_pending pass_if_svc_not_exist restart_if_stopped svc_policy_mode log_name event_id event_id_is_wildcard event_type event_source event_message fail_when search_last_days number_of_events_b4_alert", "agent:Agent policy:Policy"},
		{"CheckResult", "checks_checkresult", "agent_fk", "", "id agent_id assigned_check_id status alert_severity more_info last_run:t fail_count outage_history:j extra_details:j stdout stderr retcode execution_time history:a", "agent:Agent assigned_check:Check"},
		{"CheckHistory", "checks_checkhistory", "agent_text", "", "id check_id agent_id x:t y results:j", "check:Check"},
		{"Client", "clients_client", "client", "", "id " + audit + "name block_policy_inheritance failing_checks:j workstation_policy_id server_policy_id alert_template_id", "workstation_policy:Policy server_policy:Policy"},
		{"ClientCustomField", "clients_clientcustomfield", "client_fk", "", "id client_id field_id " + custom, "client:Client"},
		{"Site", "clients_site", "site", "", "id " + audit + "client_id name block_policy_inheritance failing_checks:j workstation_policy_id server_policy_id alert_template_id", "client:Client workstation_policy:Policy server_policy:Policy"},
		{"SiteCustomField", "clients_sitecustomfield", "site_fk", "", "id site_id field_id " + custom, "site:Site"},
		{"GlobalKVStore", "core_globalkvstore", "", "", "id " + audit + "name", ""},
		{"AuditLog", "logs_auditlog", "auditlog", "can_view_auditlogs", "id username agent agent_id entry_time:t action object_type before_value:j after_value:j message debug_info:j", ""},
		{"DebugLog", "logs_debuglog", "agent_fk_null", "can_view_debuglogs", "id entry_time:t agent_id log_level log_type message", "agent:Agent"},
		{"PendingAction", "logs_pendingaction", "agent_fk", "", "id agent_id entry_time:t action_type status details:j", "agent:Agent"},
		{"ChocoSoftware", "software_chocosoftware", "", "", "id chocos:j added:t", ""},
		{"InstalledSoftware", "software_installedsoftware", "agent_fk", "", "id agent_id software:j", "agent:Agent"},
		{"WinUpdate", "winupdate_winupdate", "agent_fk", "", "id agent_id guid kb title installed downloaded description severity categories:a category_ids:a kb_article_ids:a more_info_urls:a support_url revision_number action result date_installed:t", "agent:Agent"},
		{"WinUpdatePolicy", "winupdate_winupdatepolicy", "agent_fk_null", "", "id " + audit + "agent_id policy_id critical important moderate low other run_time_hour run_time_frequency run_time_days:a run_time_day reboot_after_install reprocess_failed_inherit reprocess_failed reprocess_failed_times email_if_fail", "agent:Agent policy:Policy"},
	}
	models := map[string]*eeDSLModel{}
	for _, spec := range specs {
		m := &eeDSLModel{name: spec.name, table: spec.table, scope: spec.scope, perm: spec.perm, columns: map[string]string{}, relations: map[string]eeDSLRelation{}}
		for _, column := range strings.Fields(spec.columns) {
			name, kind, _ := strings.Cut(column, ":")
			m.columns[name] = kind
			m.order = append(m.order, name)
		}
		for _, relation := range strings.Fields(spec.relations) {
			name, target, _ := strings.Cut(relation, ":")
			m.relations[name] = eeDSLRelation{name + "_id", target}
		}
		models[strings.ToLower(spec.name)] = m
	}
	return models
}()

// eeDSLMaxRows bounds one data source; Django had no limit.
// ponytail: fixed cap, make it configurable if real reports need more.
const eeDSLMaxRows = 10000

var eeDSLOperations = []string{"only", "defer", "filter", "exclude", "limit", "get", "first", "all", "custom_fields", "properties", "json", "csv", "select_related", "prefetch_related", "aggregate", "annotate", "count", "values", "order_by", "meta"}

var eeDSLIdent = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

type eeDSLQuery struct {
	model   *eeDSLModel
	joins   []string
	aliases map[string]string
	args    []any
}

// resolve maps a Django field path (site__client__name) to an SQL column and its kind.
func (q *eeDSLQuery) resolve(path string) (string, string, error) {
	parts := strings.Split(path, "__")
	model, alias := q.model, "x"
	for i, part := range parts {
		if part == "pk" {
			part = "id"
		}
		if !eeDSLIdent.MatchString(part) {
			return "", "", fmt.Errorf("Invalid field name: %s", path)
		}
		if relation, ok := model.relations[part]; ok {
			if i == len(parts)-1 {
				return alias + "." + relation.column, "", nil
			}
			key := strings.Join(parts[:i+1], "__")
			next, ok := q.aliases[key]
			target := eeDSLModels[strings.ToLower(relation.model)]
			if !ok {
				next = fmt.Sprintf("j%d", len(q.aliases)+1)
				q.aliases[key] = next
				q.joins = append(q.joins, fmt.Sprintf("LEFT JOIN %s %s ON %s.id = %s.%s", target.table, next, next, alias, relation.column))
			}
			model, alias = target, next
			continue
		}
		kind, ok := model.columns[part]
		if !ok || i != len(parts)-1 {
			return "", "", fmt.Errorf("Cannot resolve keyword '%s' into field on %s.", part, model.name)
		}
		return alias + `."` + part + `"`, kind, nil
	}
	return "", "", fmt.Errorf("Invalid field name: %s", path)
}

var eeDSLLookups = []string{"exact", "iexact", "contains", "icontains", "in", "gt", "gte", "lt", "lte", "startswith", "istartswith", "endswith", "iendswith", "isnull", "range"}

func eeLikeEscape(value string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
}

// condition translates one filter keyword (field__lookup=value).
func (q *eeDSLQuery) condition(key string, value any) (string, error) {
	lookup := "exact"
	if i := strings.LastIndex(key, "__"); i >= 0 && slices.Contains(eeDSLLookups, key[i+2:]) {
		key, lookup = key[:i], key[i+2:]
	}
	column, kind, err := q.resolve(key)
	if err != nil {
		return "", err
	}
	if (kind == "a" || kind == "j") && lookup != "exact" && lookup != "isnull" {
		return "", fmt.Errorf("Lookup '%s' is not supported for %s.", lookup, key)
	}
	bind := func(v any) string { q.args = append(q.args, eeDSLArg(v)); return "?" }
	switch lookup {
	case "exact":
		if value == nil {
			return column + " IS NULL", nil
		}
		if kind == "j" {
			raw, _ := json.Marshal(eeToJSON(value))
			return column + " = " + bind(string(raw)) + "::jsonb", nil
		}
		return column + " = " + bind(value), nil
	case "iexact":
		return "UPPER(" + column + "::text) = UPPER(" + bind(eePyStr(value)) + ")", nil
	case "contains", "icontains", "startswith", "istartswith", "endswith", "iendswith":
		s := eeLikeEscape(eePyStr(value))
		switch strings.TrimPrefix(lookup, "i") {
		case "contains":
			s = "%" + s + "%"
		case "startswith":
			s += "%"
		default:
			s = "%" + s
		}
		if strings.HasPrefix(lookup, "i") {
			return "UPPER(" + column + "::text) LIKE UPPER(" + bind(s) + ")", nil
		}
		return column + "::text LIKE " + bind(s), nil
	case "in":
		items, ok := value.([]any)
		if !ok {
			return "", fmt.Errorf("%s__in requires a list.", key)
		}
		if len(items) == 0 {
			return "FALSE", nil
		}
		marks := make([]string, len(items))
		for i, item := range items {
			marks[i] = bind(item)
		}
		return column + " IN (" + strings.Join(marks, ", ") + ")", nil
	case "gt", "gte", "lt", "lte":
		op := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}[lookup]
		return column + " " + op + " " + bind(value), nil
	case "isnull":
		isNull, ok := value.(bool)
		if !ok {
			return "", fmt.Errorf("%s__isnull requires true or false.", key)
		}
		if isNull {
			return column + " IS NULL", nil
		}
		return column + " IS NOT NULL", nil
	case "range":
		items, ok := value.([]any)
		if !ok || len(items) != 2 {
			return "", fmt.Errorf("%s__range requires two values.", key)
		}
		return column + " BETWEEN " + bind(items[0]) + " AND " + bind(items[1]), nil
	}
	return "", fmt.Errorf("Unsupported lookup: %s", lookup)
}

func eeDSLArg(value any) any {
	if v, ok := value.(eeDatetime); ok {
		return v.t
	}
	return value
}

// conditions is filter(**kwargs): all keywords AND-ed, keys in YAML order.
func (q *eeDSLQuery) conditions(values any) (string, error) {
	mapping, ok := values.(*eeOrderedMap)
	if !ok {
		return "", errors.New("filter/exclude/get require a mapping of field lookups.")
	}
	parts := []string{}
	for _, key := range mapping.keys {
		part, err := q.condition(key, mapping.values[key])
		if err != nil {
			return "", err
		}
		parts = append(parts, "("+part+")")
	}
	if len(parts) == 0 {
		return "TRUE", nil
	}
	return strings.Join(parts, " AND "), nil
}

// eeDSLScope restricts the base rows to what the principal may see.
func eeDSLScope(db *gorm.DB, p *accounts.Principal, model *eeDSLModel) (string, []any, error) {
	if model.perm != "" && !p.Can(model.perm) {
		return "", nil, notifyError("You do not have permission to report on " + model.name + ".")
	}
	if p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser) {
		return "TRUE", nil, nil
	}
	agents := func(column string) *gorm.DB {
		return agentScopeFor(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id"), p).Select(column)
	}
	sites := func() *gorm.DB {
		return clientSiteScopeForPrincipal(db.Table("clients_site x"), p, false, false).Select("x.id")
	}
	clients := func() *gorm.DB {
		return clientSiteScopeForPrincipal(db.Table("clients_client x"), p, true, false).Select("x.id")
	}
	switch model.scope {
	case "":
		return "TRUE", nil, nil
	case "agent":
		return "x.id IN (?)", []any{agents("a.id")}, nil
	case "agent_fk":
		return "x.agent_id IN (?)", []any{agents("a.id")}, nil
	case "agent_fk_null":
		return "x.agent_id IS NULL OR x.agent_id IN (?)", []any{agents("a.id")}, nil
	case "agent_text":
		return "x.agent_id IS NULL OR x.agent_id IN (?)", []any{agents("a.agent_id")}, nil
	case "auditlog": // the audit log UI's scope
		logs := db.Table("logs_auditlog l").Joins("LEFT JOIN agents_agent a ON a.agent_id = l.agent_id LEFT JOIN clients_site s ON s.id = a.site_id")
		return "x.id IN (?)", []any{auditLogScopeFor(logs, p).Select("l.id")}, nil
	case "alert":
		// Agentless SNMP and backup alerts carry their site in an origin context, as in the alert UI.
		origins, err := restrictSNMPAlertOrigins(db, db.Table("alerts_alert al").Select("al.id"), "al.id", sites())
		if err != nil {
			return "", nil, err
		}
		return "(x.agent_id IN (?) OR (x.agent_id IS NULL AND x.assigned_check_id IS NULL AND x.assigned_task_id IS NULL)) AND x.id IN (?)", []any{agents("a.id"), origins}, nil
	case "client":
		return "x.id IN (?)", []any{clients()}, nil
	case "client_fk":
		return "x.client_id IN (?)", []any{clients()}, nil
	case "site":
		return "x.id IN (?)", []any{sites()}, nil
	case "site_fk":
		return "x.site_id IN (?)", []any{sites()}, nil
	}
	return "", nil, fmt.Errorf("unknown report scope %q", model.scope)
}

// eeDSLRun is build_queryset for one data source. limit is limit_query_results.
func eeDSLRun(db *gorm.DB, p *accounts.Principal, source *eeOrderedMap, limit int) (any, error) {
	if _, ok := source.values["model"]; !ok {
		return nil, notifyError("Model key must be present on data_source")
	}
	name, _ := source.values["model"].(string)
	model, ok := eeDSLModels[strings.ToLower(name)]
	if !ok {
		return nil, notifyError("Model lookup failed for " + name)
	}
	q := &eeDSLQuery{model: model, aliases: map[string]string{}}
	var where, order, columns, deferred, customFields []string
	var count, get, first, asJSON, asCSV bool
	var csvColumns *eeOrderedMap
	for _, op := range source.keys {
		value := source.values[op]
		if op == "model" {
			continue
		}
		if !slices.Contains(eeDSLOperations, op) {
			return nil, notifyError(fmt.Sprintf("DB operation: %s not allowed. Supported operations: %s", op, strings.Join(eeDSLOperations, ", ")))
		}
		switch op {
		case "meta", "all", "select_related", "prefetch_related":
		case "filter", "exclude", "get":
			if op == "get" {
				get = true
				if _, ok := value.(*eeOrderedMap); !ok {
					continue
				}
			}
			cond, err := q.conditions(value)
			if err != nil {
				return nil, notifyError(err.Error())
			}
			if op == "exclude" {
				cond = "NOT COALESCE((" + cond + "), FALSE)"
			}
			where = append(where, "("+cond+")")
		case "limit":
			n, ok := value.(int64)
			if !ok || n < 0 {
				return nil, notifyError("limit requires a non-negative integer.")
			}
			limit = int(min(n, eeDSLMaxRows))
		case "count":
			count = true
		case "first":
			first = true
		case "json":
			asJSON = true
		case "csv":
			asCSV = true
			csvColumns, _ = value.(*eeOrderedMap)
		case "only", "values":
			columns = eeDSLStrings(value)
		case "defer":
			deferred = eeDSLStrings(value)
		case "order_by":
			order = eeDSLStrings(value)
		case "custom_fields":
			customFields = eeDSLStrings(value)
		case "properties":
			return nil, notifyError("Model properties are not supported by the native report renderer; select database fields instead.")
		case "aggregate", "annotate":
			return nil, notifyError(op + " is not supported by the native report renderer.")
		}
	}
	scope, scopeArgs, err := eeDSLScope(db, p, model)
	if err != nil {
		return nil, err
	}
	// Output columns: only (minus defer, plus id) or every allowed column minus defer.
	if columns == nil {
		for _, column := range model.order {
			if !slices.Contains(deferred, column) {
				columns = append(columns, column)
			}
		}
	} else {
		columns = slices.DeleteFunc(slices.Clone(columns), func(c string) bool { return slices.Contains(deferred, c) })
		if !slices.Contains(columns, "id") {
			columns = append(columns, "id")
		}
	}
	selects, kinds := []string{}, map[string]string{}
	for _, column := range columns {
		expr, kind, err := q.resolve(column)
		if err != nil {
			return nil, notifyError(err.Error())
		}
		selects = append(selects, fmt.Sprintf(`%s AS "%s"`, expr, column))
		kinds[column] = kind
	}
	orders := []string{}
	for _, field := range order {
		expr, _, err := q.resolve(strings.TrimPrefix(field, "-"))
		if err != nil {
			return nil, notifyError(err.Error())
		}
		if strings.HasPrefix(field, "-") {
			expr += " DESC"
		}
		orders = append(orders, expr)
	}
	orders = append(orders, "x.id") // first() orders by pk; keeps output deterministic
	query := db.Table(model.table + " x")
	for _, join := range q.joins {
		query = query.Joins(join)
	}
	query = query.Where(scope, scopeArgs...)
	if len(where) > 0 {
		query = query.Where(strings.Join(where, " AND "), q.args...)
	}
	if count {
		var n int64
		err := query.Distinct("x.id").Count(&n).Error
		return n, err
	}
	switch {
	case get:
		query = query.Limit(2)
	case first:
		query = query.Limit(1)
	case limit > 0:
		query = query.Limit(limit)
	default:
		query = query.Limit(eeDSLMaxRows + 1)
	}
	inner := query.Select(strings.Join(selects, ", ")).Order(strings.Join(orders, ", "))
	var raws []string
	if err := db.Table("(?) r", inner).Select("to_jsonb(r)::text").Scan(&raws).Error; err != nil {
		return nil, err
	}
	if !get && !first && limit == 0 && len(raws) > eeDSLMaxRows {
		return nil, notifyError(fmt.Sprintf("%s data source returned more than %d rows; add a filter or limit.", model.name, eeDSLMaxRows))
	}
	if get && len(raws) != 1 {
		if len(raws) == 0 {
			return nil, notifyError(model.name + " matching query does not exist.")
		}
		return nil, notifyError("get() returned more than one " + model.name + ".")
	}
	rows := make([]*eeOrderedMap, 0, len(raws))
	for _, raw := range raws {
		row, err := eeDSLDecodeRow([]byte(raw), columns, kinds)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	if len(customFields) > 0 {
		if err := eeDSLCustomFields(db, model, rows, customFields); err != nil {
			return nil, err
		}
	}
	var result any = eeRowsList(rows)
	if get || first {
		if len(rows) == 0 {
			return nil, nil
		}
		result = rows[0]
	}
	switch {
	case asJSON:
		raw, err := json.Marshal(eeToJSON(result))
		return string(raw), err
	case asCSV:
		if len(rows) > 0 && (get || first) {
			rows = rows[:1]
		}
		return eeDSLCSV(rows, csvColumns)
	}
	return result, nil
}

func eeRowsList(rows []*eeOrderedMap) []any {
	out := make([]any, len(rows))
	for i, row := range rows {
		out[i] = row
	}
	return out
}

func eeDSLStrings(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func eeDSLDecodeRow(raw []byte, columns []string, kinds map[string]string) (*eeOrderedMap, error) {
	decoded, err := decodeRow(raw)
	if err != nil {
		return nil, err
	}
	row := newEEOrderedMap()
	for _, column := range columns {
		value := eeFromJSON(decoded[column])
		if s, ok := value.(string); ok && kinds[column] == "t" {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				value = eeDatetime{t: t.UTC()}
			}
		}
		row.set(column, value)
	}
	return row, nil
}

// eeFromJSON normalizes decoded JSON: json.Number becomes int64/float64 and
// objects become ordered maps (key order of the JSON text is not kept by Go).
func eeFromJSON(value any) any {
	switch v := value.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		f, _ := v.Float64()
		return f
	case float64:
		if v == float64(int64(v)) {
			return int64(v)
		}
	case []any:
		for i := range v {
			v[i] = eeFromJSON(v[i])
		}
	case map[string]any:
		m := newEEOrderedMap()
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			m.set(k, eeFromJSON(v[k]))
		}
		return m
	}
	return value
}

// eeDSLCustomFields is add_fields: row["custom_fields"][name] = value or default.
func eeDSLCustomFields(db *gorm.DB, model *eeDSLModel, rows []*eeOrderedMap, names []string) error {
	kind := strings.ToLower(model.name)
	table := map[string]string{"agent": "agents_agentcustomfield", "client": "clients_clientcustomfield", "site": "clients_sitecustomfield"}[kind]
	if table == "" || len(rows) == 0 {
		return nil
	}
	value := func(prefix string) string {
		return "CASE f.type WHEN 'multiple' THEN to_jsonb(" + prefix + ".multiple_value) WHEN 'checkbox' THEN to_jsonb(" + prefix + ".bool_value) ELSE to_jsonb(" + prefix + ".string_value) END"
	}
	var fields []struct {
		ID      int64
		Name    string
		Default string
	}
	if err := db.Table("core_customfield f").
		Select("f.id, f.name, (CASE f.type WHEN 'multiple' THEN to_jsonb(f.default_values_multiple) WHEN 'checkbox' THEN to_jsonb(f.default_value_bool) ELSE to_jsonb(f.default_value_string) END)::text AS default").
		Where("f.model = ? AND f.name IN ?", kind, names).Order("f.id").Scan(&fields).Error; err != nil {
		return err
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		if id, ok := row.values["id"].(int64); ok {
			ids = append(ids, id)
		}
	}
	var stored []struct {
		Owner, FieldID int64
		Value          string
	}
	if len(ids) > 0 && len(fields) > 0 {
		if err := db.Table(table+" v").Joins("JOIN core_customfield f ON f.id = v.field_id").
			Select("v."+kind+"_id AS owner, v.field_id, ("+value("v")+")::text AS value").
			Where("v."+kind+"_id IN ? AND f.name IN ?", ids, names).Scan(&stored).Error; err != nil {
			return err
		}
	}
	decode := func(raw string) any {
		var out any
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&out) != nil {
			return nil
		}
		return eeFromJSON(out)
	}
	for _, row := range rows {
		id, _ := row.values["id"].(int64)
		values := newEEOrderedMap()
		for _, field := range fields {
			v := decode(field.Default)
			for _, s := range stored {
				if s.Owner == id && s.FieldID == field.ID {
					v = decode(s.Value)
				}
			}
			values.set(field.Name, v)
		}
		row.set("custom_fields", values)
	}
	return nil
}

// eeDSLCSV is pandas DataFrame.to_csv(index=False) without the id column.
func eeDSLCSV(rows []*eeOrderedMap, rename *eeOrderedMap) (string, error) {
	var header []string
	if len(rows) > 0 {
		header = slices.DeleteFunc(slices.Clone(rows[0].keys), func(k string) bool { return k == "id" })
	}
	var buf strings.Builder
	w := csv.NewWriter(&buf)
	names := make([]string, len(header))
	for i, key := range header {
		names[i] = key
		if rename != nil {
			if to, ok := rename.values[key].(string); ok {
				names[i] = to
			}
		}
	}
	if err := w.Write(names); err != nil {
		return "", err
	}
	for _, row := range rows {
		record := make([]string, len(header))
		for i, key := range header {
			if v := row.values[key]; v != nil {
				record[i] = eePyStr(v)
				if _, text := v.(string); text {
					record[i] = csvFormulaSafe(record[i])
				}
			}
		}
		if err := w.Write(record); err != nil {
			return "", err
		}
	}
	w.Flush()
	return buf.String(), w.Error()
}

var csvFormulaStart = regexp.MustCompile(`^(?:[\s\x00-\x1f]*[=+@-]|[\t\r\n])`)

// csvFormulaSafe neutralizes spreadsheet formulas in text cells (agent data
// such as hostnames or software names) like csvContent in the web client;
// numbers stay untouched.
func csvFormulaSafe(text string) string {
	if csvFormulaStart.MatchString(text) {
		return "'" + text
	}
	return text
}
