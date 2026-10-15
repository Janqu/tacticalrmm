package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
)

func TestExecuteUSBWrite(t *testing.T) {
	ack := map[string]any{"success": true, "errormsg": ""}
	var got map[string]any
	request := func(_ context.Context, subject string, payload map[string]any, timeout time.Duration) (any, error) {
		if subject != "agent" || timeout != 60*time.Second {
			t.Fatalf("bad request subject/timeout")
		}
		got = payload
		return ack, nil
	}
	status, body, err := executeUSBWrite(context.Background(), request, "agent", "disable", `USB\VID_1234`, "storage")
	if err != nil || status != 200 || body == "" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
	want := map[string]any{
		"func": "usb_action",
		"payload": map[string]any{
			"action":      "disable",
			"instance_id": `USB\VID_1234`,
			"scope":       "storage",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("payload %#v", got)
	}
}

func TestExecuteUSBWriteFailures(t *testing.T) {
	request := func(_ context.Context, _ string, _ map[string]any, _ time.Duration) (any, error) {
		return nil, agentbus.ErrTimeout
	}
	status, body, err := executeUSBWrite(context.Background(), request, "agent", "enable_all", "", "storage")
	if err != nil || status != 400 || body != "Unable to contact the agent" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
}

func TestExecuteUSBPolicyWrite(t *testing.T) {
	ack := map[string]any{"success": true, "errormsg": ""}
	var got map[string]any
	request := func(_ context.Context, subject string, payload map[string]any, timeout time.Duration) (any, error) {
		got = payload
		return ack, nil
	}
	status, body, err := executeUSBWrite(context.Background(), request, "agent", "allow_port", "PORT_#0002", "storage")
	if err != nil || status != 200 || body == "" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
	want := map[string]any{
		"func": "usb_action",
		"payload": map[string]any{
			"action":      "allow_port",
			"instance_id": "PORT_#0002",
			"scope":       "storage",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("payload %#v", got)
	}
}

func TestUSBReadResponse(t *testing.T) {
	status, reply, err := usbReadResponse(map[string]any{"devices": []any{}}, nil)
	if err != nil || status != 200 {
		t.Fatalf("got %d %v %v", status, reply, err)
	}
	status, reply, err = usbReadResponse(nil, agentbus.ErrUnavailable)
	if err != nil || status != 400 || reply != "Unable to contact the agent" {
		t.Fatalf("got %d %v %v", status, reply, err)
	}
}

func TestExecuteUSBWriteProtect(t *testing.T) {
	ack := map[string]any{"success": true, "errormsg": ""}
	var got map[string]any
	request := func(_ context.Context, _ string, payload map[string]any, _ time.Duration) (any, error) {
		got = payload
		return ack, nil
	}
	status, body, err := executeUSBWrite(context.Background(), request, "agent", "set_write_protect", "true", "storage")
	if err != nil || status != 200 || body != "USB write protection was updated successfully" {
		t.Fatalf("got %d %q %v", status, body, err)
	}
	want := map[string]any{
		"func": "usb_action",
		"payload": map[string]any{
			"action":      "set_write_protect",
			"instance_id": "true",
			"scope":       "storage",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("payload %#v", got)
	}
}

func TestValidateUSBRule(t *testing.T) {
	ok := []string{
		`USB\VID_0951&PID_1666\0012AB34`,
		`VID_0951&PID_1666`,
		`USB\VID_0951&PID_1666*`,
		"1-4",
	}
	for _, value := range ok {
		if err := validateUSBRule("instance_id", value); err != nil {
			t.Fatalf("%q: %v", value, err)
		}
	}
	// A comma or semicolon would split into two rules inside the agent.
	bad := []string{
		"", "   ", "VID_0951,VID_0952", "VID_0951;VID_0952", "VID_0951\nVID_0952",
		"VID" + string(rune(0)) + "0951", strings.Repeat("A", 256),
	}
	for _, value := range bad {
		if err := validateUSBRule("instance_id", value); err == nil {
			t.Fatalf("%q was accepted", value)
		}
	}
}

func TestNormalizeUSBEvents(t *testing.T) {
	raw := func(items ...string) []map[string]json.RawMessage {
		out := make([]map[string]json.RawMessage, 0, len(items))
		for _, item := range items {
			var parsed map[string]json.RawMessage
			if err := json.Unmarshal([]byte(item), &parsed); err != nil {
				t.Fatal(err)
			}
			out = append(out, parsed)
		}
		return out
	}
	events := normalizeUSBEvents(raw(
		`{"action":"blocked","instance_id":"USB\\VID_0951&PID_1666\\A","name":"Kingston","storage":true,"allowed":false}`,
		`{"action":"tamper","instance_id":"USB\\VID_0951&PID_1666\\B"}`,
		`{"action":"connected"}`,
		`{"action":"removed","instance_id":"USB\\VID_046D&PID_C52B\\C","name":"Mouse","allowed":true}`,
	))
	if len(events) != 2 {
		t.Fatalf("got %+v", events)
	}
	if events[0].Action != "blocked" || events[0].Name != "Kingston" || !events[0].Storage || events[0].Allowed {
		t.Fatalf("got %+v", events[0])
	}
	if events[1].Action != "removed" || !events[1].Allowed {
		t.Fatalf("got %+v", events[1])
	}

	long := `{"action":"connected","instance_id":"ID","name":"` + strings.Repeat("N", 400) + `"}`
	if got := normalizeUSBEvents(raw(long)); len(got) != 1 || len(got[0].Name) != usbEventFieldMax {
		t.Fatalf("truncation failed: %+v", got)
	}
	// json.Marshal escapes the control characters a device name may carry.
	dirty, err := json.Marshal(map[string]any{
		"action": "connected", "instance_id": "I" + string(rune(7)) + "D", "name": "a" + string(rune(8)) + "b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := normalizeUSBEvents(raw(string(dirty))); len(got) != 1 || got[0].InstanceID != "ID" || got[0].Name != "ab" {
		t.Fatalf("control characters kept: %+v", got)
	}

	flood := make([]map[string]json.RawMessage, usbEventsPerReport+10)
	for i := range flood {
		flood[i] = raw(`{"action":"connected","instance_id":"ID"}`)[0]
	}
	if got := normalizeUSBEvents(flood); len(got) != usbEventsPerReport {
		t.Fatalf("report cap: %d", len(got))
	}
}

func TestNormalizeUSBSnapshot(t *testing.T) {
	if got, err := normalizeUSBSnapshot(map[string]json.RawMessage{}, time.Now()); got != nil || err != nil {
		t.Fatalf("no devices: %s %v", got, err)
	}
	devices := []map[string]any{}
	for i := 0; i < usbSnapshotMax+5; i++ {
		devices = append(devices, map[string]any{"instance_id": "ID" + strconv.Itoa(i)})
	}
	devices[0] = map[string]any{
		"instance_id": `USB\VID_0951&PID_1666\A`,
		"name":        "Kingston" + string(rune(7)) + strings.Repeat("x", 400),
		"storage":     true, "enabled": true, "policy_blocked": true,
	}
	devices[1] = map[string]any{"name": "no id"}
	body := map[string]any{
		"devices": devices, "storage_blocked": true, "write_protect": true, "write_protectable": true,
		"policy": map[string]any{
			"default_allowed": true,
			"allowed_devices": []string{"VID_0951&PID_1666", "  ", "a" + string(rune(8)) + "b"},
			"allowed_ports":   []string{"1-4"},
			"blocked_devices": []string{},
			"write_protect":   true,
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 15, 8, 30, 0, 0, time.UTC)
	stored, err := normalizeUSBSnapshot(input, now)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		ReportedAt string `json:"reported_at"`
		Devices    []struct {
			Name          string `json:"name"`
			InstanceID    string `json:"instance_id"`
			Description   string `json:"description"`
			Storage       bool   `json:"storage"`
			PolicyBlocked bool   `json:"policy_blocked"`
		}
		StorageBlocked   bool `json:"storage_blocked"`
		WriteProtect     bool `json:"write_protect"`
		WriteProtectable bool `json:"write_protectable"`
		Policy           struct {
			DefaultAllowed bool     `json:"default_allowed"`
			AllowedDevices []string `json:"allowed_devices"`
			AllowedPorts   []string `json:"allowed_ports"`
			BlockedDevices []string `json:"blocked_devices"`
		}
	}
	if err := json.Unmarshal(stored, &out); err != nil {
		t.Fatal(err)
	}
	if out.ReportedAt != "2026-10-15T08:30:00Z" {
		t.Fatalf("reported_at %q", out.ReportedAt)
	}
	// The cap applies before the device without an instance ID is dropped.
	if len(out.Devices) != usbSnapshotMax-1 {
		t.Fatalf("device cap: %d", len(out.Devices))
	}
	if len(out.Devices[0].Name) != usbEventFieldMax || strings.ContainsRune(out.Devices[0].Name, 7) {
		t.Fatalf("device name %q", out.Devices[0].Name)
	}
	if !out.Devices[0].Storage || !out.Devices[0].PolicyBlocked || out.Devices[0].Description != "" {
		t.Fatalf("device %+v", out.Devices[0])
	}
	if !out.StorageBlocked || !out.WriteProtect || !out.WriteProtectable || !out.Policy.DefaultAllowed {
		t.Fatalf("flags %+v", out)
	}
	if !reflect.DeepEqual(out.Policy.AllowedDevices, []string{"VID_0951&PID_1666", "ab"}) {
		t.Fatalf("allowed devices %q", out.Policy.AllowedDevices)
	}
	if !reflect.DeepEqual(out.Policy.AllowedPorts, []string{"1-4"}) || len(out.Policy.BlockedDevices) != 0 {
		t.Fatalf("policy %+v", out.Policy)
	}
	if _, err := normalizeUSBSnapshot(map[string]json.RawMessage{"devices": json.RawMessage(`"nope"`)}, now); err == nil {
		t.Fatal("non-list devices accepted")
	}
	if _, err := normalizeUSBSnapshot(map[string]json.RawMessage{"devices": json.RawMessage(`[]`), "policy": json.RawMessage(`5`)}, now); err == nil {
		t.Fatal("non-object policy accepted")
	}
}

func TestUSBAlertDecision(t *testing.T) {
	for _, tc := range []struct {
		action          string
		open            int64
		create, resolve bool
	}{
		{"blocked", 0, true, false},
		{"blocked", 7, false, false}, // dedupe: attach to the open alarm only
		{"removed", 7, false, true},
		{"removed", 0, false, false},
		{"connected", 7, false, false},
	} {
		create, resolve := usbAlertDecision(tc.action, tc.open)
		if create != tc.create || resolve != tc.resolve {
			t.Fatalf("%s/%d: %v %v", tc.action, tc.open, create, resolve)
		}
	}
	if got := usbAlertMessage("PC01", usbEventInput{InstanceID: "ID", Name: "Kingston"}); got != "USB-Gerät blockiert auf PC01: Kingston (ID)" {
		t.Fatalf("message %q", got)
	}
	if got := usbAlertMessage("PC01", usbEventInput{InstanceID: "ID"}); got != "USB-Gerät blockiert auf PC01: ID (ID)" {
		t.Fatalf("nameless message %q", got)
	}
}

func TestUSBBulkKind(t *testing.T) {
	for action, want := range map[string][3]any{
		"disable_all":           {"disable_all", false, false},
		"enforce":               {"enforce", false, false},
		"write_protect_on":      {"set_write_protect", false, true},
		"write_protect_off":     {"set_write_protect", false, true},
		"allow_device":          {"allow_device", true, false},
		"block_device":          {"block_device", true, false},
		"remove_allowed_device": {"remove_allowed_device", true, false},
		"remove_blocked_device": {"remove_blocked_device", true, false},
		"allow_port":            {"allow_port", true, false},
		"remove_allowed_port":   {"remove_allowed_port", true, false},
	} {
		agentAction, deviceRule, writeProtect, known := usbBulkKind(action)
		if !known || agentAction != want[0] || deviceRule != want[1] || writeProtect != want[2] {
			t.Fatalf("%s: %q %v %v %v", action, agentAction, deviceRule, writeProtect, known)
		}
	}
	for _, action := range []string{"", "set_policy", "enable", "disable", "nope"} {
		if _, _, _, known := usbBulkKind(action); known {
			t.Fatalf("%q accepted", action)
		}
	}
	// Device rules reach the agent through the same guard as single writes.
	if err := validateUSBRule("usbInstanceId", "VID_0951,VID_0952"); err == nil {
		t.Fatal("comma rule accepted")
	}
}
