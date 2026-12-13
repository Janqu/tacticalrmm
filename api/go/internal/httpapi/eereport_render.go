package httpapi

// Native EE report preview: ee/reporting/utils.py generate_html and
// prep_variables_for_template, rendered with gonja (Jinja2 syntax) and goldmark.
// Not yet ported: PDF output (WeasyPrint), Plotly charts, the ocxsect section
// wrappers and Python modules in templates (datetime/re are reduced to now()).
// Deviations by design: dependencies and data sources are scoped to the user,
// {{global.*}} placeholders are left unresolved (GlobalKVStore values are secrets)
// and templates can only load other report templates, never files.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/config"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmparser "github.com/yuin/goldmark/parser"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"go.yaml.in/yaml/v3"
	"gorm.io/gorm"
)

// eeOrderedMap keeps Python dict insertion order for JSON output.
type eeOrderedMap struct {
	keys   []string
	values map[string]any
}

func newEEOrderedMap() *eeOrderedMap { return &eeOrderedMap{values: map[string]any{}} }

func (m *eeOrderedMap) set(key string, value any) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

func (m *eeOrderedMap) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, key := range m.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal(key)
		v, err := json.Marshal(eeToJSON(m.values[key]))
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// eeToJSON is json.dumps(default=str): datetimes become str(datetime).
func eeToJSON(value any) any {
	switch v := value.(type) {
	case eeDatetime:
		return v.String()
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = eeToJSON(v[i])
		}
		return out
	}
	return value
}

// eeTemplateValue converts ordered maps to plain maps for gonja.
func eeTemplateValue(value any) any {
	switch v := value.(type) {
	case *eeOrderedMap:
		out := make(map[string]any, len(v.keys))
		for _, k := range v.keys {
			out[k] = eeTemplateValue(v.values[k])
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = eeTemplateValue(v[i])
		}
		return out
	}
	return value
}

// eeDatetime is the subset of Python's datetime that report templates use.
type eeDatetime struct {
	t     time.Time
	naive bool
}

func (d eeDatetime) String() string {
	s := d.t.Format("2006-01-02 15:04:05")
	if us := d.t.Nanosecond() / 1000; us != 0 {
		s += fmt.Sprintf(".%06d", us)
	}
	if !d.naive {
		s += d.t.Format("-07:00")
	}
	return s
}

func (d eeDatetime) isoformat() string { return strings.Replace(d.String(), " ", "T", 1) }

func eeMethod(fn func(*exec.VarArgs) *exec.Value) (*exec.Value, bool) { return exec.AsValue(fn), true }

func (d eeDatetime) GetAttribute(name string) (*exec.Value, bool) {
	switch name {
	case "year":
		return exec.AsValue(d.t.Year()), true
	case "month":
		return exec.AsValue(int(d.t.Month())), true
	case "day":
		return exec.AsValue(d.t.Day()), true
	case "hour":
		return exec.AsValue(d.t.Hour()), true
	case "minute":
		return exec.AsValue(d.t.Minute()), true
	case "second":
		return exec.AsValue(d.t.Second()), true
	case "microsecond":
		return exec.AsValue(d.t.Nanosecond() / 1000), true
	case "isoformat":
		return eeMethod(func(*exec.VarArgs) *exec.Value { return exec.AsValue(d.isoformat()) })
	case "timestamp":
		return eeMethod(func(*exec.VarArgs) *exec.Value { return exec.AsValue(float64(d.t.UnixNano()) / 1e9) })
	case "weekday":
		return eeMethod(func(*exec.VarArgs) *exec.Value { return exec.AsValue((int(d.t.Weekday()) + 6) % 7) })
	case "date":
		return eeMethod(func(*exec.VarArgs) *exec.Value { return exec.AsValue(d.t.Format("2006-01-02")) })
	case "strftime":
		return eeMethod(func(args *exec.VarArgs) *exec.Value {
			if len(args.Args) != 1 || !args.Args[0].IsString() {
				return exec.AsValue(errors.New("strftime() takes exactly one format string"))
			}
			return exec.AsValue(eeStrftime(d.t, args.Args[0].String()))
		})
	case "astimezone":
		return eeMethod(func(args *exec.VarArgs) *exec.Value {
			loc := time.Local
			if len(args.Args) == 1 {
				var err error
				if loc, err = eeZoneArg(args.Args[0]); err != nil {
					return exec.AsValue(err)
				}
			}
			return exec.AsValue(eeDatetime{t: d.t.In(loc)})
		})
	}
	return nil, false
}

