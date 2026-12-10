package httpapi

import (
	"testing"
	"time"
)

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

func TestRetiredSNMPMetric(t *testing.T) {
	newest := time.Date(2026, 12, 10, 23, 40, 0, 0, time.UTC)
	for _, c := range []struct {
		age     time.Duration
		offline int64
		want    bool
	}{{5 * time.Minute, 15, false}, {59 * time.Minute, 15, false}, {61 * time.Minute, 15, true}, {90 * time.Minute, 120, false}, {48 * 24 * time.Hour, 15, true}} {
		if got := retiredSNMPMetric(newest, newest.Add(-c.age), c.offline); got != c.want {
			t.Errorf("age %v offline %d: %v", c.age, c.offline, got)
		}
	}
}
