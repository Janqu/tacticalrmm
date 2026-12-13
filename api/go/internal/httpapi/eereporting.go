package httpapi

// Native port of the EE reporting module (api/tacticalrmm/ee/reporting).
//
// Everything with plain data semantics is native: CRUD, import/export, shared
// templates, asset management, query schema and replay of stored history in
// html/plaintext. Template preview and variable analysis render natively
// (eereport_render.go, eereport_dsl.go). Still 501: PDF output (WeasyPrint),
// run/email of stored templates and schedules; Plotly charts are rejected.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const eeRenderUnavailable = "Report rendering (Jinja2 templates, data queries, charts and PDF) is not available in the native API."

// Overridable in tests; Django hard-codes the same repository.
var (
	eeTemplateRepo = "https://raw.githubusercontent.com/amidaware/reporting-templates/master/"
	eeHTTPClient   = &http.Client{}
)

var eeAssetURL = regexp.MustCompile(`asset://([0-9a-f]{8}-[0-9a-f]{4}-[0-5][0-9a-f]{3}-[089ab][0-9a-f]{3}-[0-9a-f]{12})`)

// ReportingPerms: GET needs view or manage, every other method manage.
func eeReportingPerms(c fiber.Ctx) error {
	p := principal(c)
	if (c.Method() == fiber.MethodGet && p.Can("can_view_reports")) || p.Can("can_manage_reports") {
		return c.Next()
	}
	return fiber.NewError(403, forbiddenMessage)
}

// GenerateReportPerms: view or manage regardless of method.
func eeGeneratePerms(c fiber.Ctx) error {
	p := principal(c)
	if p.Can("can_view_reports") || p.Can("can_manage_reports") {
		return c.Next()
	}
	return fiber.NewError(403, forbiddenMessage)
}

func drfEmpty(c fiber.Ctx) error { return c.Status(200).Type("json").Send(nil) }

func (s *Server) registerEEReporting(app *fiber.App) {
	s.eeRoutes(app, s.authenticate, s.optionalAuth)
}

func (s *Server) eeRoutes(app *fiber.App, auth, optionalAuth fiber.Handler) {
	read := []string{fiber.MethodGet, fiber.MethodHead}
	const pk = ":pk<regex(^[0-9]+$)>/"
	perms, gen := eeReportingPerms, eeGeneratePerms
	for _, m := range []*eeModel{eeTemplates, eeHTMLTemplates, eeDataQueries, eeSchedules} {
		base := "/reporting/" + m.route + "/"
		if m == eeTemplates {
			app.Add(read, base, auth, perms, s.eeListTemplates)
		} else {
			app.Add(read, base, auth, perms, s.eeList(m))
		}
		app.Post(base, auth, perms, s.eeCreate(m))
		app.Add(read, base+pk, auth, perms, s.eeGet(m))
		app.Put(base+pk, auth, perms, s.eeUpdate(m))
		app.Delete(base+pk, auth, perms, s.eeDelete(m))
	}
	app.Post("/reporting/templates/"+pk+"export/", auth, gen, s.eeExportTemplate)
	app.Post("/reporting/templates/import/", auth, perms, s.eeImportTemplate)
	app.Add(read, "/reporting/templates/shared/", auth, perms, s.eeSharedList)
	app.Post("/reporting/templates/shared/", auth, perms, s.eeSharedImport)
	app.Post("/reporting/templates/"+pk+"run/", auth, gen, s.eeRenderTemplate)
	app.Post("/reporting/templates/"+pk+"email/", auth, gen, s.eeRenderTemplate)
	app.Post("/reporting/templates/preview/", auth, perms, s.eePreview)
	app.Post("/reporting/templates/preview/analysis/", auth, gen, s.eeAnalysis)
	app.Post("/reporting/schedules/"+pk+"run/", auth, perms, s.eeRunSchedule)
	app.Add(read, "/reporting/history/", auth, perms, s.eeList(eeHistory))
	app.Delete("/reporting/history/"+pk, auth, perms, s.eeDelete(eeHistory))
	app.Post("/reporting/history/"+pk+"run/", auth, gen, s.eeRunHistory)
	s.eeAssetRoutes(app, auth, optionalAuth)
}

// ---- generic BaseAuditModel CRUD ----

type eeField struct {
	key, column string
	kind        byte // 's' scalar, 'a' varchar[] (JSON text), 'j' jsonb (raw)
	required    bool
	def         any
	parse       parser
	ref         string // related table for PrimaryKeyRelatedField
}

type eeModel struct {
	route, table, label, object, verbose string
	listView, detailView                 string
	fields                               []eeField
	unique                               bool
	sel                                  string // SELECT producing the serializer JSON of t
	times                                []string
	audit                                []string // ReportScheduleAuditSerializer fields; nil: serialize() is None
	str                                  func(row map[string]any) string
	client                               string // SQL for the row's client id; "" when not client scoped
}

var eeAuditTimes = []string{"created_time", "modified_time"}

func eeNameStr(row map[string]any) string { s, _ := row["name"].(string); return s }

func eeAuditFields() []eeField {
	return []eeField{{key: "created_by", parse: charSpec(255, true, true)}, {key: "modified_by", parse: charSpec(255, true, true)}}
}

