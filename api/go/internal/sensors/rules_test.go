package sensors

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestPauseSlots(t *testing.T) {
	windows := []PauseWindow{{Weekday: 0, From: "22:00", To: "24:00"}, {Weekday: 1, From: "00:00", To: "06:30"}, {Weekday: 6, From: "12:30", To: "13:00"}}
	slots, err := SlotsFromWindows(windows)
	if err != nil || len(slots) != 4+13+1 || slots[0] != 44 || slots[len(slots)-1] != 6*48+25 {
		t.Fatalf("slots %v %v", slots, err)
	}
	if back := WindowsFromSlots(slots); !reflect.DeepEqual(back, windows) {
		t.Fatalf("windows %+v", back)
	}
	for _, bad := range []PauseWindow{{Weekday: 7, From: "00:00", To: "01:00"}, {From: "01:15", To: "02:00"}, {From: "03:00", To: "03:00"}, {From: "24:30", To: "24:00"}, {From: "1:00", To: "2:00"}} {
		if _, err := SlotsFromWindows([]PauseWindow{bad}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	zone, _ := time.LoadLocation("Europe/Berlin")
	monday := time.Date(2026, 12, 14, 23, 10, 0, 0, zone) // Monday 23:10 local
	if !Paused(slots, monday, zone) || Paused(slots, monday.Add(-2*time.Hour), zone) || Paused(nil, monday, zone) {
		t.Fatal("paused")
	}
	if !Paused(slots, monday.UTC(), zone) {
		t.Fatal("pause must use the configured zone")
	}
	var scanned Slots
	if err := scanned.Scan([]byte("[1,2]")); err != nil || !reflect.DeepEqual(scanned, Slots{1, 2}) {
		t.Fatalf("scan %v %v", scanned, err)
	}
}

func TestValidateProbe(t *testing.T) {
	port := func(n int) *int { return &n }
	good := []Probe{
		{Type: "ping", Target: "192.0.2.1", IntervalS: 60},
		{Type: "tcp", Target: "srv01.example.com", Port: port(3389), IntervalS: 86400},
		{Type: "http", Target: "intranet", IntervalS: 300, Expect: json.RawMessage(`{"scheme":"https","path":"/health?x=1","status":200,"max_ms":2000}`)},
		{Type: "dns", Target: "2001:db8::53", IntervalS: 300, Expect: json.RawMessage(`{"record":"MX","name":"example.com"}`)},
		{Type: "smtp", Target: "mail.example.com.", IntervalS: 300, Expect: json.RawMessage(`{"tls":true}`)},
	}
	for _, p := range good {
		if err := ValidateProbe(&p); err != nil {
			t.Errorf("%s %s: %v", p.Type, p.Target, err)
		}
	}
	if p := (Probe{Type: "imap", Target: "mail", IntervalS: 60}); ValidateProbe(&p) != nil || *p.Port != 143 {
		t.Fatal("default port")
	}
	bad := []Probe{
		{Type: "ftp", Target: "a", IntervalS: 60},
		{Type: "http", Target: "https://example.com", IntervalS: 60},
		{Type: "tcp", Target: "a b", IntervalS: 60, Port: port(1)},
		{Type: "tcp", Target: "-a.example.com", IntervalS: 60, Port: port(1)},
		{Type: "tcp", Target: "a", IntervalS: 60},
		{Type: "tcp", Target: "a", IntervalS: 60, Port: port(70000)},
		{Type: "ping", Target: "a", IntervalS: 59},
		{Type: "ping", Target: "a", IntervalS: 86401},
		{Type: "ping", Target: "a", IntervalS: 60, Port: port(1)},
		{Type: "ping", Target: "a", IntervalS: 60, Expect: json.RawMessage(`{"status":200}`)},
		{Type: "http", Target: "a", IntervalS: 60, Expect: json.RawMessage(`{"path":"no-slash"}`)},
		{Type: "http", Target: "a", IntervalS: 60, Expect: json.RawMessage(`[1]`)},
	}
	for _, p := range bad {
		if ValidateProbe(&p) == nil {
			t.Errorf("accepted %+v", p)
		}
	}
}
