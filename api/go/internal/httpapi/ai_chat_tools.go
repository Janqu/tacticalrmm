package httpapi

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/cmdsafety"
)

// The 45 tools of Django's qdt_mcp server (names, docstrings, parameters,
// defaults and read-only flags verified against qdt_mcp/server.py). Schemas
// come from the native Go MCP catalog (output/qdt-rmm-go), which lives in
// another module's internal package and therefore cannot be imported.
//
//go:embed ai_chat_tools.json
var aiChatToolsJSON []byte

type aiChatTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	ReadOnly    bool           `json:"readOnly"`
	InputSchema map[string]any `json:"inputSchema"`
}

var aiChatTools, aiChatToolIndex = func() ([]aiChatTool, map[string]aiChatTool) {
	var tools []aiChatTool
	decoder := json.NewDecoder(bytes.NewReader(aiChatToolsJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&tools); err != nil {
		panic(err)
	}
	index := make(map[string]aiChatTool, len(tools))
	for _, tool := range tools {
		index[tool.Name] = tool
	}
	return tools, index
}()

// aiCall performs one request against this API as the chat's calling user.
type aiCall func(method, path string, query url.Values, body any) (any, error)

// aiInternalCall dispatches in-process through the full Fiber app with the
// caller's own credential, so authentication, role permissions, client/site
// scoping, audit logging and route timeouts apply exactly as for a direct call
// (Django instead minted a per-user "ai-chat-<pk>" API key for the same effect).
func aiInternalCall(ctx context.Context, api http.Handler, authorization, apiKey string) aiCall {
	return func(method, path string, query url.Values, data any) (any, error) {
		var body []byte
		if data != nil {
			raw, err := json.Marshal(data)
			if err != nil {
				return nil, err
			}
			body = raw
		}
		target := path
		if encoded := query.Encode(); encoded != "" {
			target += "?" + encoded
		}
		req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+target, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("%s %s failed: invalid request", method, path)
		}
		// Fiber's adaptor reads the server-side RequestURI.
		req.RequestURI = target
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		if apiKey != "" {
			req.Header.Set("X-API-KEY", apiKey)
		}
		if data != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		api.ServeHTTP(out, req)
		text := out.Body.String()
		if out.Code >= 400 {
			// Same as qdt_mcp._api: the reason is in the body; it is the caller's own data.
			if r := []rune(text); len(r) > 500 {
				text = string(r[:500])
			}
			return nil, fmt.Errorf("%s %s failed [%d]: %s", method, path, out.Code, text)
		}
		if out.Body.Len() == 0 {
			return map[string]any{"ok": true}, nil
		}
		var result any
		decoder := json.NewDecoder(out.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&result); err != nil {
			return nil, fmt.Errorf("%s %s returned invalid JSON", method, path)
		}
		return result, nil
	}
}

// aiRunTool mirrors qdt_mcp.executor.execute_mcp_tool's outcome envelope.
func aiRunTool(name string, arguments any, call aiCall) map[string]any {
	tool, ok := aiChatToolIndex[name]
	if !ok {
		return map[string]any{"ok": false, "error": "Unknown tool: " + name}
	}
	args, err := aiPrepareArgs(tool, arguments)
	if err == nil {
		var result any
		if result, err = aiDispatch(name, args, call); err == nil {
			return map[string]any{"ok": true, "result": result}
		}
	}
	return map[string]any{"ok": false, "error": err.Error()}
}

