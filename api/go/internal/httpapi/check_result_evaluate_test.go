package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEvaluateCheckResult(t *testing.T) {
	for _, tc := range []struct {
		name             string
		check            checkEvaluationConfig
		payload          string
		status, severity string
		sample           *float64
	}{
		{"cpu equality", checkEvaluationConfig{Type: "cpuload", ErrorThreshold: 90, WarningThreshold: 80}, `{"percent":80}`, "passing", "warning", f64(80)},
		{"memory error", checkEvaluationConfig{Type: "memory", ErrorThreshold: 90, WarningThreshold: 80}, `{"percent":91}`, "failing", "error", f64(91)},
		{"disabled thresholds", checkEvaluationConfig{Type: "memory"}, `{"percent":100}`, "passing", "warning", f64(100)},
		{"disk bankers rounding", checkEvaluationConfig{Type: "diskspace", ErrorThreshold: 10, WarningThreshold: 20}, `{"exists":true,"percent_used":90.5,"more_info":"disk"}`, "failing", "warning", f64(10)},
		{"disk missing", checkEvaluationConfig{Type: "diskspace", Disk: "C:"}, `{"exists":false}`, "failing", "error", nil},
		{"script precedence", checkEvaluationConfig{Type: "script", InfoReturnCodes: []int64{0}, WarningReturnCodes: []int64{0}, SuccessReturnCodes: []int64{0}}, `{"retcode":0,"runtime":1.25,"stdout":"ok","stderr":""}`, "failing", "info", f64(1)},
		{"script allowed error", checkEvaluationConfig{Type: "script", SuccessReturnCodes: []int64{42}}, `{"retcode":42,"runtime":0,"stdout":"","stderr":""}`, "passing", "warning", f64(0)},
		{"script default error", checkEvaluationConfig{Type: "script"}, `{"retcode":-1,"runtime":0,"stdout":"","stderr":""}`, "failing", "error", f64(1)},
		{"ping", checkEvaluationConfig{Type: "ping"}, `{"status":"failing","output":"timeout"}`, "failing", "warning", f64(1)},
		{"winsvc", checkEvaluationConfig{Type: "winsvc"}, `{"status":"passing","more_info":"running"}`, "passing", "warning", f64(0)},
		{"events contains", checkEvaluationConfig{Type: "eventlog", FailWhen: "contains", NumberOfEvents: 2}, `{"log":[{},{}]}`, "failing", "warning", f64(1)},
		{"events not contains", checkEvaluationConfig{Type: "eventlog", FailWhen: "not_contains", NumberOfEvents: 2}, `{"log":[{}]}`, "failing", "warning", f64(1)},
		{"empty zero threshold", checkEvaluationConfig{Type: "eventlog", FailWhen: "contains", NumberOfEvents: 0}, `{"log":[]}`, "passing", "warning", f64(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var payload map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.payload), &payload); err != nil {
				t.Fatal(err)
			}
			got, err := evaluateCheckResult(tc.check, checkEvaluationState{Severity: "warning", FailCount: 3}, payload)
			if err != nil {
				t.Fatal(err)
			}
			if got.Updates["status"] != tc.status || got.Updates["alert_severity"] != tc.severity {
				t.Fatalf("updates: %#v", got.Updates)
			}
			wantCount := 0
			if tc.status == "failing" {
				wantCount = 4
			}
			if got.Updates["fail_count"] != wantCount {
				t.Fatal("failure counter")
			}
			if (got.HistoryValue == nil) != (tc.sample == nil) || tc.sample != nil && *got.HistoryValue != *tc.sample {
				t.Fatalf("history value %v", got.HistoryValue)
			}
		})
	}
}
func f64(v float64) *float64 { return &v }
func TestCheckRollingHistoryAndValidation(t *testing.T) {
	prior := checkEvaluationState{History: make([]int, 15)}
	prior.History[0] = 100
	got, err := evaluateCheckResult(checkEvaluationConfig{Type: "cpuload"}, prior, map[string]json.RawMessage{"percent": json.RawMessage(`30`)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Updates["more_info"] != "Average CPU Load: 2%" || len(got.Updates["history"].([]int)) != 15 || prior.History[0] != 100 {
		t.Fatal("rolling history changed")
	}
	for _, tc := range []struct{ kind, body string }{{"cpuload", `{"percent":101}`}, {"memory", `{"percent":null}`}, {"diskspace", `{"exists":true,"percent_used":-1}`}, {"ping", `{"status":"pending","output":""}`}, {"script", `{"stdout":"","stderr":"","retcode":0,"runtime":-1}`}, {"eventlog", `{"log":"wrong"}`}, {"script", `{"stdout":"","stderr":"","retcode":0,"runtime":1e100}`}, {"eventlog", `{"log":[null]}`}, {"eventlog", `{"log":[1]}`}, {"unknown", `{}`}} {
		var p map[string]json.RawMessage
		json.Unmarshal([]byte(tc.body), &p)
		if _, err := evaluateCheckResult(checkEvaluationConfig{Type: tc.kind}, checkEvaluationState{}, p); err == nil {
			t.Fatalf("accepted %s", tc.body)
		}
	}
	if checkHistoryPreview(strings.Repeat("ä", 61)) != strings.Repeat("ä", 60) {
		t.Fatal("unicode preview")
	}
}
