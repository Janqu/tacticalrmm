package httpapi

import (
	"context"
	"testing"
	"time"
)

func TestEmailWorkerDisabled(t *testing.T) {
	s := &Server{}
	if err := s.RunEmailDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.enqueueEmailAlert(nil, 1, false); err != nil {
		t.Fatal(err)
	}
	if err := s.deliverOneEmail(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestAlertEmailEligibility(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	base := func() alertMailContext {
		return alertMailContext{
			prefix: "check", agent: map[string]any{}, source: map[string]any{"email_alert": true},
			alert:    map[string]any{"resolved": false, "severity": "warning"},
			template: map[string]any{}, core: map[string]any{"smtp_host": "localhost", "smtp_port": 25, "smtp_from_email": "a@example.com", "smtp_requires_auth": false, "notify_on_warning_alerts": true},
		}
	}
	for _, tc := range []struct {
		name           string
		change         func(*alertMailContext)
		recovery, want bool
	}{
		{"failure", func(m *alertMailContext) {}, false, true},
		{"maintenance", func(m *alertMailContext) { m.agent["maintenance_mode"] = true }, false, false},
		{"snoozed", func(m *alertMailContext) { m.alert["snoozed"] = true }, false, false},
		{"stale-failure", func(m *alertMailContext) { m.alert["resolved"] = true }, false, false},
		{"warning-disabled", func(m *alertMailContext) { m.core["notify_on_warning_alerts"] = false }, false, false},
		{"info-disabled", func(m *alertMailContext) { m.alert["severity"] = "info" }, false, false},
		{"template-default-excludes-info", func(m *alertMailContext) {
			m.alert["severity"] = "info"
			m.core["notify_on_info_alerts"] = true
			m.template["id"] = 1
		}, false, false},
		{"template-severity", func(m *alertMailContext) { m.template["check_email_alert_severity"] = []any{"error"} }, false, false},
		{"sent-no-interval", func(m *alertMailContext) { m.alert["email_sent"] = now.Add(-48 * time.Hour).Format(time.RFC3339) }, false, false},
		{"interval-due", func(m *alertMailContext) {
			m.alert["email_sent"] = now.Add(-25 * time.Hour).Format(time.RFC3339)
			m.template["check_periodic_alert_days"] = 1
		}, false, true},
		{"interval-boundary", func(m *alertMailContext) {
			m.alert["email_sent"] = now.Add(-24 * time.Hour).Format(time.RFC3339)
			m.template["check_periodic_alert_days"] = 1
		}, false, false},
		{"recovery", func(m *alertMailContext) { m.alert["resolved"] = true; m.template["check_email_on_resolved"] = true }, true, true},
		{"duplicate-recovery", func(m *alertMailContext) {
			m.alert["resolved"] = true
			m.template["check_email_on_resolved"] = true
			m.alert["resolved_email_sent"] = now.Format(time.RFC3339)
		}, true, false},
		{"missing-config", func(m *alertMailContext) { m.core["smtp_host"] = "" }, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := base()
			tc.change(&m)
			if got := m.allowed(tc.recovery, now); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
