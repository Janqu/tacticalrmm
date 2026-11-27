package jobs

import (
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/pep440"
)

func TestPEP440Equality(t *testing.T) {
	for _, pair := range [][2]string{
		{"v02.010.0", "2.10"}, {"00!2.10.0.0", "2.10"},
		{"2.10-alpha", "2.10a0"}, {"2.10beta_01", "2.10b1"},
		{"2.10c1", "2.10rc1"}, {"2.10pre01", "2.10preview1"},
		{"2.10rev", "2.10.post0"}, {"2.10r2", "2.10-02"},
		{"2.10dev", "2.10.dev0"}, {"2.10.post1-dev02", "2.10.post01.dev2"},
		{"2.10+ABC-001_xyz", "2.10.0+abc.1.xyz"}, {"001!2.010", "1!2.10.0"},
		{" 2.10rc01+LOCAL ", "2.10c1+local"},
	} {
		a, errA := canonicalVersion(pair[0])
		b, errB := canonicalVersion(pair[1])
		if errA != nil || errB != nil || a != b {
			t.Fatal(pair, a, b, errA, errB)
		}
	}
	for _, pair := range [][2]string{{"2.10", "2.10rc0"}, {"2.10", "2.10.post0"}, {"2.10", "2.10.dev0"}, {"2.10", "2.10+local"}, {"2.10+001", "2.10+001a"}, {"0!2.10", "1!2.10"}, {"2.10.0.1", "2.10"}} {
		a, _ := canonicalVersion(pair[0])
		b, _ := canonicalVersion(pair[1])
		if a == b {
			t.Fatal(pair)
		}
	}
	for _, raw := range []string{"", "unknown", "2..10", "2.10+", "2.10++x", "2.10evil", "٢.١٠", "2.10rc١", "1!", "-2.10"} {
		if _, err := canonicalVersion(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestPendingQDTVersions(t *testing.T) {
	for _, pair := range [][2]string{
		{"2.11.1-qdt6", "2.11.1-qdt06"},
		{"02.011.001-qdt6", "2.11.1-qdt6"},
		{"2.11.1-qdt0", "2.11.1"},
	} {
		a, errA := canonicalVersion(pair[0])
		b, errB := canonicalVersion(pair[1])
		if errA != nil || errB != nil || a != b {
			t.Fatal("equivalent QDT builds rejected", pair, errA, errB)
		}
	}
	build, err := canonicalVersion("2.11.1-qdt6")
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"2.11.1", "2.11.1-qdt5", "2.11.1-qdt7", "2.11.2-qdt6", "2.11.1+qdt.6"} {
		value, err := canonicalVersion(other)
		if err != nil || value == build {
			t.Fatal("different build matched", other, err)
		}
	}
	for _, invalid := range []string{"2.11.1-qdt", "2.11.1-qdt-1", "2.11.1-qdt6/extra", "2.11.1-qdt18446744073709551616"} {
		if _, err := canonicalVersion(invalid); err == nil {
			t.Fatal("invalid QDT build accepted", invalid)
		}
	}
}

func TestAgentCompatibilityVersion(t *testing.T) {
	minimum, _ := pep440.Parse("1.3.0")
	for _, raw := range []string{"2.11.1", "2.11.1-qdt4", " 02.011.001-qdt04 "} {
		version, err := agentCompatibilityVersion(raw)
		if err != nil || pep440.Compare(version, minimum) < 0 {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"unknown", "2.11.1-qdt", "2.11.1-qdt18446744073709551616"} {
		if _, err := agentCompatibilityVersion(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestPendingAgentOnline(t *testing.T) {
	now := time.Date(2025, 1, 2, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		age              time.Duration
		offline, overdue int64
		want             bool
	}{
		{3 * time.Minute, 4, 30, true}, {4 * time.Minute, 4, 30, true}, {4*time.Minute + time.Microsecond, 4, 30, false},
		{30 * time.Minute, 4, 30, true}, {30*time.Minute - time.Microsecond, 4, 30, false}, {30*time.Minute + time.Microsecond, 4, 30, false},
		{-time.Hour, 4, 30, true}, {5 * time.Minute, 30, 4, true}, {30 * time.Minute, 30, 4, true}, {31 * time.Minute, 30, 4, false},
		{0, 0, 0, true}, {time.Microsecond, 0, 0, false},
	} {
		seen := now.Add(-tc.age)
		got, err := agentOnline(now, &seen, tc.offline, tc.overdue)
		if err != nil || got != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	if got, err := agentOnline(now, nil, 4, 30); got || err != nil {
		t.Fatal(got, err)
	}
	if _, err := agentOnline(now, &now, 2147483647, 30); err == nil {
		t.Fatal("accepted Python datetime overflow")
	}
}

func TestPendingVersionUsesPinnedFallback(t *testing.T) {
	now := time.Now().UTC()
	seen := now.Add(time.Minute)
	latest, _ := canonicalVersion("2.11.1-qdt11")
	row := pendingAgent{Version: "2.11.1-qdt11", TargetVersion: "2.11.1-qdt10", EntryTime: now, LastSeen: &seen}
	if pendingVersionReached(row, latest) {
		t.Fatal("fallback marked complete while target is still on new version")
	}
	row.Version = "2.11.1-qdt10"
	if !pendingVersionReached(row, latest) {
		t.Fatal("confirmed fallback not accepted")
	}
	row.LastSeen = &now
	if pendingVersionReached(row, latest) {
		t.Fatal("pre-dispatch heartbeat accepted")
	}
	row.TargetVersion = "invalid"
	row.LastSeen = &seen
	if pendingVersionReached(row, latest) {
		t.Fatal("invalid target accepted")
	}
	row.TargetVersion = ""
	row.Version = "2.11.1-qdt11"
	if !pendingVersionReached(row, latest) {
		t.Fatal("legacy pending action no longer resolves")
	}
}
