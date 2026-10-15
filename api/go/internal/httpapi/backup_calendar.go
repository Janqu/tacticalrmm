package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

type backupCalendar struct {
	Kind     string `json:"kind"`
	Time     string `json:"time"`
	Timezone string `json:"timezone"`
	Weekdays []int  `json:"weekdays,omitempty"`
	MonthDay int    `json:"month_day,omitempty"`
}

func parseBackupCalendar(raw string) (backupCalendar, *time.Location, error) {
	var cal backupCalendar
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		if err := json.Unmarshal([]byte(raw), &cal); err != nil {
			return cal, nil, fmt.Errorf("Ungültiger Backup-Zeitplan.")
		}
	} else {
		kind, tod, err := parseBackupSchedule(raw)
		if err != nil {
			return cal, nil, err
		}
		cal = backupCalendar{Kind: kind, Time: tod.Format("15:04"), Timezone: "UTC"}
	}
	if cal.Kind != "" && cal.Kind != "daily" && cal.Kind != "weekly" && cal.Kind != "monthly" && cal.Kind != "hourly" {
		return cal, nil, fmt.Errorf("Unbekanntes Sicherungsintervall.")
	}
	if _, err := time.Parse("15:04", cal.Time); err != nil && cal.Kind != "" && cal.Kind != "hourly" {
		return cal, nil, fmt.Errorf("Uhrzeit muss HH:MM sein.")
	}
	loc, err := time.LoadLocation(cal.Timezone)
	if err != nil || cal.Timezone == "" {
		return cal, nil, fmt.Errorf("Ungültige Zeitzone.")
	}
	if cal.Kind == "weekly" {
		if len(cal.Weekdays) < 1 || len(cal.Weekdays) > 7 {
			return cal, nil, fmt.Errorf("Mindestens einen Wochentag auswählen.")
		}
		seen := map[int]bool{}
		for _, day := range cal.Weekdays {
			if day < 1 || day > 7 || seen[day] {
				return cal, nil, fmt.Errorf("Ungültige Wochentage.")
			}
			seen[day] = true
		}
	}
	if cal.Kind == "monthly" && (cal.MonthDay < 0 || cal.MonthDay > 31) {
		return cal, nil, fmt.Errorf("Monatstag muss 1–31 oder 0 für den letzten Tag sein.")
	}
	return cal, loc, nil
}

// The first occurrence wins on autumn clock changes. Spring gaps move forward.
func backupWallTime(day time.Time, hh, mm int) time.Time {
	candidate := time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, day.Location())
	if candidate.Hour() < hh {
		candidate = candidate.Add(time.Hour)
	}
	earlier := candidate.Add(-time.Hour)
	if earlier.Day() == day.Day() && earlier.Hour() == hh && earlier.Minute() == mm {
		candidate = earlier
	}
	return candidate
}

func backupNextRun(raw string, now time.Time, last *time.Time) (*time.Time, error) {
	cal, loc, err := parseBackupCalendar(raw)
	if err != nil {
		return nil, err
	}
	if cal.Kind == "" {
		return nil, nil
	}
	now = now.UTC().Truncate(time.Minute)
	if cal.Kind == "hourly" {
		next := now.Truncate(time.Hour)
		if last != nil && !last.Before(next) {
			next = next.Add(time.Hour)
		}
		return &next, nil
	}
	tod, _ := time.Parse("15:04", cal.Time)
	local := now.In(loc)
	for offset := -1; offset < 370; offset++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+offset, 12, 0, 0, 0, loc)
		if cal.Kind == "weekly" {
			weekday := int(day.Weekday())
			if weekday == 0 {
				weekday = 7
			}
			match := false
			for _, wanted := range cal.Weekdays {
				if wanted == weekday {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		if cal.Kind == "monthly" {
			lastDay := time.Date(day.Year(), day.Month()+1, 0, 12, 0, 0, 0, loc).Day()
			wanted := cal.MonthDay
			if wanted == 0 || wanted > lastDay {
				wanted = lastDay
			}
			if day.Day() != wanted {
				continue
			}
		}
		candidate := backupWallTime(day, tod.Hour(), tod.Minute()).UTC()
		if !candidate.Add(time.Hour).After(now) || (last != nil && !last.Before(candidate)) {
			continue
		}
		return &candidate, nil
	}
	return nil, nil
}

// A separate look-back is required: backupNextRun deliberately stops offering a
// missed slot after one hour, whereas monitoring must keep reporting it.
func backupOverdueAt(raw string, enabled bool, changed time.Time, last *time.Time, now time.Time) (*time.Time, error) {
	if !enabled {
		return nil, nil
	}
	cal, loc, err := parseBackupCalendar(raw)
	if err != nil {
		return nil, err
	}
	if cal.Kind == "" {
		return nil, nil
	}
	cutoff := now.UTC().Add(-15 * time.Minute)
	var expected time.Time
	if cal.Kind == "hourly" {
		expected = cutoff.Truncate(time.Hour)
	} else {
		tod, _ := time.Parse("15:04", cal.Time)
		local := cutoff.In(loc)
		for offset := 0; offset < 370; offset++ {
			day := time.Date(local.Year(), local.Month(), local.Day()-offset, 12, 0, 0, 0, loc)
			if cal.Kind == "weekly" {
				weekday := int(day.Weekday())
				if weekday == 0 {
					weekday = 7
				}
				match := false
				for _, wanted := range cal.Weekdays {
					if wanted == weekday {
						match = true
					}
				}
				if !match {
					continue
				}
			}
			if cal.Kind == "monthly" {
				lastDay := time.Date(day.Year(), day.Month()+1, 0, 12, 0, 0, 0, loc).Day()
				wanted := cal.MonthDay
				if wanted == 0 || wanted > lastDay {
					wanted = lastDay
				}
				if day.Day() != wanted {
					continue
				}
			}
			candidate := backupWallTime(day, tod.Hour(), tod.Minute()).UTC()
			if !candidate.After(cutoff) {
				expected = candidate
				break
			}
		}
	}
	if expected.IsZero() || expected.Before(changed) || (last != nil && !last.Before(expected)) {
		return nil, nil
	}
	return &expected, nil
}
