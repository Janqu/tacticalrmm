package httpapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRemediationWindow(t *testing.T) {
	for _, tc := range []struct {
		hour, start, end int
		allowed          bool
	}{{0, 0, 24, true}, {23, 0, 24, true}, {1, 2, 4, false}, {2, 2, 4, true}, {4, 2, 4, false}, {23, 22, 2, true}, {1, 22, 2, true}, {2, 22, 2, false}, {12, 22, 2, false}, {1, 1, 1, false}, {1, -1, 24, false}} {
		now := time.Date(2026, 10, 17, tc.hour, 0, 0, 0, time.UTC)
		if remediationWindow(now, tc.start, tc.end) != tc.allowed {
			t.Fatalf("%+v", tc)
		}
	}
	local := time.Date(2026, 10, 17, 3, 0, 0, 0, time.FixedZone("test", 2*3600))
	if !remediationWindow(local, 1, 2) {
		t.Fatal("window did not use UTC")
	}
}

func TestRemediationInputLimits(t *testing.T) {
	for key, bad := range map[string][]string{"remediation_max_24h": {"0", "101", "null"}, "remediation_cooldown_minutes": {"-1", "1441"}, "remediation_start_hour": {"-1", "24"}, "remediation_end_hour": {"0", "25"}} {
		for _, value := range bad {
			if _, err := parseFields(map[string]json.RawMessage{key: json.RawMessage(value)}, taskParsers()); err == nil {
				t.Fatalf("accepted %s=%s", key, value)
			}
		}
	}
	defaults := remediationLimits(taskDefaults())
	if defaults.Max != 1 || defaults.Cooldown != 30 || defaults.Start != 0 || defaults.End != 24 {
		t.Fatal(defaults)
	}
}
