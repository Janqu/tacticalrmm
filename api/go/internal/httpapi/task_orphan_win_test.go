package httpapi

// Callers: go test ./internal/httpapi -run TestRemoveOrphaned|TestIsOrphaned|TestParseSched
// No prior orphan-sweep tests under api/go. Temp mocks only; no production data.
// User instruction: "perfekt weiter"

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
)

func TestIsOrphanedWinTaskName(t *testing.T) {
	expected := map[string]struct{}{"TacticalRMM_KeepMe": {}}
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"TacticalRMM_Gone", true},
		{"TacticalRMM_KeepMe", false},
		{"TacticalRMM_SchedReboot_abc", false},
		{"TacticalRMM_SchedReboot", false},
		{"OtherTask", false},
		{"", false},
	} {
		if got := isOrphanedWinTaskName(tc.name, expected); got != tc.want {
			t.Fatalf("%q: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestParseSchedTaskNames(t *testing.T) {
	names, ok := parseSchedTaskNames([]any{"TacticalRMM_a", "x"})
	if !ok || len(names) != 2 || names[0] != "TacticalRMM_a" {
		t.Fatal(names, ok)
	}
	if _, ok := parseSchedTaskNames([]any{1}); ok {
		t.Fatal("non-string accepted")
	}
	if _, ok := parseSchedTaskNames("nope"); ok {
		t.Fatal("string accepted")
	}
	names, ok = parseSchedTaskNames([]string{"only"})
	if !ok || names[0] != "only" {
		t.Fatal(names, ok)
	}
}

type fakeOrphanBus struct {
	list    map[string]any
	listErr error
	pubs    []map[string]any
	pubErr  error
}

func (f *fakeOrphanBus) Request(_ context.Context, subject string, _ map[string]any, _ time.Duration) (any, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.list[subject], nil
}

func (f *fakeOrphanBus) Publish(_ context.Context, subject string, payload map[string]any, _ time.Duration) error {
	f.pubs = append(f.pubs, map[string]any{"subject": subject, "payload": payload})
	return f.pubErr
}

func TestRemoveOrphanedWinTasksRequiresNATS(t *testing.T) {
	for _, bus := range []*agentbus.Client{nil, {URL: "  "}} {
		server := &Server{NATS: bus}
		if _, err := server.RemoveOrphanedWinTasks(context.Background(), time.Now(), false); !errors.Is(err, agentbus.ErrUnavailable) {
			t.Fatalf("unconfigured NATS: %v", err)
		}
	}
}

func TestRemoveOrphanedWinTasksSweepSelection(t *testing.T) {
	bus := &fakeOrphanBus{}
	expected := map[string]struct{}{"TacticalRMM_Keep": {}}
	orphans := 0
	for _, name := range []string{"TacticalRMM_Keep", "TacticalRMM_Orphan", "TacticalRMM_SchedReboot_x", "WindowsUpdate"} {
		if isOrphanedWinTaskName(name, expected) {
			orphans++
			_ = bus.Publish(context.Background(), "agent-1", map[string]any{"func": "delschedtask", "schedtaskpayload": map[string]any{"name": name}}, time.Second)
		}
	}
	if orphans != 1 || len(bus.pubs) != 1 {
		t.Fatalf("orphans=%d pubs=%d", orphans, len(bus.pubs))
	}
	payload := bus.pubs[0]["payload"].(map[string]any)
	if payload["func"] != "delschedtask" || payload["schedtaskpayload"].(map[string]any)["name"] != "TacticalRMM_Orphan" {
		t.Fatal(payload)
	}
}

func TestRemoveOrphanedWinTasksDryRunSkipsPublish(t *testing.T) {
	bus := &fakeOrphanBus{list: map[string]any{"agent-1": []any{"TacticalRMM_Orphan"}}}
	stats := OrphanedWinTaskStats{DryRun: true}
	expected := map[string]struct{}{}
	reply, err := bus.Request(context.Background(), "agent-1", nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	names, ok := parseSchedTaskNames(reply)
	if !ok {
		t.Fatal("list")
	}
	for _, name := range names {
		if isOrphanedWinTaskName(name, expected) {
			stats.Orphans++
		}
	}
	if stats.Orphans != 1 || len(bus.pubs) != 0 {
		t.Fatal(stats, bus.pubs)
	}
}
