package httpapi

import (
	"testing"
	"time"
)

func TestBackupCalendar(t *testing.T) {
	tests := []struct{ schedule, now, want string }{
		{`{"kind":"daily","time":"23:45","timezone":"Europe/Berlin"}`, "2026-09-30T22:15:00Z", "2026-09-30T21:45:00Z"},
		{`{"kind":"daily","time":"22:15","timezone":"Europe/Berlin"}`, "2026-09-29T12:00:00Z", "2026-09-29T20:15:00Z"},
		{`{"kind":"weekly","time":"08:00","timezone":"Europe/Berlin","weekdays":[1,5]}`, "2026-09-29T12:00:00Z", "2026-10-02T06:00:00Z"},
		{`{"kind":"monthly","time":"12:00","timezone":"Europe/Berlin","month_day":31}`, "2027-02-01T00:00:00Z", "2027-02-28T11:00:00Z"},
		{`{"kind":"daily","time":"02:30","timezone":"Europe/Berlin"}`, "2027-03-28T00:00:00Z", "2027-03-28T01:30:00Z"},
		{`{"kind":"daily","time":"02:30","timezone":"Europe/Berlin"}`, "2026-10-25T00:00:00Z", "2026-10-25T00:30:00Z"},
	}
	for _, test := range tests {
		now, _ := time.Parse(time.RFC3339, test.now)
		got, err := backupNextRun(test.schedule, now, nil)
		if err != nil || got == nil || got.Format(time.RFC3339) != test.want {
			t.Fatalf("%s: %v %v want %s", test.schedule, got, err, test.want)
		}
		last := got.Add(time.Minute)
		next, err := backupNextRun(test.schedule, last, &last)
		if err != nil || next == nil || !next.After(last) {
			t.Fatalf("duplicate scheduled run: %v %v", next, err)
		}
	}
	for _, raw := range []string{`{"kind":"weekly","time":"22:00","timezone":"Europe/Berlin","weekdays":[]}`, `{"kind":"daily","time":"29:00","timezone":"Europe/Berlin"}`, `{"kind":"monthly","time":"22:00","timezone":"Europe/Berlin","month_day":32}`} {
		if _, _, err := parseBackupCalendar(raw); err == nil {
			t.Fatal("invalid calendar accepted", raw)
		}
	}
}
