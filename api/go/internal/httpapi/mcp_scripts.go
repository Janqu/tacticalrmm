package httpapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func executeMCPScript(name string, a map[string]any, call mcpAPICall) (any, error) {
	agent := url.PathEscape(fmt.Sprint(a["agent_id"]))
	for _, field := range []string{"command", "code", "script_body"} {
		if err := mcpCheckCommand(a[field]); err != nil {
			return nil, err
		}
	}
	if name == "save_script" {
		body := mcpFields(a, "name script_body shell description category default_timeout args env_vars supported_platforms run_as_user syntax filename favorite hidden")
		if a["script_id"] != nil {
			return call("PUT", "/scripts/"+fmt.Sprint(a["script_id"])+"/", nil, body)
		}
		for _, key := range []string{"name", "script_body", "shell"} {
			if body[key] == nil || body[key] == "" {
				return nil, fmt.Errorf("name, script_body and shell required")
			}
		}
		if _, err := call("POST", "/scripts/", nil, body); err != nil {
			return nil, err
		}
		value, err := call("GET", "/scripts/", nil, nil)
		if err != nil {
			return nil, err
		}
		rows := mcpRows(value)
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i]["name"] == a["name"] {
				return rows[i], nil
			}
		}
		return map[string]any{"ok": true, "name": a["name"]}, nil
	}
	body := mcpFields(a, "shell timeout run_as_user args env_vars")
	for _, key := range []string{"args", "env_vars"} {
		if body[key] == nil {
			body[key] = []string{}
		}
	}
	path := "/agents/" + agent + "/runscript/"
	switch name {
	case "run_command":
		path = "/agents/" + agent + "/cmd/"
		body = mcpFields(a, "shell timeout run_as_user")
		body["cmd"] = a["command"]
	case "run_script":
		body["script"], body["output"] = a["script_id"], "wait"
	case "run_script_code":
		path = "/scripts/" + agent + "/test/"
		body["code"] = a["code"]
	case "discover_snmp_device", "scan_snmp_subnet":
		key, flag := "ip", "--dump"
		if name == "scan_snmp_subnet" {
			key, flag = "cidr", "--scan"
		}
		for _, field := range []string{key, "community"} {
			if strings.Contains(fmt.Sprint(a[field]), "{{") {
				return nil, fmt.Errorf("Template syntax not allowed in SNMP connection values")
			}
		}
		// Use the native scoped discover/scan API (rather than generic script
		// execution) to retain both site-management and script-run permission gates.
		_ = flag
		value, err := call("GET", "/agents/", nil, nil)
		if err != nil {
			return nil, err
		}
		var probe map[string]any
		for _, row := range mcpRows(value) {
			if row["agent_id"] == a["agent_id"] {
				probe = row
				break
			}
		}
		if probe == nil {
			return nil, fmt.Errorf("Probe agent not found or outside scope")
		}
		site := probe["site_id"]
		if site == nil {
			site = probe["site"]
		}
		if site == nil || probe["id"] == nil {
			return nil, fmt.Errorf("Probe agent lacks site/ID metadata")
		}
		body = map[string]any{"site": site, "probe_agent": probe["id"], key: a[key], "community": a["community"], "port": a["port"]}
		path = "/qdt_snmp/discover/"
		if name == "scan_snmp_subnet" {
			path = "/qdt_snmp/scan/"
		}
	}
	result, err := call("POST", path, nil, body)
	if err == nil && (name == "discover_snmp_device" || name == "scan_snmp_subnet") {
		if obj, ok := result.(map[string]any); ok {
			if stdout, ok := obj["stdout"].(string); ok {
				var parsed any
				if json.Unmarshal([]byte(stdout), &parsed) == nil {
					return parsed, nil
				}
			}
		}
	}
	return result, err
}
