package httpapi

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func executeMCPRead(name string, a map[string]any, call mcpAPICall) (any, error) {
	path, stamp, pick := "", "", ""
	query := url.Values{}
	method := "GET"
	var body any
	agent := "/agents/" + url.PathEscape(fmt.Sprint(a["agent_id"])) + "/"
	switch name {
	case "list_clients":
		path = "/clients/"
	case "list_agents":
		path = "/agents/"
		pick = "agent_id hostname client_name site_name status plat operating_system last_seen needs_reboot monitoring_type maintenance_mode"
		for _, k := range []string{"site_id", "client_id", "monitoring_type"} {
			if a[k] != nil {
				query.Set(strings.TrimSuffix(k, "_id"), fmt.Sprint(a[k]))
			}
		}
		if query.Get("site") != "" {
			query.Del("client")
		}
	case "get_agent":
		v, err := call("GET", agent, nil, nil)
		if err != nil {
			return nil, err
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid agent response")
		}
		return mcpFields(obj, "agent_id hostname client site_name status plat goarch operating_system version description last_seen boot_time public_ip local_ips cpu_model total_ram disks physical_disks graphics make_model logged_in_username last_logged_in_user needs_reboot maintenance_mode monitoring_type time_zone effective_default_shell patches_last_installed"), nil
	case "list_alerts":
		path, method, stamp = "/alerts/", "PATCH", "alert_time"
		b := map[string]any{"timeFilter": a["days"]}
		if a["include_resolved"] != true {
			b["resolvedFilter"] = false
			b["snoozedFilter"] = false
		}
		if a["severity"] != nil {
			b["severityFilter"] = a["severity"]
		}
		if a["client_id"] != nil {
			b["clientFilter"] = []any{a["client_id"]}
		}
		body = b
		pick = "id alert_time severity alert_type message hostname agent_id client site resolved snoozed"
	case "list_snmp_alerts":
		path, stamp = "/qdt_snmp/alerts/", "created_time"
	case "list_processes":
		path = agent + "processes/"
	case "list_services":
		path = "/services/" + url.PathEscape(fmt.Sprint(a["agent_id"])) + "/"
		pick = "name display_name status start_type pid username"
	case "list_checks":
		path = agent + "checks/"
	case "get_event_log":
		path = agent + "eventlog/" + url.PathEscape(fmt.Sprint(a["log_type"])) + "/" + fmt.Sprint(a["days"]) + "/"
	case "get_agent_history":
		path, stamp, pick = agent+"history/", "time", "time type username command script_name results"
	case "list_scripts":
		path, pick = "/scripts/", "id name description shell supported_platforms args default_timeout syntax"
	default:
		return nil, fmt.Errorf("Unknown MCP tool")
	}
	value, err := call(method, path, query, body)
	if err != nil {
		return nil, err
	}
	rows := mcpRows(value)
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if name == "list_snmp_alerts" && a["device_id"] != nil && row["device"] != a["device_id"] {
			continue
		}
		if name == "list_services" && a["status"] != nil && !strings.EqualFold(fmt.Sprint(row["status"]), fmt.Sprint(a["status"])) {
			continue
		}
		if name == "get_event_log" && a["event_type"] != nil && !strings.EqualFold(fmt.Sprint(row["eventType"]), fmt.Sprint(a["event_type"])) {
			continue
		}
		if search, ok := a["search"].(string); ok && search != "" {
			fields := "hostname"
			if name == "list_services" {
				fields = "name display_name"
			}
			if name == "list_scripts" {
				fields = "name description"
			}
			match := false
			for _, key := range strings.Fields(fields) {
				if strings.Contains(strings.ToLower(fmt.Sprint(row[key])), strings.ToLower(search)) {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		filtered = append(filtered, row)
	}
	rows = filtered
	if name == "list_processes" {
		number := func(row map[string]any, key string) float64 {
			v, _ := strconv.ParseFloat(fmt.Sprint(row[key]), 64)
			return v
		}
		sort.SliceStable(rows, func(i, j int) bool {
			left, right := number(rows[i], "cpu_percent"), number(rows[j], "cpu_percent")
			if left == right {
				return number(rows[i], "membytes") > number(rows[j], "membytes")
			}
			return left > right
		})
	}
	if name == "get_event_log" && len(rows) > 0 {
		for _, key := range []string{"time", "timeGenerated", "timeWritten"} {
			if _, ok := rows[0][key]; ok {
				stamp = key
				break
			}
		}
		if stamp == "" {
			for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	rows = mcpLimit(rows, a, stamp)
	for i, row := range rows {
		if pick != "" {
			rows[i] = mcpFields(row, pick)
		}
		if name == "list_clients" {
			out := mcpFields(row, "id name agent_count failing_checks maintenance_mode")
			sites := []map[string]any{}
			for _, site := range mcpRows(row["sites"]) {
				sites = append(sites, mcpFields(site, "id name agent_count failing_checks"))
			}
			out["sites"] = sites
			rows[i] = out
		}
		if name == "list_checks" {
			out := mcpFields(row, "id readable_desc check_type")
			if result, ok := row["check_result"].(map[string]any); ok {
				for k, v := range mcpFields(result, "status alert_severity last_run fail_count more_info") {
					out[k] = v
				}
			}
			rows[i] = out
		}
	}
	return rows, nil
}
