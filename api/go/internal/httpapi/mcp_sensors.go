package httpapi

import (
	"fmt"
	"net/url"
)

// Sensor tools. Every call goes through the native routes, so their
// permission checks (can_list_agents plus agent scope, core settings for
// thresholds) and audit apply unchanged.
var mcpSensorTools = map[string]bool{
	"get_agent_sensors": true, "get_sensor_overview": true, "get_sensor_history": true,
	"refresh_agent_sensors": true, "list_sensor_thresholds": true, "save_sensor_threshold": true,
	"list_sensor_probes": true, "save_sensor_probe": true,
}

func executeMCPSensors(name string, a map[string]any, call mcpAPICall) (any, error) {
	agent := "/agents/" + url.PathEscape(fmt.Sprint(a["agent_id"])) + "/sensors/"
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
	case "get_agent_sensors":
		return call("GET", agent, query("sensor", "state"), nil)
	case "refresh_agent_sensors":
		return call("POST", agent+"refresh/", nil, nil)
	case "get_sensor_history":
		return call("GET", agent+"history/", query("sensor", "metric", "subject", "from", "to"), nil)
	case "get_sensor_overview":
		return call("GET", "/sensors/overview/", query("client", "site", "sensor", "state"), nil)
	case "list_sensor_thresholds":
		return call("GET", "/sensors/thresholds/", nil, nil)
	case "save_sensor_threshold":
		body := mcpFields(a, "scope scope_id agent_id sensor metric subject_pattern warning critical direction consecutive enabled pause notify")
		if id, ok := a["threshold_id"]; ok && id != nil {
			return call("PUT", "/sensors/thresholds/"+url.PathEscape(fmt.Sprint(id))+"/", nil, body)
		}
		return call("POST", "/sensors/thresholds/", nil, body)
	case "list_sensor_probes":
		return call("GET", "/sensors/probes/", query("agent_id", "site_id"), nil)
	case "save_sensor_probe":
		body := mcpFields(a, "agent site_id name type target port interval_s expect enabled")
		if id, ok := a["probe_id"]; ok && id != nil {
			return call("PUT", "/sensors/probes/"+url.PathEscape(fmt.Sprint(id))+"/", nil, body)
		}
		return call("POST", "/sensors/probes/", nil, body)
	}
	return nil, fmt.Errorf("Unknown sensor tool %s", name)
}