var eeTemplates = &eeModel{
	route: "templates", table: "reporting_reporttemplate", label: "ReportTemplate", object: "reporttemplate", verbose: "report template",
	listView: "GetAddReportTemplate", detailView: "GetEditDeleteReportTemplate", unique: true, times: eeAuditTimes, str: eeNameStr,
	sel: `SELECT (to_jsonb(t) - 'template_html_id') || jsonb_build_object('template_html', t.template_html_id) FROM reporting_reporttemplate t`,
	fields: append(eeAuditFields(),
		eeField{key: "name", required: true, parse: charSpec(200, false, false)},
		eeField{key: "template_md", required: true, parse: charSpec(unlimited, false, false)},
		eeField{key: "template_css", parse: charSpec(unlimited, true, true)},
		eeField{key: "template_html", column: "template_html_id", parse: eeRelated(true), ref: "reporting_reporthtmltemplate"},
		eeField{key: "type", def: "markdown", parse: choiceSpec("markdown", "html", "plaintext")},
		eeField{key: "template_variables", def: "", parse: charSpec(unlimited, false, true)},
		eeField{key: "depends_on", kind: 'a', def: "[]", parse: eeCharList(20, true, false)},
	),
}

var eeHTMLTemplates = &eeModel{
	route: "htmltemplates", table: "reporting_reporthtmltemplate", label: "ReportHTMLTemplate", object: "reporthtmltemplate", verbose: "report html template",
	listView: "GetAddReportHTMLTemplate", detailView: "GetEditDeleteReportHTMLTemplate", unique: true, times: eeAuditTimes, str: eeNameStr,
	sel: `SELECT to_jsonb(t) FROM reporting_reporthtmltemplate t`,
	fields: append(eeAuditFields(),
		eeField{key: "name", required: true, parse: charSpec(200, false, false)},
		eeField{key: "html", required: true, parse: charSpec(unlimited, false, false)},
	),
}

var eeDataQueries = &eeModel{
	route: "dataqueries", table: "reporting_reportdataquery", label: "ReportDataQuery", object: "reportdataquery", verbose: "report data query",
	listView: "GetAddReportDataQuery", detailView: "GetEditDeleteReportDataQuery", unique: true, times: eeAuditTimes, str: eeNameStr,
	sel: `SELECT to_jsonb(t) FROM reporting_reportdataquery t`,
	fields: append(eeAuditFields(),
		eeField{key: "name", required: true, parse: charSpec(50, false, false)},
		eeField{key: "json_query", kind: 'j', required: true, parse: eeJSONSpec},
	),
}

var eeSchedules = &eeModel{
	route: "schedules", table: "reporting_reportschedule", label: "ReportSchedule", object: "reportschedule",
	listView: "GetAddReportSchedule", detailView: "GetEditDeleteReportSchedule", times: []string{"last_run"}, str: eeNameStr,
	audit:  []string{"name", "enabled", "report_template", "format", "schedule", "email_recipients", "send_report_email", "email_settings", "timezone"},
	client: eeDependencyClient("t"),
	sel: `SELECT jsonb_build_object('id', t.id, 'name', t.name, 'enabled', t.enabled, 'report_template', t.report_template_id,
		'report_template_name', rt.name, 'format', t.format, 'schedule', t.schedule_id, 'schedule_name', cs.name,
		'email_recipients', to_jsonb(t.email_recipients), 'dependencies', t.dependencies, 'send_report_email', t.send_report_email,
		'last_run', t.last_run, 'email_settings', t.email_settings, 'timezone', t.timezone)
		FROM reporting_reportschedule t JOIN reporting_reporttemplate rt ON rt.id = t.report_template_id
		LEFT JOIN core_schedule cs ON cs.id = t.schedule_id`,
	// ReportScheduleSerializer omits the audit columns; BaseAuditModel.save still fills them.
	fields: []eeField{
		{key: "name", required: true, parse: charSpec(255, false, false)},
		{key: "enabled", def: true, parse: boolSpec},
		{key: "report_template", column: "report_template_id", required: true, parse: eeRelated(false), ref: "reporting_reporttemplate"},
		{key: "format", def: "html", parse: choiceSpec("pdf", "html", "plaintext")},
		{key: "schedule", column: "schedule_id", required: true, parse: eeRelated(false), ref: "core_schedule"},
		{key: "email_recipients", kind: 'a', def: "[]", parse: eeCharList(254, false, true)},
		{key: "dependencies", kind: 'j', def: json.RawMessage("{}"), parse: eeJSONSpec},
		{key: "send_report_email", def: true, parse: boolSpec},
		{key: "last_run", parse: eeDatetimeSpec},
		{key: "email_settings", kind: 'j', def: json.RawMessage("{}"), parse: eeJSONSpec},
		{key: "timezone", parse: charSpec(100, true, true)},
	},
}

var eeHistory = &eeModel{
	route: "history", table: "reporting_reporthistory", label: "ReportHistory", object: "reporthistory",
	detailView: "DeleteReportHistory", times: []string{"date_created"},
	// Legacy worker rows: the artifact's client, else the delivering schedule's.
	client: `COALESCE((SELECT a.client_id FROM qdt_legacy_report_artifact a WHERE a.history_id = t.id),
		(SELECT ` + eeDependencyClient("rs") + ` FROM qdt_legacy_report_delivery d
		JOIN reporting_reportschedule rs ON rs.id = d.schedule_id WHERE d.history_id = t.id ORDER BY d.occurrence DESC LIMIT 1))`,
	sel: `SELECT jsonb_build_object('id', t.id, 'report_template', t.report_template_id, 'report_template_name', rt.name,
		'report_template_type', rt.type, 'run_by', t.run_by, 'error_data', t.error_data, 'date_created', t.date_created)
		FROM reporting_reporthistory t JOIN reporting_reporttemplate rt ON rt.id = t.report_template_id`,
	// __str__: f"{report_template} - {date_created}" with Python's datetime str().
	str: func(row map[string]any) string {
		name, _ := row["report_template_name"].(string)
		return name + " - " + fmt.Sprint(row["date_created_py"])
	},
}

