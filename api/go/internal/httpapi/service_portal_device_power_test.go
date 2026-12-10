package httpapi

import (
	"encoding/json"
	"testing"
)

func TestAgentPowerEstimate(t *testing.T) {
	decode := func(raw string) any {
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		monitoring, compSys, class string
	}{
		{"workstation", `[[{"PCSystemType":2}]]`, "laptop"},
		{"workstation", `[{"PCSystemType":1}]`, "desktop"},
		{"workstation", `[[{"PCSystemType":8}]]`, "tablet"},
		{"workstation", `[[{"PCSystemType":4}]]`, "server"},
		{"server", `null`, "server"},
		{"workstation", `null`, "desktop"},
	} {
		if got := agentPowerClass(tc.monitoring, decode(tc.compSys)); got != tc.class {
			t.Fatalf("%s %s: %s want %s", tc.monitoring, tc.compSys, got, tc.class)
		}
	}
	if estimateAgentWatts("laptop", true) != 15 || estimateAgentWatts("server", true) != 150 || estimateAgentWatts("server", false) != 0 {
		t.Fatal("estimate table changed or offline devices draw power")
	}
	if total := poeTotalWatts(json.RawMessage(`[{"group":1,"watts":40},{"group":2,"watts":12}]`)); total == nil || *total != 52 {
		t.Fatalf("poe total %v", total)
	}
	if poeTotalWatts(nil) != nil || poeTotalWatts(json.RawMessage(`[]`)) != nil {
		t.Fatal("switch without PoE data reports a total")
	}
}

func TestPortalDevicePowerPermission(t *testing.T) {
	agent := int64(3)
	for _, tc := range []struct {
		contact serviceContact
		want    bool
	}{
		{serviceContact{Enabled: true, CustomerAdmin: true, DevicePower: true}, true},
		{serviceContact{Enabled: true, CustomerAdmin: true}, false},
		{serviceContact{Enabled: true, DevicePower: true}, false},
		{serviceContact{CustomerAdmin: true, DevicePower: true}, false},
		{serviceContact{AgentID: &agent, Enabled: true, CustomerAdmin: true, DevicePower: true}, false},
	} {
		if got := portalDevicePower(tc.contact); got != tc.want {
			t.Fatalf("%+v: %v", tc.contact, got)
		}
	}
}
