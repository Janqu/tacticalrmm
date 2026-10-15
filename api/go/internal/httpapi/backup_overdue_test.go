package httpapi

import (
	"testing"
	"time"
)

func TestBackupOverdueAt(t *testing.T) {
	parse := func(s string) time.Time {
		v, e := time.Parse(time.RFC3339, s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	changed := parse("2026-01-01T00:00:00Z")
	for _, tt := range []struct{ name, raw, now, want string }{
		{"hourly", "hourly", "2026-10-02T10:14:00Z", "2026-10-02T09:00:00Z"},
		{"grace ends", "hourly", "2026-10-02T10:15:00Z", "2026-10-02T10:00:00Z"},
		{"missed yesterday", "daily 02:00", "2026-10-02T01:00:00Z", "2026-10-01T02:00:00Z"},
		{"weekly", `{"kind":"weekly","time":"02:00","timezone":"Europe/Berlin","weekdays":[1]}`, "2026-10-02T10:00:00Z", "2026-09-28T00:00:00Z"},
		{"month end", `{"kind":"monthly","time":"02:00","timezone":"UTC","month_day":31}`, "2026-03-01T10:00:00Z", "2026-02-28T02:00:00Z"},
		{"spring", `{"kind":"daily","time":"02:30","timezone":"Europe/Berlin"}`, "2026-03-29T02:00:00Z", "2026-03-29T01:30:00Z"},
		{"autumn", `{"kind":"daily","time":"02:30","timezone":"Europe/Berlin"}`, "2026-10-25T03:00:00Z", "2026-10-25T00:30:00Z"},
		{"manual", "", "2026-10-02T10:00:00Z", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			now := parse(tt.now)
			got, err := backupOverdueAt(tt.raw, true, changed, nil, now)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" {
				if got != nil {
					t.Fatal(got)
				}
				return
			}
			want := parse(tt.want)
			if got == nil || !got.Equal(want) {
				t.Fatalf("got %v want %v", got, want)
			}
			for _, last := range []time.Time{want, want.Add(time.Minute)} {
				if due, err := backupOverdueAt(tt.raw, true, changed, &last, now); err != nil || due != nil {
					t.Fatalf("existing run flagged: %v %v", due, err)
				}
			}
			if due, err := backupOverdueAt(tt.raw, false, changed, nil, now); err != nil || due != nil {
				t.Fatal("disabled profile flagged")
			}
			if due, err := backupOverdueAt(tt.raw, true, now, nil, now); err != nil || due != nil {
				t.Fatal("new profile flagged retrospectively")
			}
		})
	}
	if _, err := backupOverdueAt("bad calendar", true, changed, nil, time.Now()); err == nil {
		t.Fatal("invalid schedule accepted")
	}
}
