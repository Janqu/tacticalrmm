package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// core.views.RunURLAction / RunTestURLAction. Unlike Django, the test endpoint
// only connects to public addresses (checked per dial, so redirects and DNS
// rebinding are covered) and expands {{global.*}} only for keystore viewers.
// ponytail: no allowlist for internal webhook targets; add a config CIDR list when one is needed.

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// urlActionPublicAddr is swapped in tests that target httptest servers.
var urlActionPublicAddr = func(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !cgnat.Contains(addr)
}

func urlActionDialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if addr, err := netip.ParseAddr(host); err != nil || !urlActionPublicAddr(addr) {
		return fmt.Errorf("URL action target %s is not a public address", host)
	}
	return nil
}

// publicHTTPClient only reaches public addresses. The check runs per dial, so
// redirects and DNS rebinding cannot reach loopback, link-local or RFC1918.
func publicHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // a proxy would dial the target on our behalf, past the address check
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: urlActionDialControl}).DialContext
	return &http.Client{Transport: transport}
}

func (s *Server) registerURLActionRun(app *fiber.App) {
	app.Patch("/core/urlaction/run/", s.authenticate, require("can_run_urlactions"), s.runURLAction)
	app.Post("/core/urlaction/run/test/", s.authenticate, require("can_run_urlactions"), s.runTestURLAction)
}

// errURLActionTemplate marks lookups Django resolves through arbitrary model
// attributes/str() fallbacks that the allowlisted resolver does not support.
var errURLActionTemplate = errors.New("This URL action uses a template value that cannot be resolved.")

func urlActionError(c fiber.Ctx, err error) error {
	if errors.Is(err, errURLActionTemplate) {
		return c.Status(400).JSON(err.Error())
	}
	return err
}

// tacticalrmm.utils.RE_DB_VALUE with Python's Unicode \w and \s.
var reDBValue = regexp.MustCompile(`(\{\{[\s\p{Z}]*(client|site|agent|global|alert)(?:\.([\p{L}\p{N}_\-\s\p{Z}\.]+))+[\s\p{Z}]*\}\})`)

// urlActionInstance is the resolved Agent/Client/Site of a URL action.
type urlActionInstance struct {
	model, class, name string
	id                 int64
	agentID            *string
}

// replaceDBValues is core.utils.find_and_replace_db_values_str (str(value) per match).
func replaceDBValues(db *gorm.DB, text string, instance *urlActionInstance) (string, error) {
	if instance == nil {
		return text, nil
	}
	resolve := newScriptValueResolver(db, instance.model, instance.id)
	for _, match := range reDBValue.FindAllStringSubmatch(text, -1) {
		value, err := resolve(match[2] + "." + match[3])
		if errors.Is(err, ErrScriptValueMissing) {
			value, err = nil, nil
		}
		if err != nil {
			if errors.Is(err, ErrUnsupportedScriptExpansion) || errors.Is(err, ErrScriptValueAmbiguous) {
				return "", errURLActionTemplate
			}
			return "", err
		}
		formatted, err := pyStrValue(value)
		if err != nil {
			return "", errURLActionTemplate
		}
		text = strings.ReplaceAll(text, match[1], formatted)
	}
	return text, nil
}

// pyStrValue is Python str() for resolved database values.
func pyStrValue(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "None", nil
	case string:
		return v, nil
	case bool:
		if v {
			return "True", nil
		}
		return "False", nil
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			text, ok := item.(string)
			if !ok {
				repr, err := pyStrValue(item)
				if err != nil || item == nil {
					return "", ErrUnsupportedScriptExpansion
				}
				items[i] = repr
				continue
			}
			quoted, err := urlActionRepr(text)
			if err != nil {
				return "", err
			}
			items[i] = quoted
		}
		return "[" + strings.Join(items, ", ") + "]", nil
	case map[string]any, ScriptObject:
		return "", ErrUnsupportedScriptExpansion // Python dict repr
	default:
		return formatScriptValue(value, "", false)
	}
}

