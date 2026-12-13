package httpapi

import (
	"net/url"
	"testing"
)

// Time entry tools hit the entry route with the ticket version, and the report
// returns only booked time with its scope translated to the report filters.
func TestMCPTicketTimeTools(t *testing.T) {
	var method, path string
	var query url.Values
	var body any
	call := func(m, p string, q url.Values, b any) (any, error) {
		method, path, query, body = m, p, q, b
		return map[string]any{"range": map[string]any{"from": "2026-12-01"}, "time": map[string]any{"clients": []any{}}, "sla": map[string]any{}}, nil
	}
	if _, err := executeMCPTool("delete_ticket_time_entry", map[string]any{"ticket_id": float64(4), "entry_id": float64(9), "expected_version": float64(2)}, call); err != nil {
		t.Fatal(err)
	}
	if method != "DELETE" || path != "/service_desk/tickets/4/time-entries/9/" || body.(map[string]any)["expected_version"] != float64(2) {
		t.Fatalf("delete went to %s %s %v", method, path, body)
	}
	out, err := executeMCPTool("get_ticket_time_report", map[string]any{"from": "2026-12-01", "client_id": float64(3), "agent_id": "abc"}, call)
	if err != nil {
		t.Fatal(err)
	}
	report := out.(map[string]any)
	if path != "/service_desk/reports/" || query.Get("client") != "3" || query.Get("agent") != "abc" || query.Get("from") != "2026-12-01" || report["sla"] != nil || report["time"] == nil {
		t.Fatalf("report call %s %v returned %v", path, query, report)
	}
}
