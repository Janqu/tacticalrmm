package httpapi

import (
	"fmt"
	"net/url"
)

// Wazuh and security alert tools. Every call goes through the native routes,
// so their permission checks (can_list_alerts, can_manage_alerts plus agent
// scope, admin-only delete) apply unchanged. delete is not offered here.
var mcpWazuhTools = map[string]bool{
	"get_wazuh_overview": true, "list_wazuh_agents": true, "list_wazuh_commands": true,
	"run_wazuh_command": true, "install_wazuh_agent": true, "list_security_alerts": true, "get_security_alert": true,
}

// Script names as created in the script library; install-*.{ps1,sh} in deploy/wazuh.
var mcpWazuhInstallScripts = map[string]string{
	"windows": "QDT: Wazuh-Agent installieren (Windows)",
	"linux":   "QDT: Wazuh-Agent installieren (Linux/macOS)",
	"darwin":  "QDT: Wazuh-Agent installieren (Linux/macOS)",
}

func executeMCPWazuh(name string, a map[string]any, call mcpAPICall) (any, error) {
	commands := "/wazuh/agents/" + url.PathEscape(fmt.Sprint(a["wazuh_id"])) + "/commands/"
	query := func(keys ...string) url.Values {
		q := url.Values{}
		for _, key := range keys {
			if v, ok := a[key]; ok && v != nil {
				q.Set(key, fmt.Sprint(v))
			}
		}
		return q
	}
	switch name {
	case "get_wazuh_overview":
		return call("GET", "/wazuh/", nil, nil)
	case "list_wazuh_agents":
		return call("GET", "/wazuh/agents/", query("agent_id"), nil)
	case "list_wazuh_commands":
		return call("GET", commands, nil, nil)
	case "run_wazuh_command":
		if a["op"] == "delete" {
			return nil, fmt.Errorf("Deleting Wazuh agents is only possible in the web interface")
		}
		body := map[string]any{"op": a["op"]}
		if g, ok := a["group"].(string); ok && g != "" {
			body["group"] = g
		}
		return call("POST", commands, nil, body)
	case "list_security_alerts":
		return call("GET", "/alerts/siem/", query("agent_id", "severity", "source", "limit", "before"), nil)
	case "get_security_alert":
		return call("GET", "/alerts/siem/"+url.PathEscape(fmt.Sprint(a["alert_id"]))+"/", nil, nil)
	case "install_wazuh_agent":
		agent := url.PathEscape(fmt.Sprint(a["agent_id"]))
		value, err := call("GET", "/agents/"+agent+"/", nil, nil)
		if err != nil {
			return nil, err
		}
		info, _ := value.(map[string]any)
		plat := fmt.Sprint(info["plat"])
		scriptName, ok := mcpWazuhInstallScripts[plat]
		if !ok {
			return nil, fmt.Errorf("No Wazuh install script for platform %q", plat)
		}
		// Hidden scripts count too: a second script with the same name must not
		// be able to take the place of the library script.
		scripts, err := call("GET", "/scripts/", url.Values{"showHiddenScripts": {"true"}}, nil)
		if err != nil {
			return nil, err
		}
		var matches []any
		for _, row := range mcpRows(scripts) {
			if row["name"] == scriptName {
				matches = append(matches, row["id"])
			}
		}
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("Script %q is missing from the script library", scriptName)
		case 1:
		default:
			return nil, fmt.Errorf("Script name %q is not unique in the script library; rename the duplicates", scriptName)
		}
		scriptID := matches[0]
		group, _ := a["group"].(string)
		if group == "" {
			group = "default"
		}
		args := []string{group}
		if plat == "windows" {
			args = []string{"-Group", group}
		}
		// The server expands these for the calling user; the enrollment password
		// never passes through the MCP client.
		env := []string{"WAZUH_MANAGER={{global.wazuh_manager}}", "WAZUH_VERSION={{global.wazuh_version}}",
			"WAZUH_REGISTRATION_PASSWORD={{global.wazuh_registration_password}}", "QDT_AGENT_ID={{agent.agent_id}}"}
		return call("POST", "/agents/"+agent+"/runscript/", nil, map[string]any{
			"script": scriptID, "output": "wait", "timeout": 180, "args": args, "env_vars": env})
	}
	return nil, fmt.Errorf("Unknown MCP Wazuh tool %s", name)
}
