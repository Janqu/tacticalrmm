package httpapi

import (
	"testing"
	"time"
)

func TestBackupScheduleDue(t *testing.T) {
	now := time.Date(2026, 9, 28, 2, 15, 0, 0, time.UTC)
	lastHour := time.Date(2026, 9, 28, 1, 59, 0, 0, time.UTC)
	lastDay := time.Date(2026, 9, 27, 2, 30, 0, 0, time.UTC)
	cases := []struct {
		name     string
		schedule string
		last     *time.Time
		want     bool
	}{
		{"empty", "", nil, false},
		{"hourly first in hour", "hourly", &lastHour, true},
		{"hourly already ran", "hourly", &now, false},
		{"daily window", "daily 02:00", &lastDay, true},
		{"daily shorthand", "02:00", &lastDay, true},
	}
	for _, tc := range cases {
		got, err := backupScheduleDue(tc.schedule, now, tc.last)
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %v err %v", tc.name, got, err)
		}
	}
	if _, err := backupScheduleDue("cron * * * *", now, nil); err == nil {
		t.Fatal("invalid schedule accepted")
	}
}
