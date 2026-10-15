package httpapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestHardwareEvaluation(t *testing.T) {
	now := time.Now().UTC()
	cfg := hardwareCheckConfig{Kind: "temperature", Warning: 80, Critical: 95, Hysteresis: 3, RecoverySamples: 2}
	sample := func(value float64, state string, at time.Time) json.RawMessage {
		r, _ := json.Marshal(hardwareSample{Kind: "temperature", CollectedAt: at, Readings: []hardwareReading{{Name: "CPU", Value: &value, State: state}}})
		return r
	}
	prior := checkEvaluationState{Severity: "warning"}
	evaluate := func(raw json.RawMessage) checkEvaluation {
		t.Helper()
		r, err := evaluateHardwareCheck(cfg, prior, raw, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	take := func(r checkEvaluation) {
		t.Helper()
		prior.FailCount = checkResultInt(r.Updates["fail_count"])
		prior.Severity = checkResultText(r.Updates["alert_severity"])
		raw, _ := json.Marshal(r.Updates["extra_details"].(map[string]any)["hardware"])
		if err := json.Unmarshal(raw, &prior.Hardware); err != nil {
			t.Fatal(err)
		}
	}
	r := evaluate(sample(95, "ok", now.Add(-6*time.Second)))
	if r.Updates["alert_severity"] != "error" || r.Updates["status"] != "failing" {
		t.Fatal(r)
	}
	take(r)
	r = evaluate(sample(79, "ok", now.Add(-5*time.Second)))
	if r.Updates["status"] != "failing" {
		t.Fatal("hysteresis lost")
	}
	take(r)
	r = evaluate(sample(60, "ok", now.Add(-4*time.Second)))
	if r.Updates["status"] != "failing" {
		t.Fatal("premature recovery")
	}
	take(r)
	if _, err := evaluateHardwareCheck(cfg, prior, sample(60, "ok", now.Add(-4*time.Second)), now); err == nil {
		t.Fatal("replayed sample counted")
	}
	r = evaluate(sample(0, "unknown", now.Add(-3*time.Second)))
	if r.Updates["status"] != "failing" {
		t.Fatal("unknown became healthy")
	}
	take(r)
	r = evaluate(sample(60, "ok", now.Add(-2*time.Second)))
	if r.Updates["status"] != "failing" {
		t.Fatal("unknown did not reset recovery")
	}
	take(r)
	r = evaluate(sample(60, "ok", now.Add(-time.Second)))
	if r.Updates["status"] != "passing" {
		t.Fatal("missing recovery")
	}
	prior = checkEvaluationState{Severity: "warning"}
	prior.Hardware.Sample = hardwareSample{Readings: []hardwareReading{{Name: "Lost disk", State: "error"}}}
	r = evaluate(sample(60, "ok", now))
	if r.Updates["status"] != "failing" {
		t.Fatal("missing sensor became healthy")
	}
	prior = checkEvaluationState{Severity: "warning"}
	r = evaluate(sample(60, "ok", now.Add(-time.Hour)))
	if r.Updates["status"] != "failing" {
		t.Fatal("stale sample became healthy")
	}
	for _, raw := range []json.RawMessage{sample(200, "ok", now), sample(60, "bogus", now), json.RawMessage(`{"kind":"temperature","readings":[]}`)} {
		if _, err := evaluateHardwareCheck(cfg, prior, raw, now); err == nil {
			t.Fatal("invalid reading accepted")
		}
	}
}

func TestHardwareConfig(t *testing.T) {
	for _, body := range []string{`{}`, `{"kind":"smart","recovery_samples":2}`, `{"kind":"temperature","warning":80,"critical":95,"hysteresis":3,"recovery_samples":2}`} {
		if _, problem := parseHardwareConfig([]byte(body)); problem != nil {
			t.Fatalf("%s: %v", body, problem)
		}
	}
	for _, body := range []string{`null`, `{"kind":"foo","recovery_samples":2}`, `{"kind":"temperature","warning":95,"critical":80,"recovery_samples":2}`, `{"kind":"smart","warning":1,"recovery_samples":2}`, `{"kind":"smart","recovery_samples":0}`, `{"kind":"smart","recovery_samples":2,"command":"unsafe"}`} {
		if _, problem := parseHardwareConfig([]byte(body)); problem == nil {
			t.Fatal("bad config accepted", body)
		}
	}
	if _, err := hardwareConfigFrom(map[string]any{}); err == nil {
		t.Fatal("missing hardware kind accepted")
	}
}