// aiPrepareArgs validates against the tool schema and fills defaults into a
// copy. Django called the Python functions without validation, so a wrong
// type only failed later; here it is rejected before any API request.
func aiPrepareArgs(tool aiChatTool, arguments any) (map[string]any, error) {
	given, ok := arguments.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s() arguments must be an object", tool.Name)
	}
	props, _ := tool.InputSchema["properties"].(map[string]any)
	args := map[string]any{}
	for key, value := range given {
		schema, known := props[key].(map[string]any)
		if !known {
			return nil, fmt.Errorf("%s() got an unexpected keyword argument '%s'", tool.Name, key)
		}
		normalized, valid := aiSchemaValue(schema, value)
		if !valid {
			return nil, fmt.Errorf("%s() got an invalid value for argument '%s'", tool.Name, key)
		}
		args[key] = normalized
	}
	required, _ := tool.InputSchema["required"].([]any)
	for _, key := range required {
		if _, ok := args[key.(string)]; !ok {
			return nil, fmt.Errorf("%s() missing required argument: '%s'", tool.Name, key)
		}
	}
	for key, raw := range props {
		if _, ok := args[key]; !ok {
			args[key] = raw.(map[string]any)["default"]
		}
	}
	return args, nil
}

var aiPatternCache = map[string]*regexp.Regexp{}

func init() {
	for _, tool := range aiChatTools {
		props, _ := tool.InputSchema["properties"].(map[string]any)
		for _, p := range props {
			if pattern, ok := p.(map[string]any)["pattern"].(string); ok {
				aiPatternCache[pattern] = regexp.MustCompile(pattern)
			}
		}
	}
}

// aiSchemaValue checks the JSON-schema subset used by the catalog (type,
// anyOf, enum, pattern, minimum, maximum, items) and normalizes integers.
func aiSchemaValue(schema map[string]any, value any) (any, bool) {
	if branches, ok := schema["anyOf"].([]any); ok {
		matched := false
		for _, branch := range branches {
			if v, ok := aiSchemaValue(branch.(map[string]any), value); ok {
				value, matched = v, true
				break
			}
		}
		if !matched {
			return nil, false
		}
	}
	if kind, ok := schema["type"].(string); ok {
		switch kind {
		case "null":
			if value != nil {
				return nil, false
			}
		case "string":
			if _, ok := value.(string); !ok {
				return nil, false
			}
		case "boolean":
			if _, ok := value.(bool); !ok {
				return nil, false
			}
		case "object":
			if _, ok := value.(map[string]any); !ok {
				return nil, false
			}
		case "array":
			items, ok := value.([]any)
			if !ok {
				return nil, false
			}
			if itemSchema, ok := schema["items"].(map[string]any); ok {
				copied := make([]any, len(items))
				for i, item := range items {
					if copied[i], ok = aiSchemaValue(itemSchema, item); !ok {
						return nil, false
					}
				}
				value = copied
			}
		case "integer", "number":
			n, ok := value.(json.Number)
			if !ok {
				return nil, false
			}
			f, err := n.Float64()
			if err != nil || math.IsInf(f, 0) {
				return nil, false
			}
			if kind == "integer" {
				if f != math.Trunc(f) || math.Abs(f) > 1<<53 {
					return nil, false
				}
				value = json.Number(strconv.FormatInt(int64(f), 10))
			}
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		found := false
		for _, option := range enum {
			if option == value {
				found = true
			}
		}
		if !found {
			return nil, false
		}
	}
	if n, ok := value.(json.Number); ok {
		f, _ := n.Float64()
		if limit, ok := schema["minimum"].(json.Number); ok {
			if min, _ := limit.Float64(); f < min {
				return nil, false
			}
		}
		if limit, ok := schema["maximum"].(json.Number); ok {
			if max, _ := limit.Float64(); f > max {
				return nil, false
			}
		}
	}
	if text, ok := value.(string); ok {
		if pattern, ok := schema["pattern"].(string); ok && !aiPatternCache[pattern].MatchString(text) {
			return nil, false
		}
	}
	return value, true
}

// aiCheckText applies the catastrophic-command block (qdt_mcp/safety.py).
func aiCheckText(value any) error {
	if !pyTruthy(value) {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("expected string or bytes-like object")
	}
	return cmdsafety.Check(text)
}

// aiPick is qdt_mcp._pick: every field is present, missing ones as null.
func aiPick(obj map[string]any, fields string) map[string]any {
	out := map[string]any{}
	for _, field := range strings.Fields(fields) {
		out[field] = obj[field]
	}
	return out
}

func aiRows(value any) ([]map[string]any, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected API response: expected a list")
	}
	rows := make([]map[string]any, 0, len(list))
	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unexpected API response: expected objects")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func aiSortDesc(rows []map[string]any, key func(map[string]any) string) {
	sort.SliceStable(rows, func(i, j int) bool { return key(rows[i]) > key(rows[j]) })
}

