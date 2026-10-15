package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAlertActionPolicyAndTransport(t *testing.T) {
	m := alertMailContext{prefix: "check", agent: map[string]any{}, alert: map[string]any{"resolved": false, "severity": "warning"}, template: map[string]any{"check_script_actions": true, "action_type": "rest", "action_rest_id": int64(1)}, core: map[string]any{"notify_on_warning_alerts": true}}
	if !alertActionAllowed(m, false) || alertActionAllowed(m, true) {
		t.Fatal("wrong action transition")
	}
	m.agent["maintenance_mode"] = true
	if alertActionAllowed(m, false) {
		t.Fatal("maintenance bypass")
	}
	m.agent["maintenance_mode"] = false
	m.alert["action_run"] = "already-ran"
	if alertActionAllowed(m, false) {
		t.Fatal("duplicate action")
	}
	delete(m.alert, "action_run")
	m.core["notify_on_warning_alerts"] = false
	if alertActionAllowed(m, false) {
		t.Fatal("REST severity bypass")
	}
	m.template["action_type"] = "script"
	m.template["action_id"] = int64(1)
	if !alertActionAllowed(m, false) {
		t.Fatal("script actions incorrectly inherit REST severity filter")
	}
	out, err := runAlertServerScript(context.Background(), &alertActionClaim{ServerEnabled: false, Code: "#!/bin/sh\nexit 42", Timeout: 1})
	if err != nil || out.Retcode != 1 {
		t.Fatal("disabled server script ran")
	}
	out, err = runAlertServerScript(context.Background(), &alertActionClaim{ServerEnabled: true, Code: "#!/bin/sh\nprintf '%s' \"$1\"", Args: []string{"$(not-a-command); untouched"}, Timeout: 2})
	if err != nil || out.Retcode != 0 || out.Stdout != "$(not-a-command); untouched" {
		t.Fatalf("arguments evaluated: %+v %v", out, err)
	}
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetCalls.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	result, err := runAlertREST(context.Background(), map[string]any{"pattern": redirect.URL, "rest_method": "post", "rest_headers": `{"Authorization":"fixture-secret"}`, "rest_body": `{"message":"fixture"}`})
	if err != nil || result.Retcode != 302 || targetCalls.Load() != 0 {
		t.Fatal("redirect credentials could escape", err)
	}
}
