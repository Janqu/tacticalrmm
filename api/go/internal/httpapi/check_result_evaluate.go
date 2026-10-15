package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
)

type checkEvaluationConfig struct {
	Hardware                                                hardwareCheckConfig
	Type, Disk, FailWhen                                    string
	ErrorThreshold, WarningThreshold, NumberOfEvents        int
	InfoReturnCodes, WarningReturnCodes, SuccessReturnCodes []int64
}

type checkEvaluationState struct {
	Hardware  hardwareResultDetails
	History   []int
	Severity  string
	FailCount int
}

type checkEvaluation struct {
	Updates        map[string]any
	HistoryValue   *float64
	HistoryDetails any
}

// evaluateCheckResult mirrors CheckResult.handle_check without database or alert effects.
func evaluateCheckResult(check checkEvaluationConfig, prior checkEvaluationState, payload map[string]json.RawMessage) (checkEvaluation, error) {
	result := checkEvaluation{Updates: map[string]any{}}
	invalid := func(field string) error { return validationError{field: {"Invalid or missing check result value."}} }
	read := func(field string, into any) error {
		raw, ok := payload[field]
		if !ok || string(raw) == "null" || json.Unmarshal(raw, into) != nil {
			return invalid(field)
		}
		return nil
	}
	number := func(field string) (float64, error) {
		var n float64
		if err := read(field, &n); err != nil {
			return 0, err
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, invalid(field)
		}
		return n, nil
	}
	sample := func(value float64) { result.HistoryValue = &value }
	status, severity := "passing", prior.Severity
	switch check.Type {
	case "hardware":
		return evaluateHardwareCheck(check.Hardware, prior, payload["hardware"], time.Now().UTC())
	case "cpuload", "memory":
		var percent int
		if err := read("percent", &percent); err != nil {
			return result, err
		}
		if percent < 0 || percent > 100 {
			return result, invalid("percent")
		}
		history := append(append([]int(nil), prior.History...), percent)
		if len(history) > 15 {
			history = history[len(history)-15:]
		}
		sum := 0
		for _, n := range history {
			if n < 0 || n > 100 {
				return result, fmt.Errorf("invalid stored check history")
			}
			sum += n
		}
		avg := sum / len(history)
		title := "CPU Load"
		if check.Type == "memory" {
			title = "Memory Usage"
		}
		result.Updates["history"] = history
		result.Updates["more_info"] = fmt.Sprintf("Average %s: %d%%", title, avg)
		if check.ErrorThreshold != 0 && avg > check.ErrorThreshold {
			status, severity = "failing", "error"
		} else if check.WarningThreshold != 0 && avg > check.WarningThreshold {
			status, severity = "failing", "warning"
		}
		sample(float64(percent))
	case "diskspace":
		var exists bool
		if err := read("exists", &exists); err != nil {
			return result, err
		}
		if !exists {
			status, severity = "failing", "error"
			result.Updates["more_info"] = "Disk " + check.Disk + " does not exist"
		} else {
			used, err := number("percent_used")
			if err != nil {
				return result, err
			}
			if used < 0 || used > 100 {
				return result, invalid("percent_used")
			}
			var info string
			if err := read("more_info", &info); err != nil {
				return result, err
			}
			result.Updates["more_info"] = info
			free := 100 - math.RoundToEven(used)
			if check.ErrorThreshold != 0 && free < float64(check.ErrorThreshold) {
				status, severity = "failing", "error"
			} else if check.WarningThreshold != 0 && free < float64(check.WarningThreshold) {
				status, severity = "failing", "warning"
			}
			sample(free)
		}
	case "script":
		var stdout, stderr string
		var retcode int64
		if err := read("stdout", &stdout); err != nil {
			return result, err
		}
		if err := read("stderr", &stderr); err != nil {
			return result, err
		}
		if err := read("retcode", &retcode); err != nil {
			return result, err
		}
		runtime, err := number("runtime")
		if err != nil {
			return result, err
		}
		if runtime < 0 {
			return result, invalid("runtime")
		}
		switch {
		case slices.Contains(check.InfoReturnCodes, retcode):
			status, severity = "failing", "info"
		case slices.Contains(check.WarningReturnCodes, retcode):
			status, severity = "failing", "warning"
		case slices.Contains(check.SuccessReturnCodes, retcode):
		case retcode != 0:
			status, severity = "failing", "error"
		}
		execution := fmt.Sprintf("%.4f", runtime)
		if len(execution) > 100 {
			return result, invalid("runtime")
		}
		result.Updates["stdout"], result.Updates["stderr"], result.Updates["retcode"], result.Updates["execution_time"] = stdout, stderr, retcode, execution
		result.HistoryDetails = map[string]any{"stdout": checkHistoryPreview(stdout), "stderr": checkHistoryPreview(stderr), "retcode": retcode, "execution_time": execution}
	case "ping", "winsvc":
		if err := read("status", &status); err != nil {
			return result, err
		}
		if status != "passing" && status != "failing" {
			return result, invalid("status")
		}
		field := "more_info"
		if check.Type == "ping" {
			field = "output"
		}
		var info string
		if err := read(field, &info); err != nil {
			return result, err
		}
		result.Updates["more_info"] = info
		result.HistoryDetails = checkHistoryPreview(info)
	case "eventlog":
		raw, ok := payload["log"]
		if !ok {
			return result, invalid("log")
		}
		var events []json.RawMessage
		if json.Unmarshal(raw, &events) != nil {
			return result, invalid("log")
		}
		for _, event := range events {
			if raw := bytes.TrimSpace(event); len(raw) == 0 || raw[0] != '{' {
				return result, invalid("log")
			}
		}
		found := len(events) > 0 && len(events) >= check.NumberOfEvents
		switch check.FailWhen {
		case "contains":
			if found {
				status = "failing"
			}
		case "not_contains":
			if !found {
				status = "failing"
			}
		default:
			return result, fmt.Errorf("invalid event log check configuration")
		}
		result.Updates["extra_details"] = map[string]any{"log": events}
		result.HistoryDetails = fmt.Sprintf("Events Found:%d", len(events))
	default:
		return result, validationError{"check_type": {"Unsupported check result type."}}
	}
	if check.Type != "cpuload" && check.Type != "memory" && check.Type != "diskspace" {
		value := 0.0
		if status == "failing" {
			value = 1
		}
		sample(value)
	}
	failCount := 0
	if status == "failing" {
		failCount = prior.FailCount + 1
	}
	result.Updates["status"], result.Updates["alert_severity"], result.Updates["fail_count"] = status, severity, failCount
	return result, nil
}

func checkHistoryPreview(value string) string {
	runes := []rune(value)
	return string(runes[:min(60, len(runes))])
}