// urlActionRepr covers printable strings without backslashes or both quote kinds.
func urlActionRepr(text string) (string, error) {
	for _, r := range text {
		if r == '\\' || !unicode.IsPrint(r) {
			return "", ErrUnsupportedScriptExpansion
		}
	}
	switch {
	case !strings.Contains(text, "'"):
		return "'" + text + "'", nil
	case !strings.Contains(text, `"`):
		return `"` + text + `"`, nil
	}
	return "", ErrUnsupportedScriptExpansion
}

const requoteSafe = "!#$%&'()*+,/:;=?@[]~"

// requoteURI is requests.utils.requote_uri.
func requoteURI(uri string) string {
	if unquoted, ok := unquoteUnreserved(uri); ok {
		return pyQuote(unquoted, requoteSafe)
	}
	return pyQuote(uri, strings.ReplaceAll(requoteSafe, "%", ""))
}

func unquoteUnreserved(uri string) (string, bool) {
	parts := strings.Split(uri, "%")
	for i := 1; i < len(parts); i++ {
		runes := []rune(parts[i])
		if len(runes) >= 2 && isAlnum(runes[0]) && isAlnum(runes[1]) {
			n, err := strconv.ParseUint(string(runes[:2]), 16, 8)
			if err != nil {
				return "", false // requests raises InvalidURL
			}
			if c := byte(n); c < 128 && (isASCIIAlnum(c) || strings.IndexByte("-._~", c) >= 0) {
				parts[i] = string(c) + string(runes[2:])
				continue
			}
		}
		parts[i] = "%" + parts[i]
	}
	return strings.Join(parts, ""), true
}

func isAlnum(r rune) bool      { return unicode.IsLetter(r) || unicode.IsDigit(r) }
func isASCIIAlnum(c byte) bool { return c < 128 && isAlnum(rune(c)) }

// pyQuote is urllib.parse.quote over UTF-8 bytes.
func pyQuote(text, safe string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if isASCIIAlnum(c) || strings.IndexByte("_.-~", c) >= 0 || strings.IndexByte(safe, c) >= 0 {
			out.WriteByte(c)
		} else {
			fmt.Fprintf(&out, "%%%02X", c)
		}
	}
	return out.String()
}

// jsonID accepts DRF-style integer keys sent as numbers or digit strings.
func jsonID(raw json.RawMessage) (int64, bool) {
	text := strings.TrimSpace(string(raw))
	var quoted string
	if json.Unmarshal(raw, &quoted) == nil {
		text = strings.TrimSpace(quoted)
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n > 0
}

func rawJSONText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	return strings.TrimSpace(string(raw))
}

// loadURLActionInstance checks _has_perm_on_* and loads the object (404 when missing).
func (s *Server) loadURLActionInstance(c fiber.Ctx, model string, raw json.RawMessage) (*urlActionInstance, error) {
	db := s.DB.WithContext(c.Context())
	if model == "agent" {
		agentID := rawJSONText(raw)
		if err := s.hasPermOnAgent(c, agentID); err != nil {
			return nil, err
		}
		var rows []struct {
			ID       int64
			Hostname string
		}
		if err := db.Table("agents_agent").Select("id, hostname").Where("agent_id = ?", agentID).Limit(1).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, agentNotFound()
		}
		return &urlActionInstance{model: "agent", class: "Agent", name: rows[0].Hostname, id: rows[0].ID, agentID: &agentID}, nil
	}
	label := map[string]string{"site": "Site", "client": "Client"}[model]
	id, ok := jsonID(raw)
	if !ok {
		return nil, fiber.NewError(404, "No "+label+" matches the given query.")
	}
	if err := hasPermOnObject(db, c, model == "site", id); err != nil {
		return nil, err
	}
	var names []string
	if err := db.Table("clients_"+model).Where("id = ?", id).Limit(1).Pluck("name", &names).Error; err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fiber.NewError(404, "No "+label+" matches the given query.")
	}
	return &urlActionInstance{model: model, class: label, name: names[0], id: id}, nil
}

func (i *urlActionInstance) auditFields() (agent *string, agentID *string, object string) {
	if i == nil {
		return nil, nil, "nonetype"
	}
	if i.model == "agent" {
		return &i.name, i.agentID, "agent"
	}
	return nil, nil, i.model
}