func (f eeField) col() string {
	if f.column != "" {
		return f.column
	}
	return f.key
}

func eeRelated(nullable bool) parser {
	return func(raw json.RawMessage) (any, any) {
		if nullable && jsonType(raw) == "NoneType" {
			return nil, nil
		}
		id, messages := relatedID(raw)
		if len(messages) > 0 {
			return nil, messages
		}
		return id, nil
	}
}

func eeJSONSpec(raw json.RawMessage) (any, any) {
	if jsonType(raw) == "NoneType" {
		return nil, []string{"This field may not be null."}
	}
	return append(json.RawMessage(nil), raw...), nil
}

func eeDatetimeSpec(raw json.RawMessage) (any, any) {
	value, messages := datetimeField(raw)
	if len(messages) > 0 {
		return nil, messages
	}
	if value == nil {
		return nil, nil
	}
	return *value, nil
}

// eeCharList is DRF ListField(child=CharField|EmailField) built from an
// ArrayField whose base field is neither nullable nor (for emails) blank.
// The value is JSON array text for the varchar[] column.
func eeCharList(max int, blank, email bool) parser {
	return func(raw json.RawMessage) (any, any) {
		kind := jsonType(raw)
		if kind == "NoneType" {
			return nil, []string{"This field may not be null."}
		}
		var items []json.RawMessage
		if kind != "list" || json.Unmarshal(raw, &items) != nil {
			return nil, []string{fmt.Sprintf("Expected a list of items but got type \"%s\".", kind)}
		}
		values, problems := make([]string, 0, len(items)), map[string][]string{}
		for i, item := range items {
			value, messages := charField(item, max, false, blank)
			if email && value != nil && *value != "" && !validEmail(*value) {
				messages = append(messages, "Enter a valid email address.")
			}
			if len(messages) > 0 {
				problems[fmt.Sprint(i)] = messages
			} else {
				values = append(values, *value)
			}
		}
		if len(problems) > 0 {
			return nil, problems
		}
		text, _ := json.Marshal(values)
		return string(text), nil
	}
}

func (m *eeModel) rows(tx *gorm.DB, where string, args ...any) ([]map[string]any, error) {
	rows, err := tx.Raw(m.sel+" "+where, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			return nil, err
		}
		for _, key := range m.times {
			text, ok := row[key].(string)
			if !ok {
				continue
			}
			parsed, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return nil, err
			}
			row[key] = *datetime(&parsed)
			if key == "date_created" {
				row["date_created_py"] = eePyDatetime(parsed)
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// eePyDatetime is str() of an aware UTC datetime.
func eePyDatetime(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/1000 != 0 {
		return t.Format("2006-01-02 15:04:05.000000+00:00")
	}
	return t.Format("2006-01-02 15:04:05+00:00")
}

// eeDependencyClient is a schedule's dependencies.client as bigint, NULL when absent.
func eeDependencyClient(alias string) string {
	value := alias + ".dependencies->>'client'"
	return "CASE WHEN " + value + " ~ '^[0-9]{1,18}$' THEN (" + value + ")::bigint END"
}

// eeClientCond limits rows by client: users without client or site
// restriction see every row (also rows without a known client); others only
// rows whose client is in can_view_clients or whose client's sites are all
// in can_view_sites, because a client report covers every site.
func eeClientCond(p *accounts.Principal, client string) string {
	if client == "" || p == nil || p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser) {
		return ""
	}
	if p.Role == nil {
		return "FALSE"
	}
	clients := fmt.Sprintf("SELECT client_id FROM accounts_role_can_view_clients WHERE role_id = %d", p.Role.ID)
	sites := fmt.Sprintf("SELECT site_id FROM accounts_role_can_view_sites WHERE role_id = %d", p.Role.ID)
	return fmt.Sprintf(`((NOT EXISTS (%[2]s) AND NOT EXISTS (%[3]s)) OR EXISTS (
		SELECT 1 FROM clients_client x WHERE x.id = (%[1]s) AND (x.id IN (%[2]s) OR (
			EXISTS (SELECT 1 FROM clients_site s WHERE s.client_id = x.id) AND
			NOT EXISTS (SELECT 1 FROM clients_site s WHERE s.client_id = x.id AND s.id NOT IN (%[3]s))))))`, client, clients, sites)
}

// scoped adds p's client restriction to a "WHERE ..." or "ORDER BY ..." tail.
func (m *eeModel) scoped(p *accounts.Principal, where string) string {
	cond := eeClientCond(p, m.client)
	if cond == "" {
		return where
	}
	if rest, ok := strings.CutPrefix(where, "WHERE "); ok {
		return "WHERE " + cond + " AND " + rest
	}
	return "WHERE " + cond + " " + where
}

// one reads row id; p restricts client scoped models (nil: unrestricted).
func (m *eeModel) one(p *accounts.Principal, tx *gorm.DB, id int64, lock bool) (map[string]any, error) {
	where := "WHERE t.id = ?"
	if lock {
		where += " FOR UPDATE OF t"
	}
	rows, err := m.rows(tx, m.scoped(p, where), id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, lookupError(gorm.ErrRecordNotFound, m.label)
	}
	delete(rows[0], "date_created_py")
	return rows[0], nil
}

func eeClean(rows []map[string]any) []map[string]any {
	for _, row := range rows {
		delete(row, "date_created_py")
	}
	return rows
}

func (s *Server) eeList(m *eeModel) fiber.Handler {
	return func(c fiber.Ctx) error {
		rows, err := m.rows(s.DB.WithContext(c.Context()), m.scoped(principal(c), "ORDER BY t.id"))
		if err != nil {
			return err
		}
		return c.JSON(eeClean(rows))
	}
}

func (s *Server) eeListTemplates(c fiber.Ctx) error {
	var depends []string
	for _, value := range c.RequestCtx().QueryArgs().PeekMulti("dependsOn[]") {
		depends = append(depends, string(value))
	}
	tx := s.DB.WithContext(c.Context())
	var rows []map[string]any
	var err error
	if len(depends) > 0 {
		text, _ := json.Marshal(depends)
		rows, err = eeTemplates.rows(tx, "WHERE t.depends_on && ARRAY(SELECT jsonb_array_elements_text(?::jsonb))::varchar[] ORDER BY t.id", string(text))
	} else {
		rows, err = eeTemplates.rows(tx, "ORDER BY t.id")
	}
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) eeGet(m *eeModel) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		row, err := m.one(principal(c), s.DB.WithContext(c.Context()), id, false)
		if err != nil {
			return err
		}
		return c.JSON(row)
	}
}

