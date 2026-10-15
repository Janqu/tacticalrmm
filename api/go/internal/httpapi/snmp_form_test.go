package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestSNMPBuiltinPresets(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		count int
	}{{"", 3}, {"switch", 1}, {"server", 2}, {"printer", 0}, {"unknown", 0}} {
		presets := builtinSNMPPresets(tc.kind)
		if len(presets) != tc.count {
			t.Fatalf("%s: got %d", tc.kind, len(presets))
		}
		for _, value := range presets {
			p := value.(fiber.Map)
			if tc.kind != "" && p["device_type"] != tc.kind {
				t.Fatal("wrong device type")
			}
		}
	}
	p := builtinSNMPPresets("server")[0].(fiber.Map)
	if p["metric_map"].(fiber.Map)["health.overall"].(fiber.Map)["oid"] != "1.3.6.1.4.1.232.6.1.3" {
		t.Fatal("iLO overall OID changed")
	}
	if _, present := builtinSNMPPresets("switch")[0].(fiber.Map)["built_in"]; present {
		t.Fatal("USW fields must match Python preset")
	}
}

func TestSNMPProbeReadiness(t *testing.T) {
	// Callers: snmp_probe.go readiness + ensureSNMPProvisionScript. User: "ja"
	for _, tc := range []struct {
		platform, wantName, wantShell, embedded string
	}{
		{"windows", "QDT SNMP Poller Windows", "cmd", snmpProvisionWindows},
		{"linux", "QDT SNMP Poller Unix", "shell", snmpProvisionUnix},
		{"darwin", "QDT SNMP Poller Unix", "shell", snmpProvisionUnix},
	} {
		name, shell, body, ok := snmpProbeLauncher(tc.platform)
		if !ok || name != tc.wantName || shell != tc.wantShell || body != tc.embedded {
			t.Fatalf("%s launcher mismatch", tc.platform)
		}
		if !snmpProbeScriptCurrent(body, shell) || snmpProbeScriptCurrent(body+"\n", shell) {
			t.Fatalf("update snmpProbe SHA for %s when the shipped launcher changes", tc.platform)
		}
		if snmpProbeScriptCurrent(body, "python") {
			t.Fatal("python shell must not match native launchers")
		}
	}
	if _, _, _, ok := snmpProbeLauncher("freebsd"); ok {
		t.Fatal("unsupported platform accepted")
	}
	for _, tc := range []struct {
		actions string
		want    bool
	}{
		{`[{"env_vars":["QDT_SNMP_API_KEY={{global.snmp_api_key_3}}"]}]`, true},
		{`[{"env_vars":["QDT_SNMP_API_KEY={{global.snmp_api_key_4}}"]}]`, false},
		{`[{"script_args":["--api-key","{{global.snmp_api_key_3}}"],"env_vars":[]}]`, false},
		{`[{"env_vars":"QDT_SNMP_API_KEY={{global.snmp_api_key_3}}"}]`, false},
		{`[{"env_vars":[{"secret":"unused"}]}]`, false},
		{`[{"env_vars":["QDT_SNMP_API_KEY={{global.snmp_api_key_3}}"]},{}]`, false},
		{`null`, false}, {`{}`, false}, {`[]`, false},
	} {
		if got := snmpProbeArgsReady(json.RawMessage(tc.actions), 3); got != tc.want {
			t.Fatalf("%s: got %v", tc.actions, got)
		}
	}
}
