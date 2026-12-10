package httpapi

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestReportDeliveryScheduleValidation(t *testing.T) {
	parse := func(raw string) (reportDeliveryRow, validationError) {
		var input map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Fatal(err)
		}
		row := reportDeliveryRow{RunTime: "08:00:00"}
		problems := validationError{}
		applyDeliverySchedule(input, &row, problems)
		return row, problems
	}
	row, problems := parse(`{"run_times":["22:15","06:50"],"run_time":"12:00","weekdays":[4,0,1,1],"attach_html":true}`)
	if len(problems) > 0 || !reflect.DeepEqual(row.runTimes(), []string{"06:50", "22:15"}) || row.RunTime != "06:50:00" ||
		!reflect.DeepEqual(row.weekdays(), []int{0, 1, 4}) || !row.AttachHTML {
		t.Fatalf("%+v %v", row, problems)
	}
	// Old payloads send only run_time.
	row, problems = parse(`{"run_time":"07:30:00"}`)
	if len(problems) > 0 || !reflect.DeepEqual(row.runTimes(), []string{"07:30"}) || row.RunTime != "07:30:00" || row.AttachHTML {
		t.Fatalf("%+v %v", row, problems)
	}
	// Rows from before migration 125 fall back to run_time and every day.
	legacy := reportDeliveryRow{RunTime: "09:45:00", RunTimes: json.RawMessage(`[]`)}
	if !reflect.DeepEqual(legacy.runTimes(), []string{"09:45"}) || len(legacy.weekdays()) != 0 || legacy.weekdays() == nil {
		t.Fatal(legacy.runTimes(), legacy.weekdays())
	}
	for raw, field := range map[string]string{
		`{"run_times":[]}`: "run_times",
		`{"run_times":["1:00","2:00","3:00","4:00","5:00","6:00","7:00"]}`: "run_times",
		`{"run_times":["06:50","06:50:00"]}`:                               "run_times",
		`{"run_times":["06:50:30"]}`:                                       "run_times",
		`{"run_times":"06:50"}`:                                            "run_times",
		`{"run_times":[650]}`:                                              "run_times",
		`{"run_time":"25:00"}`:                                             "run_time",
		`{"weekdays":[7]}`:                                                 "weekdays",
		`{"weekdays":[-1]}`:                                                "weekdays",
		`{"weekdays":"0"}`:                                                 "weekdays",
		`{"weekdays":[1.5]}`:                                               "weekdays",
		`{"attach_html":"maybe"}`:                                          "attach_html",
	} {
		row, problems := parse(raw)
		if problems[field] == nil {
			t.Fatalf("%s accepted", raw)
		}
		if row.RunTime != "08:00:00" && field == "run_times" {
			t.Fatalf("%s changed run_time", raw)
		}
	}
	// next_run_at uses all times and weekdays.
	row, _ = parse(`{"run_times":["06:50","22:15"],"weekdays":[0,1,2,3,4]}`)
	row.Frequency, row.Timezone, row.MonthDay = "daily", "Europe/Berlin", 1
	schedule := row.schedule()
	if !reflect.DeepEqual(schedule.RunTimes, []string{"06:50", "22:15"}) || !reflect.DeepEqual(schedule.Weekdays, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("%+v", schedule)
	}
}

func TestReportConfigurationAcceptsPower(t *testing.T) {
	got, err := validateReportConfiguration(json.RawMessage(`{"template":"power","sections":["summary","agents"],"client_id":3,"site_id":4}`))
	if err != nil || got["template"] != "power" || got["site_id"] != int64(4) {
		t.Fatalf("%v %v", got, err)
	}
}