// validate runs the ModelSerializer: field parsing, required fields,
// relation existence and the name UniqueValidator.
func (m *eeModel) validate(tx *gorm.DB, input map[string]json.RawMessage, id int64, partial bool) (map[string]any, error) {
	values, problems := map[string]any{}, nestedValidation{}
	for _, f := range m.fields {
		raw, ok := input[f.key]
		if !ok {
			if f.required && !partial {
				problems[f.key] = []string{"This field is required."}
			}
			continue
		}
		value, problem := f.parse(raw)
		if problem != nil {
			problems[f.key] = problem
			continue
		}
		if f.ref != "" && value != nil {
			var n int64
			if err := tx.Raw("SELECT count(*) FROM "+f.ref+" WHERE id = ?", value).Scan(&n).Error; err != nil {
				return nil, err
			}
			if n == 0 {
				problems[f.key] = []string{`Invalid pk "` + eePyText(raw) + `" - object does not exist.`}
				continue
			}
		}
		values[f.key] = value
	}
	if name, ok := values["name"].(string); ok && m.unique {
		var n int64
		if err := tx.Raw("SELECT count(*) FROM "+m.table+" WHERE name = ? AND id <> ?", name, id).Scan(&n).Error; err != nil {
			return nil, err
		}
		if n > 0 {
			problems["name"] = []string{m.verbose + " with this name already exists."}
		}
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return values, nil
}

// eePyText is str() of a scalar JSON value as DRF formats it into messages.
func eePyText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return string(bytes.TrimSpace(raw))
}

func (f eeField) expr() string {
	switch f.kind {
	case 'a':
		return "ARRAY(SELECT jsonb_array_elements_text(?::jsonb))::varchar[]"
	case 'j':
		return "?::jsonb"
	}
	return "?"
}

func eeArg(value any) any {
	if raw, ok := value.(json.RawMessage); ok {
		return string(raw)
	}
	return value
}

// auditValue projects ReportScheduleAuditSerializer; nil reproduces the
// abstract BaseAuditModel.serialize() that returns None.
func (m *eeModel) auditValue(row map[string]any) map[string]any {
	if m.audit == nil {
		return nil
	}
	out := map[string]any{}
	for _, key := range m.audit {
		value := row[key]
		if text, ok := value.(string); ok && (key == "email_recipients") {
			value = json.RawMessage(text)
		}
		out[key] = value
	}
	raw, _ := json.Marshal(out)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var normalized map[string]any
	_ = decoder.Decode(&normalized)
	return normalized
}

func (s *Server) eeCreate(m *eeModel) fiber.Handler {
	return func(c fiber.Ctx) error {
		var out map[string]any
		err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			input, err := jsonObject(c)
			if err != nil {
				return err
			}
			values, err := m.validate(tx, input, 0, false)
			if err != nil {
				return err
			}
			for _, f := range m.fields {
				if _, ok := values[f.key]; !ok {
					values[f.key] = f.def
				}
			}
			name, _ := values["name"].(string)
			if err := coreAudit(tx, c, m.listView, "add", m.object, name, nil, nil, m.auditValue(values), nil); err != nil {
				return err
			}
			id, err := m.insert(tx, values, principal(c).User.Username)
			if err != nil {
				return err
			}
			out, err = m.one(principal(c), tx, id, false)
			return err
		})
		if err != nil {
			return coreError(c, err)
		}
		return c.JSON(out)
	}
}

func (m *eeModel) insert(tx *gorm.DB, values map[string]any, actor string) (int64, error) {
	now := time.Now().UTC()
	createdBy := values["created_by"]
	if text, _ := createdBy.(string); text == "" {
		createdBy = actor
	}
	columns := []string{"created_by", "modified_by", "created_time", "modified_time"}
	marks := []string{"?", "?", "?", "?"}
	args := []any{createdBy, actor, now, now}
	for _, f := range m.fields {
		if f.key == "created_by" || f.key == "modified_by" {
			continue
		}
		columns, marks, args = append(columns, `"`+f.col()+`"`), append(marks, f.expr()), append(args, eeArg(values[f.key]))
	}
	var id int64
	err := tx.Raw("INSERT INTO "+m.table+" ("+strings.Join(columns, ",")+") VALUES ("+strings.Join(marks, ",")+") RETURNING id", args...).Scan(&id).Error
	return id, err
}

