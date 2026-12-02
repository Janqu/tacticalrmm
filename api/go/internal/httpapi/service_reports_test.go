package httpapi

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func testServiceReportsPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Range boundaries must not depend on the session time zone.
	exec("SET LOCAL TIME ZONE 'America/New_York'")
	defer exec("SET LOCAL TIME ZONE DEFAULT")
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(900,'=Report',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(901,'Seen',900,false,'{}'),(902,'Secret',900,false,'{}')`)
	role := accounts.Role{Name: "Report site", CanManageTickets: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,901)`, role.ID)
	// Times are offsets inside January 2025, set after insert because 083/092 triggers own them.
	ticket := func(site int, title, status, category, created, answered, responseDue, closed, resolutionDue string) int64 {
		t.Helper()
		var id int64
		if err := tx.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,category,author,tags) VALUES('tickets',?,?,'Body',?,'normal',?,'test','["vpn"]') RETURNING id`, site, title, status, category).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE go_service_record SET first_response_at=NULLIF(?,'')::timestamptz WHERE id=?`, answered, id)
		exec(`UPDATE go_service_record SET created_at=?::timestamptz,response_due_at=?::timestamptz,closed_at=NULLIF(?,'')::timestamptz,resolution_due_at=?::timestamptz WHERE id=?`, created, responseDue, closed, resolutionDue, id)
		return id
	}
	at := func(v string) string { return "2025-01-" + v + ":00Z" }
	one := ticket(901, "=HYPERLINK(1)", "closed", "Netz", at("01T00:00"), at("01T00:30"), at("01T01:00"), at("02T00:00"), at("03T00:00"))
	two := ticket(901, "Late", "closed", "Netz", at("05T10:00"), at("05T13:00"), at("05T11:00"), at("31T23:59"), at("06T10:00"))
	open := ticket(901, "Unanswered", "open", "Drucker", at("06T10:00"), "", at("06T12:00"), "", at("07T10:00"))
	merged := ticket(901, "Merged", "closed", "Netz", at("07T10:00"), at("07T10:01"), at("07T11:00"), at("07T12:00"), at("08T10:00"))
	hidden := ticket(902, "Hidden ticket", "closed", "Netz", at("08T10:00"), at("08T10:01"), at("08T11:00"), at("08T12:00"), at("09T10:00"))
	ticket(901, "Next month", "open", "Netz", "2025-02-01T00:00:00Z", "", "2025-02-02T00:00:00Z", "", "2025-02-03T00:00:00Z")
	exec("UPDATE go_service_record SET merged_into_id=? WHERE id=?", one, merged)
	for _, id := range []int64{one, merged, hidden} {
		exec(`INSERT INTO go_service_comment(record_id,body,author,minutes,created_at) VALUES(?,'x','alice',30,'2025-01-01T00:00:00Z')`, id)
		exec(`INSERT INTO go_service_time_entry(record_id,work_date,minutes,description,author) VALUES(?,'2025-01-31',60,'x','alice')`, id)
		exec(`INSERT INTO go_service_csat(record_id,rating,rated_at) VALUES(?,5,'2025-01-03T00:00:00Z')`, id)
	}
	exec(`INSERT INTO go_service_csat(record_id,rating,rated_at) VALUES(?,2,'2025-01-10T00:00:00Z')`, two)
	exec(`INSERT INTO go_service_time_entry(record_id,work_date,minutes,description,author) VALUES(?,'2025-02-01',60,'out of range','alice')`, one)
	// A channel reply stores its minutes in the outbox and in a comment: counted once.
	reply := serviceChannelReply{RecordID: one, Channel: "portal", RoutingKey: "portal", Body: "Reply", RequestID: "11111111-2222-4333-8444-555555555555", Actor: "bob", CreatedAt: time.Date(2025, 1, 4, 0, 0, 0, 0, time.UTC), Minutes: 15}
	if err := serviceInsertChannelReply(tx, &reply); err != nil {
		t.Fatal(err)
	}

	s := &Server{DB: tx}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 1, Username: "reporter"}, Role: &role}
		switch c.Get("Authorization") {
		case "admin":
			p.User.IsSuperuser = true
		case "none":
			p.Role = &accounts.Role{}
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/r/", ticketReadPermission, s.serviceReport)
	app.Get("/r/export.csv", ticketReadPermission, s.serviceReportExport)
	const jan = "from=2025-01-01&to=2025-01-31"
	call := func(path, auth string, want int) string {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", auth)
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s: %d %s", path, res.StatusCode, out)
		}
		return string(out)
	}
	var got struct {
		Summary serviceReportSummary
		SLA     struct {
			ResponsePercent    float64 `json:"response_percent"`
			ResponseBreached   int     `json:"response_breached"`
			ResolutionPercent  float64 `json:"resolution_percent"`
			ResolutionBreached int     `json:"resolution_breached"`
		}
		Periods []struct {
			Period                   string
			Created, Closed, Backlog int
		}
		Time struct{ Clients, Technicians []serviceReportMinutes }
		CSAT struct {
			Average      float64
			Count        int
			Distribution []int
			Periods      []struct{ Count int }
		}
		Top map[string][]serviceReportCount
	}
	if err := json.Unmarshal([]byte(call("/r/?group=month&"+jan, "", 200)), &got); err != nil {
		t.Fatal(err)
	}
	sum := got.Summary
	if sum.Open != 2 || sum.Created != 3 || sum.Closed != 2 || *sum.ResponseMedian != 105 || *sum.ResponseAvg != 105 || sum.ResolutionMedian == nil {
		t.Fatalf("summary: %+v", sum)
	}
	if got.SLA.ResponsePercent != 33.3 || got.SLA.ResponseBreached != 2 || got.SLA.ResolutionPercent != 50 || got.SLA.ResolutionBreached != 1 {
		t.Fatalf("sla: %+v", got.SLA)
	}
	if len(got.Periods) != 1 || got.Periods[0].Period != "2025-01-01" || got.Periods[0].Created != 3 || got.Periods[0].Closed != 2 || got.Periods[0].Backlog != 1 {
		t.Fatalf("periods: %+v", got.Periods)
	}
	if len(got.Time.Clients) != 1 || got.Time.Clients[0].Minutes != 105 || len(got.Time.Technicians) != 2 || got.Time.Technicians[0].Minutes != 90 || got.Time.Technicians[1].Name != "bob" || got.Time.Technicians[1].Minutes != 15 {
		t.Fatalf("time: %+v", got.Time)
	}
	if got.CSAT.Count != 2 || got.CSAT.Average != 3.5 || got.CSAT.Distribution[1] != 1 || got.CSAT.Distribution[4] != 1 || len(got.CSAT.Periods) != 1 || got.CSAT.Periods[0].Count != 2 {
		t.Fatalf("csat: %+v", got.CSAT)
	}
	if got.Top["category"][0] != (serviceReportCount{Name: "Netz", Count: 2}) || got.Top["tag"][0].Count != 3 || got.Top["type"][0].Count != 3 {
		t.Fatalf("top: %+v", got.Top)
	}
	// Asking for the hidden site explicitly reveals nothing; a superuser does see it.
	hiddenReport := call("/r/?site=902&"+jan, "", 200)
	if !strings.Contains(hiddenReport, `"created":0,"closed":0`) || !strings.Contains(hiddenReport, `"time":{"clients":[],"technicians":[]}`) || !strings.Contains(hiddenReport, `"top":{"category":[],"tag":[],"type":[]}`) || !strings.Contains(hiddenReport, `"distribution":[0,0,0,0,0]`) {
		t.Fatal(hiddenReport)
	}
	if out := call("/r/?site=902&"+jan, "admin", 200); !strings.Contains(out, `"created":1,"closed":1`) {
		t.Fatal(out)
	}
	call("/r/?"+jan, "none", 403)
	call("/r/export.csv?table=time&"+jan, "none", 403)

	for table, lines := range map[string]int{"tickets": 4, "sla": 4, "time": 4} {
		out := call("/r/export.csv?table="+table+"&"+jan, "", 200)
		if strings.Count(out, "\n") != lines || strings.Contains(out, "Hidden") || strings.Contains(out, "Merged") || !strings.Contains(out, "'=HYPERLINK(1)") || strings.Contains(out, ";=") {
			t.Fatalf("%s export: %s", table, out)
		}
	}
	for cell, want := range map[string]string{"=1": "'=1", " +1": "' +1", "-1": "'-1", "@x": "'@x", "\t=1": "'\t=1", "ok-1": "ok-1", "": ""} {
		if serviceCSVCell(cell) != want {
			t.Fatalf("cell %q", cell)
		}
	}
	for _, bad := range []string{"from=x", "from=2025-01-02&to=2025-01-01", "from=2020-01-01&to=2025-01-01", "group=day", "assignee=x", "assignee=0", "site=-1", "client=1%20OR%201"} {
		call("/r/?"+bad, "", 400)
		call("/r/export.csv?table=time&"+bad, "", 400)
	}
	call("/r/export.csv?table=users", "", 400)

	// closed_at follows the status; a pause after the answer no longer moves the response target.
	check := func(query string, id int64) {
		t.Helper()
		var ok bool
		if err := tx.Raw("SELECT "+query+" FROM go_service_record WHERE id=?", id).Scan(&ok).Error; err != nil || !ok {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", open)
	check("closed_at IS NOT NULL", open)
	exec("UPDATE go_service_record SET status='open' WHERE id=?", open)
	check("closed_at IS NULL", open)
	exec("UPDATE go_service_record SET status='waiting' WHERE id=?", two)
	exec("UPDATE go_service_record SET sla_paused_at=now()-interval '1 day' WHERE id=?", two)
	exec("UPDATE go_service_record SET status='open' WHERE id=?", two)
	check("sla_paused_seconds>80000 AND response_due_at='2025-01-05T11:00:00Z'", two)
}