func aiField(field string) func(map[string]any) string {
	return func(row map[string]any) string {
		if !pyTruthy(row[field]) {
			return ""
		}
		return pyStr(row[field])
	}
}

func aiLimit(rows []map[string]any, limit any) []map[string]any {
	n, _ := strconv.Atoi(fmt.Sprint(limit))
	if n >= 0 && n < len(rows) {
		return rows[:n]
	}
	return rows
}

func aiContains(row map[string]any, needle string, fields ...string) bool {
	for _, field := range fields {
		if !pyTruthy(row[field]) {
			continue
		}
		if strings.Contains(strings.ToLower(pyStr(row[field])), needle) {
			return true
		}
	}
	return false
}

// aiDispatch ports each qdt_mcp.server tool onto the same REST paths.
func aiDispatch(name string, a map[string]any, call aiCall) (any, error) {
	seg := func(key string) string { return url.PathEscape(pyStr(a[key])) }
	agent := "/agents/" + seg("agent_id") + "/"
	get := func(path string) (any, error) { return call("GET", path, nil, nil) }
	listOf := func(path string, query url.Values) ([]map[string]any, error) {
		value, err := call("GET", path, query, nil)
		if err != nil {
			return nil, err
		}
		return aiRows(value)
	}
	resource := "checks"
	if a["kind"] == "task" {
		resource = "tasks"
	}
	if mcpWazuhTools[name] || mcpSensorTools[name] || mcpAISkillTools[name] || name == "search_software" || name == "get_ticket" {
		return executeMCPTool(name, a, mcpAPICall(call))
	}
	switch name {
	case "list_clients":
		rows, err := listOf("/clients/", nil)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(rows))
		for _, c := range rows {
			item := aiPick(c, "id name agent_count failing_checks maintenance_mode")
			sites := []any{}
			if list, ok := c["sites"].([]any); ok {
				for _, s := range list {
					if site, ok := s.(map[string]any); ok {
						sites = append(sites, aiPick(site, "id name agent_count failing_checks"))
					}
				}
			}
			item["sites"] = sites
			out = append(out, item)
		}
		return out, nil
	case "list_alerts":
		body := map[string]any{"timeFilter": a["days"]}
		if a["include_resolved"] != true {
			body["resolvedFilter"], body["snoozedFilter"] = false, false
		}
		if pyTruthy(a["severity"]) {
			body["severityFilter"] = a["severity"]
		}
		if a["client_id"] != nil {
			body["clientFilter"] = []any{a["client_id"]}
		}
		value, err := call("PATCH", "/alerts/", nil, body)
		if err != nil {
			return nil, err
		}
		rows, err := aiRows(value)
		if err != nil {
			return nil, err
		}
		aiSortDesc(rows, aiField("alert_time"))
		return aiPickAll(aiLimit(rows, a["limit"]), "id alert_time severity alert_type message hostname agent_id client site resolved snoozed"), nil
	case "list_snmp_devices":
		query := url.Values{}
		if a["client_id"] != nil {
			query.Set("client", pyStr(a["client_id"]))
		}
		rows, err := listOf("/qdt_snmp/devices/", query)
		if err != nil {
			return nil, err
		}
		return aiPickAll(rows, "id name device_type ip site site_name client_name status enabled model_name serial last_seen last_error metric_map"), nil
	case "get_snmp_readings":
		query := url.Values{"days": {pyStr(a["days"])}}
		if pyTruthy(a["metric"]) {
			query.Set("metric", pyStr(a["metric"]))
		}
		return call("GET", "/qdt_snmp/devices/"+seg("device_id")+"/readings/", query, nil)
	case "list_agents":
		query := url.Values{}
		if a["site_id"] != nil {
			query.Set("site", pyStr(a["site_id"]))
		} else if a["client_id"] != nil {
			query.Set("client", pyStr(a["client_id"]))
		}
		if pyTruthy(a["monitoring_type"]) {
			query.Set("monitoring_type", pyStr(a["monitoring_type"]))
		}
		rows, err := listOf("/agents/", query)
		if err != nil {
			return nil, err
		}
		if pyTruthy(a["search"]) {
			rows = aiFilter(rows, func(r map[string]any) bool { return aiContains(r, strings.ToLower(pyStr(a["search"])), "hostname") })
		}
		return aiPickAll(rows, "agent_id hostname client_name site_name status plat operating_system last_seen needs_reboot monitoring_type maintenance_mode"), nil
	case "get_agent":
		value, err := get(agent)
		if err != nil {
			return nil, err
		}
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unexpected API response: expected an object")
		}
		return aiPick(obj, "agent_id hostname client site_name status plat goarch operating_system version description last_seen boot_time public_ip local_ips cpu_model total_ram disks physical_disks graphics make_model logged_in_username last_logged_in_user needs_reboot maintenance_mode monitoring_type time_zone effective_default_shell patches_last_installed"), nil
	case "ping_agent":
		return get(agent + "ping/")
	case "list_processes":
		rows, err := listOf(agent+"processes/", nil)
		if err != nil {
			return nil, err
		}
		number := func(row map[string]any, key string) float64 {
			if !pyTruthy(row[key]) {
				return 0
			}
			f, _ := strconv.ParseFloat(pyStr(row[key]), 64)
			return f
		}
		sort.SliceStable(rows, func(i, j int) bool {
			ci, cj := number(rows[i], "cpu_percent"), number(rows[j], "cpu_percent")
			if ci != cj {
				return ci > cj
			}
			return number(rows[i], "membytes") > number(rows[j], "membytes")
		})
		return aiLimit(rows, a["limit"]), nil
	case "list_services":
		rows, err := listOf("/services/"+seg("agent_id")+"/", nil)
		if err != nil {
			return nil, err
		}
		if pyTruthy(a["status"]) {
			rows = aiFilter(rows, func(r map[string]any) bool { return strings.EqualFold(aiField("status")(r), pyStr(a["status"])) })
		}
		if pyTruthy(a["search"]) {
			rows = aiFilter(rows, func(r map[string]any) bool {
				return aiContains(r, strings.ToLower(pyStr(a["search"])), "name", "display_name")
			})
		}
		return aiPickAll(aiLimit(rows, a["limit"]), "name display_name status start_type pid username"), nil
	case "list_checks":
		rows, err := listOf(agent+"checks/", nil)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(rows))
		for _, c := range rows {
			item := aiPick(c, "id readable_desc check_type")
			result, _ := c["check_result"].(map[string]any)
			for k, v := range aiPick(result, "status alert_severity last_run fail_count more_info") {
				item[k] = v
			}
			out = append(out, item)
		}
		return out, nil
	case "get_event_log":
		rows, err := listOf(agent+"eventlog/"+seg("log_type")+"/"+seg("days")+"/", nil)
		if err != nil {
			return nil, err
		}
		if pyTruthy(a["event_type"]) {
			rows = aiFilter(rows, func(r map[string]any) bool { return strings.EqualFold(aiField("eventType")(r), pyStr(a["event_type"])) })
		}
		// Same heuristic as Django: sort on a known timestamp field, else take the tail.
		if len(rows) > 0 {
			for _, key := range []string{"time", "timeGenerated", "timeWritten"} {
				if _, ok := rows[0][key]; ok {
					aiSortDesc(rows, aiField(key))
					return aiLimit(rows, a["limit"]), nil
				}
			}
		}
		n, _ := strconv.Atoi(pyStr(a["limit"]))
		if n < len(rows) {
			rows = rows[len(rows)-n:]
		}
		out := make([]map[string]any, len(rows))
		for i, row := range rows {
			out[len(rows)-1-i] = row
		}
		return out, nil
	case "get_proxmox_status":
		return get("/agents/" + seg("agent_id") + "/proxmox/status/")
	case "list_software":
		return get("/software/" + seg("agent_id") + "/")
	case "list_windows_updates":
		return get("/winupdate/" + seg("agent_id") + "/")
	case "list_pending_actions":
		return get(agent + "pendingactions/")
	case "get_agent_history":
		rows, err := listOf(agent+"history/", nil)
		if err != nil {
			return nil, err
		}
		aiSortDesc(rows, aiField("time"))
		return aiPickAll(aiLimit(rows, a["limit"]), "time type username command script_name results"), nil
	case "list_scripts":
		rows, err := listOf("/scripts/", nil)
		if err != nil {
			return nil, err
		}
		picked := make([]map[string]any, len(rows))
		for i, row := range rows {
			picked[i] = aiPick(row, "id name description shell supported_platforms args default_timeout syntax")
		}
		if pyTruthy(a["search"]) {
			picked = aiFilter(picked, func(r map[string]any) bool {
				return aiContains(r, strings.ToLower(pyStr(a["search"])), "name", "description")
			})
		}
		return picked, nil
	case "get_script":
		return get("/scripts/" + seg("script_id") + "/")
	case "list_automation_policies":
		return get("/automation/policies/")
	case "get_automation_policy", "get_alert_template":
		base, parts := "/automation/policies/"+seg("policy_id")+"/", []string{"policy", "checks", "tasks", "related"}
		if name == "get_alert_template" {
			base, parts = "/alerts/templates/"+seg("template_id")+"/", []string{"template", "related"}
		}
		out := map[string]any{}
		for i, part := range parts {
			path := base
			if i > 0 {
				path += part + "/"
			}
			value, err := get(path)
			if err != nil {
				return nil, err
			}
			out[part] = value
		}
		return out, nil
	case "get_automation_overview":
		return get("/automation/policies/overview/")
	case "save_automation_policy", "save_alert_template":
		base, id, message := "/automation/policies/", "policy_id", "name is required to create a policy"
		if name == "save_alert_template" {
			base, id, message = "/alerts/templates/", "template_id", "name is required to create an alert template"
		}
		data, _ := a["data"].(map[string]any)
		if a[id] == nil {
			if !pyTruthy(data["name"]) {
				return nil, fmt.Errorf("%s", message)
			}
			return call("POST", base, nil, data)
		}
		return call("PUT", base+seg(id)+"/", nil, data)
	case "delete_automation_policy":
		return call("DELETE", "/automation/policies/"+seg("policy_id")+"/", nil, nil)
	case "get_automation_item":
		if a["status"] == true {
			return get("/automation/" + resource + "/" + seg("item_id") + "/status/")
		}
		return get("/" + resource + "/" + seg("item_id") + "/")
	case "save_automation_item":
		data, _ := a["data"].(map[string]any)
		if a["item_id"] == nil && !pyTruthy(data["policy"]) {
			return nil, fmt.Errorf("policy is required to create a policy check/task")
		}
		kind := "check_type"
		if resource == "tasks" {
			kind = "task_type"
		}
		if a["item_id"] == nil && !pyTruthy(data[kind]) {
			return nil, fmt.Errorf("check_type/task_type is required")
		}
		if actions, ok := data["actions"]; ok {
			list, ok := actions.([]any)
			if !ok {
				return nil, fmt.Errorf("actions must be a list")
			}
			for _, item := range list {
				action, ok := item.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("each action must be an object")
				}
				if err := aiCheckText(action["command"]); err != nil {
					return nil, err
				}
			}
		}
		if a["item_id"] == nil {
			return call("POST", "/"+resource+"/", nil, data)
		}
		return call("PUT", "/"+resource+"/"+seg("item_id")+"/", nil, data)
	case "delete_automation_item":
		return call("DELETE", "/"+resource+"/"+seg("item_id")+"/", nil, nil)
	case "run_automation_task":
		return call("POST", "/tasks/"+seg("task_id")+"/run/", nil, map[string]any{"agent_id": a["agent_id"]})
	case "list_alert_templates":
		return get("/alerts/templates/")
	case "delete_alert_template":
		return call("DELETE", "/alerts/templates/"+seg("template_id")+"/", nil, nil)
	case "get_alert":
		return get("/alerts/" + seg("alert_id") + "/")
	case "update_alert":
		body := map[string]any{"type": a["action"]}
		if a["action"] == "snooze" {
			days, _ := strconv.Atoi(pyStr(a["snooze_days"]))
			if a["snooze_days"] == nil || days < 1 {
				return nil, fmt.Errorf("snooze_days must be positive")
			}
			body["snooze_days"] = a["snooze_days"]
		}
		return call("PUT", "/alerts/"+seg("alert_id")+"/", nil, body)
	case "run_command":
		if err := aiCheckText(a["command"]); err != nil {
			return nil, err
		}
		return call("POST", agent+"cmd/", nil, map[string]any{"cmd": a["command"], "shell": a["shell"], "timeout": a["timeout"], "run_as_user": a["run_as_user"]})
	case "run_script":
		return call("POST", agent+"runscript/", nil, map[string]any{"script": a["script_id"], "output": "wait",
			"args": aiList(a["args"]), "env_vars": aiList(a["env_vars"]), "timeout": a["timeout"], "run_as_user": a["run_as_user"]})
	case "run_script_code":
		if err := aiCheckText(a["code"]); err != nil {
			return nil, err
		}
		return call("POST", "/scripts/"+seg("agent_id")+"/test/", nil, map[string]any{"code": a["code"], "shell": a["shell"],
			"args": aiList(a["args"]), "env_vars": aiList(a["env_vars"]), "timeout": a["timeout"], "run_as_user": a["run_as_user"]})
	case "save_script":
		if err := aiCheckText(a["script_body"]); err != nil {
			return nil, err
		}
		payload := aiNonNil(a, "name script_body shell description category default_timeout args env_vars supported_platforms run_as_user syntax filename favorite hidden")
		if pyTruthy(a["script_id"]) {
			return call("PUT", "/scripts/"+seg("script_id")+"/", nil, payload)
		}
		if !pyTruthy(a["name"]) || !pyTruthy(a["script_body"]) || !pyTruthy(a["shell"]) {
			return nil, fmt.Errorf("name, script_body and shell are required to create a script")
		}
		if _, err := call("POST", "/scripts/", nil, payload); err != nil {
			return nil, err
		}
		// POST answers with a message, so hand back the created row for run_script.
		rows, err := listOf("/scripts/", nil)
		if err != nil {
			return nil, err
		}
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i]["name"] == a["name"] {
				return rows[i], nil
			}
		}
		return map[string]any{"ok": true, "name": a["name"]}, nil
	case "create_snmp_device":
		metricMap := a["metric_map"]
		if !pyTruthy(metricMap) {
			metricMap = map[string]any{}
		}
		return call("POST", "/qdt_snmp/devices/", nil, map[string]any{"site": a["site_id"], "name": a["name"], "ip": a["ip"],
			"device_type": a["device_type"], "community": a["community"], "port": a["port"], "metric_map": metricMap, "description": a["description"]})
	case "update_snmp_device":
		fields := aiNonNil(a, "name device_type ip port community enabled description offline_minutes metric_map")
		if len(fields) == 0 {
			return nil, fmt.Errorf("nothing to update: pass at least one field")
		}
		return call("PUT", "/qdt_snmp/devices/"+seg("device_id")+"/", nil, fields)
	case "discover_snmp_device", "scan_snmp_subnet":
		return aiSNMPProbe(name, a, call)
	case "list_snmp_device_presets":
		query := url.Values{}
		if pyTruthy(a["device_type"]) {
			query.Set("device_type", pyStr(a["device_type"]))
		}
		return call("GET", "/qdt_snmp/presets/", query, nil)
	case "kill_process":
		return call("DELETE", agent+"processes/"+seg("pid")+"/", nil, nil)
	case "control_service":
		return call("POST", "/services/"+seg("agent_id")+"/"+seg("service_name")+"/", nil, map[string]any{"sv_action": a["action"]})
	case "run_checks":
		return call("POST", "/checks/"+seg("agent_id")+"/run/", nil, nil)
	case "reboot_agent":
		return call("POST", agent+"reboot/", nil, nil)
	}
	return nil, fmt.Errorf("Unknown tool: %s", name)
}