func (s *Server) eeUpdate(m *eeModel) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		var out map[string]any
		err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			before, err := m.one(principal(c), tx, id, true)
			if err != nil {
				return err
			}
			input, err := jsonObject(c)
			if err != nil {
				return err
			}
			values, err := m.validate(tx, input, id, true)
			if err != nil {
				return err
			}
			after := map[string]any{}
			for key, value := range before {
				after[key] = value
			}
			for key, value := range values {
				after[key] = value
			}
			if old, now := m.auditValue(before), m.auditValue(after); !reflect.DeepEqual(old, now) {
				name, _ := after["name"].(string)
				if err := coreAudit(tx, c, m.detailView, "modify", m.object, name, &id, old, now, nil); err != nil {
					return err
				}
			}
			actor := principal(c).User.Username
			var stored *string
			if err := tx.Raw("SELECT created_by FROM "+m.table+" WHERE id = ?", id).Row().Scan(&stored); err != nil {
				return err
			}
			var createdBy any
			if stored != nil {
				createdBy = *stored
			}
			if v, ok := values["created_by"]; ok {
				createdBy = v
			}
			if text, _ := createdBy.(string); text == "" {
				createdBy = actor
			}
			sets, args := []string{"created_by = ?", "modified_by = ?", "modified_time = ?"}, []any{createdBy, actor, time.Now().UTC()}
			for _, f := range m.fields {
				value, ok := values[f.key]
				if !ok || f.key == "created_by" || f.key == "modified_by" {
					continue
				}
				sets, args = append(sets, `"`+f.col()+`" = `+f.expr()), append(args, eeArg(value))
			}
			if err := tx.Exec("UPDATE "+m.table+" SET "+strings.Join(sets, ", ")+" WHERE id = ?", append(args, id)...).Error; err != nil {
				return err
			}
			out, err = m.one(principal(c), tx, id, false)
			return err
		})
		if err != nil {
			return coreError(c, err)
		}
		return c.JSON(out)
	}
}

func (s *Server) eeDelete(m *eeModel) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			rows, err := m.rows(tx, m.scoped(principal(c), "WHERE t.id = ? FOR UPDATE OF t"), id)
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return lookupError(gorm.ErrRecordNotFound, m.label)
			}
			before := rows[0]
			if m == eeTemplates { // on_delete=CASCADE, collected without per-row audits
				for _, child := range []string{"reporting_reportschedule", "reporting_reporthistory"} {
					if err := tx.Exec("DELETE FROM "+child+" WHERE report_template_id = ?", id).Error; err != nil {
						return err
					}
				}
			}
			if err := tx.Exec("DELETE FROM "+m.table+" WHERE id = ?", id).Error; err != nil {
				return err
			}
			return coreAudit(tx, c, m.detailView, "delete", m.object, m.str(before), &id, m.auditValue(before), nil, nil)
		})
		if err != nil {
			return err
		}
		return drfEmpty(c)
	}
}

// ---- rendering boundary ----

func eeRenderUnavailableHandler(c fiber.Ctx) error { return fiber.NewError(501, eeRenderUnavailable) }

// eeFormat reproduces `format = request.data["format"]` plus the choice check.
func eeFormat(c fiber.Ctx) (string, error) {
	input, err := jsonObject(c)
	if err != nil {
		return "", err
	}
	raw, ok := input["format"]
	if !ok {
		return "", errors.New("KeyError: 'format'") // Django: uncaught KeyError, 500
	}
	var format string
	if json.Unmarshal(raw, &format) != nil || (format != "pdf" && format != "html" && format != "plaintext") {
		return "", notifyError("Report format is incorrect.")
	}
	return format, nil
}

func (s *Server) eeRenderTemplate(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	if _, err := eeTemplates.one(nil, s.DB.WithContext(c.Context()), id, false); err != nil {
		return err
	}
	if _, err := eeFormat(c); err != nil {
		return writeError(c, err)
	}
	return eeRenderUnavailableHandler(c)
}

func (s *Server) eeRunSchedule(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	if _, err := eeSchedules.one(principal(c), s.DB.WithContext(c.Context()), id, false); err != nil {
		return err
	}
	return eeRenderUnavailableHandler(c)
}

// eeRunHistory replays stored report HTML. Native PDF artifacts from the
// reviewed legacy adapter are served as-is; other PDFs use a text-only export
// instead of WeasyPrint.
func (s *Server) eeRunHistory(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	tx := s.DB.WithContext(c.Context())
	var data string
	result := tx.Raw("SELECT t.report_data FROM reporting_reporthistory t "+eeHistory.scoped(principal(c), "WHERE t.id = ?"), id).Scan(&data)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return lookupError(gorm.ErrRecordNotFound, "ReportHistory")
	}
	format, err := eeFormat(c)
	if err != nil {
		return writeError(c, err)
	}
	if format == "pdf" {
		var artifact struct{ PDF []byte }
		err = tx.Table("qdt_legacy_report_artifact").Select("pdf").Where("history_id=?", id).Take(&artifact).Error
		if err == nil {
			c.Set("Cache-Control", "no-store")
			c.Set("Content-Disposition", `inline; filename="report.pdf"`)
			return c.Type("pdf").Send(artifact.PDF)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		pdf, err := legacyHistoryPDF(data)
		if err != nil {
			return err
		}
		c.Set("Cache-Control", "no-store")
		c.Set("Content-Disposition", `inline; filename="report.pdf"`)
		return c.Type("pdf").Send(pdf)
	}
	html, err := s.normalizeAssetURLs(c, tx, data, format)
	if err != nil {
		return writeError(c, err)
	}
	return c.JSON(html)
}

// normalizeAssetURLs is utils.normalize_asset_url.
func (s *Server) normalizeAssetURLs(c fiber.Ctx, tx *gorm.DB, text, format string) (string, error) {
	store := s.eeAssets(c)
	out := text
	for _, match := range eeAssetURL.FindAllStringSubmatch(text, -1) {
		var names []string
		if err := tx.Raw("SELECT file FROM reporting_reportasset WHERE id = ?", match[1]).Scan(&names).Error; err != nil {
			return "", err
		}
		if len(names) == 0 {
			continue
		}
		if format == "html" {
			out = strings.ReplaceAll(out, match[0], store.url(names[0])+"?id="+match[1])
			continue
		}
		full, err := store.path(names[0])
		if err != nil {
			return "", notifyError(err.Error())
		}
		out = strings.ReplaceAll(out, match[0], "file://"+full)
	}
	return out, nil
}

