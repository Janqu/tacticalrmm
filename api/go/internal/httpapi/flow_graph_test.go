package httpapi

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func flowGraphFixture() FlowGraph {
	return FlowGraph{1, []FlowNode{
		{"start", "start", map[string]any{"trigger": "manual"}},
		{"disk", "recheck", map[string]any{"check_id": 8}},
		{"full", "condition", map[string]any{"source": "disk", "field": "passing", "operator": "eq", "value": false}},
		{"open", "ticket", map[string]any{"title": "Festplatte voll", "priority": "high"}},
		{"mail", "notify", map[string]any{"channel": "email", "message": "Bitte Festplatte prüfen."}},
	}, []FlowEdge{{"start", "success", "disk"}, {"disk", "success", "full"}, {"full", "true", "open"}, {"open", "success", "mail"}, {"full", "false", "mail"}}}
}

func TestFlowGraphPaths(t *testing.T) {
	graph := flowGraphFixture()
	wire, err := json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire, &graph); err != nil {
		t.Fatal(err)
	}
	if err := ValidateFlowGraph(graph); err != nil {
		t.Fatal(err)
	}
	if graph.Start().ID != "start" || graph.Next("full", "true") != "open" || graph.Next("full", "false") != "mail" || graph.Next("mail", "success") != "" {
		t.Fatal("unexpected transitions")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*FlowGraph)
	}{
		{"cycle", func(g *FlowGraph) { g.Edges = append(g.Edges, FlowEdge{"mail", "success", "disk"}) }},
		{"unreachable", func(g *FlowGraph) { g.Nodes = append(g.Nodes, FlowNode{"lost", "wait", map[string]any{"seconds": 5}}) }},
		{"multiple starts", func(g *FlowGraph) { g.Nodes[1] = FlowNode{"disk", "start", map[string]any{"trigger": "manual"}} }},
		{"bad start edge", func(g *FlowGraph) { g.Edges = append(g.Edges, FlowEdge{"mail", "success", "start"}) }},
		{"unknown port", func(g *FlowGraph) { g.Edges[0].Port = "next" }},
		{"duplicate port", func(g *FlowGraph) { g.Edges = append(g.Edges, FlowEdge{"full", "true", "mail"}) }},
		{"duplicate id", func(g *FlowGraph) { g.Nodes[1].ID = "start" }},
		{"unknown endpoint", func(g *FlowGraph) { g.Edges[0].Target = "missing" }},
		{"too many nodes", func(g *FlowGraph) { g.Nodes = make([]FlowNode, 101) }},
		{"unknown version", func(g *FlowGraph) { g.SchemaVersion++ }},
		{"unknown output", func(g *FlowGraph) { g.Nodes[2].Config["field"] = "stderr" }},
		{"wrong value type", func(g *FlowGraph) { g.Nodes[2].Config["value"] = 0 }},
		{"wrong operator", func(g *FlowGraph) { g.Nodes[2].Config["operator"] = "gte" }},
		{"error path", func(g *FlowGraph) { g.Edges[1].Port = "error" }},
		{"bypass", func(g *FlowGraph) {
			g.Nodes[4] = FlowNode{"mail", "condition", map[string]any{"source": "open", "field": "ticket_id", "operator": "gt", "value": 0}}
		}},
		{"merge of success and error", func(g *FlowGraph) { g.Edges = append(g.Edges, FlowEdge{"disk", "error", "full"}) }},
		{"self-reference", func(g *FlowGraph) { g.Nodes[2].Config["source"] = "full" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := flowGraphFixture()
			tc.mutate(&g)
			if err := ValidateFlowGraph(g); err == nil {
				t.Fatal("accepted invalid graph")
			}
		})
	}
}

