package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestServiceRecurrencePostgres(t *testing.T) {
	// Next-run computation: wall-clock 06:00 in Europe/Berlin, last day of month, DST.
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	utc := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		r    serviceRecurrence
		from time.Time
		want []time.Time
	}{
		// Jan 31, Feb 28, Mar 31 (CEST from Mar 28), Apr 30; leap year Feb 29.
		{serviceRecurrence{Frequency: "monthly", MonthDay: 0, StartDate: day(2027, 1, 15)}, utc(2027, 1, 1, 0), []time.Time{utc(2027, 1, 31, 5), utc(2027, 2, 28, 5), utc(2027, 3, 31, 4), utc(2027, 4, 30, 4)}},
		{serviceRecurrence{Frequency: "monthly", MonthDay: 0, StartDate: day(2028, 2, 1)}, utc(2028, 2, 1, 0), []time.Time{utc(2028, 2, 29, 5)}},
		{serviceRecurrence{Frequency: "monthly", MonthInterval: 3, MonthDay: 15, StartDate: day(2027, 1, 20)}, utc(2027, 1, 1, 0), []time.Time{utc(2027, 4, 15, 4), utc(2027, 7, 15, 4), utc(2027, 10, 15, 4)}},
		// Mondays around the end of DST on Sunday Oct 31 2027.
		{serviceRecurrence{Frequency: "weekly", Weekday: 0, StartDate: day(2027, 10, 1)}, utc(2027, 10, 20, 0), []time.Time{utc(2027, 10, 25, 4), utc(2027, 11, 1, 5)}},
		{serviceRecurrence{Frequency: "daily", StartDate: day(2027, 3, 27)}, utc(2027, 3, 1, 0), []time.Time{utc(2027, 3, 27, 5), utc(2027, 3, 28, 4)}},
	} {
		at := tc.from
		for _, want := range tc.want {
			if at = tc.r.next(at, berlin); !at.Equal(want) {
				t.Fatalf("%+v: got %s want %s", tc.r, at, want)
			}
		}
	}

	dsn := os.Getenv("TRMM_SERVICE_DESK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	// Committed schema: concurrent claims need separate connections.
	schema := fmt.Sprintf("recurring_test_%d", time.Now().UnixNano())
	base, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		base.Exec("DROP SCHEMA " + schema + " CASCADE")
		conn, _ := base.DB()
		conn.Close()
	}()
	if err := base.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	sep := " "
	if strings.Contains(dsn, "://") {
		sep = "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
	}
	open := func(conns int) *gorm.DB {
		db, err := gorm.Open(postgres.Open(dsn+sep+"search_path="+schema), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		conn, _ := db.DB()
		conn.SetMaxOpenConns(conns)
		return db
	}
	migrate := open(1)
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"051_service_desk", "055_service_desk_portal", "059_service_desk_workflow", "060_service_desk_templates", "061_service_desk_whatsapp", "062_service_desk_providers", "063_documentation_revisions", "064_service_desk_media", "065_service_desk_reply_channel", "064_documentation_word", "068_service_desk_work_time", "069_service_portal_registration", "071_service_rmm_tickets", "075_service_time_entries", "076_documentation_visibility", "077_ticket_manager_role", "083_service_desk_sla", "084_service_desk_links", "085_service_desk_assignment", "086_service_desk_watchers_csat", "049_rustdesk", "087_service_desk_rustdesk", "088_service_desk_macros", "089_service_desk_recurring", "042_inventory_floorplans", "043_inventory_placement_icon", "044_inventory_racks", "061_floorplan_backgrounds", "101_documentation_audience", "113_portal_floorplans", "114_portal_users", "115_avatars", "117_floorplan_panels", "118_agent_tags", "119_portal_device_power", "120_toner_report", "121_portal_power_lock", "124_portal_tags"}
	sql := []string{strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial))}
	for _, f := range files {
		m, err := os.ReadFile("../../migrations/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		sql = append(sql, string(m))
	}
	for _, q := range append(sql,
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'ACME',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'HQ',1,false,'{}')`,
		`INSERT INTO accounts_user (id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
		 VALUES (1,'',true,'tech','','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false),(2,'',true,'gone','','','',false,now(),false,false,false,false,'','',10,'',0,'','','','','',false,false)`,
		`INSERT INTO go_service_sla_policy(client_id,priority,response_minutes,resolution_minutes) VALUES(NULL,'high',60,480)`,
		`INSERT INTO go_service_assignment_rule(position,name,enabled,channel,team,assignee_id,keywords,round_robin) VALUES(0,'Wartung',true,'recurring','Wartung',1,'[]','[]')`,
	) {
		if err := migrate.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	conn, _ := migrate.DB()
	conn.Close()
	db := open(8)
	defer func() { conn, _ := db.DB(); conn.Close() }()
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()

	// Save through the API: the next run is computed and lies in the future.
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, Username: "tech", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/r/", serviceDeskAdminPermission, s.serviceRecurrenceSave)
	call := func(body string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/r/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%d want %d: %s", res.StatusCode, want, data)
		}
	}
	tmpl := `{"name":"Backup","enabled":true,"site_id":1,"title":"Backup-Check {monat} {jahr} {kunde}","body":"Bitte prüfen","priority":"high","ticket_type":"task","tags":["Wartung"],"due_days":5,"frequency":"monthly","month_day":0,"start_date":"2026-01-01T00:00:00Z"%s}`
	call(fmt.Sprintf(tmpl, `,"assignee_id":2`), 400) // inactive assignee refused at save time
	call(fmt.Sprintf(tmpl, `,"month_day":31`), 400)
	call(fmt.Sprintf(tmpl, ""), 200)
	var backup serviceRecurrence
	if err := db.Take(&backup).Error; err != nil || !backup.NextRunAt.After(time.Now()) || backup.Tags[0] != "wartung" {
		t.Fatalf("saved recurrence: %+v %v", backup, err)
	}

	// Downtime since August: one ticket for the latest missed period, then the next future run.
	now := utc(2026, 12, 1, 10)
	db.Model(&backup).Update("next_run_at", utc(2026, 8, 31, 6))
	tickets := func() (n int64) {
		db.Table("go_service_record").Where("author='system:recurring'").Count(&n)
		return
	}

	// A worker holding the row lock makes the others skip it instead of waiting or duplicating.
	lock := db.Begin()
	if err := lock.Exec("SELECT 1 FROM go_service_recurrence WHERE id=? FOR UPDATE", backup.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.RunServiceRecurrences(ctx, now); err != nil || tickets() != 0 {
		t.Fatalf("locked row not skipped: %v %d", err, tickets())
	}
	lock.Rollback()
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for range 6 {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.RunServiceRecurrences(ctx, now) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := tickets(); n != 1 {
		t.Fatalf("concurrent catch-up created %d tickets", n)
	}
	var ticket serviceRecord
	if err := db.Table("go_service_record").Where("author='system:recurring'").Select("*").Take(&ticket).Error; err != nil {
		t.Fatal(err)
	}
	db.Take(&backup, backup.ID)
	if ticket.Title != "Backup-Check November 2026 ACME" || ticket.Priority != "high" || ticket.TicketType != "task" || string(ticket.Tags) != `["wartung"]` ||
		ticket.DueAt == nil || !ticket.DueAt.Equal(now.AddDate(0, 0, 5)) || ticket.PortalClientID == nil || *ticket.PortalClientID != 1 {
		t.Fatalf("ticket fields: %+v", ticket)
	}
	if ticket.AssigneeID == nil || *ticket.AssigneeID != 1 || ticket.Team != "Wartung" || ticket.ResponseDueAt == nil || ticket.ResolutionDueAt == nil {
		t.Fatalf("auto-assign/SLA not applied: %+v", ticket)
	}
	if !backup.NextRunAt.Equal(utc(2026, 12, 31, 6)) || backup.LastRecordID == nil || *backup.LastRecordID != ticket.ID {
		t.Fatalf("schedule not advanced: %+v", backup)
	}

	// Skip-if-open; a run-time assignee without access is dropped and the rules assign.
	daily := serviceRecurrence{Name: "Daily", Enabled: true, SiteID: 1, Title: "Täglich {datum}", Body: "x", Priority: "normal", TicketType: "task", Tags: []string{}, AssigneeID: ptr(int64(2)), Frequency: "daily", MonthInterval: 1, StartDate: day(2026, 1, 1), SkipIfOpen: true, NextRunAt: utc(2026, 12, 1, 6)}
	if err := db.Create(&daily).Error; err != nil {
		t.Fatal(err)
	}
	run := func(at time.Time) {
		t.Helper()
		db.Model(&daily).Update("next_run_at", at.Add(-time.Hour))
		if err := s.RunServiceRecurrences(ctx, at); err != nil {
			t.Fatal(err)
		}
		db.Take(&daily, daily.ID)
	}
	run(now)
	first := *daily.LastRecordID
	var assignee int64
	db.Table("go_service_record").Where("id=?", first).Select("assignee_id").Scan(&assignee)
	if tickets() != 2 || assignee != 1 {
		t.Fatalf("daily run: %d tickets, assignee %d", tickets(), assignee)
	}
	run(now.AddDate(0, 0, 1))
	if tickets() != 2 || *daily.LastRecordID != first || !daily.NextRunAt.After(now.AddDate(0, 0, 1)) {
		t.Fatalf("open ticket not skipped: %d %+v", tickets(), daily)
	}
	db.Exec("UPDATE go_service_record SET status='closed' WHERE id=?", first)
	run(now.AddDate(0, 0, 2))
	if tickets() != 3 || *daily.LastRecordID == first {
		t.Fatalf("closed ticket blocked the next run: %d", tickets())
	}
}