// ---- export / import ----

func (s *Server) eeExportTemplate(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	tx := s.DB.WithContext(c.Context())
	t, err := eeTemplates.one(nil, tx, id, false)
	if err != nil {
		return err
	}
	text, _ := t["template_md"].(string)
	var base any
	if htmlID := t["template_html"]; htmlID != nil {
		var rows []struct{ Name, HTML string }
		if err := tx.Raw("SELECT name, html FROM reporting_reporthtmltemplate WHERE id = ?", htmlID).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 1 {
			base = map[string]any{"name": rows[0].Name, "html": rows[0].HTML}
			text += rows[0].HTML
		}
	}
	store := s.eeAssets(c)
	assets, seen := []map[string]any{}, map[string]bool{}
	for _, match := range eeAssetURL.FindAllStringSubmatch(text, -1) {
		if seen[match[1]] {
			continue
		}
		var names []string
		if err := tx.Raw("SELECT file FROM reporting_reportasset WHERE id = ?", match[1]).Scan(&names).Error; err != nil {
			return err
		}
		if len(names) == 0 {
			continue
		}
		full, err := store.path(names[0])
		if err != nil {
			return err
		}
		content, err := os.ReadFile(full)
		if err != nil {
			return err // Django: uncaught FileNotFoundError, 500
		}
		assets = append(assets, map[string]any{"id": match[1], "name": names[0], "file": base64.StdEncoding.EncodeToString(content)})
		seen[match[1]] = true
	}
	return c.JSON(map[string]any{
		"base_template": base,
		"template": map[string]any{
			"name": t["name"], "template_css": t["template_css"], "template_md": t["template_md"],
			"type": t["type"], "depends_on": t["depends_on"], "template_variables": t["template_variables"],
		},
		"assets": assets,
	})
}

// eePyTruthy is Python truthiness of a decoded JSON value.
func eePyTruthy(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", "false", "0", "0.0", `""`, "[]", "{}":
		return false
	}
	var number float64
	if json.Unmarshal(raw, &number) == nil {
		return number != 0
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) == nil {
		return len(items) > 0
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		return len(object) > 0
	}
	return true
}

// drfValidationText is str(rest_framework.ValidationError(message)).
func drfValidationText(message string) string {
	return "[ErrorDetail(string=" + eePyRepr(message) + ", code='invalid')]"
}

func eePyRepr(text string) string {
	quote := "'"
	if strings.Contains(text, "'") && !strings.Contains(text, `"`) {
		quote = `"`
	}
	text = strings.ReplaceAll(text, `\`, `\\`)
	if quote == "'" {
		text = strings.ReplaceAll(text, "'", `\'`)
	}
	text = strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(text)
	return quote + text + quote
}

func eeRandom(length int, alphabet string) string {
	out := make([]byte, length)
	for i := range out {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		out[i] = alphabet[n.Int64()]
	}
	return string(out)
}

// eeObject decodes a JSON object or returns Python's AttributeError text for .get().
func eeObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if jsonType(raw) != "dict" || json.Unmarshal(raw, &object) != nil {
		return nil, notifyError(fmt.Sprintf("'%s' object has no attribute 'get'", jsonType(raw)))
	}
	return object, nil
}

// eeString reads an optional text value the importer writes without validation.
func eeString(raw json.RawMessage) (string, bool) {
	switch jsonType(raw) {
	case "str":
		var text string
		_ = json.Unmarshal(raw, &text)
		return text, true
	case "int", "float":
		return string(raw), true
	}
	return "", false
}

type eeImporter struct {
	s     *Server
	c     fiber.Ctx
	tx    *gorm.DB
	view  string
	actor string
}

func (im eeImporter) audit(object, name string) error {
	return coreAudit(im.tx, im.c, im.view, "add", object, name, nil, nil, nil, nil)
}

