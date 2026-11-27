package httpapi

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestServiceTimeInputValidation(t *testing.T) {
	good := serviceTimeInput{WorkDate: "2026-11-20", Minutes: 30, Description: "Drucker geprüft", ExpectedVersion: 1}
	if err := good.validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []serviceTimeInput{
		{WorkDate: "2026-02-30", Minutes: 30, Description: "Test", ExpectedVersion: 1},
		{WorkDate: "2026-11-20", Minutes: 0, Description: "Test", ExpectedVersion: 1},
		{WorkDate: "2026-11-20", Minutes: 1441, Description: "Test", ExpectedVersion: 1},
		{WorkDate: "2026-11-20", Minutes: 30, Description: " ", ExpectedVersion: 1},
		{WorkDate: "2026-11-20", Minutes: 30, Description: "Test", ExpectedVersion: 0},
	} {
		if err := bad.validate(); err == nil {
			t.Fatalf("invalid time entry accepted: %+v", bad)
		}
	}
}

func testServiceTimeEntriesPostgres(t *testing.T, call func(string, string, string, string, int) []byte) {
	t.Helper()
	var ticket serviceRecord
	if err := json.Unmarshal(call("POST", "/desk/tickets/", `{"site_id":1,"title":"Time entry","body":"Service task","status":"open","priority":"normal"}`, "limited", 201), &ticket); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/desk/tickets/%d/", ticket.ID)
	entries := path + "time-entries/"
	create := `{"work_date":"2026-11-20","minutes":30,"description":"Drucker geprüft","expected_version":1}`
	call("POST", entries, create, "readonly", 403)
	call("POST", entries, `{"work_date":"2026-02-30","minutes":30,"description":"Test","expected_version":1}`, "limited", 400)
	var booked serviceTimeEntry
	if err := json.Unmarshal(call("POST", entries, create, "limited", 201), &booked); err != nil || booked.ID == 0 || booked.Author != "tester" {
		t.Fatalf("booking failed: %+v %v", booked, err)
	}
	call("POST", entries, create, "limited", 409)
	var detail struct {
		Record      serviceRecord      `json:"record"`
		Entries     []serviceTimeEntry `json:"time_entries"`
		TotalMinute int                `json:"total_minutes"`
	}
	if err := json.Unmarshal(call("GET", path, "", "limited", 200), &detail); err != nil || detail.TotalMinute != 30 || len(detail.Entries) != 1 || detail.Record.Version != 2 {
		t.Fatalf("booking detail: %+v %v", detail, err)
	}
	update := `{"work_date":"2026-11-19","minutes":45,"description":"Korrigierte Leistung","expected_version":2}`
	call("PUT", fmt.Sprintf("%s%d/", entries, booked.ID), update, "readonly", 403)
	call("PUT", fmt.Sprintf("%s%d/", entries, booked.ID), update, "limited", 200)
	call("PUT", fmt.Sprintf("%s%d/", entries, booked.ID), update, "limited", 409)
	if err := json.Unmarshal(call("GET", path, "", "limited", 200), &detail); err != nil || detail.TotalMinute != 45 || detail.Entries[0].WorkDate != "2026-11-19" {
		t.Fatalf("correction detail: %+v %v", detail, err)
	}
	call("DELETE", fmt.Sprintf("%s%d/", entries, booked.ID), `{"expected_version":3}`, "limited", 204)
	call("DELETE", fmt.Sprintf("%s%d/", entries, booked.ID), `{"expected_version":4}`, "limited", 404)
	call("PUT", fmt.Sprintf("%s%d/", entries, booked.ID), `{"work_date":"2026-11-19","minutes":45,"description":"Korrigierte Leistung","expected_version":4}`, "limited", 404)
	if err := json.Unmarshal(call("GET", path, "", "limited", 200), &detail); err != nil || detail.TotalMinute != 0 || len(detail.Entries) != 0 {
		t.Fatalf("deletion detail: %+v %v", detail, err)
	}
}
