package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Every allowlisted report column must exist in the reviewed baseline schema.
func TestEEDSLAllowlistMatchesSchema(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema := string(raw)
	for _, model := range eeDSLModels {
		block := regexp.MustCompile(`(?s)CREATE TABLE public\.` + model.table + ` \((.*?)\n\);`).FindStringSubmatch(schema)
		if block == nil {
			t.Fatalf("%s: table %s missing", model.name, model.table)
		}
		for column := range model.columns {
			if !regexp.MustCompile(`(?m)^\s+"?` + column + `"? `).MatchString(block[1]) {
				t.Errorf("%s.%s not in %s", model.name, column, model.table)
			}
		}
		for name, relation := range model.relations {
			if _, ok := model.columns[relation.column]; !ok || eeDSLModels[strings.ToLower(relation.model)] == nil {
				t.Errorf("%s.%s relation broken", model.name, name)
			}
		}
	}
	for _, secret := range []struct{ model, column string }{{"globalkvstore", "value"}, {"check", "env_vars"}, {"automatedtask", "actions"}} {
		if _, ok := eeDSLModels[secret.model].columns[secret.column]; ok {
			t.Errorf("secret column %s.%s is selectable", secret.model, secret.column)
		}
	}
}

func TestEEMarkdownKeepsJinja(t *testing.T) {
	html, err := eeMarkdownToHTML("# Report for {{ agent.host_name|default(\"none\") }}\n\n{% for a in data_sources.my_agents %}\n* **{{ a.hostname }}**\n{% endfor %}\n\n| A | B |\n|---|---|\n| 1 | 2 |")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<h1>Report for {{ agent.host_name|default("none") }}</h1>`, "{% for a in data_sources.my_agents %}", "<strong>{{ a.hostname }}</strong>", "{% endfor %}", "<table>"} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in:\n%s", want, html)
		}
	}
	if strings.Contains(html, "<!---") || strings.Contains(html, "QDTJINJA") {
		t.Fatalf("protection leaked:\n%s", html)
	}
}

func TestEEStrftimeYAMLAndRender(t *testing.T) {
	ts := time.Date(2026, 3, 4, 17, 5, 9, 123000, time.UTC)
	if got := eeStrftime(ts, "%b %d %Y, %I:%M %p %% %Y-%m-%dT%H:%M:%S.%f %j %q"); got != "Mar 04 2026, 05:05 PM % 2026-03-04T17:05:09.000123 063 %q" {
		t.Fatal(got)
	}
	if got := (eeDatetime{t: ts}).String(); got != "2026-03-04 17:05:09.000123+00:00" {
		t.Fatal(got)
	}
	loaded, err := eeYAML("zeta: 1\nalpha:\n  b: [1, 2.5, yes, ~]\n  a: text\nwhen: 2026-03-04T17:05:09Z\n")
	if err != nil {
		t.Fatal(err)
	}
	m := loaded.(*eeOrderedMap)
	raw, _ := json.Marshal(m)
	if string(raw) != `{"zeta":1,"alpha":{"b":[1,2.5,"yes",null],"a":"text"},"when":"2026-03-04 17:05:09+00:00"}` {
		t.Fatal(string(raw))
	}
	out, err := eeRenderTemplate(`{= hidden =}{{ when|as_tz("Europe/Berlin") }}|{{ when.astimezone(ZoneInfo("Europe/Berlin")).strftime("%H:%M") }}|{% for k in alpha.b %}{% if loop.index > 2 %}{% break %}{% endif %}{{ k }},{% endfor %}|{{ wmi|local_ips|join(" ") }}`, map[string]any{
		"when":  m.values["when"],
		"alpha": eeTemplateValue(m.values["alpha"]),
		"wmi":   map[string]any{"network_config": []any{[]any{map[string]any{"Foo": 1}, map[string]any{"IPAddress": []any{"10.0.0.5", "fe80::1"}}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Mar 04 2026, 06:05 PM|18:05|1,2.5,|10.0.0.5" {
		t.Fatal(out)
	}
}

func TestEEYAMLAliasBudget(t *testing.T) {
	bomb := "a: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: [*e,*e,*e,*e,*e,*e,*e,*e,*e,*e]\n"
	if _, err := eeYAML(bomb); err == nil || !strings.Contains(err.Error(), "too many YAML nodes") {
		t.Fatal(err)
	}
}

func eeReportTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for local test container")
	}
	db, err := gorm.Open(postgres.Open(eeTestDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	schema := fmt.Sprintf("ee_render_test_%d", time.Now().UnixNano())
	statements := []string{"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema}
	// One table per report model with every allowlisted column.
	for _, model := range eeDSLModels {
		columns := []string{}
		for _, column := range model.order {
			kind := map[string]string{"t": "timestamptz", "a": "text[]", "j": "jsonb", "": "text"}[model.columns[column]]
			if column == "id" || (strings.HasSuffix(column, "_id") && !(column == "agent_id" && (model.scope == "agent_text" || model.scope == "auditlog")) && !(model.name == "Agent" && column == "agent_id")) {
				kind = "bigint"
			}
			columns = append(columns, `"`+column+`" `+kind)
		}
		statements = append(statements, "CREATE TABLE "+model.table+" ("+strings.Join(columns, ", ")+")")
	}
	statements = append(statements,
		`CREATE TABLE accounts_role_can_view_clients (role_id bigint, client_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites (role_id bigint, site_id bigint)`,
		`CREATE TABLE core_customfield (id bigint, model text, type text, name text, default_value_string text, default_value_bool bool, default_values_multiple text[])`,
		`CREATE TABLE reporting_reporthtmltemplate (id bigint, name text, html text)`,
		`CREATE TABLE reporting_reporttemplate (id bigint, name text, template_md text)`,
		`CREATE TABLE reporting_reportasset (id uuid, file text)`,
		`INSERT INTO clients_client (id, name) VALUES (1, 'Alpha'), (2, 'Beta')`,
		`INSERT INTO clients_site (id, client_id, name) VALUES (11, 1, 'HQ'), (12, 2, 'Remote')`,
		`INSERT INTO agents_agent (id, agent_id, hostname, site_id, last_seen, plat) VALUES (1, 'a1', 'pc-alpha', 11, '2026-03-04T17:05:09Z', 'windows'), (2, 'a2', 'pc-beta', 12, NULL, 'linux')`,
		`INSERT INTO accounts_role_can_view_sites VALUES (7, 11)`,
		`INSERT INTO core_customfield VALUES (5, 'agent', 'text', 'Owner', 'nobody', NULL, NULL)`,
		`INSERT INTO agents_agentcustomfield (id, agent_id, field_id, string_value) VALUES (1, 1, 5, 'Jan')`,
		`INSERT INTO core_globalkvstore (id, name) VALUES (1, 'secret')`,
		`INSERT INTO reporting_reporthtmltemplate VALUES (3, 'base', '<html><style>{{ css }}</style>{% block content %}{% endblock %}</html>')`,
	)
	for _, statement := range statements {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(statement, err)
		}
	}
	return tx
}

func TestEEReportPreviewPostgres(t *testing.T) {
	db := eeReportTestDB(t)
	s := &Server{DB: db}
	defer func(previous time.Duration) { eeRenderTimeout = previous }(eeRenderTimeout)
	eeRenderTimeout = 5 * time.Second
	scoped := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7}}
	super := &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: true}}
	call := func(p *accounts.Principal, path string, body map[string]any) (int, string) {
		app := fiber.New()
		app.Post("/preview/", func(c fiber.Ctx) error { c.Locals("principal", p); return s.eePreview(c) })
		app.Post("/analysis/", func(c fiber.Ctx) error { c.Locals("principal", p); return s.eeAnalysis(c) })
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 45 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			out.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return resp.StatusCode, out.String()
	}
	preview := func(template, variables string, deps map[string]any) map[string]any {
		return map[string]any{"template_md": template, "type": "markdown", "template_css": "b{}", "template_html": 3, "template_variables": variables, "dependencies": deps, "format": "html"}
	}
	raw := func(template string) map[string]any {
		return map[string]any{"template_md": template, "type": "html", "template_variables": "", "dependencies": map[string]any{}, "format": "html"}
	}
	agents := "data_sources:\n  agents:\n    model: agent\n    only: [hostname, last_seen, site__client__name]\n    custom_fields: [Owner]\n    order_by: -hostname\n"
	body := "{% block content %}{% for a in data_sources.agents %}{{ a.hostname }}/{{ a.site__client__name }}/{{ a.custom_fields.Owner }}/{{ a.last_seen }};{% endfor %}{% endblock %}"
	for _, tc := range []struct {
		name   string
		p      *accounts.Principal
		path   string
		body   map[string]any
		status int
		want   string
	}{
		{"scoped user sees own site only", scoped, "/preview/", preview(body, agents, map[string]any{}), 200, `"\u003chtml\u003e\u003cstyle\u003eb{}\u003c/style\u003epc-alpha/Alpha/Jan/2026-03-04 17:05:09+00:00;\u003c/html\u003e"`},
		{"superuser sees all, default custom field", super, "/preview/", preview(body, agents, map[string]any{}), 200, "pc-beta/Beta/nobody/None;pc-alpha/"},
		{"file include is not possible", super, "/preview/", raw(`{% include "/etc/passwd" %}`), 400, `not found`},
		{"include of a report template works", super, "/preview/", raw(`[{% include "base" %}]`), 200, `[\u003chtml\u003e`},
		{"foreign agent dependency", scoped, "/preview/", preview("{{ agent.hostname }}", "", map[string]any{"agent": "a2"}), 400, "Agent matching query does not exist."},
		{"own agent dependency and db value", scoped, "/preview/", preview("{% block content %}{{ agent.hostname }} {{ greeting }}{% endblock %}", "greeting: hi {{agent.hostname}}", map[string]any{"agent": "a1"}), 200, "pc-alpha hi pc-alpha"},
		{"secret column", super, "/preview/", preview("x", "data_sources:\n  kv:\n    model: globalkvstore\n    only: [value]\n", map[string]any{}), 400, "Cannot resolve keyword 'value'"},
		{"debug log needs permission", scoped, "/preview/", preview("x", "data_sources:\n  d:\n    model: debuglog\n", map[string]any{}), 400, "permission"},
		{"filter count exclude", super, "/preview/", preview("{% block content %}{{ data_sources.n }}{% endblock %}", "data_sources:\n  n:\n    model: agent\n    filter: {hostname__icontains: PC, site__client__name__in: [Alpha, Beta]}\n    exclude: {plat: linux}\n    count: true\n", map[string]any{}), 200, "e1\\u003c"},
		{"properties rejected", super, "/preview/", preview("x", "data_sources:\n  a:\n    model: agent\n    properties: [status]\n", map[string]any{}), 400, "properties are not supported"},
		{"analysis", scoped, "/analysis/", map[string]any{"variables": agents}, 200, `"data_sources.agents":"Array (1 Results)","data_sources.agents[0].hostname":"str","data_sources.agents[0].last_seen":"datetime"`},
		{"self include does not crash the API", super, "/preview/", raw(`{% include "__qdt_report_root__" %}`), 400, "too many template includes"},
		{"recursive macro does not crash the API", super, "/preview/", raw(`{% macro f() %}{{ f() }}{% endmacro %}{{ f() }}`), 400, "failed or exceeded"},
		{"huge string is bounded", super, "/preview/", raw(`{{ ("a" * 100000000000)|length }}`), 400, "report rendering "}, // Linux: RLIMIT_AS; elsewhere: timeout
		{"empty analysis", scoped, "/analysis/", map[string]any{"variables": ""}, 200, ""},
		{"pdf still unavailable", super, "/preview/", map[string]any{"template_md": "x", "type": "html", "template_variables": "", "dependencies": map[string]any{}, "format": "pdf"}, 501, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, out := call(tc.p, tc.path, tc.body)
			if status != tc.status || !strings.Contains(out, tc.want) {
				t.Fatalf("status %d body %s", status, out)
			}
		})
	}
}

// Scoped reports must not see agentless SNMP alerts of foreign sites or audit
// rows with an empty agent_id, matching the alert and audit log UIs.
func TestEEDSLScopeAlertsAndAuditLogs(t *testing.T) {
	db := eeReportTestDB(t)
	for _, statement := range []string{
		`CREATE TABLE qdt_snmp_alert_context (alert_id bigint PRIMARY KEY, site_id bigint NOT NULL)`,
		`INSERT INTO alerts_alert (id, agent_id) VALUES (1, 1), (2, 2), (3, NULL), (4, NULL), (5, NULL)`,
		`INSERT INTO qdt_snmp_alert_context VALUES (3, 12), (4, 11)`,
		`INSERT INTO logs_auditlog (id, agent_id) VALUES (1, 'a1'), (2, ''), (3, NULL), (4, 'a2')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(statement, err)
		}
	}
	s := &Server{DB: db}
	variables := "data_sources:\n  al:\n    model: alert\n    only: [id]\n    order_by: id\n  lg:\n    model: auditlog\n    only: [id]\n    order_by: id\n"
	template := "{% block content %}{% for a in data_sources.al %}{{ a.id }},{% endfor %}|{% for l in data_sources.lg %}{{ l.id }},{% endfor %}{% endblock %}"
	for _, tc := range []struct {
		p    *accounts.Principal
		want string
	}{
		{&accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanViewAuditlogs: true}}, "1,4,5,|1,3,"},
		{&accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: true}}, "1,2,3,4,5,|1,2,3,4,"},
	} {
		app := fiber.New()
		app.Post("/preview/", func(c fiber.Ctx) error { c.Locals("principal", tc.p); return s.eePreview(c) })
		raw, _ := json.Marshal(map[string]any{"template_md": template, "type": "markdown", "template_css": "", "template_html": 3, "template_variables": variables, "dependencies": map[string]any{}, "format": "html"})
		req := httptest.NewRequest("POST", "/preview/", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 45 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 || !strings.Contains(string(body), tc.want) {
			t.Fatalf("user %d: %d %s", tc.p.User.ID, resp.StatusCode, body)
		}
	}
}

