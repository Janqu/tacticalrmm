package httpapi

import (
	"testing"
	"time"
)

func TestPowerReportRows(t *testing.T) {
	zone, _ := time.LoadLocation("Europe/Berlin")
	now := time.Date(2026, 12, 10, 21, 15, 0, 0, time.UTC) // 22:15 Berlin
	dayStart := time.Date(2026, 12, 10, 0, 0, 0, 0, zone)
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 10, hour, minute, 0, 0, zone) }
	ptr := func(v time.Time) *time.Time { return &v }
	boot := func(v time.Time) *float64 { f := float64(v.Unix()); return &f }
	seenNow := ptr(now.Add(-time.Minute))
	agents := []healthReportAgent{
		// Booted 06:41, still running: no off time.
		{ID: 1, Hostname: "PC-1", Site: "Büro", BootTime: boot(at(6, 41)), LastSeen: seenNow, OfflineTime: 4},
		// Booted yesterday, came back at 07:02 after the night: on from the transition;
		// last night's shutdown (recorded at reconnect) is not an off time today.
		{ID: 2, Hostname: "PC-2", Site: "Büro", BootTime: boot(at(6, 0).AddDate(0, 0, -1)), LastSeen: seenNow, OfflineTime: 4},
		// Switched off at 17:30 (last check-in) and still off.
		{ID: 3, Hostname: "PC-3", Site: "Lager", BootTime: boot(at(7, 10)), LastSeen: ptr(at(17, 30)), OfflineTime: 4},
		// Off since yesterday.
		{ID: 4, Hostname: "PC-4", Site: "Lager", BootTime: boot(at(7, 0).AddDate(0, 0, -1)), LastSeen: ptr(at(18, 0).AddDate(0, 0, -1)), OfflineTime: 4},
		// On 07:00, off 12:00, back 12:30: off time shown although online.
		{ID: 5, Hostname: "PC-5", Site: "Büro", BootTime: boot(at(12, 30)), LastSeen: seenNow, OfflineTime: 4},
	}
	events := map[int64][]agentPresenceEvent{
		2: {{2, false, at(0, 5)}, {2, true, at(7, 2)}},
		5: {{5, true, at(7, 0)}, {5, false, at(12, 0)}, {5, true, at(12, 30)}},
	}
	topic := assemblePowerReportTopic(agents, events, dayStart, now, zone)
	want := [][]any{
		{"PC-1", "Büro", "06:41", "–", "Online"},
		{"PC-2", "Büro", "07:02", "–", "Online"},
		{"PC-3", "Lager", "07:10", "17:30", "Offline"},
		{"PC-4", "Lager", "–", "–", "Offline"},
		{"PC-5", "Büro", "07:00", "12:00", "Online"},
	}
	for i, row := range want {
		for j := range row {
			if topic.Rows[i][j] != row[j] {
				t.Fatalf("row %d: got %v, want %v", i, topic.Rows[i], row)
			}
		}
	}
	if topic.Metrics[0].Value != 3 || topic.Metrics[1].Value != 2 || topic.Metrics[2].Value != 5 {
		t.Fatalf("metrics %+v", topic.Metrics)
	}
}
