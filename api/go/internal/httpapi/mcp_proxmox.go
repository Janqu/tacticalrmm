package httpapi

import (
	"fmt"
	"net/url"
)

// Proxmox VE tools. Every call goes through the native routes, so their
// permission checks (agent read, can_reboot_agents, admin-only snapshot
// rollback and delete, agent scope) and the audit log apply unchanged.
var mcpProxmoxTools = map[string]bool{"get_proxmox_status": true, "get_proxmox_guest": true, "run_proxmox_action": true}

func executeMCPProxmox(name string, a map[string]any, call mcpAPICall) (any, error) {
	base := "/agents/" + url.PathEscape(fmt.Sprint(a["agent_id"])) + "/proxmox/"
	guest := base + "guests/" + url.PathEscape(fmt.Sprint(a["vmid"])) + "/"
	switch name {
	case "get_proxmox_status":
		return call("GET", base+"status/", nil, nil)
	case "get_proxmox_guest":
		return call("GET", guest, nil, nil)
	case "run_proxmox_action":
		return call("POST", guest+"actions/", nil, mcpFields(a, "action snapshot description vmstate timeout"))
	}
	return nil, fmt.Errorf("Unknown MCP Proxmox tool %s", name)
}