func (s *Server) runURLAction(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return coreError(c, err)
	}
	var instance *urlActionInstance
	for _, key := range []string{"agent_id", "site", "client"} {
		if raw, ok := input[key]; ok {
			if instance, err = s.loadURLActionInstance(c, strings.TrimSuffix(key, "_id"), raw); err != nil {
				return err
			}
			break
		}
	}
	if instance == nil {
		return c.Status(400).JSON("received an incorrect request")
	}
	db := s.DB.WithContext(c.Context())
	actionID, ok := jsonID(input["action"])
	var patterns []string
	if ok {
		if err := db.Table("core_urlaction").Where("id = ?", actionID).Limit(1).Pluck("pattern", &patterns).Error; err != nil {
			return err
		}
	}
	if len(patterns) == 0 {
		return fiber.NewError(404, "No URLAction matches the given query.")
	}
	url, err := replaceDBValues(db, patterns[0], instance)
	if err != nil {
		return urlActionError(c, err)
	}
	username := principal(c).User.Username
	agent, agentID, object := instance.auditFields()
	if err := audit.Write(db, audit.Entry{Username: username, Agent: agent, AgentID: agentID, ObjectType: object, Action: "url_action",
		Message:   fmt.Sprintf("%s ran url action: %s on %s: %s", username, patterns[0], instance.class, instance.name),
		DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
		return err
	}
	return c.JSON(requoteURI(url))
}

var urlTestParsers = map[string]parser{
	"pattern": charSpec(unlimited, false, false), "rest_body": charSpec(unlimited, false, false),
	"rest_headers":      charSpec(unlimited, false, false),
	"rest_method":       choiceSpec("get", "post", "put", "delete", "patch"),
	"run_instance_type": choiceSpec("agent", "client", "site", "none"),
	"run_instance_id":   charSpec(unlimited, true, false),
}

func (s *Server) runTestURLAction(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return coreError(c, err)
	}
	values, err := parseFields(input, urlTestParsers)
	problems, _ := err.(nestedValidation)
	if err != nil && problems == nil {
		return err
	}
	for field := range urlTestParsers {
		if _, ok := input[field]; !ok {
			if problems == nil {
				problems = nestedValidation{}
			}
			problems[field] = []string{"This field is required."}
		}
	}
	if problems != nil {
		return c.Status(400).JSON(problems)
	}
	url, body, headers := values["pattern"].(string), values["rest_body"].(string), values["rest_headers"].(string)
	method, kind := values["rest_method"].(string), values["run_instance_type"].(string)
	// The test echoes the substituted URL/body back, so it must not read the keystore for non-viewers.
	if p := principal(c); !p.Can("can_view_global_keystore") && !p.Can("can_edit_global_keystore") {
		for _, text := range []string{url, body, headers} {
			for _, match := range reDBValue.FindAllStringSubmatch(text, -1) {
				if match[2] == "global" {
					return errForbidden()
				}
			}
		}
	}
	var instance *urlActionInstance
	if kind != "none" {
		id, _ := values["run_instance_id"].(string)
		raw, _ := json.Marshal(id)
		if values["run_instance_id"] == nil {
			raw = []byte("null") // Django dereferences a missing object later (500); fail before sending
		}
		if instance, err = s.loadURLActionInstance(c, kind, raw); err != nil {
			return err
		}
	}
	db := s.DB.WithContext(c.Context())
	result, finalURL, finalBody, err := s.sendURLActionTest(c.Context(), db, url, body, headers, method, instance)
	if err != nil {
		return urlActionError(c, err)
	}
	username := principal(c).User.Username
	agent, agentID, object := instance.auditFields()
	class, name := "NoneType", "None"
	if instance != nil {
		class, name = instance.class, instance.name
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 5*time.Second)
	defer cancel()
	if err := audit.Write(s.DB.WithContext(auditCtx), audit.Entry{Username: username, Agent: agent, AgentID: agentID, ObjectType: object, Action: "url_action",
		Message:   fmt.Sprintf("%s tested url action: %s on %s: %s", username, url, class, name),
		DebugInfo: map[string]any{"ip": clientIP(c), "body": finalBody, "headers": headers}}); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"url": finalURL, "result": result, "body": finalBody})
}