// eeZone is zoneinfo.ZoneInfo(key).
type eeZone struct{ loc *time.Location }

func (z eeZone) String() string { return z.loc.String() }

func eeZoneArg(value *exec.Value) (*time.Location, error) {
	if zone, ok := value.Interface().(eeZone); ok {
		return zone.loc, nil
	}
	if value.IsString() {
		return time.LoadLocation(value.String())
	}
	return nil, errors.New("astimezone() argument must be a ZoneInfo")
}

// eeStrftime implements the C89 directives of Python's strftime.
func eeStrftime(t time.Time, format string) string {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 == len(format) {
			b.WriteByte(format[i])
			continue
		}
		i++
		switch format[i] {
		case 'a':
			b.WriteString(t.Format("Mon"))
		case 'A':
			b.WriteString(t.Format("Monday"))
		case 'w':
			b.WriteString(strconv.Itoa(int(t.Weekday())))
		case 'd':
			b.WriteString(t.Format("02"))
		case 'b':
			b.WriteString(t.Format("Jan"))
		case 'B':
			b.WriteString(t.Format("January"))
		case 'm':
			b.WriteString(t.Format("01"))
		case 'y':
			b.WriteString(t.Format("06"))
		case 'Y':
			b.WriteString(fmt.Sprintf("%04d", t.Year()))
		case 'H':
			b.WriteString(t.Format("15"))
		case 'I':
			b.WriteString(t.Format("03"))
		case 'p':
			b.WriteString(t.Format("PM"))
		case 'M':
			b.WriteString(t.Format("04"))
		case 'S':
			b.WriteString(t.Format("05"))
		case 'f':
			b.WriteString(fmt.Sprintf("%06d", t.Nanosecond()/1000))
		case 'z':
			b.WriteString(t.Format("-0700"))
		case 'Z':
			b.WriteString(t.Format("MST"))
		case 'j':
			b.WriteString(fmt.Sprintf("%03d", t.YearDay()))
		case 'x':
			b.WriteString(t.Format("01/02/06"))
		case 'X':
			b.WriteString(t.Format("15:04:05"))
		case 'c':
			b.WriteString(t.Format("Mon Jan _2 15:04:05 2006"))
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte('%')
			b.WriteByte(format[i])
		}
	}
	return b.String()
}

var eeTemplateFiltersOnce sync.Once

// custom_filters.py: as_tz and local_ips, registered once on gonja's filter set.
func eeTemplateFilters() {
	eeTemplateFiltersOnce.Do(func() {
		_ = builtins.Filters.Register("as_tz", func(_ *exec.Evaluator, in *exec.Value, params *exec.VarArgs) *exec.Value {
			d, ok := in.Interface().(eeDatetime)
			if !ok || len(params.Args) < 1 {
				return exec.AsValue(errors.New("as_tz expects a datetime and a time zone"))
			}
			loc, err := time.LoadLocation(params.Args[0].String())
			if err != nil {
				return exec.AsValue(err)
			}
			format := "%b %d %Y, %I:%M %p"
			if len(params.Args) > 1 {
				format = params.Args[1].String()
			} else if kw, ok := params.KwArgs["format"]; ok {
				format = kw.String()
			}
			return exec.AsValue(eeStrftime(d.t.In(loc), format))
		})
		_ = builtins.Filters.Register("local_ips", func(_ *exec.Evaluator, in *exec.Value, _ *exec.VarArgs) *exec.Value {
			return exec.AsValue(eeLocalIPs(in.Interface()))
		})
	})
}

