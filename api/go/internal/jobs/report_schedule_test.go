package jobs

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestReportSchedulePythonVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/report_schedule.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Timezone, After, Frequency, Expected string
		RunTime                              string `json:"run_time"`
		Weekday                              int
		MonthDay                             int `json:"month_day"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		t.Run(v.Timezone+"/"+v.After+"/"+v.Frequency, func(t *testing.T) {
			after, err := time.Parse(time.RFC3339, v.After)
			if err != nil {
				t.Fatal(err)
			}
			want, err := time.Parse(time.RFC3339, v.Expected)
			if err != nil {
				t.Fatal(err)
			}
			got, err := NextReportOccurrence(ReportSchedule{Timezone: v.Timezone, Frequency: v.Frequency, RunTime: v.RunTime, Weekday: v.Weekday, MonthDay: v.MonthDay}, after)
			if err != nil || !got.Equal(want) {
				t.Fatalf("got %s (%v), want %s", got, err, want)
			}
		})
	}
}

func TestReportScheduleRejectsInvalidInput(t *testing.T) {
	for _, schedule := range []ReportSchedule{
		{Timezone: "Local", Frequency: "daily", RunTime: "12:00", MonthDay: 1},
		{Timezone: "UTC", Frequency: "daily", RunTime: "12:00:01", MonthDay: 1},
		{Timezone: "UTC", Frequency: "daily", RunTime: "12:00", MonthDay: 0},
		{Timezone: "UTC", Frequency: "weekly", RunTime: "12:00", MonthDay: 1, Weekday: 7},
		{Timezone: "UTC", Frequency: "hourly", RunTime: "12:00", MonthDay: 1},
	} {
		if _, err := NextReportOccurrence(schedule, time.Now()); err == nil {
			t.Fatalf("accepted %#v", schedule)
		}
	}
}

func TestReportScheduleMultipleTimesAndWeekdays(t *testing.T) {
	// Mon–Fri at 06:50 and 22:15 Berlin time.
	schedule := ReportSchedule{Timezone: "Europe/Berlin", Frequency: "daily", RunTimes: []string{"06:50", "22:15"}, Weekdays: []int{0, 1, 2, 3, 4}, MonthDay: 1}
	for _, v := range []struct{ after, want string }{
		{"2026-12-07T05:00:00Z", "2026-12-07T05:50:00Z"}, // Monday morning
		{"2026-12-07T05:50:00Z", "2026-12-07T21:15:00Z"}, // exact run time is not repeated
		{"2026-12-11T21:15:00Z", "2026-12-14T05:50:00Z"}, // Friday evening skips the weekend
		{"2026-12-12T10:00:00Z", "2026-12-14T05:50:00Z"}, // Saturday
		// Spring DST: CET 06:50 is 05:50Z, CEST 06:50 is 04:50Z.
		{"2027-03-26T21:15:00Z", "2027-03-29T04:50:00Z"},
		// Autumn DST back to CET.
		{"2027-10-29T20:15:00Z", "2027-11-01T05:50:00Z"},
	} {
		after, _ := time.Parse(time.RFC3339, v.after)
		want, _ := time.Parse(time.RFC3339, v.want)
		got, err := NextReportOccurrence(schedule, after)
		if err != nil || !got.Equal(want) {
			t.Fatalf("after %s: got %s (%v), want %s", v.after, got, err, want)
		}
	}
	// Weekdays only restrict daily schedules; weekly keeps its single weekday.
	weekly := ReportSchedule{Timezone: "UTC", Frequency: "weekly", Weekday: 2, RunTimes: []string{"08:00", "18:00"}, Weekdays: []int{0}, MonthDay: 1}
	got, err := NextReportOccurrence(weekly, time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC))
	if err != nil || !got.Equal(time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("weekly got %s %v", got, err)
	}
	for _, bad := range []ReportSchedule{
		{Timezone: "UTC", Frequency: "daily", RunTimes: []string{"08:00", "25:00"}, MonthDay: 1},
		{Timezone: "UTC", Frequency: "daily", RunTimes: []string{"08:00"}, Weekdays: []int{7}, MonthDay: 1},
	} {
		if _, err := NextReportOccurrence(bad, time.Now()); err == nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
}