// sendURLActionTest is core.utils.run_test_url_rest_action. Request failures
// become the (result, url, body) strings, as in Django; err is reserved for
// template/database errors raised before anything is sent.
func (s *Server) sendURLActionTest(ctx context.Context, db *gorm.DB, rawURL, rawBody, rawHeaders, method string, instance *urlActionInstance) (string, string, any, error) {
	url, err := replaceDBValues(db, rawURL, instance)
	if err != nil {
		return "", "", nil, err
	}
	body, err := replaceDBValues(db, rawBody, instance)
	if err != nil {
		return "", "", nil, err
	}
	headerText, err := replaceDBValues(db, rawHeaders, instance)
	if err != nil {
		return "", "", nil, err
	}
	url = requoteURI(url)
	payload := pythonJSONRoundTrip(sanitizeWebhook(body))
	fail := func(message string) (string, string, any, error) { return message, message, message, nil }
	headers, message := urlActionHeaders(headerText)
	if message != "" {
		return fail(message)
	}
	prepared, message := prepareRequestsURL(url)
	if message != "" {
		return fail(message)
	}
	var sent any // response.request.body: None for get/delete
	var reader io.Reader
	client := publicHTTPClient()
	if method != "get" && method != "delete" {
		sent, reader = payload, strings.NewReader(payload)
		client.Timeout = 8 * time.Second
	}
	request, err := http.NewRequestWithContext(ctx, strings.ToUpper(method), prepared, reader)
	if err != nil {
		return fail(err.Error())
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		var urlErr interface{ Timeout() bool }
		if errors.As(err, &urlErr) && urlErr.Timeout() {
			return fail(err.Error())
		}
		bodyText := "None"
		if sent != nil {
			bodyText = payload
		}
		return err.Error(), prepared, bodyText, nil
	}
	defer response.Body.Close()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return fail(err.Error())
	}
	if len(data) > limit {
		return fail("Response body exceeds 4 MiB.")
	}
	if response.Request != request {
		prepared = response.Request.URL.String()
		if response.Request.Method != request.Method {
			sent = nil // requests drops the body when a redirect turns the call into GET
		}
	}
	return string(data), prepared, sent, nil
}

// urlActionHeaders mirrors json.loads + requests' header handling. A non-empty
// error message is what Django returns as all three response strings.
func urlActionHeaders(text string) (map[string]string, string) {
	value, ok := decodePythonJSON(text)
	if !ok {
		if text == "" {
			return nil, ""
		}
		return nil, "'str' object has no attribute 'items'"
	}
	switch v := value.(type) {
	case nil:
		return nil, ""
	case ScriptObject:
		headers := map[string]string{}
		for _, field := range v {
			text, ok := field.Value.(string)
			if !ok {
				return nil, fmt.Sprintf("Header part (%v) from ('%s', %v) must be of type str or bytes", field.Value, field.Key, field.Value)
			}
			headers[field.Key] = text
		}
		return headers, ""
	case []any:
		if len(v) == 0 {
			return nil, ""
		}
		return nil, "'list' object has no attribute 'items'"
	case bool:
		if !v {
			return nil, ""
		}
		return nil, "'bool' object has no attribute 'items'"
	case string:
		if v == "" {
			return nil, ""
		}
		return nil, "'str' object has no attribute 'items'"
	case float64:
		if v == 0 {
			return nil, ""
		}
		return nil, "'float' object has no attribute 'items'"
	default:
		if fmt.Sprint(v) == "0" {
			return nil, ""
		}
		return nil, "'int' object has no attribute 'items'"
	}
}