func eeLocalIPs(wmi any) []any {
	out := []any{}
	detail, _ := wmi.(map[string]any)
	configs, _ := detail["network_config"].([]any)
	for _, config := range configs {
		entries, _ := config.([]any)
		for _, entry := range entries {
			item, _ := entry.(map[string]any)
			addresses, ok := item["IPAddress"].([]any)
			if !ok {
				continue
			}
			for _, address := range addresses {
				if s, ok := address.(string); ok && !strings.Contains(s, ":") && net.ParseIP(s) != nil {
					out = append(out, s)
				}
			}
			break // Python takes the first entry that has an IPAddress key
		}
	}
	return out
}

// eeTemplateLoader is db_template_loader over the templates preloaded by eeRender.
type eeTemplateLoader map[string]string

func (l eeTemplateLoader) Read(name string) (io.Reader, error) {
	body, ok := l[name]
	if !ok {
		return nil, fmt.Errorf("template %q not found", name)
	}
	return strings.NewReader(body), nil
}

func (l eeTemplateLoader) Resolve(name string) (string, error)    { return name, nil }
func (l eeTemplateLoader) Inherit(string) (loaders.Loader, error) { return l, nil }

// eeLimitedWriter stops runaway templates from exhausting memory.
type eeLimitedWriter struct {
	bytes.Buffer
	left int
}

func (w *eeLimitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		return 0, errors.New("rendered report exceeds 32 MiB")
	}
	w.left -= len(p)
	return w.Buffer.Write(p)
}

func eeTemplateGlobals() map[string]any {
	now := func(args *exec.VarArgs) *exec.Value {
		zone := (*exec.Value)(nil)
		if len(args.Args) == 1 {
			zone = args.Args[0]
		} else if tz, ok := args.KwArgs["tz"]; ok {
			zone = tz
		}
		if zone == nil {
			return exec.AsValue(eeDatetime{t: time.Now(), naive: true})
		}
		loc, err := eeZoneArg(zone)
		if err != nil {
			return exec.AsValue(err)
		}
		return exec.AsValue(eeDatetime{t: time.Now().In(loc)})
	}
	return map[string]any{
		"datetime": map[string]any{
			"datetime": map[string]any{
				"now":    now,
				"utcnow": func(*exec.VarArgs) *exec.Value { return exec.AsValue(eeDatetime{t: time.Now().UTC(), naive: true}) },
			},
			"timezone": map[string]any{"utc": eeZone{time.UTC}},
		},
		"ZoneInfo": func(args *exec.VarArgs) *exec.Value {
			if len(args.Args) != 1 || !args.Args[0].IsString() {
				return exec.AsValue(errors.New("ZoneInfo() takes a time zone key"))
			}
			loc, err := time.LoadLocation(args.Args[0].String())
			if err != nil {
				return exec.AsValue(fmt.Errorf("No time zone found with key %s", args.Args[0].String()))
			}
			return exec.AsValue(eeZone{loc})
		},
	}
}

