package httpapi

import "testing"

func TestManualFeedTray(t *testing.T) {
	for metric, want := range map[string]bool{
		"tray.mp_tray": true, "tray.bypass": true, "tray.manual_feed": true, "tray.multi_purpose_tray": true, "tray.mehrzweckeinzug": true,
		"tray.tray_1": false, "tray.kassette_2": false, "tray.lamp": false, "supply.mp": false, "tray.1_1": false,
	} {
		if got := manualFeedTray(metric); got != want {
			t.Errorf("manualFeedTray(%q) = %v", metric, got)
		}
	}
	device := snmpPollDevice{DeviceType: "printer", Thresholds: `{"tray.":{"warning":20,"error":0,"direction":"below"}}`}
	if severity, evaluated, err := snmpSeverity(device, "tray.mp_tray", 0); err != nil || !evaluated || severity != "" {
		t.Fatalf("manual tray alerted: %q %v %v", severity, evaluated, err)
	}
	if severity, _, _ := snmpSeverity(device, "tray.tray_2", 0); severity != "error" {
		t.Fatalf("normal tray: %q", severity)
	}
	device.Thresholds = `{"tray.mp_tray":{"error":0,"direction":"below"}}`
	if severity, _, _ := snmpSeverity(device, "tray.mp_tray", 0); severity != "error" {
		t.Fatalf("explicit threshold ignored: %q", severity)
	}
}