// aiSNMPProbe uses the native /qdt_snmp/discover/ and /scan/ routes instead of
// Django's run_script_code with the probe script: same probe, but they keep
// both the site-management and script-run permission gates.
func aiSNMPProbe(name string, a map[string]any, call aiCall) (any, error) {
	key, path := "ip", "/qdt_snmp/discover/"
	if name == "scan_snmp_subnet" {
		key, path = "cidr", "/qdt_snmp/scan/"
	}
	for _, field := range []string{key, "community"} {
		if strings.Contains(pyStr(a[field]), "{{") {
			return nil, fmt.Errorf("template syntax ({{...}}) is not allowed in %s or community", key)
		}
	}
	detail, err := call("GET", "/agents/"+url.PathEscape(pyStr(a["agent_id"]))+"/", nil, nil)
	if err != nil {
		return nil, err
	}
	site := map[string]any(nil)
	if obj, ok := detail.(map[string]any); ok {
		site = obj
	}
	value, err := call("GET", "/agents/", url.Values{"detail": {"false"}, "site": {pyStr(site["site"])}}, nil)
	if err != nil {
		return nil, err
	}
	rows, err := aiRows(value)
	if err != nil {
		return nil, err
	}
	var probe any
	for _, row := range rows {
		if row["agent_id"] == a["agent_id"] {
			probe = row["id"]
		}
	}
	if site["site"] == nil || probe == nil {
		return nil, fmt.Errorf("probe agent not found")
	}
	result, err := call("POST", path, nil, map[string]any{"site": site["site"], "probe_agent": probe, key: a[key], "community": a["community"], "port": a["port"]})
	if err != nil {
		return nil, err
	}
	if obj, ok := result.(map[string]any); ok {
		if stdout, ok := obj["stdout"].(string); ok && stdout != "" {
			var parsed any
			if json.Unmarshal([]byte(stdout), &parsed) == nil {
				return parsed, nil
			}
		}
	}
	return result, nil
}

func aiPickAll(rows []map[string]any, fields string) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		out[i] = aiPick(row, fields)
	}
	return out
}

func aiFilter(rows []map[string]any, keep func(map[string]any) bool) []map[string]any {
	out := rows[:0:0]
	for _, row := range rows {
		if keep(row) {
			out = append(out, row)
		}
	}
	return out
}

func aiNonNil(a map[string]any, fields string) map[string]any {
	out := map[string]any{}
	for _, field := range strings.Fields(fields) {
		if a[field] != nil {
			out[field] = a[field]
		}
	}
	return out
}

func aiList(value any) any {
	if !pyTruthy(value) {
		return []any{}
	}
	return value
}