func TestEERenderTemplateEscapesData(t *testing.T) {
	out, err := eeRenderTemplate(`<style>{{ css }}</style><p>{{ host }}</p>{% for row in rows %}<td>{{ row.name }}</td>{% endfor %}{{ trusted|safe }}`, map[string]any{
		"css":     `a > b { content: "x"; }`,
		"host":    `<img src=x onerror=alert(1)>`,
		"rows":    []any{map[string]any{"name": `"><script>alert(2)</script>`}},
		"trusted": `<b>ok</b>`,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "<img") || strings.Contains(out, "<script>") {
		t.Fatalf("data not escaped: %s", out)
	}
	if !strings.Contains(out, "&lt;img src=x onerror=alert(1)&gt;") || !strings.Contains(out, `<style>a > b { content: "x"; }</style>`) || !strings.Contains(out, "<b>ok</b>") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestEEDSLCSVNeutralizesFormulas(t *testing.T) {
	row := newEEOrderedMap()
	row.set("id", int64(1))
	row.set("hostname", "=HYPERLINK(\"http://evil\")")
	row.set("note", " @SUM(A1)")
	row.set("delta", int64(-5))
	row.set("plain", "pc-01")
	out, err := eeDSLCSV([]*eeOrderedMap{row}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "hostname,note,delta,plain\n\"'=HYPERLINK(\"\"http://evil\"\")\",' @SUM(A1),-5,pc-01\n"; out != want {
		t.Fatalf("csv = %q, want %q", out, want)
	}
}
