package sensors

import (
	"strings"
	"testing"
	"time"
)

func report(readings ...any) map[string]any {
	return map[string]any{"agent_id": "agent-1", "collected_at": "2026-12-13T10:00:00Z", "readings": readings}
}

func reading(kv ...any) map[string]any {
	m := map[string]any{"sensor": "disk_usage", "subject": "C:", "metric": "used_percent", "value": 93.5, "unit": "%", "state": "warning", "message": "C: zu 93 % belegt"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestParseValidation(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 5, 0, 0, time.UTC)
	r, err := Parse(report(reading(), reading("value", int64(95)), reading("metric", "free_bytes", "value", uint64(1<<31), "attrs", map[string]any{"model": "Samsung"})), now)
	if err != nil || len(r.Readings) != 2 || *r.Readings[0].Value != 95 || r.Readings[1].Attrs["model"] != "Samsung" {
		t.Fatalf("valid report: %+v %v", r, err)
	}
	if r, err := Parse(report(reading("state", "", "value", nil, "text", "PASSED")), now); err != nil || r.Readings[0].State != "unknown" || r.Readings[0].Value != nil {
		t.Fatalf("empty state and textual value: %+v %v", r, err)
	}
	many := make([]any, MaxReadings+1)
	for i := range many {
		many[i] = reading("subject", strings.Repeat("x", i%50))
	}
	attrs := map[string]any{}
	for i := range 17 {
		attrs[string(rune('a'+i))] = "v"
	}
	for name, bad := range map[string]map[string]any{
		"sensor pattern":     report(reading("sensor", "Disk-Usage")),
		"sensor too short":   report(reading("sensor", "d")),
		"metric pattern":     report(reading("metric", "1used")),
		"state":              report(reading("state", "bad")),
		"subject length":     report(reading("subject", strings.Repeat("x", 201))),
		"text length":        report(reading("text", strings.Repeat("x", 501))),
		"message length":     report(reading("message", strings.Repeat("x", 301))),
		"value type":         report(reading("value", "93")),
		"nul byte":           report(reading("message", "a\x00b")),
		"too many attrs":     report(reading("attrs", attrs)),
		"attr value":         report(reading("attrs", map[string]any{"k": strings.Repeat("x", 201)})),
		"attr key":           report(reading("attrs", map[string]any{"bad key": "v"})),
		"too many readings":  report(many...),
		"reading not object": report("x"),
		"time value":         {"agent_id": "agent-1", "collected_at": now, "readings": []any{}},
		"time not rfc3339":   {"agent_id": "agent-1", "collected_at": "13.12.2026", "readings": []any{}},
		"time far future":    {"agent_id": "agent-1", "collected_at": "2026-12-14T10:00:00Z", "readings": []any{}},
		"missing agent":      {"collected_at": "2026-12-13T10:00:00Z", "readings": []any{}},
	} {
		if _, err := Parse(bad, now); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func f(v float64) *float64 { return &v }

func TestResolveThresholds(t *testing.T) {
	id := func(n int64) *int64 { return &n }
	ths := []Threshold{
		{ID: 1, Scope: "global", Sensor: "disk_usage", Metric: "used_percent", SubjectPattern: "*", Warning: f(85), Critical: f(95), Direction: "above", Enabled: true},
		{ID: 2, Scope: "client", ScopeID: id(1), Sensor: "disk_usage", Metric: "used_percent", SubjectPattern: "*", Warning: f(80), Direction: "above", Enabled: true},
		{ID: 3, Scope: "site", ScopeID: id(2), Sensor: "disk_usage", Metric: "used_percent", SubjectPattern: "*", Warning: f(70), Direction: "above", Enabled: true},
		{ID: 4, Scope: "agent", ScopeID: id(3), Sensor: "disk_usage", Metric: "used_percent", SubjectPattern: "D:", Warning: f(99), Direction: "above", Enabled: true},
		{ID: 5, Scope: "agent", ScopeID: id(3), Sensor: "disk_usage", Metric: "used_percent", SubjectPattern: "/mnt/*", Warning: f(60), Direction: "above", Enabled: true},
		{ID: 6, Scope: "agent", ScopeID: id(3), Sensor: "disk_usage", Metric: "used_percent", SubjectPattern: "*", Warning: f(1), Direction: "above", Enabled: false},
	}
	for subject, want := range map[string]int64{"C:": 3, "D:": 4, "/mnt/backup/x": 5} {
		got := Resolve(ths, Reading{Sensor: "disk_usage", Subject: subject, Metric: "used_percent"})
		if got == nil || got.ID != want {
			t.Errorf("%s: got %+v want %d", subject, got, want)
		}
	}
	if got := Resolve(ths[:2], Reading{Sensor: "disk_usage", Subject: "C:", Metric: "used_percent"}); got.ID != 2 {
		t.Errorf("client must beat global, got %d", got.ID)
	}
	if Resolve(ths, Reading{Sensor: "memory", Metric: "used_percent"}) != nil {
		t.Error("unrelated sensor matched")
	}
	wear := &Threshold{Warning: f(20), Critical: f(10), Direction: "below"}
	for v, want := range map[float64]string{50: "ok", 20: "warning", 15: "warning", 10: "critical", 3: "critical"} {
		if got := Evaluate(wear, Reading{Value: f(v), State: "ok"}); got != want {
			t.Errorf("below %v: %s want %s", v, got, want)
		}
	}
	if got := Evaluate(&ths[0], Reading{Value: f(96)}); got != "critical" {
		t.Errorf("above: %s", got)
	}
	if Evaluate(nil, Reading{Value: f(99), State: "warning"}) != "warning" || Evaluate(&ths[0], Reading{State: "critical"}) != "critical" {
		t.Error("agent state must stand without threshold or value")
	}
	if !Glob("/dev/*", "/dev/nvme0n1") || Glob("/dev/sd?", "/dev/sda1") || !Glob("*Fan*", "CPU Fan 1") || Glob("C:", "D:") {
		t.Error("glob")
	}
}

func TestDebounce(t *testing.T) {
	// New ok reading: taken as is, no event.
	if s, _, _, changed := Debounce(Prior{}, "ok", 2); s != "ok" || changed {
		t.Fatal("first ok")
	}
	// New problem: pending first, confirmed on the second reading.
	s, pending, count, changed := Debounce(Prior{}, "critical", 2)
	if s != "unknown" || pending != "critical" || count != 1 || changed {
		t.Fatalf("first critical: %s %s %d %v", s, pending, count, changed)
	}
	p := Prior{Exists: true, State: s, PendingState: pending, PendingCount: count}
	if s, _, _, changed := Debounce(p, "critical", 2); s != "critical" || !changed {
		t.Fatal("second critical must confirm")
	}
	// A flapping reading never confirms.
	p = Prior{Exists: true, State: "ok"}
	for i, v := range []string{"warning", "ok", "warning", "ok"} {
		s, pending, count, changed = Debounce(p, v, 2)
		if s != "ok" || changed {
			t.Fatalf("flap %d confirmed %s", i, s)
		}
		p = Prior{Exists: true, State: s, PendingState: pending, PendingCount: count}
	}
	// CPU: three consecutive readings before warning.
	p = Prior{Exists: true, State: "ok"}
	for i := 1; i <= 3; i++ {
		s, pending, count, changed = Debounce(p, "warning", Need(&Threshold{Consecutive: 3}, "warning"))
		if changed != (i == 3) {
			t.Fatalf("cpu reading %d changed=%v", i, changed)
		}
		p = Prior{Exists: true, State: s, PendingState: pending, PendingCount: count}
	}
	if Need(&Threshold{Consecutive: 3}, "ok") != 2 || Need(nil, "critical") != 2 {
		t.Fatal("recovery and default need two readings")
	}
}