// eeRenderTemplate parses and renders one template (worker process only);
// Jinja comments are {= =} because {# collides with CSS selectors.
func eeRenderTemplate(source string, data map[string]any, templates map[string]string) (string, error) {
	eeTemplateFilters()
	cfg := config.New()
	cfg.CommentStartString, cfg.CommentEndString = "{=", "=}"
	// Report data (hostnames, software names, event texts …) comes from agents
	// and users: escape it like Django templates. Templates mark deliberate
	// HTML with |safe; the report CSS is the template author's own.
	cfg.AutoEscape = true
	if css, ok := data["css"].(string); ok {
		data["css"] = exec.AsSafeValue(css)
	}
	root := "__qdt_report_root__"
	shifted, err := loaders.NewShiftedLoader(root, strings.NewReader(source), eeTemplateLoader(templates))
	if err != nil {
		return "", err
	}
	loader := eeCountingLoader{shifted, new(int)}
	env := &exec.Environment{
		Context:           exec.EmptyContext().Update(builtins.GlobalFunctions).Update(exec.NewContext(eeTemplateGlobals())),
		Filters:           builtins.Filters,
		Tests:             builtins.Tests,
		ControlStructures: builtins.ControlStructures,
		Methods:           builtins.Methods,
	}
	tpl, err := exec.NewTemplate(root, cfg, loader, env)
	if err != nil {
		return "", err
	}
	out := &eeLimitedWriter{left: 32 << 20}
	// CPU, memory and stack are bounded by the worker process (eereport_worker.go).
	if err := tpl.Execute(out, exec.NewContext(data)); err != nil {
		return "", err
	}
	return out.String(), nil
}

var (
	eeJinjaBlockLine = regexp.MustCompile(`(\{%.*%\})`)
	eeJinjaComment   = regexp.MustCompile(`<!--- (\{%.*%\}) -->`)
	eeJinjaVariable  = regexp.MustCompile(`\{\{.*?\}\}`)
	eeJinjaToken     = regexp.MustCompile(`QDTJINJA(\d+)X`)
	eeMarkdown       = goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.DefinitionList),
		goldmark.WithParserOptions(gmparser.WithAttribute()),
		goldmark.WithRendererOptions(gmhtml.WithHardWraps(), gmhtml.WithUnsafe()),
	)
)

// eeMarkdownToHTML is Markdown.convert with IgnoreJinjaExtension: block tags
// travel through an HTML comment, {{ }} expressions through opaque tokens so
// Markdown cannot escape their quotes or emphasize their underscores.
func eeMarkdownToHTML(source string) (string, error) {
	var saved []string
	protected := eeJinjaVariable.ReplaceAllStringFunc(source, func(m string) string {
		saved = append(saved, m)
		return fmt.Sprintf("QDTJINJA%dX", len(saved)-1)
	})
	lines := strings.Split(protected, "\n")
	for i, line := range lines {
		if m := eeJinjaBlockLine.FindString(line); m != "" {
			lines[i] = strings.Replace(line, m, "<!--- "+m+" -->", 1)
		}
	}
	var out bytes.Buffer
	if err := eeMarkdown.Convert([]byte(strings.Join(lines, "\n")), &out); err != nil {
		return "", err
	}
	html := eeJinjaComment.ReplaceAllString(out.String(), "$1")
	return eeJinjaToken.ReplaceAllStringFunc(html, func(m string) string {
		i, _ := strconv.Atoi(eeJinjaToken.FindStringSubmatch(m)[1])
		if i < len(saved) {
			return saved[i]
		}
		return m
	}), nil
}

// eeYAML is yaml.safe_load preserving mapping order.
func eeYAML(text string) (any, error) {
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(text), &node); err != nil {
		return nil, err
	}
	if len(node.Content) == 0 {
		return nil, nil
	}
	budget := 100000 // alias expansion (billion laughs) and huge documents
	return eeYAMLNode(node.Content[0], 0, &budget)
}

func eeYAMLNode(node *yaml.Node, depth int, budget *int) (any, error) {
	if *budget--; *budget < 0 {
		return nil, errors.New("template variables expand to too many YAML nodes")
	}
	if depth > 64 {
		return nil, errors.New("YAML nesting is too deep")
	}
	switch node.Kind {
	case yaml.AliasNode:
		return eeYAMLNode(node.Alias, depth+1, budget)
	case yaml.MappingNode:
		m := newEEOrderedMap()
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := eeYAMLNode(node.Content[i+1], depth+1, budget)
			if err != nil {
				return nil, err
			}
			if node.Content[i].Tag == "!!merge" {
				if merged, ok := value.(*eeOrderedMap); ok {
					for _, k := range merged.keys {
						if _, exists := m.values[k]; !exists {
							m.set(k, merged.values[k])
						}
					}
				}
				continue
			}
			m.set(node.Content[i].Value, value)
		}
		return m, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := eeYAMLNode(item, depth+1, budget)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	}
	var value any
	if err := node.Decode(&value); err != nil {
		return nil, err
	}
	switch v := value.(type) {
	case int:
		return int64(v), nil
	case uint64:
		return float64(v), nil
	case time.Time:
		return eeDatetime{t: v, naive: len(node.Value) <= 10 || !strings.ContainsAny(node.Value[10:], "Zz+-")}, nil
	}
	return value, nil
}

