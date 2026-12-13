package httpapi

import (
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/sensors"
)

func TestSensorFlowTriggerAndStep(t *testing.T) {
	graph := FlowGraph{1, []FlowNode{
		{"start", "start", map[string]any{"trigger": "sensor", "sensor": "disk_usage", "metric": "used_percent", "subject": "C*", "states": []any{"critical"}}},
		{"now", "sensors", map[string]any{"sensor": "disk_usage"}},
		{"bad", "condition", map[string]any{"source": "now", "field": "problem_count", "operator": "gt", "value": 0}},
		{"crit", "condition", map[string]any{"source": "start", "field": "to_state", "operator": "eq", "value": "critical"}},
		{"open", "ticket", map[string]any{"title": "Festplatte voll"}},
	}, []FlowEdge{{"start", "success", "now"}, {"now", "success", "bad"}, {"bad", "true", "crit"}, {"crit", "true", "open"}}}
	if err := ValidateFlowGraph(graph); err != nil {
		t.Fatal(err)
	}
	for name, config := range map[string]map[string]any{
		"missing sensor": {"trigger": "sensor"},
		"bad sensor":     {"trigger": "sensor", "sensor": "Disk"},
		"bad metric":     {"trigger": "sensor", "sensor": "disk_usage", "metric": "1x"},
		"bad state":      {"trigger": "sensor", "sensor": "disk_usage", "states": []any{"broken"}},
		"duplicate":      {"trigger": "sensor", "sensor": "disk_usage", "states": []any{"ok", "ok"}},
		"unknown field":  {"trigger": "sensor", "sensor": "disk_usage", "check_id": 1},
	} {
		if err := validateFlowConfig(FlowNode{"start", "start", config}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// A condition must match the declared output types.
	graph.Nodes[2].Config["value"] = "x"
	if err := ValidateFlowGraph(graph); err == nil {
		t.Fatal("string compared with numeric problem_count")
	}

	start := graph.Nodes[0].Config
	event := sensorEvent{Sensor: "disk_usage", Subject: "C:", Metric: "used_percent", ToState: "critical"}
	if !sensorTriggerMatches(start, event) {
		t.Fatal("matching event rejected")
	}
	for _, e := range []sensorEvent{
		{Sensor: "disk_usage", Subject: "D:", Metric: "used_percent", ToState: "critical"},
		{Sensor: "disk_usage", Subject: "C:", Metric: "free_bytes", ToState: "critical"},
		{Sensor: "disk_usage", Subject: "C:", Metric: "used_percent", ToState: "warning"},
		{Sensor: "memory", Subject: "C:", Metric: "used_percent", ToState: "critical"},
	} {
		if sensorTriggerMatches(start, e) {
			t.Errorf("%+v matched", e)
		}
	}
	// Without states the trigger fires on warning and critical only.
	if !sensorTriggerMatches(map[string]any{"sensor": "cpu"}, sensorEvent{Sensor: "cpu", ToState: "warning"}) ||
		sensorTriggerMatches(map[string]any{"sensor": "cpu"}, sensorEvent{Sensor: "cpu", ToState: "ok"}) {
		t.Fatal("default states")
	}
}

func TestSensorThresholdValidation(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	ok := sensorThresholdInput{Scope: "global", Sensor: "disk_health", Metric: "wearout_percent", Warning: f(20), Critical: f(10), Direction: "below"}
	if err := validSensorThreshold(&ok); err != nil || *ok.SubjectPattern != "*" || *ok.Consecutive != 2 || !*ok.Enabled {
		t.Fatalf("valid: %v %+v", err, ok)
	}
	zero, many := 0, 21
	for name, in := range map[string]sensorThresholdInput{
		"scope":        {Scope: "tenant", Sensor: "cpu", Metric: "usage_percent", Warning: f(1)},
		"sensor":       {Scope: "global", Sensor: "CPU", Metric: "usage_percent", Warning: f(1)},
		"pause":        {Scope: "global", Sensor: "cpu", Metric: "usage_percent", Pause: &[]sensors.PauseWindow{{Weekday: 7, From: "00:00", To: "01:00"}}},
		"direction":    {Scope: "global", Sensor: "cpu", Metric: "usage_percent", Warning: f(1), Direction: "sideways"},
		"order above":  {Scope: "global", Sensor: "cpu", Metric: "usage_percent", Warning: f(90), Critical: f(80)},
		"order below":  {Scope: "global", Sensor: "battery", Metric: "health_percent", Warning: f(10), Critical: f(20), Direction: "below"},
		"consecutive0": {Scope: "global", Sensor: "cpu", Metric: "usage_percent", Warning: f(1), Consecutive: &zero},
		"consecutive":  {Scope: "global", Sensor: "cpu", Metric: "usage_percent", Warning: f(1), Consecutive: &many},
	} {
		if err := validSensorThreshold(&in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
