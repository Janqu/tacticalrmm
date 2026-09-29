package httpapi

import "testing"

func TestSNMPThresholds(t *testing.T) {
	for _, tt := range []struct {
		name, kind, custom, metric string
		value                      float64
		severity                   string
		evaluate                   bool
	}{
		{"printer warning", "printer", "{}", "supply.black", 20, "warning", true},
		{"printer error", "printer", "{}", "supply.black", 10, "error", true},
		{"printer healthy", "printer", "{}", "supply.black", 21, "", true},
		{"ups above", "ups", "{}", "output.load_percent", 95, "error", true},
		{"ilo inclusive", "server", "{}", "health.disk", 3, "warning", true},
		{"idrac inclusive", "server", "{}", "idrac.disk", 5, "error", true},
		{"custom before default", "printer", `{"supply.":{"warning":5}}`, "supply.black", 10, "", true},
		{"exact before prefix", "printer", `{"supply.":{"warning":20},"supply.black":{"error":5}}`, "supply.black", 10, "", true},
		{"ordered prefix", "printer", `{"supply.":{"error":20},"supply.black.":{"warning":20}}`, "supply.black.level", 10, "error", true},
		{"empty masks default", "printer", `{"supply.black":{}}`, "supply.black", 1, "", false},
		{"null masks default", "printer", `{"supply.black":null}`, "supply.black", 1, "", false},
		{"unmapped", "switch", "{}", "other", 1, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			severity, evaluate, err := snmpSeverity(snmpPollDevice{DeviceType: tt.kind, Thresholds: tt.custom}, tt.metric, tt.value)
			if err != nil || severity != tt.severity || evaluate != tt.evaluate {
				t.Fatalf("got %s %v %v", severity, evaluate, err)
			}
		})
	}
}

func TestSNMPFloatMessage(t *testing.T) {
	for _, tt := range []struct {
		value float64
		want  string
	}{{1, "1.0"}, {-3, "-3.0"}, {1.5, "1.5"}, {1e-5, "1e-05"}, {1e-4, "0.0001"}, {1e15, "1000000000000000.0"}, {1e16, "1e+16"}, {1.2345678901234567, "1.2345678901234567"}} {
		if got := snmpFloat(tt.value); got != tt.want {
			t.Errorf("%v: got %s want %s", tt.value, got, tt.want)
		}
	}
}
