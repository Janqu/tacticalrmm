package httpapi

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestServiceWorkValidation(t *testing.T) {
	for _, w := range []serviceWorkInput{{Minutes: -1}, {Minutes: 1441, ExpectedVersion: 1}, {Minutes: 1}, {Status: "closed"}, {Status: "unknown", ExpectedVersion: 1}, {ExpectedVersion: -1}} {
		if w.validate() == nil {
			t.Fatalf("accepted invalid work: %+v", w)
		}
	}
	for _, w := range []serviceWorkInput{{}, {Minutes: 1440, ExpectedVersion: 3}, {Status: "closed", ExpectedVersion: 3}} {
		if err := w.validate(); err != nil {
			t.Fatal(err)
		}
		if _, err := w.updates(serviceRecord{Version: 3}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (serviceWorkInput{ExpectedVersion: 2}).updates(serviceRecord{Version: 3}, time.Now()); err == nil {
		t.Fatal("stale work accepted")
	}
}

func testServiceWorkPostgres(t *testing.T, db *gorm.DB, call func(string, string, string, string, int) []byte) {
	t.Helper()
	t.Run("quick work", func(t *testing.T) {
		var record serviceRecord
		if err := json.Unmarshal(call("POST", "/desk/tickets/", `{"site_id":1,"title":"Quick work","body":"Task","status":"open","priority":"normal"}`, "limited", 201), &record); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/desk/tickets/%d/", record.ID)
		for _, fields := range []string{`"minutes":-1`, `"minutes":1441`, `"minutes":1.5`, `"minutes":15,"status":"invalid"`, `"minutes":15`} {
			call("POST", path+"comments/", `{"body":"Not saved",`+fields+`}`, "limited", 400)
		}
		payload := `{"body":"Standardantwort: Druckdienst geprüft.","minutes":15,"status":"closed","expected_version":1}`
		call("POST", path+"comments/", payload, "readonly", 403)
		call("POST", path+"comments/", payload, "limited", 201)
		call("POST", path+"comments/", payload, "limited", 409)
		var detail struct {
			Record   serviceRecord    `json:"record"`
			Comments []serviceComment `json:"comments"`
			Minutes  int              `json:"total_minutes"`
		}
		if err := json.Unmarshal(call("GET", path, "", "limited", 200), &detail); err != nil {
			t.Fatal(err)
		}
		if detail.Record.Status != "closed" || detail.Record.Version != 2 || detail.Minutes != 15 || len(detail.Comments) != 1 || detail.Comments[0].Minutes != 15 || detail.Comments[0].Public {
			t.Fatalf("work not saved together or duplicated: %+v", detail)
		}
		call("POST", path+"comments/", `{"body":"Nachprüfung","minutes":5,"status":"progress","expected_version":2}`, "limited", 201)
		json.Unmarshal(call("GET", path, "", "limited", 200), &detail)
		if detail.Minutes != 20 || detail.Record.Status != "progress" || detail.Record.Version != 3 {
			t.Fatalf("work total or reopening: %+v", detail)
		}
		call("POST", path+"comments/", `{"body":"Grenzwert","minutes":1440,"expected_version":3}`, "limited", 201)
		var count int64
		if err := db.Table("go_service_comment").Where("record_id=?", record.ID).Count(&count).Error; err != nil || count != 3 {
			t.Fatalf("unexpected comments after rejected writes: %d %v", count, err)
		}
	})
}
