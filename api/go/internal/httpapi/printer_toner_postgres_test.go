package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPortalPrintersAndTonerReportPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SERVICE_DESK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("portal_toner_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	for _, file := range []string{"041_snmp_retention.sql", "051_service_desk.sql", "055_service_desk_portal.sql", "042_inventory_floorplans.sql", "043_inventory_placement_icon.sql", "044_inventory_racks.sql", "061_floorplan_backgrounds.sql", "101_documentation_audience.sql", "113_portal_floorplans.sql", "117_floorplan_panels.sql", "069_service_portal_registration.sql", "114_portal_users.sql", "115_avatars.sql", "116_portal_photo_source.sql", "118_agent_tags.sql", "119_portal_device_power.sql", "120_toner_report.sql", "121_portal_power_lock.sql", "124_portal_tags.sql"} {
		sql, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Kunde',false,'{}'),(2,'Fremd',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Zentrale',1,false,'{}'),(2,'Lager',1,false,'{}'),(3,'Fremdsitz',2,false,'{}')`)
	for _, d := range []struct {
		id, site   int
		name, kind string
	}{{1, 1, "Empfangsdrucker", "printer"}, {2, 2, "Lagerdrucker", "printer"}, {3, 3, "Fremddrucker", "printer"}, {4, 1, "Switch", "switch"}} {
		exec(`INSERT INTO qdt_snmp_snmpdevice(id,site_id,name,device_type,ip,port,community,enabled,offline_minutes,metric_map,thresholds,email_alerts,switch_snapshot,created_time,modified_time,model_name)
			VALUES(?,?,?,?,?,161,'geheim-community',true,15,'{}','{}',false,'{}',now(),now(),'LaserJet')`, d.id, d.site, d.name, d.kind, fmt.Sprintf("10.9.9.%d", d.id))
	}
	now := time.Now().UTC()
	reading := func(device int, metric string, value float64, age time.Duration) {
		exec(`INSERT INTO qdt_snmp_snmpreading(device_id,metric,value,timestamp) VALUES(?,?,?,?)`, device, metric, value, now.Add(-age))
	}
	day := 24 * time.Hour
	reading(1, "supply.black", 60, 3*day)
	reading(1, "supply.black", 40, 2*day)
	reading(1, "supply.black", 100, day) // change
	reading(1, "supply.black", 8, time.Hour)
	reading(1, "pages.total", 1000, 3*day)
	reading(1, "pages.total", 1400, time.Hour)
	reading(2, "supply.cyan", 50, time.Hour)
	reading(3, "supply.black", 5, time.Hour)
	// A renamed metric's leftover latest row, 3 days older than the device's newest reading.
	exec(`INSERT INTO go_snmp_latest(device_id,metric,value,timestamp,reading_id) VALUES(2,'supply.cyan_old',90,?,0)`, now.Add(-3*day-time.Hour))
	exec(`INSERT INTO go_snmp_hourly(device_id,metric,hour,samples,value,timestamp) VALUES(1,'supply.black',?,1,70,?)`, now.Add(-40*day).Truncate(time.Hour), now.Add(-40*day))

	contacts := []serviceContact{
		{Email: "admin@kunde.test", Name: "Admin", SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true},
		{Email: "user@kunde.test", SiteID: 1, ClientID: 1, Enabled: true, TonerReport: true},
		{Email: "admin@fremd.test", SiteID: 3, ClientID: 2, Enabled: true, CustomerAdmin: true, TonerReport: true},
		{Email: "gesperrt@kunde.test", SiteID: 1, ClientID: 1, Enabled: false, CustomerAdmin: true, TonerReport: true},
	}
	sessions := []string{}
	for i := range contacts {
		if err := tx.Table("go_service_contact").Create(&contacts[i]).Error; err != nil {
			t.Fatal(err)
		}
		raw, token, err := newPortalToken(contacts[i].ID, "session", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Table("go_service_portal_token").Create(&token).Error; err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, raw)
	}
	admin, user, foreign := sessions[0], sessions[1], sessions[2]

	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	call := func(method, path, body, session string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "https://api.example.test/service_desk/portal/"+path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Portal-Request", "1")
		req.AddCookie(&http.Cookie{Name: portalCookie, Value: session})
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return data
	}

	call("GET", "printers/", "", user, 404)
	call("PUT", "printers/report/", `{"enabled":true}`, user, 404)
	call("GET", "printers/?days=7", "", admin, 400)
	raw := call("GET", "printers/?days=90", "", admin, 200)
	if strings.Contains(string(raw), "10.9.9.") || strings.Contains(string(raw), "geheim") {
		t.Fatalf("printer list leaks SNMP details: %s", raw)
	}
	var page struct {
		TonerReport bool `json:"toner_report"`
		Printers    []tonerPrinter
	}
	if err := json.Unmarshal(raw, &page); err != nil || len(page.Printers) != 2 || page.TonerReport {
		t.Fatalf("admin printers: %s %v", raw, err)
	}
	if other := call("GET", "printers/", "", foreign, 200); !strings.Contains(string(other), "Fremddrucker") || strings.Contains(string(other), "Empfangsdrucker") {
		t.Fatalf("foreign client printers: %s", other)
	}
	if lager := page.Printers[0]; len(lager.Supplies) != 1 || lager.Supplies[0].Name != "cyan" {
		t.Fatalf("stale supply row shown: %+v", lager.Supplies)
	}
	empfang := page.Printers[1] // ordered by site name: Lager, Zentrale
	if empfang.Name != "Empfangsdrucker" || page.Printers[0].Name != "Lagerdrucker" || empfang.Pages == nil || *empfang.Pages != 400 || len(empfang.Supplies) != 1 {
		t.Fatalf("printers: %+v", page.Printers)
	}
	black := empfang.Supplies[0]
	// 70 (hourly, 40 days ago) -> 60 -> 40 -> change to 100 -> 8
	if black.Name != "black" || black.Percent != 8 || black.Severity != "error" || black.Consumption != 122 || black.Changes != 1 || len(black.Daily) < 4 {
		t.Fatalf("black: %+v", black)
	}
	if err := json.Unmarshal(call("GET", "printers/?days=30", "", admin, 200), &page); err != nil || page.Printers[1].Supplies[0].Consumption != 112 {
		t.Fatalf("30 days: %+v %v", page.Printers, err)
	}

	// Device sessions never reach the toner page.
	agentID := int64(7)
	device := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	device.Use(func(c fiber.Ctx) error {
		c.Locals("service_contact", serviceContact{AgentID: &agentID, SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true})
		return c.Next()
	})
	device.Get("/p/", portalAdminGuard, s.portalPrinters)
	res, err := device.Test(httptest.NewRequest("GET", "/p/", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("device mode: %d", res.StatusCode)
	}

	// Floor plan devices carry the printer levels, nothing else of the SNMP device.
	exec(`INSERT INTO qdt_inventory_asset(id,site_id,inventory_number,name,category,state,manufacturer,model_name,serial_number,location,assigned_to,supplier,documentation_url,notes,attributes,version,created_at,updated_at,snmp_device_id)
		VALUES(1,1,'INV-1','Drucker Empfang','printer','active','','','','','','','','','{}',1,now(),now(),1)`)
	plan := inventoryFloorplan{Site: 1, Name: "EG", Width: 1000, Height: 800, Rooms: []floorplanRoom{}, Racks: []floorplanRack{}, Panels: []floorplanPanel{}, Placements: []floorplanPlacement{}, Version: 1, BackgroundOpacity: 1, CustomerShared: true, UpdatedAt: now}
	if err := tx.Table("go_inventory_floorplan").Create(&plan).Error; err != nil {
		t.Fatal(err)
	}
	planRaw := call("GET", fmt.Sprintf("floorplans/%d/", plan.ID), "", admin, 200)
	var view struct{ Devices []portalFloorplanDevice }
	if err := json.Unmarshal(planRaw, &view); err != nil || len(view.Devices) != 1 || len(view.Devices[0].Supplies) != 1 || view.Devices[0].Supplies[0].Severity != "error" || strings.Contains(string(planRaw), "10.9.9.") {
		t.Fatalf("plan devices: %s %v", planRaw, err)
	}

	// Opt-in and weekly sending.
	if got := call("PUT", "printers/report/", `{"enabled":true}`, admin, 200); !strings.Contains(string(got), `"toner_report":true`) {
		t.Fatalf("opt-in: %s", got)
	}
	exec(`DROP TABLE core_coresettings CASCADE`)
	exec(`CREATE TABLE core_coresettings(id bigint PRIMARY KEY,smtp_host text,smtp_port int,smtp_from_email text,smtp_requires_auth bool)`)
	exec(`INSERT INTO core_coresettings VALUES(1,'smtp.example.test',587,'rmm@example.test',false)`)
	var sent []mailer.Message
	send := func(_ context.Context, _ mailer.Settings, m mailer.Message) error {
		sent = append(sent, m)
		return nil
	}
	monday := tonerWeekStart(now).Add(time.Minute)
	stats, err := s.sendTonerReports(context.Background(), monday, send)
	// admin@kunde and admin@fremd; the non-admin and the disabled contact get nothing.
	if err != nil || stats.Sent != 2 || len(sent) != 2 {
		t.Fatalf("first run: %+v %v %d", stats, err, len(sent))
	}
	for _, m := range sent {
		if m.AttachmentType != "pdf" || !bytes.HasPrefix(m.Attachment, []byte("%PDF-")) || len(m.Recipients) != 1 {
			t.Fatalf("message: %+v", m.Recipients)
		}
	}
	if sent[0].Recipients[0] != "admin@kunde.test" || sent[1].Recipients[0] != "admin@fremd.test" {
		t.Fatalf("recipients: %v %v", sent[0].Recipients, sent[1].Recipients)
	}
	stats, err = s.sendTonerReports(context.Background(), monday.Add(3*day), send)
	if err != nil || stats.Due != 0 || len(sent) != 2 {
		t.Fatalf("same week: %+v %v %d", stats, err, len(sent))
	}
	stats, err = s.sendTonerReports(context.Background(), monday.Add(7*day), send)
	if err != nil || stats.Sent != 2 || len(sent) != 4 {
		t.Fatalf("next week: %+v %v %d", stats, err, len(sent))
	}
	call("PUT", "printers/report/", `{"enabled":false}`, admin, 200)
	if stats, err = s.sendTonerReports(context.Background(), monday.Add(14*day), send); err != nil || stats.Sent != 1 || sent[4].Recipients[0] != "admin@fremd.test" {
		t.Fatalf("after opt-out: %+v %v", stats, err)
	}
}
