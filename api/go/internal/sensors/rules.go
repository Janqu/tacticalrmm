package sensors

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Slots are half-hour slots of the week: weekday (0 = Monday) * 48 + half hour.
type Slots []int

func (s *Slots) Scan(src any) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
		*s = nil
		return nil
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("pause slots: unsupported %T", src)
	}
	return json.Unmarshal(raw, (*[]int)(s))
}

func (s Slots) Value() (driver.Value, error) {
	if s == nil {
		s = Slots{}
	}
	raw, err := json.Marshal([]int(s))
	return string(raw), err
}

// PauseWindow is one weekly pause in local time, half-hour aligned; To may be "24:00".
type PauseWindow struct {
	Weekday int    `json:"weekday"`
	From    string `json:"from"`
	To      string `json:"to"`
}

func halfHour(clock string) (int, bool) {
	var h, m int
	if len(clock) != 5 || clock[2] != ':' {
		return 0, false
	}
	if _, err := fmt.Sscanf(clock, "%02d:%02d", &h, &m); err != nil || m%30 != 0 || h < 0 || h > 24 || (h == 24 && m != 0) {
		return 0, false
	}
	return h*2 + m/30, true
}

func SlotsFromWindows(windows []PauseWindow) (Slots, error) {
	set := map[int]bool{}
	for _, w := range windows {
		from, ok1 := halfHour(w.From)
		to, ok2 := halfHour(w.To)
		if w.Weekday < 0 || w.Weekday > 6 || !ok1 || !ok2 || from >= to {
			return nil, errors.New("Pausen brauchen Wochentag 0-6 und Uhrzeiten im Halbstundenraster (von < bis).")
		}
		for i := from; i < to; i++ {
			set[w.Weekday*48+i] = true
		}
	}
	out := Slots{}
	for slot := range set {
		out = append(out, slot)
	}
	slices.Sort(out)
	return out, nil
}

func WindowsFromSlots(slots Slots) []PauseWindow {
	out := []PauseWindow{}
	sorted := slices.Clone(slots)
	slices.Sort(sorted)
	clock := func(i int) string { return fmt.Sprintf("%02d:%02d", i/2, i%2*30) }
	for i := 0; i < len(sorted); {
		j := i
		for j+1 < len(sorted) && sorted[j+1] == sorted[j]+1 && sorted[j+1]/48 == sorted[i]/48 {
			j++
		}
		day, from := sorted[i]/48, sorted[i]%48
		out = append(out, PauseWindow{Weekday: day, From: clock(from), To: clock(sorted[j]%48 + 1)})
		i = j + 1
	}
	return out
}

// Paused reports whether t falls into a pause slot in zone.
func Paused(slots Slots, t time.Time, zone *time.Location) bool {
	if len(slots) == 0 {
		return false
	}
	if zone == nil {
		zone = time.UTC
	}
	local := t.In(zone)
	slot := (int(local.Weekday())+6)%7*48 + local.Hour()*2 + local.Minute()/30
	return slices.Contains(slots, slot)
}
