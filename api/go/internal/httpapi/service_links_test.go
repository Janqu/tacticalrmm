package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"gorm.io/gorm"
)

func testServiceLinksPostgres(t *testing.T, tx *gorm.DB, s *Server, call func(string, string, string, string, int) []byte, hiddenID int64) {
	t.Helper()
	ticket := func(title string) (int64, string) {
		var r serviceRecord
		if err := json.Unmarshal(call("POST", "/desk/tickets/", `{"site_id":1,"title":"`+title+`","body":"Body","status":"open","priority":"normal","portal_visible":true}`, "limited", 201), &r); err != nil {
			t.Fatal(err)
		}
		return r.ID, fmt.Sprintf("/desk/tickets/%d/", r.ID)
	}
	a, aPath := ticket("Merge target")
	b, bPath := ticket("Merge source")
	cID, cPath := ticket("Grandchild")
	hidden := fmt.Sprint(hiddenID)

	// Links: scope, duplicates and cycles.
	call("POST", aPath+"links/", `{"ticket_id":`+hidden+`,"role":"related"}`, "limited", 404)
	call("POST", aPath+"links/", fmt.Sprintf(`{"ticket_id":%d,"role":"related"}`, a), "limited", 400)
	call("POST", aPath+"links/", fmt.Sprintf(`{"ticket_id":%d,"role":"child"}`, b), "limited", 201)
	call("POST", bPath+"links/", fmt.Sprintf(`{"ticket_id":%d,"role":"related"}`, a), "limited", 409)
	call("POST", bPath+"links/", fmt.Sprintf(`{"ticket_id":%d,"role":"child"}`, cID), "limited", 201)
	call("POST", cPath+"links/", fmt.Sprintf(`{"ticket_id":%d,"role":"child"}`, a), "limited", 409)
	call("POST", aPath+"links/", `{"ticket_id":`+hidden+`,"role":"related"}`, "admin", 201)
	if links := string(call("GET", aPath+"links/", "", "limited", 200)); strings.Contains(links, hidden) || !strings.Contains(links, `"role":"child"`) {
		t.Fatalf("link list scope: %s", links)
	}

	// Data on the source that must follow the merge.
	call("POST", bPath+"comments/", `{"body":"Source note"}`, "limited", 201)
	var version int64
	tx.Table("go_service_record").Select("version").Where("id=?", b).Scan(&version)
	call("POST", bPath+"time-entries/", fmt.Sprintf(`{"work_date":"2026-11-20","minutes":15,"description":"Source work","expected_version":%d}`, version), "limited", 201)
	var source struct {
		Record serviceRecord `json:"record"`
	}
	json.Unmarshal(call("GET", bPath, "", "limited", 200), &source)

	merge := func(target int64, version int64) string {
		return fmt.Sprintf(`{"target_id":%d,"expected_version":%d}`, target, version)
	}
	call("POST", bPath+"merge/", merge(hiddenID, source.Record.Version), "limited", 404)
	call("POST", bPath+"merge/", merge(a, source.Record.Version-1), "limited", 409)
	call("POST", bPath+"merge/", merge(a, source.Record.Version), "limited", 200)
	call("POST", bPath+"merge/", merge(a, source.Record.Version+1), "limited", 409)

	var count int64
	tx.Table("go_service_comment").Where("record_id=? AND body='Source note'", a).Count(&count)
	var moved int64
	tx.Table("go_service_time_entry").Where("record_id=?", a).Count(&moved)
	if count != 1 || moved != 1 {
		t.Fatalf("merge did not move data: comments=%d entries=%d", count, moved)
	}
	json.Unmarshal(call("GET", bPath, "", "limited", 200), &source)
	if source.Record.Status != "closed" || source.Record.MergedIntoID == nil || *source.Record.MergedIntoID != a {
		t.Fatalf("source not closed as merged: %+v", source.Record)
	}
	call("POST", bPath+"comments/", `{"body":"late"}`, "limited", 409)
	if links := string(call("GET", aPath+"links/", "", "limited", 200)); !strings.Contains(links, fmt.Sprintf(`"ticket_id":%d`, cID)) || strings.Contains(links, fmt.Sprintf(`"ticket_id":%d,`, b)) {
		t.Fatalf("links not moved to target: %s", links)
	}

	// Mail replies quoting the merged ticket thread into the target.
	mailbox := "support@example.test" // registered by the portal mail test
	s.ServiceDesk.Graph = &servicemail.Graph{Config: servicemail.Config{Mailbox: mailbox}}
	if err := tx.Exec("INSERT INTO go_service_inbound(mailbox,message_id,sender,subject,body,received_at,state) VALUES(?,?,?,?,?,now(),'pending')", mailbox, "merge-reply", "alice@example.test", serviceMailSubject(b, "Merge source"), "Reply to old ticket").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.importServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	var threaded serviceInbound
	if err := tx.Table("go_service_inbound").Where("message_id='merge-reply'").Take(&threaded).Error; err != nil || threaded.RecordID == nil || *threaded.RecordID != a {
		t.Fatalf("mail to merged ticket not threaded to target: %+v %v", threaded.RecordID, err)
	}
}