// baseTemplate is utils._import_base_template.
func (im eeImporter) baseTemplate(raw json.RawMessage, overwrite bool) (any, error) {
	if !eePyTruthy(raw) {
		return nil, nil
	}
	data, err := eeObject(raw)
	if err != nil {
		return nil, err
	}
	name, nameOK := eeString(data["name"])
	html, htmlOK := eeString(data["html"])
	if !eePyTruthy(data["name"]) {
		return nil, notifyError(drfValidationText("base_template is missing 'name' key"))
	}
	if !eePyTruthy(data["html"]) {
		return nil, notifyError(drfValidationText("base_template is missing 'html' field"))
	}
	if !nameOK || !htmlOK {
		return nil, notifyError("unsupported base_template value type")
	}
	var ids []int64
	if err := im.tx.Raw("SELECT id FROM reporting_reporthtmltemplate WHERE name = ? FOR UPDATE", name).Scan(&ids).Error; err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if len(ids) == 1 {
		if overwrite {
			return ids[0], im.tx.Exec(`UPDATE reporting_reporthtmltemplate SET html = ?, modified_by = ?, modified_time = ?,
				created_by = COALESCE(NULLIF(created_by, ''), ?) WHERE id = ?`, html, im.actor, now, im.actor, ids[0]).Error
		}
		name += "_" + eeRandom(6, "abcdefghijklmnopqrstuvwxyz")
	}
	if err := im.audit("reporthtmltemplate", name); err != nil {
		return nil, err
	}
	var id int64
	err = im.tx.Raw(`INSERT INTO reporting_reporthtmltemplate (created_by, modified_by, created_time, modified_time, name, html)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, im.actor, im.actor, now, now, name, html).Scan(&id).Error
	return id, err
}

// reportTemplate is utils._import_report_template; it returns the new id.
func (im eeImporter) reportTemplate(raw json.RawMessage, baseID any, overwrite bool) (int64, error) {
	if !eePyTruthy(raw) {
		return 0, notifyError(drfValidationText("'template' key is required in input"))
	}
	data, err := eeObject(raw)
	if err != nil {
		return 0, err
	}
	nameRaw := data["name"]
	delete(data, "name")
	if !eePyTruthy(nameRaw) {
		return 0, notifyError(drfValidationText("template requires a 'name' key"))
	}
	if !eePyTruthy(data["template_md"]) {
		return 0, notifyError(drfValidationText("template requires a 'template_md' field"))
	}
	name, ok := eeString(nameRaw)
	if !ok {
		return 0, notifyError("unsupported template name type")
	}
	// Exported keys plus the audit names; Django's other model fields
	// (id, template_html, timestamps) are not supported as import keys.
	sets, args, unexpected := []string{}, []any{}, []string{}
	values := map[string]any{"template_css": nil, "type": "markdown", "template_variables": "", "depends_on": "[]"}
	for key, value := range data {
		switch key {
		case "template_md", "template_css", "type", "template_variables", "created_by", "modified_by":
			if jsonType(value) == "NoneType" {
				values[key] = nil
			} else if text, ok := eeString(value); ok {
				values[key] = text
			} else {
				return 0, notifyError("unsupported value type for " + key)
			}
		case "depends_on":
			var list []string
			if json.Unmarshal(value, &list) != nil {
				return 0, notifyError("depends_on must be a list of strings")
			}
			text, _ := json.Marshal(list)
			values[key] = string(text)
		case "id", "created_time", "modified_time", "template_html", "template_html_id":
			return 0, notifyError("unsupported template import key: " + key)
		default:
			if !overwrite {
				unexpected = append(unexpected, eePyRepr(key))
			}
			continue
		}
		expr := "?"
		if key == "depends_on" {
			expr = "ARRAY(SELECT jsonb_array_elements_text(?::jsonb))::varchar[]"
		}
		sets, args = append(sets, `"`+key+`" = `+expr), append(args, values[key])
	}
	var ids []int64
	if err := im.tx.Raw("SELECT id FROM reporting_reporttemplate WHERE name = ? FOR UPDATE", name).Scan(&ids).Error; err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	if len(ids) == 1 && overwrite {
		sets = append(sets, "modified_by = ?", "modified_time = ?", "created_by = COALESCE(NULLIF(created_by, ''), ?)")
		args = append(args, im.actor, now, im.actor, ids[0])
		return ids[0], im.tx.Exec("UPDATE reporting_reporttemplate SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...).Error
	}
	if len(unexpected) > 0 {
		return 0, notifyError("ReportTemplate() got unexpected keyword arguments: " + strings.Join(unexpected, ", "))
	}
	if len(ids) == 1 {
		name += "_" + eeRandom(6, "abcdefghijklmnopqrstuvwxyz")
	}
	if err := im.audit("reporttemplate", name); err != nil {
		return 0, err
	}
	createdBy := values["created_by"]
	if text, _ := createdBy.(string); text == "" {
		createdBy = im.actor
	}
	var id int64
	err = im.tx.Raw(`INSERT INTO reporting_reporttemplate (created_by, modified_by, created_time, modified_time, name,
		template_md, template_css, template_html_id, type, template_variables, depends_on)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ARRAY(SELECT jsonb_array_elements_text(?::jsonb))::varchar[]) RETURNING id`,
		createdBy, im.actor, now, now, name, values["template_md"], values["template_css"], baseID, values["type"],
		values["template_variables"], values["depends_on"]).Scan(&id).Error
	return id, err
}

// assets is utils._import_assets. Files written before a later failure stay
// on disk, as in Django (only the database transaction rolls back).
func (im eeImporter) assets(raw json.RawMessage) error {
	var list []json.RawMessage
	if jsonType(raw) != "list" || json.Unmarshal(raw, &list) != nil {
		return nil
	}
	store := im.s.eeAssets(im.c)
	for _, item := range list {
		var asset map[string]json.RawMessage
		if json.Unmarshal(item, &asset) != nil {
			return notifyError(fmt.Sprintf("'%s' object is not subscriptable", jsonType(item)))
		}
		for _, key := range []string{"name", "id", "file"} {
			if _, ok := asset[key]; !ok {
				return notifyError("'" + key + "'")
			}
		}
		var name, encoded string
		if json.Unmarshal(asset["name"], &name) != nil || json.Unmarshal(asset["file"], &encoded) != nil {
			return notifyError("asset name and file must be strings")
		}
		parent := ""
		exists, err := store.exists(name)
		if err != nil {
			return notifyError(err.Error())
		}
		if exists {
			parent = eePyDirname(name)
		}
		target, err := store.availableName(eePyJoin(parent, name), 0)
		if err != nil {
			return notifyError(err.Error())
		}
		content, err := eePyB64Decode(encoded)
		if err != nil {
			return notifyError(err.Error())
		}
		saved, err := store.saveField(target, content)
		if err != nil {
			return notifyError(eePyOSError(err))
		}
		id, err := eePyUUIDField(asset["id"])
		if err != nil {
			return err
		}
		if err := im.tx.Exec("INSERT INTO reporting_reportasset (id, file) VALUES (?, ?)", id, saved).Error; err != nil {
			return notifyError(eePyDBError(err))
		}
	}
	return nil
}

// eePyB64Decode is base64.b64decode(s) without validation: non-alphabet bytes are dropped.
func eePyB64Decode(text string) ([]byte, error) {
	clean := strings.Map(func(r rune) rune {
		if r < 128 && (r == '+' || r == '/' || r == '=' || ('0' <= r && r <= '9') || ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z')) {
			return r
		}
		return -1
	}, text)
	decoded, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return nil, errors.New("Incorrect padding")
	}
	return decoded, nil
}

// eePyUUIDField is UUIDField.to_python for the importer's explicit asset id.
func eePyUUIDField(raw json.RawMessage) (string, error) {
	invalid := notifyError("['“" + eePyText(raw) + "” is not a valid UUID.']")
	var number big.Int
	if jsonType(raw) == "int" {
		if _, ok := number.SetString(string(raw), 10); !ok || number.Sign() < 0 || number.BitLen() > 128 {
			return "", invalid
		}
		return eeFormatUUID(fmt.Sprintf("%032x", &number)), nil
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return "", invalid
	}
	hex, ok := eePyUUIDHex(text)
	if !ok {
		return "", invalid
	}
	return eeFormatUUID(hex), nil
}

// eePyUUIDHex mirrors uuid.UUID(hex=...) normalization.
func eePyUUIDHex(text string) (string, bool) {
	text = strings.NewReplacer("urn:", "", "uuid:", "").Replace(text)
	text = strings.ReplaceAll(strings.Trim(text, "{}"), "-", "")
	if len(text) != 32 {
		return "", false
	}
	for _, r := range text {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return "", false
		}
	}
	return strings.ToLower(text), true
}

func eeFormatUUID(hex string) string {
	return hex[:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:]
}

// eePyDBError approximates str() of the psycopg error Django re-raises.
func eePyDBError(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if pg.Detail != "" {
			return pg.Message + "\nDETAIL:  " + pg.Detail
		}
		return pg.Message
	}
	return err.Error()
}

func (s *Server) eeImportTemplate(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var out map[string]any
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		raw, ok := input["template"]
		if !ok {
			return notifyError("'template'")
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return notifyError("the JSON object must be str, bytes or bytearray, not " + jsonType(raw))
		}
		var object json.RawMessage
		if err := json.Unmarshal([]byte(text), &object); err != nil {
			return notifyError(err.Error())
		}
		data, err := eeObject(object)
		if err != nil {
			return err
		}
		im := eeImporter{s: s, c: c, tx: tx, view: "ImportReportTemplate", actor: principal(c).User.Username}
		overwrite := eePyTruthy(input["overwrite"])
		baseID, err := im.baseTemplate(data["base_template"], overwrite)
		if err != nil {
			return err
		}
		id, err := im.reportTemplate(data["template"], baseID, overwrite)
		if err != nil {
			return err
		}
		if err := im.assets(data["assets"]); err != nil {
			return err
		}
		out, err = eeTemplates.one(nil, tx, id, false)
		return err
	})
	if err != nil {
		return eeNotify(c, err)
	}
	return c.JSON(out)
}

// eeNotify turns the views' `except Exception as e: notify_error(str(e))` into a 400.
func eeNotify(c fiber.Ctx, err error) error {
	var ne notifyError
	if errors.As(err, &ne) {
		return c.Status(400).JSON(string(ne))
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return err
	}
	return c.Status(400).JSON(eePyDBError(err))
}

func eeFetchJSON(ctx context.Context, url string, timeout time.Duration) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := eeHTTPClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	var value json.RawMessage
	if err := json.Unmarshal(body, &value); err != nil {
		return nil, err
	}
	return value, nil
}

func (s *Server) eeSharedList(c fiber.Ctx) error {
	raw, err := eeFetchJSON(c.Context(), eeTemplateRepo+"index.json", 15*time.Second)
	if err != nil {
		return c.Status(400).JSON(err.Error())
	}
	var files []map[string]json.RawMessage
	if json.Unmarshal(raw, &files) != nil {
		return c.Status(400).JSON("unexpected template index format")
	}
	out := []map[string]any{}
	for _, file := range files {
		if !eePyTruthy(file["download_url"]) {
			continue
		}
		out = append(out, map[string]any{"name": file["name"], "url": file["download_url"]})
	}
	return c.JSON(out)
}

func (s *Server) eeSharedImport(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	if !eePyTruthy(input["templates"]) {
		return c.Status(400).JSON("No templates to import")
	}
	var list []json.RawMessage
	if json.Unmarshal(input["templates"], &list) != nil {
		return c.Status(400).JSON("templates must be a list")
	}
	overwrite := eePyTruthy(input["overwrite"])
	var invalid bool
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		im := eeImporter{s: s, c: c, tx: tx, view: "SharedTemplatesRepo", actor: principal(c).User.Username}
		for _, item := range list {
			template, err := eeObject(item)
			if err != nil {
				return err
			}
			var url string
			if json.Unmarshal(template["url"], &url) != nil || url == "" || !strings.HasPrefix(url, eeTemplateRepo) {
				invalid = true // Django returns without rolling back earlier imports.
				return nil
			}
			raw, err := eeFetchJSON(c.Context(), url, 10*time.Second)
			if err != nil {
				return notifyError(err.Error())
			}
			data, err := eeObject(raw)
			if err != nil {
				return err
			}
			baseID, err := im.baseTemplate(data["base_template"], overwrite)
			if err != nil {
				return err
			}
			if _, err := im.reportTemplate(data["template"], baseID, overwrite); err != nil {
				return err
			}
			if err := im.assets(data["assets"]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return eeNotify(c, err)
	}
	if invalid {
		return c.Status(400).JSON("Invalid template")
	}
	return drfEmpty(c)
}
