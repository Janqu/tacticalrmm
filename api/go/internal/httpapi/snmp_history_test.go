package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSNMPHistoryWindow(t *testing.T) {
	for _, test := range []struct {
		raw     string
		want    int64
		message string
	}{
		{"１_２", 12, ""}, {"\u2003+٢\u2003", 2, ""}, {"365", 365, ""},
		{"0", 0, "days must be between 1 and 365"}, {"-1", 0, "days must be between 1 and 365"},
		{"999999999999999999999999", 0, "days must be between 1 and 365"},
		{"1.0", 0, "days must be an integer"}, {"1__2", 0, "days must be an integer"},
		{"", 0, "days must be an integer"}, {strings.Repeat("1", 4301), 0, "days must be an integer"},
	} {
		got, message := snmpHistoryWindow(test.raw, "days", 365)
		if got != test.want || message != test.message {
			t.Fatalf("%q: %d %q", test.raw, got, message)
		}
	}
}

func TestSNMPCounterMonths(t *testing.T) {
	var rows []snmpCounterReading
	for _, item := range []struct {
		stamp string
		value float64
	}{
		{"2025-12-31T23:00:00Z", 100}, {"2026-01-01T00:30:00+01:00", 101},
		{"2026-01-15T12:00:00Z", 103.5}, {"2026-02-15T12:00:00Z", 107},
		{"2026-03-01T12:00:00Z", 1}, {"2026-03-15T12:00:00Z", 110},
		{"2026-05-15T12:00:00Z", 120}, {"2026-06-15T12:00:00Z", 125.5},
	} {
		stamp, err := time.Parse(time.RFC3339, item.stamp)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, snmpCounterReading{Timestamp: stamp, Value: item.value})
	}
	got, err := json.Marshal(snmpCounterMonths(rows, 36))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"month":"2025-12","counter":101,"pages":null,"reset":false},{"month":"2026-01","counter":103.5,"pages":2,"reset":false},{"month":"2026-02","counter":107,"pages":4,"reset":false},{"month":"2026-03","counter":110,"pages":null,"reset":true},{"month":"2026-05","counter":120,"pages":null,"reset":false},{"month":"2026-06","counter":125.5,"pages":6,"reset":false}]`
	if string(got) != want {
		t.Fatalf("got %s", got)
	}
	last := snmpCounterMonths(rows, 1)
	if len(last) != 1 || last[0].Pages == nil || string(*last[0].Pages) != "6" {
		t.Fatalf("window lost preceding history: %#v", last)
	}
}

func TestSNMPArchivedCounterReset(t *testing.T) {
	rows := []snmpCounterReading{
		{Timestamp: time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC), Value: 100},
		{Timestamp: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), Value: 120, Reset: true},
		{Timestamp: time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC), Value: 140},
	}
	months := snmpCounterMonths(rows, 12)
	if !months[1].Reset || months[1].Pages != nil || months[2].Pages == nil || string(*months[2].Pages) != "20" {
		t.Fatalf("archived reset lost: %+v", months)
	}
}