// eePyStr is str(value) for substitution into the variables text.
func eePyStr(value any) string {
	switch v := value.(type) {
	case *eeOrderedMap:
		if name, ok := v.values["hostname"].(string); ok {
			return name // Agent.__str__
		}
		if name, ok := v.values["name"].(string); ok {
			return name // Client/Site.__str__
		}
	case eeDatetime:
		return v.String()
	}
	text, err := pyStrValue(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return text
}

func eeValueTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case bool:
		return v
	case int64:
		return v != 0
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	}
	return true
}

var eeDependencyValue = regexp.MustCompile(`(\{\{\s*(.*)\s*\}\})`)

// eePrepVariables is prep_variables_for_template: dependencies, YAML, data sources.
func eePrepVariables(db *gorm.DB, p *accounts.Principal, text string, dependencies *eeOrderedMap, limit int) (*eeOrderedMap, error) {
	if dependencies == nil {
		dependencies = newEEOrderedMap()
	}
	for _, dep := range []string{"client", "site", "agent"} {
		raw, ok := dependencies.values[dep]
		if !ok {
			continue
		}
		lookup := "id"
		if dep == "agent" {
			lookup = "agent_id"
		}
		filter := newEEOrderedMap()
		filter.set(lookup, raw)
		source := newEEOrderedMap()
		source.set("model", dep)
		source.set("get", filter)
		row, err := eeDSLRun(db, p, source, 0)
		if err != nil {
			return nil, err
		}
		dependencies.set(dep, row)
	}
	for _, match := range reDBValue.FindAllStringSubmatch(text, -1) {
		row, ok := dependencies.values[match[2]].(*eeOrderedMap)
		if match[2] == "global" || !ok {
			continue // global.* stays unresolved: GlobalKVStore values are secrets
		}
		id, _ := row.values["id"].(int64)
		value, err := newScriptValueResolver(db, match[2], id)(match[2] + "." + match[3])
		if errors.Is(err, ErrScriptValueMissing) {
			continue
		}
		if err != nil {
			return nil, notifyError(err.Error())
		}
		if eeValueTruthy(value) {
			text = strings.ReplaceAll(text, match[1], eePyStr(value))
		}
	}
	for _, match := range eeDependencyValue.FindAllStringSubmatch(text, -1) {
		if value, ok := dependencies.values[match[2]]; ok && eeValueTruthy(value) {
			text = strings.ReplaceAll(text, match[1], eePyStr(value))
		}
	}
	loaded, err := eeYAML(text)
	if err != nil {
		return nil, notifyError(err.Error())
	}
	variables, ok := loaded.(*eeOrderedMap)
	if loaded == nil {
		variables, ok = newEEOrderedMap(), true
	}
	if !ok {
		return nil, notifyError("Template variables must be a YAML mapping.")
	}
	for _, key := range dependencies.keys {
		variables.set(key, dependencies.values[key])
	}
	if sources, ok := variables.values["data_sources"].(*eeOrderedMap); ok {
		total := 0
		for _, key := range sources.keys {
			if source, ok := sources.values[key].(*eeOrderedMap); ok {
				result, err := eeDSLRun(db, p, source, limit)
				if err != nil {
					return nil, err
				}
				if rows, ok := result.([]any); ok {
					if total += len(rows); total > eeDSLMaxRows {
						return nil, notifyError(fmt.Sprintf("Data sources returned more than %d rows in total; add filters or limits.", eeDSLMaxRows))
					}
				}
				sources.set(key, result)
			}
		}
	}
	if charts, ok := variables.values["charts"].(*eeOrderedMap); ok && len(charts.keys) > 0 {
		return nil, notifyError("Charts are not supported by the native report renderer yet.")
	}
	return variables, nil
}

