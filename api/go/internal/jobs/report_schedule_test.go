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