// prepareRequestsURL is PreparedRequest.prepare_url plus adapter selection.
func prepareRequestsURL(url string) (string, string) {
	url = strings.TrimLeftFunc(url, unicode.IsSpace)
	repr, err := urlActionRepr(url)
	if err != nil {
		repr = strconv.Quote(url)
	}
	lower := strings.ToLower(url)
	scheme, rest, found := strings.Cut(url, "://")
	if strings.Contains(url, ":") && !strings.HasPrefix(lower, "http") || found && !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return "", "No connection adapters were found for " + repr
	}
	if !found {
		return "", fmt.Sprintf("Invalid URL %s: No scheme supplied. Perhaps you meant https://%s?", repr, url)
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	userinfo, host := "", rest[:end]
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		userinfo, host = host[:at+1], host[at+1:]
	}
	host = strings.ToLower(host) // urllib3 normalizes the host
	rest = userinfo + host + rest[end:]
	end = len(userinfo) + len(host)
	if host == "" || strings.HasPrefix(host, ":") {
		return "", fmt.Sprintf("Invalid URL %s: No host supplied", repr)
	}
	if strings.HasPrefix(host, "*") || strings.HasPrefix(host, ".") {
		return "", "URL has an invalid label."
	}
	if end == len(rest) || rest[end] != '/' {
		rest = rest[:end] + "/" + rest[end:]
	}
	return requoteURI(strings.ToLower(scheme) + "://" + rest), ""
}

// sanitizeWebhook is core.utils._sanitize_webhook.
func sanitizeWebhook(text string) string {
	var cleaned strings.Builder
	for _, r := range text {
		if r <= 0x08 || r == 0x0b || r == 0x0c || (r >= 0x0e && r <= 0x1f) || (r >= 0x7f && r <= 0x9f) {
			cleaned.WriteByte(' ')
		} else {
			cleaned.WriteRune(r)
		}
	}
	s := cleaned.String()
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && (i == 0 || s[i-1] != '\\') && (i+1 >= len(s) || strings.IndexByte(`\nrt`, s[i+1]) < 0) {
			out.WriteString(`\\`)
		} else {
			out.WriteByte(s[i])
		}
	}
	return out.String()
}

// pythonJSONRoundTrip is json.dumps(json.loads(body, strict=False)), falling
// back to json.dumps(body) when the body is not JSON.
func pythonJSONRoundTrip(body string) string {
	if value, ok := decodePythonJSON(body); ok {
		if text, err := scriptJSON(value); err == nil {
			return text
		}
	}
	return scriptJSONString(body)
}

// decodePythonJSON decodes with Python's object order, duplicate-key and
// strict=False semantics. ponytail: NaN/Infinity literals are treated as invalid.
func decodePythonJSON(text string) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(escapeJSONStringControls(text)))
	decoder.UseNumber()
	value, err := decodeOrderedJSON(decoder)
	if err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}
	return value, true
}

// escapeJSONStringControls escapes raw tab/newline/CR inside strings (strict=False).
func escapeJSONStringControls(text string) []byte {
	out := make([]byte, 0, len(text))
	inString, escaped := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case inString && escaped:
			escaped = false
		case inString && c == '\\':
			escaped = true
		case c == '"':
			inString = !inString
		case inString && c < 0x20:
			out = append(out, fmt.Sprintf(`\u%04x`, c)...)
			continue
		}
		out = append(out, c)
	}
	return out
}

func decodeOrderedJSON(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		if t == '[' {
			list := []any{}
			for decoder.More() {
				item, err := decodeOrderedJSON(decoder)
				if err != nil {
					return nil, err
				}
				list = append(list, item)
			}
			_, err := decoder.Token()
			return list, err
		}
		object := ScriptObject{}
	fields:
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			value, err := decodeOrderedJSON(decoder)
			if err != nil {
				return nil, err
			}
			for i := range object {
				if object[i].Key == key.(string) {
					object[i].Value = value // dict keeps the first position, last value
					continue fields
				}
			}
			object = append(object, ScriptObjectField{key.(string), value})
		}
		_, err := decoder.Token()
		return object, err
	case json.Number:
		if strings.ContainsAny(t.String(), ".eE") {
			n, err := strconv.ParseFloat(t.String(), 64)
			if err != nil && !math.IsInf(n, 0) {
				return nil, err
			}
			return n, nil
		}
		n, _ := new(big.Int).SetString(t.String(), 10)
		return json.Number(n.String()), nil
	default:
		return t, nil
	}
}