var reAssetURL = regexp.MustCompile(`(asset://([0-9a-f]{8}-[0-9a-f]{4}-[0-5][0-9a-f]{3}-[089ab][0-9a-f]{3}-[0-9a-f]{12}))`)

// eeNormalizeAssets is normalize_asset_url for html/plaintext output.
func (s *Server) eeNormalizeAssets(c fiber.Ctx, db *gorm.DB, text, format string) (string, error) {
	store := s.eeAssets(c)
	for _, match := range reAssetURL.FindAllStringSubmatch(text, -1) {
		var files []string
		if err := db.Table("reporting_reportasset").Where("id = ?", match[2]).Limit(1).Pluck("file", &files).Error; err != nil {
			return "", err
		}
		if len(files) == 0 {
			continue
		}
		if format == "html" {
			text = strings.ReplaceAll(text, "asset://"+match[2], store.url(files[0])+"?id="+match[2])
			continue
		}
		path, err := store.path(files[0])
		if err != nil {
			continue
		}
		text = strings.ReplaceAll(text, match[1], "file://"+path)
	}
	return text, nil
}

// eeJSONField decodes a DRF JSONField value (dependencies are keyed lookups,
// so object key order does not matter here).
func eeJSONField(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return eeFromJSON(value), nil
}

func (s *Server) eePreview(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	problems := validationError{}
	text := func(key string, required, blank bool) string {
		raw, ok := input[key]
		if !ok {
			if required {
				problems[key] = []string{"This field is required."}
			}
			return ""
		}
		var v string
		if jsonType(raw) == "NoneType" {
			problems[key] = []string{"This field may not be null."}
		} else if jsonType(raw) != "str" || json.Unmarshal(raw, &v) != nil {
			problems[key] = []string{"Not a valid string."}
		} else if v == "" && !blank {
			problems[key] = []string{"This field may not be blank."}
		}
		return v
	}
	templateMD := text("template_md", true, false)
	templateType := text("type", true, false)
	css := text("template_css", false, true)
	format := text("format", true, false)
	if _, bad := problems["format"]; !bad && format != "html" && format != "pdf" && format != "plaintext" {
		problems["format"] = []string{fmt.Sprintf(`"%s" is not a valid choice.`, format)}
	}
	var htmlTemplate *int64
	if raw, ok := input["template_html"]; ok && jsonType(raw) != "NoneType" {
		id, ok := alertQueryInteger(raw)
		if !ok {
			problems["template_html"] = []string{"A valid integer is required."}
		}
		htmlTemplate = &id
	}
	for _, key := range []string{"template_variables", "dependencies"} {
		if raw, ok := input[key]; !ok {
			problems[key] = []string{"This field is required."}
		} else if jsonType(raw) == "NoneType" {
			problems[key] = []string{"This field may not be null."}
		}
	}
	debug := false
	if raw, ok := input["debug"]; ok && json.Unmarshal(raw, &debug) != nil {
		problems["debug"] = []string{"Must be a valid boolean."}
	}
	if len(problems) > 0 {
		return problems
	}
	if format == "pdf" {
		return eeRenderUnavailableHandler(c)
	}
	ctx, cancel := context.WithTimeout(c.Context(), 60*time.Second)
	defer cancel()
	db := s.DB.WithContext(ctx)
	html, variables, err := s.eeGenerateHTML(db, principal(c), templateMD, templateType, css, htmlTemplate, input["template_variables"], input["dependencies"])
	if err != nil {
		return writeError(c, err)
	}
	if debug {
		return c.JSON(fiber.Map{"template": html, "variables": variables})
	}
	html, err = s.eeNormalizeAssets(c, db, html, format)
	if err != nil {
		return err
	}
	return c.JSON(html)
}

