package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestValidTeamURL(t *testing.T) {
	for raw, want := range map[string]string{"": "", "https://team.qdt.computer/": "https://team.qdt.computer", " https://team.qdt.computer ": "https://team.qdt.computer"} {
		if got, ok := validTeamURL(raw); !ok || got != want {
			t.Fatalf("%q: %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"http://team.qdt.computer", "https://team.qdt.computer/api", "https://u:p@team.qdt.computer", "https://team.qdt.computer?x=1", "team.qdt.computer"} {
		if _, ok := validTeamURL(raw); ok {
			t.Fatalf("%q accepted", raw)
		}
	}
}

func TestTeamBookingSpanAndFailure(t *testing.T) {
	written := time.Date(2026, 12, 14, 10, 30, 45, 0, time.UTC)
	start, end := teamBookingSpan(teamBookingSource{Minutes: 30, WorkDate: "2026-12-14", CreatedAt: written})
	if !end.Equal(time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)) || end.Sub(start) != 30*time.Minute {
		t.Fatal(start, end)
	}
	start, end = teamBookingSpan(teamBookingSource{Minutes: 90, WorkDate: "2026-12-10", CreatedAt: written})
	if !end.Equal(time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)) || end.Sub(start) != 90*time.Minute {
		t.Fatal(start, end)
	}
	for status, want := range map[int]string{400: "blocked", 403: "blocked", 409: "blocked", 401: "error", 429: "error", 502: "error"} {
		if state, _, _ := teamSyncFailure(&teamError{Status: status}); state != want {
			t.Fatalf("%d: %s", status, state)
		}
	}
	if state, _, _ := teamSyncFailure(errors.New("dial")); state != "error" {
		t.Fatal(state)
	}
}

func teamID(v int64) string { return strconv.FormatInt(v, 10) }

// fakeTeam records what the RMM sends to Team.
type fakeTeam struct {
	mu       sync.Mutex
	bookings []map[string]any
	deleted  []string
	tasks    []map[string]any
}

func (f *fakeTeam) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer qdtk_"+strings.Repeat("a", 40) {
		w.WriteHeader(401)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var in map[string]any
	data, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(data, &in)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/v1/auth/directory":
		_, _ = w.Write([]byte(`{"data":[{"id":7,"name":"Anna","email":"Team-Anna@example.test"}]}`))
	case r.Method == "POST" && r.URL.Path == "/api/v1/time-bookings":
		f.bookings = append(f.bookings, in)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 100 + len(f.bookings)})
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/v1/time-bookings/external/qdt-rmm/"):
		f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/api/v1/time-bookings/external/qdt-rmm/"))
		w.WriteHeader(204)
	case r.Method == "POST" && r.URL.Path == "/api/v1/tasks":
		in["id"] = 55
		f.tasks = append(f.tasks, in)
		_ = json.NewEncoder(w).Encode(in)
	case r.Method == "GET" && r.URL.Path == "/api/v1/tasks":
		// One foreign task: the RMM must filter it out.
		_ = json.NewEncoder(w).Encode(map[string]any{"data": append(append([]map[string]any{}, f.tasks...), map[string]any{"id": 56, "externalSystem": "qdt-rmm", "externalId": "999999"})})
	default:
		w.WriteHeader(404)
	}
}

func testServiceTeamPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	scan := func(dst any, query string, args ...any) {
		t.Helper()
		if err := tx.Raw(query, args...).Scan(dst).Error; err != nil {
			t.Fatal(err)
		}
	}
	team := &fakeTeam{}
	srv := httptest.NewServer(team)
	defer srv.Close()
	s := &Server{DB: tx}
	runSync := func() {
		t.Helper()
		if err := s.SyncTeamBookings(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	state := func(kind string, ref int64) (row struct{ State, Error string }) {
		t.Helper()
		scan(&row, "SELECT state,error FROM go_team_booking WHERE kind=? AND ref_id=?", kind, ref)
		return row
	}

	var anna int64
	scan(&anna, `INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
		VALUES ('',true,'team-anna','Anna','Team','team-anna@example.test',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false) RETURNING id`)
	var ticket int64
	scan(&ticket, `INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author) VALUES('tickets',2,'Drucker','Body','open','normal','test') RETURNING id`)

	// Disabled: times are not queued.
	var entry int64
	scan(&entry, "INSERT INTO go_service_time_entry(record_id,work_date,minutes,description,author) VALUES(?,current_date,10,'vorher','team-anna') RETURNING id", ticket)
	var queued int64
	scan(&queued, "SELECT count(*) FROM go_team_booking WHERE record_id=?", ticket)
	if queued != 0 {
		t.Fatal("queued while disabled")
	}

	exec("UPDATE go_team_settings SET enabled=true,base_url=?,token=? WHERE id=1", srv.URL, "qdtk_"+strings.Repeat("a", 40))
	scan(&entry, "INSERT INTO go_service_time_entry(record_id,work_date,minutes,description,author) VALUES(?,current_date,30,'Treiber neu','team-anna') RETURNING id", ticket)
	if got := state("entry", entry); got.State != "pending" {
		t.Fatalf("entry not queued: %+v", got)
	}
	runSync()
	if got := state("entry", entry); got.State != "blocked" || !strings.Contains(got.Error, "Team-Organisation") {
		t.Fatalf("unmapped customer: %+v", got)
	}

	exec("INSERT INTO go_team_customer(client_id,organization_id,organization_name) SELECT client_id,9,'Kunde' FROM clients_site WHERE id=2")
	exec("UPDATE go_team_booking SET state='pending',next_at=now() WHERE kind='entry' AND ref_id=?", entry)
	runSync()
	if got := state("entry", entry); got.State != "synced" || len(team.bookings) != 1 {
		t.Fatalf("not synced: %+v %+v", got, team.bookings)
	}
	b := team.bookings[0]
	start, _ := time.Parse(time.RFC3339, b["start"].(string))
	end, _ := time.Parse(time.RFC3339, b["end"].(string))
	if b["customerId"] != float64(9) || b["userId"] != float64(7) || b["externalSystem"] != "qdt-rmm" || b["externalId"] != "entry-"+teamID(entry) ||
		end.Sub(start) != 30*time.Minute || !strings.Contains(b["description"].(string), "Drucker: Treiber neu") {
		t.Fatalf("booking %+v", b)
	}
	var bookingID int64
	scan(&bookingID, "SELECT team_booking_id FROM go_team_booking WHERE kind='entry' AND ref_id=?", entry)
	if bookingID != 101 {
		t.Fatal(bookingID)
	}

	// Comments count only with minutes.
	var plain, worked int64
	scan(&plain, "INSERT INTO go_service_comment(record_id,body,author,created_at) VALUES(?,'nur Text','team-anna',now()) RETURNING id", ticket)
	scan(&worked, "INSERT INTO go_service_comment(record_id,body,author,created_at,minutes) VALUES(?,'<!--qdt-rich--><p>Vor <b>Ort</b></p>','team-anna',now(),15) RETURNING id", ticket)
	if got := state("comment", plain); got.State != "" {
		t.Fatalf("comment without minutes queued: %+v", got)
	}
	runSync()
	if got := state("comment", worked); got.State != "synced" || len(team.bookings) != 2 || !strings.HasSuffix(team.bookings[1]["description"].(string), ": Vor Ort") {
		t.Fatalf("comment booking %+v %+v", got, team.bookings)
	}

	// Deleting the time removes the booking in Team.
	exec("DELETE FROM go_service_time_entry WHERE id=?", entry)
	runSync()
	if got := state("entry", entry); got.State != "deleted" || len(team.deleted) != 1 || team.deleted[0] != "entry-"+teamID(entry) {
		t.Fatalf("delete %+v %v", got, team.deleted)
	}

	// Handover with a Team task.
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		// The colleague handing over; Anna takes the ticket.
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, Username: "team-lead", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/w/:kind/:pk/handover/", s.ticketHandover)
	app.Get("/w/:kind/:pk/team/", s.ticketTeam)
	var version int64
	scan(&version, "SELECT version FROM go_service_record WHERE id=?", ticket)
	body := `{"assignee_id":` + teamID(anna) + `,"note":"Bitte Treiber prüfen","expected_version":` + teamID(version) + `,"task":{"title":""}}`
	req := httptest.NewRequest("POST", "/w/tickets/"+teamID(ticket)+"/handover/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || strings.Contains(string(data), "task_error") {
		t.Fatalf("handover %d %s", res.StatusCode, data)
	}
	var assignee *int64
	scan(&assignee, "SELECT assignee_id FROM go_service_record WHERE id=?", ticket)
	var mentions int64
	scan(&mentions, "SELECT count(*) FROM go_service_mention WHERE record_id=? AND user_id=?", ticket, anna)
	if assignee == nil || *assignee != anna || mentions != 1 {
		t.Fatalf("assignee %v mentions %d", assignee, mentions)
	}
	if len(team.tasks) != 1 || team.tasks[0]["externalId"] != teamID(ticket) || team.tasks[0]["assigneeId"] != float64(7) || team.tasks[0]["organizationId"] != float64(9) {
		t.Fatalf("task %+v", team.tasks)
	}
	res, err = app.Test(httptest.NewRequest("GET", "/w/tickets/"+teamID(ticket)+"/team/", nil))
	if err != nil {
		t.Fatal(err)
	}
	var view struct {
		Tasks          []teamTask         `json:"tasks"`
		CustomerMapped bool               `json:"customer_mapped"`
		Bookings       []teamBookingState `json:"bookings"`
	}
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil || len(view.Tasks) != 1 || view.Tasks[0].ID != 55 || !view.CustomerMapped || len(view.Bookings) != 2 {
		t.Fatalf("team view %v %+v", err, view)
	}
	exec("UPDATE go_team_settings SET enabled=false,base_url='',token='' WHERE id=1")
}
