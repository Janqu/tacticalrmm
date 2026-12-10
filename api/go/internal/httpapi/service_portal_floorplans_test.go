package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/fernet/fernet-go"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPortalFloorplanRoutesRejectAnonymous(t *testing.T) {
	s := &Server{ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	for _, r := range []struct{ method, path string }{
		{"GET", "/service_desk/portal/floorplans/"},
		{"GET", "/service_desk/portal/floorplans/1/"},
		{"PUT", "/service_desk/portal/floorplans/1/"},
		{"GET", "/service_desk/portal/floorplans/1/background/"},
		{"GET", "/service_desk/portal/floorplans/1/devices/2/photos/"},
		{"POST", "/service_desk/portal/floorplans/1/devices/2/photos/"},
		{"POST", "/service_desk/portal/floorplans/1/devices/2/power/"},
	} {
		req := httptest.NewRequest(r.method, r.path, nil)
		req.Header.Set("X-Portal-Request", "1")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%s %s: %d", r.method, r.path, res.StatusCode)
		}
	}
}

func TestPortalFloorplansPostgres(t *testing.T) {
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
	schema := fmt.Sprintf("portal_plan_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	for _, file := range []string{"051_service_desk.sql", "055_service_desk_portal.sql", "042_inventory_floorplans.sql", "043_inventory_placement_icon.sql", "044_inventory_racks.sql", "061_floorplan_backgrounds.sql", "101_documentation_audience.sql", "113_portal_floorplans.sql", "117_floorplan_panels.sql", "069_service_portal_registration.sql", "114_portal_users.sql", "115_avatars.sql", "116_portal_photo_source.sql", "118_agent_tags.sql", "119_portal_device_power.sql", "120_toner_report.sql", "121_portal_power_lock.sql", "122_asset_notes.sql", "123_asset_credentials.sql", "124_portal_tags.sql"} {
		sql, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Kunde',false,'{}'),(2,'Fremd',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Zentrale',1,false,'{}'),(2,'Lager',1,false,'{}'),(3,'Fremdsitz',2,false,'{}')`)
	for _, a := range []struct {
		id   int
		site int
		name string
	}{{1, 1, "PC Empfang"}, {2, 1, "Drucker"}, {3, 3, "Fremdgerät"}, {4, 1, "Switch"}, {5, 2, "Lagerscanner"}, {6, 1, "Unplatziert"}} {
		exec(`INSERT INTO qdt_inventory_asset(id,site_id,inventory_number,name,category,state,manufacturer,model_name,serial_number,location,assigned_to,supplier,documentation_url,notes,attributes,version,created_at,updated_at)
			VALUES(?,?,?,?,'computer','active','Acme','M1',?,'','Max Mustermann','','https://docs.example.test','geheime Notiz','{"ip":"10.0.0.1"}',1,now(),now())`, a.id, a.site, fmt.Sprintf("INV-%d", a.id), a.name, fmt.Sprintf("SN-SECRET-%d", a.id))
	}
	contacts := []serviceContact{
		{Email: "admin@kunde.test", SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true},
		{Email: "user@kunde.test", SiteID: 1, ClientID: 1, Enabled: true},
		{Email: "admin@fremd.test", SiteID: 3, ClientID: 2, Enabled: true, CustomerAdmin: true},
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
	room := floorplanRoom{ID: "r1", Name: "Empfang", Number: "001", X: 0, Y: 0, Width: 400, Height: 400}
	plans := []inventoryFloorplan{
		{Site: 1, Name: "EG", Width: 1000, Height: 800, Rooms: []floorplanRoom{room}, Racks: []floorplanRack{{ID: "k1", Name: "Rack", Units: 42, RoomID: "r1", X: 300, Y: 300}}, Panels: []floorplanPanel{}, Version: 1, BackgroundOpacity: 1, CustomerShared: true},
		{Site: 1, Name: "Intern", Width: 1000, Height: 800, Rooms: []floorplanRoom{}, Racks: []floorplanRack{}, Panels: []floorplanPanel{}, Version: 1, BackgroundOpacity: 1},
		{Site: 3, Name: "Fremd", Width: 1000, Height: 800, Rooms: []floorplanRoom{}, Racks: []floorplanRack{}, Panels: []floorplanPanel{}, Version: 1, BackgroundOpacity: 1, CustomerShared: true},
	}
	for i := range plans {
		plans[i].UpdatedAt = time.Now().UTC()
		if err := tx.Table("go_inventory_floorplan").Create(&plans[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	shared, internal, other := plans[0].ID, plans[1].ID, plans[2].ID
	placements := []floorplanPlacement{{AssetID: 1, PlanID: shared, RoomID: "r1", X: 50, Y: 50}, {AssetID: 4, PlanID: shared, RoomID: "r1", RackID: "k1", UStart: 1, UHeight: 1, X: 300, Y: 300}, {AssetID: 3, PlanID: other, X: 10, Y: 10}}
	if err := tx.Table("go_inventory_placement").Create(&placements).Error; err != nil {
		t.Fatal(err)
	}
	keyFile := t.TempDir() + "/attachment.key"
	if err := os.WriteFile(keyFile, []byte(attachmentFixtureKey), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}, InventoryAttachmentKeyFile: keyFile}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	send := func(method, path, contentType string, body []byte, session string, want int) ([]byte, *http.Response) {
		t.Helper()
		req := httptest.NewRequest(method, "https://api.example.test/service_desk/portal/"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-Portal-Request", "1")
		req.AddCookie(&http.Cookie{Name: portalCookie, Value: session})
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if want != 0 && res.StatusCode != want { // 0: any status
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return data, res
	}
	call := func(method, path, body, session string, want int) []byte {
		t.Helper()
		data, _ := send(method, path, "application/json", []byte(body), session, want)
		return data
	}
	planPath := fmt.Sprintf("floorplans/%d/", shared)

	if me := call("GET", "me/", "", admin, 200); !strings.Contains(string(me), `"can_floorplans":true`) {
		t.Fatalf("admin me: %s", me)
	}
	if me := call("GET", "me/", "", user, 200); !strings.Contains(string(me), `"can_floorplans":false`) {
		t.Fatalf("user me: %s", me)
	}
	// Non-admin contacts learn nothing about plans.
	call("GET", "floorplans/", "", user, 404)
	call("GET", planPath, "", user, 404)
	call("PUT", planPath, `{}`, user, 404)
	// Unshared plans and plans of other clients are indistinguishable from missing ones.
	call("GET", fmt.Sprintf("floorplans/%d/", internal), "", admin, 404)
	call("GET", fmt.Sprintf("floorplans/%d/", other), "", admin, 404)
	call("GET", planPath, "", foreign, 404)
	call("GET", "floorplans/999999/", "", admin, 404)
	var list struct{ Results []struct{ ID int64 } }
	if err := json.Unmarshal(call("GET", "floorplans/", "", admin, 200), &list); err != nil || len(list.Results) != 1 || list.Results[0].ID != shared {
		t.Fatalf("list: %+v %v", list, err)
	}

	// Device sessions never reach plan handlers, whatever the contact flags say.
	agentID := int64(7)
	device := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	device.Use(func(c fiber.Ctx) error {
		c.Locals("service_contact", serviceContact{AgentID: &agentID, SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true})
		return c.Next()
	})
	device.Get("/p/:pk/", portalAdminGuard, s.portalFloorplanDetail)
	res, err := device.Test(httptest.NewRequest("GET", fmt.Sprintf("/p/%d/", shared), nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("device mode: %d", res.StatusCode)
	}

	raw := call("GET", planPath, "", admin, 200)
	for _, secret := range []string{"SN-SECRET", "serial", "INV-", "inventory_number", "geheime Notiz", "10.0.0.1", "Mustermann", "docs.example.test", "agent_id", "snmp", "Fremdgerät", "Lagerscanner", "customer_shared", "background_id", "site\":"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("portal plan leaks %q: %s", secret, raw)
		}
	}
	var view portalFloorplanView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Placements) != 2 || len(view.Devices) != 4 || view.SiteName != "Zentrale" || len(view.Racks) != 1 || view.HasBackground {
		t.Fatalf("unexpected view: %+v", view)
	}
	call("GET", planPath+"background/", "", admin, 404)

	edit := func(version int64, rooms []floorplanRoom, placements []floorplanPlacement) string {
		b, _ := json.Marshal(map[string]any{"expected_version": version, "rooms": rooms, "placements": placements})
		return string(b)
	}
	rooms := append(view.Rooms, floorplanRoom{ID: "r2", Name: "Büro", Number: "002", X: 500, Y: 0, Width: 300, Height: 300})
	moved := []floorplanPlacement{{AssetID: 1, RoomID: "r2", X: 600, Y: 100}, {AssetID: 2, X: 900, Y: 700}}
	call("PUT", planPath, edit(0, rooms, moved), admin, 409)
	call("PUT", planPath, edit(1, rooms, append(moved, floorplanPlacement{AssetID: 3, X: 950, Y: 750})), admin, 400)
	call("PUT", planPath, edit(1, rooms, append(moved, floorplanPlacement{AssetID: 5, X: 950, Y: 750})), admin, 400)
	call("PUT", planPath, edit(1, rooms, append(moved, floorplanPlacement{AssetID: 6, RoomID: "r1", RackID: "k1", UStart: 5, UHeight: 1})), admin, 400)
	call("PUT", planPath, edit(1, rooms[1:], moved), admin, 400) // the rack's room cannot be removed
	var count int64
	tx.Table("logs_auditlog").Where("username=?", "admin@kunde.test").Count(&count)
	if count != 0 {
		t.Fatal("rejected edits were audited")
	}
	// The rack population is omitted on purpose: it stays staff-owned.
	if err := json.Unmarshal(call("PUT", planPath, edit(1, rooms, moved), admin, 200), &view); err != nil {
		t.Fatal(err)
	}
	if view.Version != 2 || len(view.Rooms) != 2 || len(view.Placements) != 3 {
		t.Fatalf("saved view: %+v", view)
	}
	var stored inventoryFloorplan
	if err := tx.Table("go_inventory_floorplan").Where("id=?", shared).Take(&stored).Error; err != nil || stored.Name != "EG" || !stored.CustomerShared || len(stored.Racks) != 1 {
		t.Fatalf("plan properties changed: %+v %v", stored, err)
	}
	var rack floorplanPlacement
	if err := tx.Table("go_inventory_placement").Where("asset_id=4").Take(&rack).Error; err != nil || rack.RackID != "k1" || rack.UStart != 1 {
		t.Fatalf("rack placement lost: %+v %v", rack, err)
	}
	var entry struct {
		Message   string
		DebugInfo string
	}
	if err := tx.Table("logs_auditlog").Select("message, debug_info::text AS debug_info").Where("username=? AND object_type='inventory'", "admin@kunde.test").Take(&entry).Error; err != nil ||
		entry.Message != "Customer portal floorplan saved" || !strings.Contains(entry.DebugInfo, fmt.Sprintf(`"portal_contact_id": %d`, contacts[0].ID)) {
		t.Fatalf("audit: %+v %v", entry, err)
	}
	call("PUT", planPath, edit(1, rooms, moved), admin, 409)

	// Power: asset 1 is an online laptop agent, asset 3 an agent of the other client.
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom,last_seen,wmi_detail)
		VALUES(11,'agent-own','pc-empfang',1,'2.0','windows','workstation',false,false,false,4,30,120,false,false,false,false,'powershell','',now(),'{"comp_sys":[[{"PCSystemType":2}]]}'),
		(12,'agent-foreign','pc-fremd',3,'2.0','windows','workstation',false,false,false,4,30,120,false,false,false,false,'powershell','',now() - interval '1 day','{}')`)
	exec(`UPDATE qdt_inventory_asset SET agent_id=11 WHERE id=1`)
	exec(`UPDATE qdt_inventory_asset SET agent_id=12 WHERE id=3`)
	powered := call("GET", planPath, "", admin, 200)
	if !strings.Contains(string(powered), `"watts":15,"estimated":true`) || !strings.Contains(string(powered), `"can_power_devices":false`) || strings.Contains(string(powered), "pc-empfang") {
		t.Fatalf("plan power: %s", powered)
	}
	power := func(asset int64, action, session string, want int) {
		t.Helper()
		call("POST", fmt.Sprintf("%sdevices/%d/power/", planPath, asset), `{"action":"`+action+`"}`, session, want)
	}
	power(1, "reboot", admin, 403) // admin without the flag
	power(1, "reboot", user, 404)  // not an admin
	exec("UPDATE go_service_contact SET device_power=true WHERE id IN (?,?,?)", contacts[0].ID, contacts[1].ID, contacts[2].ID)
	power(1, "reboot", user, 404) // the flag alone grants nothing
	power(1, "reboot", foreign, 404)
	power(3, "wake", admin, 404)   // other client's device
	power(6, "reboot", admin, 404) // not placed on the plan
	power(2, "reboot", admin, 404) // placed, but no agent
	power(1, "explode", admin, 400)
	power(1, "wake", admin, 409)                                                                          // already online
	power(1, "reboot", admin, 501)                                                                        // scoped and permitted; no agent messaging in tests
	// The WOL path answers 503 without messaging, in German.
	if got := call("POST", fmt.Sprintf("floorplans/%d/devices/3/power/", other), `{"action":"wake"}`, foreign, 503); !strings.Contains(string(got), "nicht verfügbar") {
		t.Fatalf("portal wake without messaging: %s", got)
	}
	tx.Table("logs_auditlog").Where("username=? AND action='agent_power' AND agent_id='agent-own'", "admin@kunde.test").Count(&count)
	if count != 1 {
		t.Fatalf("power audit entries: %d", count)
	}
	deviceSession := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	deviceSession.Use(func(c fiber.Ctx) error {
		c.Locals("service_contact", serviceContact{AgentID: &agentID, SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true, DevicePower: true})
		return c.Next()
	})
	deviceSession.Post("/p/:pk/devices/:asset/power/", portalAdminGuard, s.portalDevicePowerAction)
	req := httptest.NewRequest("POST", fmt.Sprintf("/p/%d/devices/1/power/", shared), strings.NewReader(`{"action":"reboot"}`))
	if res, err = deviceSession.Test(req); err != nil || res.StatusCode != 404 {
		t.Fatalf("device session power: %v %v", res, err)
	}
	exec("UPDATE go_service_contact SET device_power=false WHERE id IN (?,?)", contacts[1].ID, contacts[2].ID)

	// Lock: a staff flag or a server (monitoring type, PCSystemType 4/5/7, OS name)
	// blocks portal power on the single device.
	for _, lock := range []string{"portal_power_locked=true", "monitoring_type='server'", `wmi_detail='{"comp_sys":[[{"PCSystemType":4}]]}'`,
		`wmi_detail='{"comp_sys":[{"PCSystemType":"7"}]}'`, "operating_system='Microsoft Windows Server 2022 Standard'"} {
		exec("UPDATE agents_agent SET " + lock + " WHERE id=11")
		power(1, "reboot", admin, 403)
		if plan := call("GET", planPath, "", admin, 200); !strings.Contains(string(plan), `"power_locked":true`) {
			t.Fatalf("locked device not marked (%s): %s", lock, plan)
		}
		exec(`UPDATE agents_agent SET portal_power_locked=false, monitoring_type='workstation', operating_system='Windows 11 Pro', wmi_detail='{"comp_sys":[[{"PCSystemType":2}]]}' WHERE id=11`)
	}
	if plan := call("GET", planPath, "", admin, 200); strings.Contains(string(plan), `"power_locked":true`) {
		t.Fatalf("unlocked device marked: %s", plan)
	}

	// Device groups by tag: 11 online, 13 offline, 14 online server (by OS name), 15 online but
	// locked, 16 untagged, 12 the other client's device with the same tag.
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom,last_seen,wmi_detail,tags,portal_power_locked,operating_system)
		VALUES(13,'agent-off','pc-aus',2,'2.0','windows','workstation',false,false,false,4,30,120,false,false,false,false,'powershell','',now() - interval '1 day','{}','{buero}',false,NULL),
		(14,'agent-srv','srv',1,'2.0','windows','workstation',false,false,false,4,30,120,false,false,false,false,'powershell','',now(),'{}','{BUERO}',false,'Windows Server 2019 Datacenter'),
		(15,'agent-lock','pc-lock',1,'2.0','windows','workstation',false,false,false,4,30,120,false,false,false,false,'powershell','',now(),'{}','{Buero}',true,NULL),
		(16,'agent-none','pc-none',1,'2.0','windows','workstation',false,false,false,4,30,120,false,false,false,false,'powershell','',now(),'{}','{}',false,NULL)`)
	exec(`UPDATE agents_agent SET tags='{Buero,Empfang}' WHERE id=11`)
	exec(`UPDATE agents_agent SET tags='{Buero}' WHERE id=12`)
	var groups struct{ Results []portalDeviceGroup }
	// Tags stay staff-internal until marked visible: nothing listed, nothing switchable.
	if err := json.Unmarshal(call("GET", "device-groups/", "", admin, 200), &groups); err != nil || len(groups.Results) != 0 {
		t.Fatalf("device groups without visible tags: %+v %v", groups, err)
	}
	// Hidden tags have no targets, which the power handler answers with 404 (direct call: the write limiter is tight).
	if _, total, _, _, err := portalGroupTargets(tx, contacts[0], "Buero", "reboot"); err != nil || total != 0 {
		t.Fatalf("hidden tag targets: %d %v", total, err)
	}
	exec(`INSERT INTO go_portal_tag(tag, visible) VALUES('buero', true), ('empfang', false)`)
	if err := json.Unmarshal(call("GET", "device-groups/", "", admin, 200), &groups); err != nil || len(groups.Results) != 1 ||
		groups.Results[0] != (portalDeviceGroup{Tag: "Buero", Total: 4, Online: 3, Locked: 2}) {
		t.Fatalf("device groups with one visible tag: %+v %v", groups, err)
	}
	if _, total, _, _, err := portalGroupTargets(tx, contacts[0], "Empfang", "reboot"); err != nil || total != 0 {
		t.Fatalf("hidden tag targets: %d %v", total, err)
	}
	exec(`UPDATE go_portal_tag SET visible=true WHERE tag='empfang'`)
	if err := json.Unmarshal(call("GET", "device-groups/", "", admin, 200), &groups); err != nil || len(groups.Results) != 2 ||
		groups.Results[0] != (portalDeviceGroup{Tag: "Buero", Total: 4, Online: 3, Locked: 2}) || groups.Results[1] != (portalDeviceGroup{Tag: "Empfang", Total: 1, Online: 1}) {
		t.Fatalf("device groups: %+v %v", groups, err)
	}
	call("GET", "device-groups/", "", user, 404)
	call("GET", "device-groups/", "", foreign, 403) // admin without the flag
	groupPower := func(body, session string, want int) map[string]any {
		t.Helper()
		var out map[string]any
		_ = json.Unmarshal(call("POST", "device-groups/power/", body, session, want), &out)
		return out
	}
	preview := groupPower(`{"tag":"buero","action":"reboot","preview":true}`, admin, 200)
	if fmt.Sprint(preview) != "map[affected:1 devices:[PC Empfang] skipped_locked:2 skipped_state:1]" {
		t.Fatalf("reboot preview: %v", preview)
	}
	preview = groupPower(`{"tag":"Buero","action":"wake","preview":true}`, admin, 200)
	if fmt.Sprint(preview) != "map[affected:1 devices:[Gerät ohne Inventareintrag] skipped_locked:2 skipped_state:1]" {
		t.Fatalf("wake preview: %v", preview)
	}
	groupPower(`{"tag":"Unbekannt","action":"reboot","preview":true}`, admin, 404)
	groupPower(`{"tag":"Buero","action":"explode"}`, admin, 400)
	groupPower(`{"tag":" ","action":"reboot"}`, admin, 400)
	groupPower(`{"tag":"Buero\u0000","action":"reboot","preview":true}`, admin, 400)
	groupPower(`{"tag":"Buero","action":"reboot","preview":true}`, user, 404)
	groupPower(`{"tag":"Buero","action":"reboot","preview":true}`, foreign, 403)
	var before int64
	tx.Table("logs_auditlog").Where("username=?", "admin@kunde.test").Count(&before)
	groupPower(`{"tag":"Buero","action":"reboot"}`, admin, 503) // no agent messaging in tests: nothing is audited or sent
	tx.Table("logs_auditlog").Where("username=?", "admin@kunde.test").Count(&count)
	if count != before {
		t.Fatal("previews or unsent group actions were audited")
	}
	eligible, _, _, _, err := portalGroupTargets(tx, contacts[0], "BUERO", "reboot")
	if err != nil || len(eligible) != 1 || eligible[0].AgentID != "agent-own" {
		t.Fatalf("eligible: %+v %v", eligible, err)
	}
	if err := auditGroupPower(tx, contacts[0], map[string]any{"ip": "test"}, "Buero", "reboot", eligible, 2, 1); err != nil {
		t.Fatal(err)
	}
	tx.Table("logs_auditlog").Where("username=? AND ((action='agent_power' AND agent_id='agent-own') OR action='bulk_action')", "admin@kunde.test").Count(&count)
	if count != 3 { // single-device entry from above, the group entry, the summary
		t.Fatalf("group audit entries: %d", count)
	}
	deviceSession.Get("/g/", portalAdminGuard, s.portalDeviceGroups)
	if res, err = deviceSession.Test(httptest.NewRequest("GET", "/g/", nil)); err != nil || res.StatusCode != 404 {
		t.Fatalf("device session groups: %v %v", res, err)
	}
	app = fiber.New(fiber.Config{ErrorHandler: s.handleError}) // fresh write limiter for the rest
	s.registerServicePortal(app)

	// Notes: customers see shared and their private notes, never internal ones;
	// staff without the permission see private notes only as existing.
	staffApp := func(role accounts.Role) func(method, path, body string, want int) []byte {
		a := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		a.Use(func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "tech"}, Role: &role})
			return c.Next()
		})
		// The routes of registerInventoryNotes without session authentication.
		base := "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/notes/"
		a.Get(base, inventoryReadPermission, s.staffAssetNotes)
		a.Post(base, inventoryWritePermission, s.staffAssetNotes)
		a.Add([]string{fiber.MethodPut, fiber.MethodDelete}, base+":note<regex(^[0-9]+$)>/", inventoryWritePermission, s.staffAssetNotes)
		creds := "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/credentials/"
		a.Get(creds, inventoryReadPermission, s.staffAssetCredentials)
		a.Post(creds, inventoryWritePermission, credentialPermission, s.staffAssetCredentials)
		a.Add([]string{fiber.MethodPut, fiber.MethodDelete}, creds+":credential<regex(^[0-9]+$)>/", inventoryWritePermission, credentialPermission, s.staffAssetCredentials)
		a.Post(creds+":credential<regex(^[0-9]+$)>/reveal/", inventoryReadPermission, credentialPermission, credentialRevealRate(), s.staffAssetCredentials)
		return func(method, path, body string, want int) []byte {
			t.Helper()
			res, err := a.Test(httptest.NewRequest(method, "/qdt_inventory/assets/"+path, strings.NewReader(body)))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			data, _ := io.ReadAll(res.Body)
			if res.StatusCode != want {
				t.Fatalf("staff %s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
			}
			return data
		}
	}
	tech := staffApp(accounts.Role{CanListSites: true, CanManageSites: true})
	lead := staffApp(accounts.Role{CanListSites: true, CanManageSites: true, CanViewCustomerPrivateNotes: true})
	reader := staffApp(accounts.Role{CanListSites: true})
	type noteList struct {
		Results        []assetNote
		CanViewPrivate bool `json:"can_view_private"`
	}
	notesPath := planPath + "devices/1/notes/"
	var created assetNote
	json.Unmarshal(call("POST", notesPath, `{"body":"Kundennotiz"}`, admin, 201), &created)
	if created.Visibility != "shared" || created.CreatedBy != "admin@kunde.test" {
		t.Fatalf("customer default: %+v", created)
	}
	var private, internalNote, staffShared assetNote
	json.Unmarshal(call("POST", notesPath, `{"body":"Nur für uns","visibility":"customer"}`, admin, 201), &private)
	call("POST", notesPath, `{"body":"x","visibility":"internal"}`, admin, 400)
	call("POST", notesPath, `{"body":"  "}`, admin, 400)
	call("POST", notesPath, `{"body":"`+strings.Repeat("ä", 4001)+`"}`, admin, 400)
	call("GET", notesPath, "", user, 404)
	call("GET", notesPath, "", foreign, 404)
	call("GET", planPath+"devices/3/notes/", "", admin, 404) // other client's device
	call("GET", planPath+"devices/6/notes/", "", admin, 404) // not placed on the plan
	json.Unmarshal(tech("POST", "1/notes/", `{"body":"Passwort liegt im Tresor"}`, 201), &internalNote)
	json.Unmarshal(tech("POST", "1/notes/", `{"body":"Wartung Montag","visibility":"shared"}`, 201), &staffShared)
	if internalNote.Visibility != "internal" || internalNote.CreatedBy != "tech" {
		t.Fatalf("staff default: %+v", internalNote)
	}
	tech("POST", "1/notes/", `{"body":"x","visibility":"customer"}`, 400)
	tech("POST", "1/notes/", `{"body":"a\u0000b"}`, 400)
	reader("POST", "1/notes/", `{"body":"x"}`, 403)
	tech("GET", "3/notes/", "", 200) // staff scope is the role's, not the contact's
	var customerView noteList
	json.Unmarshal(call("GET", notesPath, "", admin, 200), &customerView)
	if len(customerView.Results) != 3 || strings.Contains(fmt.Sprint(customerView), "Tresor") {
		t.Fatalf("customer notes: %+v", customerView)
	}
	call("PUT", fmt.Sprintf("%s%d/", notesPath, internalNote.ID), `{"body":"x"}`, admin, 404)
	call("DELETE", fmt.Sprintf("%s%d/", notesPath, internalNote.ID), "", admin, 404)
	call("PUT", fmt.Sprintf("%s%d/", notesPath, staffShared.ID), `{"body":"Wartung Dienstag"}`, admin, 200)
	var staffView noteList
	json.Unmarshal(reader("GET", "1/notes/", "", 200), &staffView)
	if len(staffView.Results) != 4 || staffView.CanViewPrivate || strings.Contains(fmt.Sprint(staffView), "Nur für uns") {
		t.Fatalf("staff notes without permission: %+v", staffView)
	}
	for _, n := range staffView.Results {
		if (n.ID == private.ID) != n.Redacted {
			t.Fatalf("redaction: %+v", n)
		}
	}
	json.Unmarshal(lead("GET", "1/notes/", "", 200), &staffView)
	if !staffView.CanViewPrivate || !strings.Contains(fmt.Sprint(staffView), "Nur für uns") {
		t.Fatalf("staff notes with permission: %+v", staffView)
	}
	tech("PUT", fmt.Sprintf("1/notes/%d/", private.ID), `{"body":"x"}`, 403)
	lead("PUT", fmt.Sprintf("1/notes/%d/", private.ID), `{"body":"x"}`, 403) // the permission reads, never edits
	tech("DELETE", fmt.Sprintf("1/notes/%d/", private.ID), "", 403)
	tech("PUT", fmt.Sprintf("1/notes/%d/", created.ID), `{"visibility":"internal"}`, 200) // staff may hide a shared note
	json.Unmarshal(call("GET", notesPath, "", admin, 200), &customerView)
	if len(customerView.Results) != 2 {
		t.Fatalf("hidden note still visible: %+v", customerView)
	}
	tech("PUT", fmt.Sprintf("1/notes/%d/", internalNote.ID), `{"body":"y"}`, 200)
	tech("GET", "1/notes/999999/", "", 405)
	lead("DELETE", fmt.Sprintf("1/notes/%d/", private.ID), "", 204)
	call("DELETE", fmt.Sprintf("%s%d/", notesPath, staffShared.ID), "", admin, 204)
	var noteAudits []struct{ BeforeValue, AfterValue string }
	tx.Table("logs_auditlog").Select("COALESCE(before_value::text,'') AS before_value, COALESCE(after_value::text,'') AS after_value").Where("message LIKE '%device note%'").Scan(&noteAudits)
	if len(noteAudits) != 9 || strings.Contains(fmt.Sprint(noteAudits), "Nur für uns") || strings.Contains(fmt.Sprint(noteAudits), "Tresor") || strings.Contains(fmt.Sprint(noteAudits), "Wartung") {
		t.Fatalf("note audit: %d %v", len(noteAudits), noteAudits)
	}
	app = fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)

	// Credentials: sealed with the keyring, never listed, every reveal audited.
	credPath := planPath + "devices/1/credentials/"
	call("GET", credPath, "", admin, 503) // no keyring configured
	tech("GET", "1/credentials/", "", 503)
	s.CredentialKeys = testCredentialKeys(t)
	keeper := staffApp(accounts.Role{CanListSites: true, CanManageSites: true, CanViewDeviceCredentials: true})
	var custCred, internalCred assetCredential
	json.Unmarshal(call("POST", credPath, `{"label":"Router","username":"admin","url":"https://192.168.0.1","password":"Kunde-Geheim","note":"Notiz-Geheim"}`, admin, 201), &custCred)
	if custCred.Visibility != "shared" || custCred.ID == 0 {
		t.Fatalf("customer credential: %+v", custCred)
	}
	call("POST", credPath, `{"label":"x","visibility":"internal"}`, admin, 400)
	call("POST", credPath, `{"label":" "}`, admin, 400)
	for _, field := range []string{"label", "username", "url", "password", "note"} {
		call("POST", credPath, `{"label":"Router",`+strconv.Quote(field)+`:"a\u0000b"}`, admin, 400)
	}
	call("GET", credPath, "", user, 404)
	call("GET", credPath, "", foreign, 404)
	call("GET", planPath+"devices/3/credentials/", "", admin, 404)
	tech("POST", "1/credentials/", `{"label":"x"}`, 403) // inventory rights without the credential right
	json.Unmarshal(keeper("POST", "1/credentials/", `{"label":"BIOS","password":"Intern-Geheim"}`, 201), &internalCred)
	if internalCred.Visibility != "internal" {
		t.Fatalf("staff default: %+v", internalCred)
	}
	if list := string(tech("GET", "1/credentials/", "", 200)); !strings.Contains(list, `"can_reveal":false`) || !strings.Contains(list, "BIOS") || strings.Contains(list, "Geheim") {
		t.Fatalf("staff list: %s", list)
	}
	reader("GET", "1/credentials/", "", 200)
	tech("POST", fmt.Sprintf("1/credentials/%d/reveal/", internalCred.ID), "", 403)
	if list := string(call("GET", credPath, "", admin, 200)); !strings.Contains(list, "Router") || strings.Contains(list, "BIOS") || strings.Contains(list, "Geheim") {
		t.Fatalf("customer list: %s", list)
	}
	call("POST", fmt.Sprintf("%s%d/reveal/", credPath, internalCred.ID), "", admin, 404)
	call("PUT", fmt.Sprintf("%s%d/", credPath, internalCred.ID), `{"label":"x"}`, admin, 404)
	reveal := func(raw []byte) credentialSecret {
		var secret credentialSecret
		json.Unmarshal(raw, &secret)
		return secret
	}
	if got := reveal(call("POST", fmt.Sprintf("%s%d/reveal/", credPath, custCred.ID), "", admin, 200)); got != (credentialSecret{"Kunde-Geheim", "Notiz-Geheim"}) {
		t.Fatalf("customer reveal: %+v", got)
	}
	if got := reveal(keeper("POST", fmt.Sprintf("1/credentials/%d/reveal/", internalCred.ID), "", 200)); got.Password != "Intern-Geheim" {
		t.Fatalf("staff reveal: %+v", got)
	}
	keeper("PUT", fmt.Sprintf("1/credentials/%d/", custCred.ID), `{"label":"Router EG"}`, 200) // secret untouched
	call("PUT", fmt.Sprintf("%s%d/", credPath, custCred.ID), `{"password":"Neu-Geheim"}`, admin, 200)
	if got := reveal(keeper("POST", fmt.Sprintf("1/credentials/%d/reveal/", custCred.ID), "", 200)); got != (credentialSecret{"Neu-Geheim", "Notiz-Geheim"}) {
		t.Fatalf("after update: %+v", got)
	}
	tx.Table("go_inventory_asset_credential").Where("position(convert_to('Geheim','UTF8') in secret_ciphertext) > 0 OR label LIKE '%Geheim%'").Count(&count)
	if count != 0 {
		t.Fatal("plaintext secret stored")
	}
	var credAudits []string
	tx.Table("logs_auditlog").Select("action || COALESCE(before_value::text,'') || COALESCE(after_value::text,'') || COALESCE(debug_info::text,'')").Where("message LIKE '%device credential%'").Scan(&credAudits)
	reveals := 0
	for _, entry := range credAudits {
		if strings.Contains(entry, "Geheim") {
			t.Fatalf("secret in audit: %s", entry)
		}
		if strings.HasPrefix(entry, "credential_reveal") {
			reveals++
		}
	}
	if len(credAudits) != 7 || reveals != 3 {
		t.Fatalf("credential audit: %d entries, %d reveals", len(credAudits), reveals)
	}
	for i := 1; ; i++ { // reveals are limited to 10 per minute and contact
		if _, res := send("POST", fmt.Sprintf("%s%d/reveal/", credPath, custCred.ID), "application/json", nil, admin, 0); res.StatusCode == 429 {
			if i != 9 { // two reveal requests above (one refused) already counted
				t.Fatalf("reveal limit after %d", i)
			}
			break
		}
	}
	call("DELETE", fmt.Sprintf("%s%d/", credPath, custCred.ID), "", admin, 204)
	keeper("DELETE", fmt.Sprintf("1/credentials/%d/", internalCred.ID), "", 204)
	app = fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)

	// Photos: images of devices placed on the shared plan only.
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	upload := func(asset int64, name string, data []byte, session string, want int) []byte {
		t.Helper()
		body, kind := attachmentMultipart(t, name, data)
		out, _ := send("POST", fmt.Sprintf("%sdevices/%d/photos/", planPath, asset), kind, body, session, want)
		return out
	}
	var photo struct{ ID int64 }
	if err := json.Unmarshal(upload(1, "foto.png", pngData.Bytes(), admin, 201), &photo); err != nil || photo.ID == 0 {
		t.Fatal(err)
	}
	upload(1, "notiz.txt", []byte("hello world"), admin, 400)
	upload(1, "fake.png", []byte("\x89PNG\r\n\x1a\nnot really an image"), admin, 400) // signature only, no decodable image
	upload(3, "foto.png", pngData.Bytes(), admin, 404)                                // other client's device
	upload(6, "foto.png", pngData.Bytes(), admin, 404)                                // not placed on the plan
	upload(1, "foto.png", pngData.Bytes(), user, 404)
	upload(1, "foto.png", pngData.Bytes(), foreign, 404)
	var actor string
	if err := tx.Table("qdt_inventory_assetevent").Select("actor_name").Where("asset_id=1 AND actor_id IS NULL").Scan(&actor).Error; err != nil || actor != "Kundenportal: admin@kunde.test" {
		t.Fatalf("asset event actor %q %v", actor, err)
	}
	tx.Table("logs_auditlog").Where("username=? AND message=?", "admin@kunde.test", "Customer portal device photo added").Count(&count)
	if count != 1 {
		t.Fatal("photo upload not audited")
	}
	// Staff-only document attachments never appear through the portal.
	key := fernet.MustDecodeKeys(attachmentFixtureKey)[0]
	encName, _ := fernet.EncryptAndSign([]byte("vertrag.pdf"), key)
	encContent, _ := fernet.EncryptAndSign([]byte("%PDF-1.4"), key)
	pdfID, err := insertAssetAttachment(tx, 1, encryptedAttachment{name: "vertrag.pdf", size: 8, encryptedName: encName, content: encContent}, time.Now().UTC(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	photos := call("GET", planPath+"devices/1/photos/", "", admin, 200)
	if strings.Contains(string(photos), "vertrag") || !strings.Contains(string(photos), "foto.png") {
		t.Fatalf("photo list: %s", photos)
	}
	call("GET", fmt.Sprintf("%sdevices/1/photos/%d/", planPath, pdfID), "", admin, 404)
	call("GET", planPath+"devices/3/photos/", "", admin, 404)
	call("GET", planPath+"devices/1/photos/", "", foreign, 404)
	data, headers := send("GET", fmt.Sprintf("%sdevices/1/photos/%d/", planPath, photo.ID), "", nil, admin, 200)
	if !bytes.Equal(data, pngData.Bytes()) || headers.Header.Get("Content-Type") != "application/octet-stream" || headers.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("photo download differs or is served inline")
	}
	// Staff photos show only when taken for the plan; other staff images stay internal.
	encLabel, _ := fernet.EncryptAndSign([]byte("etikett.png"), key)
	encPNG, _ := fernet.EncryptAndSign(pngData.Bytes(), key)
	plan := "plan"
	labelID, _ := insertAssetAttachment(tx, 1, encryptedAttachment{name: "etikett.png", size: pngData.Len(), encryptedName: encLabel, content: encPNG}, time.Now().UTC(), nil, nil)
	planID, _ := insertAssetAttachment(tx, 1, encryptedAttachment{name: "etikett.png", size: pngData.Len(), encryptedName: encLabel, content: encPNG}, time.Now().UTC(), nil, &plan)
	var shown struct{ Results []struct{ ID int64 } }
	json.Unmarshal(call("GET", planPath+"devices/1/photos/", "", admin, 200), &shown)
	if len(shown.Results) != 2 || shown.Results[0].ID != planID && shown.Results[1].ID != planID {
		t.Fatalf("portal photo list: %+v", shown)
	}
	call("GET", fmt.Sprintf("%sdevices/1/photos/%d/", planPath, labelID), "", admin, 404)
	call("GET", fmt.Sprintf("%sdevices/1/photos/%d/", planPath, planID), "", admin, 200)
	// Customer uploads have their own per-device cap.
	portal := "portal"
	for i := 0; i < portalPhotoUploadMax-1; i++ {
		if _, err := insertAssetAttachment(tx, 1, encryptedAttachment{name: "foto.png", size: pngData.Len(), encryptedName: encLabel, content: encPNG}, time.Now().UTC(), nil, &portal); err != nil {
			t.Fatal(err)
		}
	}
	upload(1, "foto.png", pngData.Bytes(), admin, 400)
	staff, err := s.listAssetAttachments(tx, 1, false)
	if err != nil || len(staff) != 4+portalPhotoUploadMax-1 {
		t.Fatalf("staff list: %v %v", staff, err)
	}

	// Revoking the flag or the share applies to the very next request.
	exec("UPDATE go_service_contact SET customer_admin=false WHERE id=?", contacts[0].ID)
	call("GET", planPath, "", admin, 404)
	call("GET", planPath+"devices/1/photos/", "", admin, 404)
	exec("UPDATE go_service_contact SET customer_admin=true WHERE id=?", contacts[0].ID)
	call("GET", planPath, "", admin, 200)
	exec("UPDATE go_inventory_floorplan SET customer_shared=false WHERE id=?", shared)
	call("GET", planPath, "", admin, 404)
	call("PUT", planPath, edit(2, rooms, moved), admin, 404)
}
