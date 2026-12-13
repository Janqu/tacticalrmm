package httpapi

import (
	"fmt"
	"maps"
	"net/url"
	"strings"
)

func executeMCPTicket(name string, a map[string]any, call mcpAPICall) (any, error) {
	const collection = "/service_desk/tickets/"
	const editable = "title body body_format status priority category agent_id requester_id assignee_id team ticket_type tags due_at portal_visible"
	ticket := collection + url.PathEscape(fmt.Sprint(a["ticket_id"])) + "/"
	query := func(keys string) url.Values {
		q := url.Values{}
		for _, key := range strings.Fields(keys) {
			if v := a[key]; v != nil {
				q.Set(key, fmt.Sprint(v))
			}
		}
		return q
	}
	site := func() url.Values { return url.Values{"site": {fmt.Sprint(a["site_id"])}} }
	switch name {
	case "list_tickets":
		q := query("search page status priority category team tag view sort")
		if id, ok := a["agent_id"].(string); ok {
			q.Set("agent", id)
		}
		for _, key := range []string{"site", "client"} {
			if id := a[key+"_id"]; id != nil {
				q.Set(key, fmt.Sprint(id))
			}
		}
		return call("GET", collection, q, nil)
	case "get_ticket":
		return call("GET", ticket, query("comments_before"), nil)
	case "get_ticket_options":
		return call("GET", "/service_desk/options/", nil, nil)
	case "list_ticket_assignees":
		return call("GET", "/service_desk/assignees/", site(), nil)
	case "list_ticket_time_entries":
		return call("GET", ticket+"time-entries/", query("before"), nil)
	case "create_ticket":
		body := map[string]any{"status": "open", "priority": "normal"}
		maps.Copy(body, mcpFields(a, "site_id "+editable))
		return call("POST", collection, nil, body)
	case "update_ticket":
		current, err := call("GET", ticket, nil, nil)
		if err != nil {
			return nil, err
		}
		response, _ := current.(map[string]any)
		record, ok := response["record"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid ticket response")
		}
		body := mcpFields(record, "site_id "+editable)
		maps.Copy(body, a["changes"].(map[string]any))
		body["expected_version"] = a["expected_version"]
		return call("PUT", ticket, nil, body)
	case "add_ticket_comment":
		return call("POST", ticket+"comments/", nil, mcpFields(a, "body public expected_version"))
	case "add_ticket_time_entry":
		return call("POST", ticket+"time-entries/", nil, mcpFields(a, "work_date minutes description expected_version"))
	case "update_ticket_time_entry":
		return call("PUT", ticket+"time-entries/"+url.PathEscape(fmt.Sprint(a["entry_id"]))+"/", nil, mcpFields(a, "work_date minutes description expected_version"))
	case "delete_ticket_time_entry":
		return call("DELETE", ticket+"time-entries/"+url.PathEscape(fmt.Sprint(a["entry_id"]))+"/", nil, mcpFields(a, "expected_version"))
	case "get_ticket_time_report":
		q := query("from to assignee")
		for _, key := range []string{"site", "client"} {
			if id := a[key+"_id"]; id != nil {
				q.Set(key, fmt.Sprint(id))
			}
		}
		if id, ok := a["agent_id"].(string); ok {
			q.Set("agent", id)
		}
		value, err := call("GET", "/service_desk/reports/", q, nil)
		if err != nil {
			return nil, err
		}
		report, _ := value.(map[string]any)
		// Only the booked time; the full report also carries SLA and CSAT figures.
		return mcpFields(report, "range time"), nil
	default:
		return nil, fmt.Errorf("Unknown MCP ticket tool")
	}
}
