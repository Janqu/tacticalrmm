package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func TestNativeSNMPDiscoveryRequiresCapability(t *testing.T) {
	for _, capability := range []any{nil, "pong", map[string]any{"snmp_scan": true}, map[string]any{"snmp_dump": "true"}, map[string]any{"snmp_dump": false}} {
		calls := 0
		_, err := requestNativeSNMPDump(context.Background(), "probe-1", nil, func(ctx context.Context, id string, payload map[string]any, timeout time.Duration) (any, error) {
			calls++
			if id != "probe-1" || payload["func"] != "snmp_capabilities" || timeout != time.Second {
				t.Fatal("unexpected capability request")
			}
			return capability, nil
		})
		var problem *fiber.Error
		if calls != 1 || !errors.As(err, &problem) || problem.Code != 409 {
			t.Fatalf("unsupported agent dispatched: %d %v", calls, err)
		}
	}
	_, err := requestNativeSNMPDump(context.Background(), "probe-1", nil, func(context.Context, string, map[string]any, time.Duration) (any, error) {
		return map[string]any{"snmp_dump": true}, agentbus.ErrTimeout
	})
	if err == nil {
		t.Fatal("failed capability check accepted")
	}
}

func TestNativeSNMPDiscoveryDispatchAndRedaction(t *testing.T) {
	payload := map[string]any{"func": "snmp_dump", "payload": map[string]any{"host": "192.0.2.1", "port": "161", "community": "private-community"}}
	calls := 0
	reply, err := requestNativeSNMPDump(context.Background(), "probe-1", payload, func(ctx context.Context, id string, request map[string]any, timeout time.Duration) (any, error) {
		calls++
		if calls == 1 {
			return map[string]any{"snmp_dump": true}, nil
		}
		if request["func"] != "snmp_dump" || request["script_args"] != nil || request["shell"] != nil || timeout != snmpDiscoverTimeout {
			t.Fatal("legacy script execution or wrong deadline")
		}
		return map[string]any{"retcode": 0, "stdout": `{"suggested_metric_map":{},"incomplete":false}`}, nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("native request failed: %v", err)
	}
	status, _ := snmpDiscoveryResponse(reply, "probe-1", "private-community")
	if status != 200 {
		t.Fatal("native result not accepted")
	}
	safe, _ := redactSNMPDiscovery(payload, "private-community", 0)
	if strings.Contains(safe.(map[string]any)["payload"].(map[string]any)["community"].(string), "private-community") {
		t.Fatal("native payload leaked credential")
	}
}
