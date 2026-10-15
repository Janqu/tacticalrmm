package httpapi

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type smsRoundTrip func(*http.Request) (*http.Response, error)

func (f smsRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSMSPolicyAndTransport(t *testing.T) {
	sid := "AC" + strings.Repeat("a", 32)
	m := alertMailContext{prefix: "check", agent: map[string]any{}, source: map[string]any{"text_alert": true}, alert: map[string]any{"resolved": false, "severity": "warning"}, template: map[string]any{"check_text_on_resolved": true, "check_periodic_alert_days": 1}, core: map[string]any{"twilio_account_sid": sid, "twilio_auth_token": "fixture-token", "twilio_number": "+10000000001", "notify_on_warning_alerts": true}}
	now := time.Now()
	if !m.smsAllowed(false, now) || m.smsAllowed(true, now) {
		t.Fatal("wrong initial SMS policy")
	}
	m.alert["sms_sent"] = now.Format(time.RFC3339Nano)
	if m.smsAllowed(false, now) {
		t.Fatal("duplicate SMS")
	}
	m.alert["sms_sent"] = now.Add(-48 * time.Hour).Format(time.RFC3339Nano)
	if !m.smsAllowed(false, now) {
		t.Fatal("missing periodic SMS")
	}
	m.alert["snoozed"] = true
	if m.smsAllowed(false, now) {
		t.Fatal("snooze bypass")
	}
	m.alert["snoozed"] = false
	m.agent["maintenance_mode"] = true
	if m.smsAllowed(false, now) {
		t.Fatal("maintenance bypass")
	}
	m.agent["maintenance_mode"] = false
	m.alert["resolved"] = true
	if !m.smsAllowed(true, now) {
		t.Fatal("missing recovery")
	}
	m.alert["resolved_sms_sent"] = now.Format(time.RFC3339Nano)
	if m.smsAllowed(true, now) {
		t.Fatal("duplicate recovery")
	}
	settings := coreSMSSettings(m.core)
	count := 0
	client := &http.Client{Transport: smsRoundTrip(func(r *http.Request) (*http.Response, error) {
		count++
		user, password, ok := r.BasicAuth()
		if !ok || user != sid || password != "fixture-token" || r.URL.Scheme != "https" || r.URL.Host != "api.twilio.com" || r.Method != "POST" {
			t.Fatal("wrong SMS request identity")
		}
		if err := r.ParseForm(); err != nil || r.Form.Get("To") != "+10000000002" || r.Form.Get("From") != "+10000000001" || r.Form.Get("Body") != "fixture" {
			t.Fatal("wrong SMS body")
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"sid":"SMfixture"}`)), Header: make(http.Header)}, nil
	})}
	if err := deliverAlertTwilioSMS(t.Context(), client, settings, smsMessage{Body: "fixture", Recipients: []string{"+10000000002"}}); err != nil || count != 1 {
		t.Fatal("SMS request failed", err)
	}
	client.Transport = smsRoundTrip(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("secret fixture-token provider detail")
	})
	if err := deliverAlertTwilioSMS(t.Context(), client, settings, smsMessage{Body: "fixture", Recipients: []string{"+10000000002"}}); err == nil || strings.Contains(err.Error(), "fixture-token") {
		t.Fatal("provider detail exposed")
	}
}