// eeGenerateHTML is generate_html.
func (s *Server) eeGenerateHTML(db *gorm.DB, p *accounts.Principal, template, templateType, css string, htmlTemplate *int64, rawVariables, rawDependencies json.RawMessage) (string, *eeOrderedMap, error) {
	var variablesText string
	if jsonType(rawVariables) != "str" || json.Unmarshal(rawVariables, &variablesText) != nil {
		return "", nil, notifyError("expected string or bytes-like object")
	}
	deps, err := eeJSONField(rawDependencies)
	if err != nil {
		return "", nil, err
	}
	dependencies, _ := deps.(*eeOrderedMap)
	source := template
	if templateType == "markdown" {
		if source, err = eeMarkdownToHTML(template); err != nil {
			return "", nil, notifyError(err.Error())
		}
	}
	if htmlTemplate != nil {
		var names []string
		if err := db.Table("reporting_reporthtmltemplate").Where("id = ?", *htmlTemplate).Limit(1).Pluck("name", &names).Error; err != nil {
			return "", nil, err
		}
		if len(names) == 1 {
			source = fmt.Sprintf("{%% extends %q %%}\n%s", names[0], source)
		}
	}
	variables, err := eePrepVariables(db, p, variablesText, dependencies, 0)
	if err != nil {
		return "", nil, err
	}
	data := map[string]any{}
	for _, key := range variables.keys {
		data[key] = eeTemplateValue(variables.values[key])
	}
	data["css"] = css
	html, err := eeRender(db, source, data)
	if err != nil {
		return "", nil, notifyError(err.Error())
	}
	return html, variables, nil
}

func (s *Server) eeAnalysis(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	raw, ok := input["variables"]
	if !ok || jsonType(raw) == "NoneType" {
		return c.Status(400).JSON("'variables' is required")
	}
	var text string
	if jsonType(raw) != "str" || json.Unmarshal(raw, &text) != nil {
		return c.Status(400).JSON("expected string or bytes-like object")
	}
	var dependencies *eeOrderedMap
	if rawDeps, ok := input["dependencies"]; ok && jsonType(rawDeps) != "NoneType" {
		deps, err := eeJSONField(rawDeps)
		if err != nil {
			return err
		}
		dependencies, _ = deps.(*eeOrderedMap)
	}
	ctx, cancel := context.WithTimeout(c.Context(), 60*time.Second)
	defer cancel()
	variables, err := eePrepVariables(s.DB.WithContext(ctx), principal(c), text, dependencies, 1)
	if err != nil {
		return writeError(c, err)
	}
	if len(variables.keys) == 0 {
		return drfEmpty(c)
	}
	out := newEEOrderedMap()
	eeDotNotation(variables, "", out)
	return c.JSON(out)
}

func eePyTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case string:
		return "str"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case eeDatetime:
		return "datetime"
	}
	return fmt.Sprintf("%T", value)
}

// eeDotNotation is GetAllowedValues._get_dot_notation.
func eeDotNotation(m *eeOrderedMap, parent string, out *eeOrderedMap) {
	for _, k := range m.keys {
		key := k
		if parent != "" {
			key = parent + "." + k
		}
		switch v := m.values[k].(type) {
		case *eeOrderedMap:
			out.set(key, "Object")
			eeDotNotation(v, key, out)
		case []any:
			out.set(key, fmt.Sprintf("Array (%d Results)", len(v)))
			if len(v) > 0 {
				if item, ok := v[0].(*eeOrderedMap); ok {
					eeDotNotation(item, key+"[0]", out)
				} else {
					out.set(key+"[0]", eePyTypeName(v[0]))
				}
			}
		default:
			out.set(key, eePyTypeName(v))
		}
	}
}
