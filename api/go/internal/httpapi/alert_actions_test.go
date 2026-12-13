package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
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
	allow := urlActionPublicAddr
	urlActionPublicAddr = func(netip.Addr) bool { return true }
	defer func() { urlActionPublicAddr = allow }()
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

// Alert REST actions share the manual URL actions' public-address dial check.
func TestAlertRESTRefusesInternalTargets(t *testing.T) {
	var calls atomic.Int32
	local := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer local.Close()
	for _, target := range []string{local.URL, "http://127.0.0.1:9/", "http://169.254.169.254/latest/meta-data/", "http://10.0.0.1/", "http://172.16.0.1/", "http://192.168.1.1/", "http://[::1]:9/"} {
		_, err := runAlertREST(context.Background(), map[string]any{"pattern": target, "rest_method": "get"})
		if err == nil || !strings.Contains(err.Error(), "not a public address") {
			t.Fatalf("%s: internal target not refused: %v", target, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("loopback target was contacted")
	}
}

// Agent-controlled values cannot add JSON fields, headers or URL components.
func TestAlertActionValuesAreEncoded(t *testing.T) {
	values := map[string]any{"agent.hostname": `x","priority":"P1`, "agent.logged_in_username": "eve\r\nX-Injected: 1", "agent.site": "a/b?c=d&e#f g"}
	resolve := func(expression string) (any, error) { return values[expression], nil }
	expand := func(field, template string) string {
		text, err := expandAlertActionText(template, resolve, alertActionEncoder(field, template))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	body := expand("rest_body", `{"host":"{{agent.hostname}}","priority":"P3"}`)
	var decoded map[string]string
	if err := json.Unmarshal([]byte(body), &decoded); err != nil || decoded["host"] != `x","priority":"P1` || decoded["priority"] != "P3" || len(decoded) != 2 {
		t.Fatalf("body injection: %s %v", body, err)
	}
	if text := expand("rest_body", `plain {{agent.hostname}}`); text != `plain x","priority":"P1` {
		t.Fatalf("plain body is sent as one JSON string and stays unchanged: %q", text)
	}
	headers := expand("rest_headers", `{"X-User":"{{agent.logged_in_username}}","X-Host":"{{agent.hostname}}"}`)
	decoded = nil
	if err := json.Unmarshal([]byte(headers), &decoded); err != nil || decoded["X-User"] != "eveX-Injected: 1" || decoded["X-Host"] != `x","priority":"P1` || len(decoded) != 2 {
		t.Fatalf("header injection: %s %v", headers, err)
	}
	if text := expand("pattern", "https://example.com/hosts/{{agent.site}}?q={{agent.hostname}}"); text != "https://example.com/hosts/a%2Fb%3Fc%3Dd%26e%23f%20g?q=x%22%2C%22priority%22%3A%22P1" {
		t.Fatalf("URL injection: %s", text)
	}
}
