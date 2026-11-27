package httpapi

import (
	"fmt"
	"net/url"
)

func executeMCPFlow(name string, a map[string]any, call mcpAPICall) (any, error) {
	collection := "/automation/flows/"
	flow := collection
	if a["flow_id"] != nil {
		flow += url.PathEscape(fmt.Sprint(a["flow_id"])) + "/"
	}
	run := "/automation/flow-runs/"
	if a["run_id"] != nil {
		run += url.PathEscape(fmt.Sprint(a["run_id"])) + "/"
	}
	switch name {
	case "schedule_flow_run":
		return call("POST", flow+"schedule-approval/", nil, mcpFields(a, "agent_id run_at"))
	case "list_flows", "get_flow", "list_flow_runs", "get_flow_run":
		path := flow
		if name == "list_flows" {
			path = collection
		} else if name == "list_flow_runs" {
			path += "runs/"
		} else if name == "get_flow_run" {
			path = run
		}
		return call("GET", path, nil, nil)
	case "create_flow", "update_flow":
		body := mcpFields(a, "name purpose goal graph layout agent_ids")
		method := "POST"
		if name == "update_flow" {
			method = "PUT"
			body["draft_revision"] = a["draft_revision"]
		}
		path := collection
		if name == "update_flow" {
			path = flow
		}
		return call(method, path, nil, body)
	case "validate_flow":
		return call("POST", collection+"validate/", nil, mcpFields(a, "graph"))
	case "publish_flow":
		return call("POST", flow+"publish/", nil, mcpFields(a, "draft_revision"))
	case "set_flow_enabled":
		return call("POST", flow+"enable/", nil, mcpFields(a, "draft_revision enabled"))
	case "delete_flow_draft":
		return call("DELETE", flow, nil, mcpFields(a, "draft_revision"))
	case "run_flow":
		return call("POST", flow+"run/", nil, mcpFields(a, "agent_ids input debug_step"))
	case "pause_flow_run", "continue_flow_run", "abort_flow_run", "confirm_flow_run":
		action := "continue"
		if name == "pause_flow_run" {
			action = "pause"
		} else if name == "abort_flow_run" {
			action = "abort"
		} else if name == "confirm_flow_run" {
			action = "confirm"
		}
		body := map[string]any{}
		if name == "confirm_flow_run" {
			body = mcpFields(a, "node_id outcome")
		}
		return call("POST", run+action+"/", nil, body)
	default:
		return nil, fmt.Errorf("Unknown MCP flow tool")
	}
}
