package httpapi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

//go:embed mcp_blocked_commands.json
var mcpBlockedJSON []byte

var mcpBlockedPatterns = func() []*regexp.Regexp {
	var patterns []string
	if err := json.Unmarshal(mcpBlockedJSON, &patterns); err != nil {
		panic(err)
	}
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		out = append(out, regexp.MustCompile("(?i)"+p))
	}
	return out
}()

func mcpCheckCommand(value any) error {
	text, _ := value.(string)
	for _, pattern := range mcpBlockedPatterns {
		if pattern.MatchString(text) {
			return fmt.Errorf("Blocked catastrophic command pattern")
		}
	}
	return nil
}

func mcpFields(a map[string]any, keys string) map[string]any {
	out := map[string]any{}
	for _, key := range strings.Fields(keys) {
		if v, ok := a[key]; ok && v != nil {
			out[key] = v
		}
	}
	return out
}

func mcpRows(value any) []map[string]any {
	if obj, ok := value.(map[string]any); ok {
		value = obj["results"]
	}
	rows := []map[string]any{}
	if values, ok := value.([]any); ok {
		for _, item := range values {
			if row, ok := item.(map[string]any); ok {
				rows = append(rows, row)
			}
		}
	}
	return rows
}

func executeMCPTool(name string, a map[string]any, call mcpAPICall) (any, error) {
	if mcpRemoteTools[name] {
		return call("POST", "/remote-control/ai/"+name+"/", nil, a)
	}
	if mcpWazuhTools[name] {
		return executeMCPWazuh(name, a, call)
	}
	if mcpFirewallTools[name] {
		return executeMCPFirewall(name, a, call)
	}
	if mcpProxmoxTools[name] {
		return executeMCPProxmox(name, a, call)
	}
	if mcpSensorTools[name] {
		return executeMCPSensors(name, a, call)
	}
	if mcpAISkillTools[name] {
		return executeMCPAISkill(name, a, call)
	}
	if mcpArticleMediaTools[name] {
		return executeMCPArticleMedia(name, a, call)
	}
	if strings.Contains(name, "backup") {
		return executeMCPBackup(name, a, call)
	}
	if strings.Contains(name, "flow") {
		return executeMCPFlow(name, a, call)
	}
	if strings.Contains(name, "article") {
		return executeMCPArticle(name, a, call)
	}
	if strings.Contains(name, "ticket") {
		return executeMCPTicket(name, a, call)
	}
	if strings.Contains(name, "inventory_floorplan") || strings.Contains(name, "inventory_room") {
		return executeMCPFloorplan(name, a, call)
	}
	pathArg := func(key string) string { return url.PathEscape(fmt.Sprint(a[key])) }
	get := func(path string) (any, error) { return call("GET", path, nil, nil) }
	query := func(mapping map[string]string) url.Values {
		q := url.Values{}
		for key, target := range mapping {
			if value, ok := a[key]; ok && value != nil {
				q.Set(target, fmt.Sprint(value))
			}
		}
		return q
	}
	device := "/qdt_snmp/devices/" + pathArg("device_id") + "/"
	asset := "/qdt_inventory/assets/" + pathArg("asset_id") + "/"
	agent := "/agents/" + pathArg("agent_id") + "/"
	// These paths are constants plus schema-validated path components; callers
	// never supply URLs or HTTP methods and credentials never leave this process.
	simple := map[string]string{
		"list_agent_tasks": agent + "tasks/",
		"take_screenshot":  agent + "screenshot/",
		"ping_agent":       agent + "ping/", "list_software": "/software/" + pathArg("agent_id") + "/",
		"list_windows_updates": "/winupdate/" + pathArg("agent_id") + "/", "list_pending_actions": agent + "pendingactions/",
		"get_script": "/scripts/" + pathArg("script_id") + "/", "list_automation_policies": "/automation/policies/",
		"get_automation_overview": "/automation/policies/overview/", "list_alert_templates": "/alerts/templates/",
		"get_alert": "/alerts/" + pathArg("alert_id") + "/", "get_inventory_asset": asset,
		"get_inventory_options": "/qdt_inventory/options/", "list_inventory_profiles": "/qdt_inventory/profiles/",
		"get_snmp_device": device, "get_snmp_site_probe": "/qdt_snmp/sites/" + pathArg("site_id") + "/probe/",
	}
	if path, ok := simple[name]; ok {
		if name == "take_screenshot" {
			return call("POST", path, nil, map[string]any{})
		}
		return get(path)
	}
	switch name {
	case "search_software":
		return call("GET", "/software/search/", query(map[string]string{"name": "name", "client": "client"}), nil)
	case "get_latest_snmp_readings", "list_snmp_devices":
		q := query(map[string]string{"site_id": "site", "client_id": "client"})
		if q.Get("site") != "" {
			q.Del("client")
		}
		path := "/qdt_snmp/latest/"
		if name == "list_snmp_devices" {
			path = "/qdt_snmp/devices/"
		}
		return call("GET", path, q, nil)
	case "get_snmp_readings":
		return call("GET", device+"readings/", query(map[string]string{"metric": "metric", "days": "days"}), nil)
	case "list_snmp_device_presets":
		return call("GET", "/qdt_snmp/presets/", query(map[string]string{"device_type": "device_type"}), nil)
	case "list_inventory_assets":
		return call("GET", "/qdt_inventory/assets/", query(map[string]string{"site_id": "site", "profile_id": "profile", "plan_id": "plan", "room_id": "room", "search": "search", "category": "category", "state": "state", "source": "source", "page": "page"}), nil)
	case "get_inventory_asset_history":
		return call("GET", asset+"history/", query(map[string]string{"page": "page"}), nil)
	case "list_inventory_sources":
		return call("GET", "/qdt_inventory/sources/", query(map[string]string{"site_id": "site"}), nil)
	case "create_inventory_asset":
		body := map[string]any{}
		if fields, ok := a["fields"].(map[string]any); ok {
			for k, v := range fields {
				body[k] = v
			}
		}
		body["site"], body["name"], body["inventory_number"] = a["site_id"], a["name"], a["inventory_number"]
		return call("POST", "/qdt_inventory/assets/", nil, body)
	case "update_inventory_asset":
		body := map[string]any{}
		for k, v := range a["changes"].(map[string]any) {
			body[k] = v
		}
		body["expected_version"] = a["expected_version"]
		return call("PATCH", asset, nil, body)
	case "create_inventory_from_snmp":
		return call("POST", "/qdt_inventory/from-snmp/"+pathArg("device_id")+"/", nil, map[string]any{})
	case "create_inventory_from_agent":
		return call("POST", "/qdt_inventory/from-agent/"+pathArg("agent_id")+"/", nil, map[string]any{})
	case "create_snmp_device":
		body := mcpFields(a, "name ip device_type community port metric_map description")
		body["site"] = a["site_id"]
		if body["metric_map"] == nil {
			body["metric_map"] = map[string]any{}
		}
		return call("POST", "/qdt_snmp/devices/", nil, body)
	case "update_snmp_device":
		body := mcpFields(a, "name device_type ip port community enabled description offline_minutes metric_map")
		if len(body) == 0 {
			return nil, fmt.Errorf("No changes supplied")
		}
		return call("PUT", device, nil, body)
	case "get_automation_policy", "get_alert_template":
		base := "/automation/policies/" + pathArg("policy_id") + "/"
		parts := []string{"policy", "checks", "tasks", "related"}
		if name == "get_alert_template" {
			base = "/alerts/templates/" + pathArg("template_id") + "/"
			parts = []string{"template", "related"}
		}
		out := map[string]any{}
		for i, key := range parts {
			path := base
			if i > 0 {
				path += key + "/"
			}
			v, err := get(path)
			if err != nil {
				return nil, err
			}
			out[key] = v
		}
		return out, nil
	case "save_automation_policy", "save_alert_template":
		base, id := "/automation/policies/", "policy_id"
		if name == "save_alert_template" {
			base, id = "/alerts/templates/", "template_id"
		}
		method := "POST"
		if a[id] != nil {
			method = "PUT"
			base += pathArg(id) + "/"
		} else if body, ok := a["data"].(map[string]any); !ok || body["name"] == nil || body["name"] == "" {
			return nil, fmt.Errorf("name required")
		}
		return call(method, base, nil, a["data"])
	case "delete_automation_policy":
		return call("DELETE", "/automation/policies/"+pathArg("policy_id")+"/", nil, nil)
	case "delete_alert_template":
		return call("DELETE", "/alerts/templates/"+pathArg("template_id")+"/", nil, nil)
	case "get_automation_item", "save_automation_item", "delete_automation_item":
		resource := "checks"
		if a["kind"] == "task" {
			resource = "tasks"
		}
		path := "/" + resource + "/"
		method := "GET"
		if a["item_id"] != nil {
			path += pathArg("item_id") + "/"
		}
		if name == "get_automation_item" && a["status"] == true {
			path = "/automation" + path + "status/"
		}
		if name == "delete_automation_item" {
			method = "DELETE"
		}
		if name == "save_automation_item" {
			method = "POST"
			if a["item_id"] != nil {
				method = "PUT"
			}
			body := a["data"].(map[string]any)
			if method == "POST" {
				key := "check_type"
				if resource == "tasks" {
					key = "task_type"
				}
				hasPolicy, hasAgent := body["policy"] != nil, body["agent"] != nil
				if body[key] == nil || (!hasPolicy && !(resource == "tasks" && hasAgent)) || (hasPolicy && hasAgent) {
					return nil, fmt.Errorf("item type and exactly one target required: policy, or agent for tasks")
				}
			}
			if actions, ok := body["actions"].([]any); ok {
				for _, item := range actions {
					if action, ok := item.(map[string]any); ok {
						if err := mcpCheckCommand(action["command"]); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		return call(method, path, nil, a["data"])
	case "run_automation_task":
		return call("POST", "/tasks/"+pathArg("task_id")+"/run/", nil, map[string]any{"agent_id": a["agent_id"]})
	case "update_alert":
		body := map[string]any{"type": a["action"]}
		if a["action"] == "snooze" {
			if a["snooze_days"] == nil {
				return nil, fmt.Errorf("snooze_days required")
			}
			body["snooze_days"] = a["snooze_days"]
		}
		return call("PUT", "/alerts/"+pathArg("alert_id")+"/", nil, body)
	case "kill_process":
		return call("DELETE", agent+"processes/"+pathArg("pid")+"/", nil, nil)
	case "control_service":
		return call("POST", "/services/"+pathArg("agent_id")+"/"+pathArg("service_name")+"/", nil, map[string]any{"sv_action": a["action"]})
	case "run_checks":
		return call("POST", "/checks/"+pathArg("agent_id")+"/run/", nil, nil)
	case "reboot_agent":
		return call("POST", agent+"reboot/", nil, nil)
	case "run_command", "run_script", "run_script_code", "save_script", "discover_snmp_device", "scan_snmp_subnet":
		return executeMCPScript(name, a, call)
	default:
		return executeMCPRead(name, a, call)
	}
}

func mcpLimit(rows []map[string]any, a map[string]any, stamp string) []map[string]any {
	if stamp != "" {
		sort.SliceStable(rows, func(i, j int) bool { return fmt.Sprint(rows[i][stamp]) > fmt.Sprint(rows[j][stamp]) })
	}
	if n, ok := a["limit"].(float64); ok && int(n) < len(rows) {
		rows = rows[:int(n)]
	}
	return rows
}