func TestFlowNodeConfigs(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		config map[string]any
		valid  bool
	}{
		{"start", map[string]any{"trigger": "alarm", "check_id": 9}, true},
		{"start", map[string]any{"trigger": "alarm", "check_id": "9"}, false},
		{"start", map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Europe/Berlin", "run_time": "02:30"}, true},
		{"start", map[string]any{"trigger": "schedule", "frequency": "monthly", "timezone": "UTC", "run_time": "17:35", "month_day": 31}, true},
		{"start", map[string]any{"trigger": "schedule", "frequency": "weekly", "timezone": "UTC", "run_time": "17:35", "weekday": 0}, true},
		{"start", map[string]any{"trigger": "schedule", "frequency": "weekly", "timezone": "UTC", "run_time": "17:35"}, false},
		{"start", map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Local", "run_time": "05:00"}, false},
		{"start", map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Europe/Berlin", "run_time": "06:30", "weekdays": []any{0.0, 1.0, 2.0, 3.0, 4.0}}, true},
		{"start", map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Europe/Berlin", "run_time": "06:30", "weekdays": []any{}}, false},
		{"start", map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Europe/Berlin", "run_time": "06:30", "weekdays": []any{1.0, 1.0}}, false},
		{"start", map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Europe/Berlin", "run_time": "06:30", "weekdays": []any{7.0}}, false},
		{"start", map[string]any{"trigger": "manual", "inputs": map[string]any{}}, false},
		{"start", map[string]any{"trigger": "webhook", "inputs": map[string]any{"a": []int{1}}}, false},
		{"wait", map[string]any{"seconds": 1}, true},
		{"wait", map[string]any{"seconds": 86401}, false},
		{"wait", map[string]any{"seconds": 1.5}, false},
		{"recheck", map[string]any{"check_id": 1, "override": true}, false},
		{"service", map[string]any{"action": "restart", "name": "Spooler"}, true},
		{"service", map[string]any{"action": "restart", "name": "test;test"}, false},
		{"ticket", map[string]any{"title": " "}, false},
		{"notify", map[string]any{"channel": "matrix", "channel_id": 32, "message": "Speicher prüfen"}, true},
		{"notify", map[string]any{"channel": "matrix", "message": "Speicher prüfen"}, false},
		{"notify", map[string]any{"channel": "email", "channel_id": 12, "message": "Speicher prüfen"}, false},
		{"notify", map[string]any{"channel": "email", "message": "Speicher prüfen", "to": "unlisted"}, false},
		{"cmd", map[string]any{}, false},
		{"manual_task", map[string]any{"task_id": 23}, true},
		{"manual_task", map[string]any{"task_id": 23, "code": "bad"}, false},
	} {
		err := validateFlowConfig(FlowNode{ID: "node", Type: tc.kind, Config: tc.config})
		if (err == nil) != tc.valid {
			t.Fatalf("%s %v: got %v", tc.kind, tc.config, err)
		}
	}
}

func TestFlowTypedInputsAndConditions(t *testing.T) {
	start := FlowNode{"hook", "start", map[string]any{"trigger": "webhook", "inputs": map[string]any{"fill": "number", "label": "string", "urgent": "boolean"}}}
	input := map[string]any{"fill": 93, "label": "disk", "urgent": true}
	if err := ValidateFlowWebhookInput(start, input); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []map[string]any{nil, {"label": "disk", "fill": 93, "urgent": true, "other": true}, {"label": "disk", "fill": "93", "urgent": true}, {"label": strings.Repeat("x", 1025), "fill": 93, "urgent": true}, {"label": "disk", "fill": math.Inf(1), "urgent": true}} {
		if err := ValidateFlowWebhookInput(start, invalid); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	for _, tc := range []struct {
		field, op   string
		value       any
		want, valid bool
	}{
		{"fill", "gt", 92, true, true}, {"fill", "gt", 93, false, true}, {"fill", "lte", 93, true, true}, {"fill", "lt", 92, false, true}, {"fill", "eq", 93.0, true, true}, {"label", "ne", "cpu", true, true}, {"urgent", "eq", false, false, true},
		{"missing", "eq", "", false, false}, {"fill", "eq", "93", false, false}, {"urgent", "gt", false, false, false}, {"label", "eq", []string{"disk"}, false, false},
	} {
		n := FlowNode{"check", "condition", map[string]any{"source": "hook", "field": tc.field, "operator": tc.op, "value": tc.value}}
		g := FlowGraph{1, []FlowNode{start, n}, []FlowEdge{{"hook", "success", "check"}}}
		err := ValidateFlowGraph(g)
		if (err == nil) != tc.valid {
			t.Fatalf("%#v validation: %v", tc, err)
		}
		got, err := EvaluateFlowCondition(n, map[string]map[string]any{"hook": input})
		if (err == nil) != tc.valid || got != tc.want {
			t.Fatalf("%#v evaluation: %v %v", tc, got, err)
		}
	}
}

func TestFlowScheduleWeekdays(t *testing.T) {
	s, err := FlowSchedule(map[string]any{"trigger": "schedule", "frequency": "daily", "timezone": "Europe/Berlin", "run_time": "06:30", "weekdays": []any{0.0, 1.0, 2.0, 3.0, 4.0}})
	if err != nil {
		t.Fatal(err)
	}
	zone, _ := time.LoadLocation("Europe/Berlin")
	// Friday 07:00 -> skips the weekend to Monday 06:30.
	next, err := nextFlowOccurrence(s, time.Date(2026, 12, 11, 7, 0, 0, 0, zone))
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 14, 6, 30, 0, 0, zone); !next.Equal(want) {
		t.Fatalf("next = %s, want %s", next, want)
	}
}
