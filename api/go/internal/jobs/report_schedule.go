package jobs

import (
	"errors"
	"slices"
	"time"
	_ "time/tzdata"
)

type ReportSchedule struct {
	Frequency, RunTime, Timezone string
	Weekday, MonthDay            int
	// RunTimes, when set, replaces RunTime. Weekdays (0 = Monday) limits daily
	// schedules; empty means every day.
	RunTimes []string
	Weekdays []int
}

// NextReportOccurrence matches qdt_reports.delivery.next_occurrence: skip
// nonexistent local times and use only the first occurrence of an autumn fold.
// With several run times the earliest next occurrence wins.
func NextReportOccurrence(schedule ReportSchedule, after time.Time) (time.Time, error) {
	times := schedule.RunTimes
	if len(times) == 0 {
		times = []string{schedule.RunTime}
	}
	for _, day := range schedule.Weekdays {
		if day < 0 || day > 6 {
			return time.Time{}, errors.New("invalid report calendar day")
		}
	}
	var next time.Time
	for _, runTime := range times {
		single := schedule
		single.RunTime = runTime
		candidate, err := nextReportOccurrence(single, after)
		if err != nil {
			return time.Time{}, err
		}
		if next.IsZero() || candidate.Before(next) {
			next = candidate
		}
	}
	return next, nil
}

func nextReportOccurrence(schedule ReportSchedule, after time.Time) (time.Time, error) {
	if schedule.Timezone == "" || schedule.Timezone == "Local" {
		return time.Time{}, errors.New("Unknown IANA timezone.")
	}
	zone, err := time.LoadLocation(schedule.Timezone)
	if err != nil {
		return time.Time{}, errors.New("Unknown IANA timezone.")
	}
	clock, err := time.Parse("15:04:05", schedule.RunTime)
	if err != nil {
		clock, err = time.Parse("15:04", schedule.RunTime)
	}
	if err != nil || clock.Second() != 0 || clock.Nanosecond() != 0 {
		return time.Time{}, errors.New("Use hour and minute only.")
	}
	if schedule.Frequency != "daily" && schedule.Frequency != "weekly" && schedule.Frequency != "monthly" {
		return time.Time{}, errors.New("invalid report frequency")
	}
	if schedule.Weekday < 0 || schedule.Weekday > 6 || schedule.MonthDay < 1 || schedule.MonthDay > 31 {
		return time.Time{}, errors.New("invalid report calendar day")
	}
	local := after.In(zone)
	start := time.Date(local.Year(), local.Month(), local.Day(), clock.Hour(), clock.Minute(), 0, 0, time.UTC)
	for day := 0; day < 367; day++ {
		wall := start.AddDate(0, 0, day)
		if schedule.Frequency == "weekly" && (int(wall.Weekday())+6)%7 != schedule.Weekday {
			continue
		}
		if schedule.Frequency == "monthly" && wall.Day() != schedule.MonthDay {
			continue
		}
		if schedule.Frequency == "daily" && len(schedule.Weekdays) > 0 && !slices.Contains(schedule.Weekdays, (int(wall.Weekday())+6)%7) {
			continue
		}
		var first time.Time
		// Enumerate actual zone periods around the wall time. This also handles
		// non-hour transitions and date-line jumps without assuming DST is 1 hour.
		limit := wall.Add(36 * time.Hour)
		for point := wall.Add(-36 * time.Hour); point.Before(limit); {
			zoned := point.In(zone)
			_, offset := zoned.Zone()
			candidate := wall.Add(-time.Duration(offset) * time.Second)
			actual := candidate.In(zone)
			if actual.Year() == wall.Year() && actual.Month() == wall.Month() && actual.Day() == wall.Day() && actual.Hour() == wall.Hour() && actual.Minute() == wall.Minute() && actual.Second() == 0 {
				if first.IsZero() || candidate.Before(first) {
					first = candidate
				}
			}
			_, end := zoned.ZoneBounds()
			if end.IsZero() || !end.After(point) {
				break
			}
			point = end
		}
		if !first.IsZero() && first.After(after) {
			return first.UTC(), nil
		}
	}
	return time.Time{}, errors.New("No occurrence found")
}
