package httpapi

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"
)

func TestMCPTicketsFilterByAgent(t *testing.T) {
	const agentID = "agent-visible-abcdefghijklmnop"
	_, err := executeMCPTicket("list_tickets", map[string]any{"agent_id": agentID, "site_id": 7, "view": "active"}, func(method, path string, query url.Values, _ any) (any, error) {
		if method != "GET" || path != "/service_desk/tickets/" || query.Get("agent") != agentID || query.Get("site") != "7" || query.Get("view") != "active" {
			t.Fatalf("unexpected device ticket query: %s %s %v", method, path, query)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMCPTicketPartialUpdate(t *testing.T) {
	args := map[string]any{"ticket_id": 7, "expected_version": 3, "changes": map[string]any{"status": "closed", "assignee_id": nil}}
	record := map[string]any{
		"site_id": 4, "title": "Printer", "body": "Paper jam", "status": "open", "priority": "normal",
		"assignee_id": 8, "requester_id": 9, "portal_visible": true, "tags": []any{"printing"},
	}
	calls := 0
	_, err := executeMCPTool("update_ticket", args, func(method, path string, query url.Values, body any) (any, error) {
		calls++
		if path != "/service_desk/tickets/7/" || len(query) != 0 {
			t.Fatalf("unexpected route: %s %s %s", method, path, query.Encode())
		}
		if calls == 1 && method == "GET" {
			return map[string]any{"record": record}, nil
		}
		want := map[string]any{
			"site_id": 4, "title": "Printer", "body": "Paper jam", "status": "closed", "priority": "normal",
			"assignee_id": nil, "requester_id": 9, "portal_visible": true, "tags": []any{"printing"}, "expected_version": 3,
		}
		if calls != 2 || method != "PUT" || !reflect.DeepEqual(body, want) {
			t.Fatalf("unexpected update: %s %#v", method, body)
		}
		return nil, nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestMCPRoomEditsPreserveFloorplan(t *testing.T) {
	const saved = `{"id":7,"version":3,"site":4,"background_id":8,"racks":[{"id":"rack1"}],"placements":[{"asset_id":12,"room_id":"r1"}],"rooms":[{"id":"r1","name":"Old","vertices":[{"x":2,"y":5}]}]}`
	for _, tc := range []struct {
		tool, id, want string
	}{
		{"update_inventory_room", "r1", `[{"id":"r1","name":"New","vertices":[{"x":2,"y":5}]}]`},
		{"create_inventory_room", "r2", `[{"id":"r1","name":"Old","vertices":[{"x":2,"y":5}]},{"id":"r2","name":"New","x":0,"y":0,"width":50,"height":50}]`},
		{"create_inventory_room", "r1", ""},
		{"update_inventory_room", "r2", ""},
	} {
		t.Run(tc.tool+"/"+tc.id, func(t *testing.T) {
			args := map[string]any{"plan_id": 7, "room_id": tc.id, "expected_version": float64(3), "name": "New",
				"x": float64(0), "y": float64(0), "width": float64(50), "height": float64(50), "changes": map[string]any{"name": "New"}}
			writes := 0
			_, err := executeMCPTool(tc.tool, args, func(method, path string, query url.Values, body any) (any, error) {
				if path != "/qdt_inventory/plans/7/" || len(query) != 0 {
					t.Fatalf("unexpected route: %s %s %s", method, path, query.Encode())
				}
				var expected map[string]any
				if err := json.Unmarshal([]byte(saved), &expected); err != nil {
					t.Fatal(err)
				}
				if method == "GET" {
					return expected, nil
				}
				writes++
				var rooms []any
				if err := json.Unmarshal([]byte(tc.want), &rooms); err != nil {
					t.Fatal(err)
				}
				expected["rooms"] = rooms
				expected["expected_version"] = args["expected_version"]
				if method != "PUT" || !reflect.DeepEqual(body, expected) {
					t.Fatalf("unexpected save: %s %#v", method, body)
				}
				return nil, nil
			})
			if tc.want == "" {
				if writes != 0 || err == nil {
					t.Fatalf("expected no save and a room error, got writes=%d, err=%v", writes, err)
				}
			} else if writes != 1 || err != nil {
				t.Fatalf("writes=%d err=%v", writes, err)
			}
		})
	}
}
