package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func validFloorplan() inventoryFloorplan {
	return inventoryFloorplan{Site: 1, Name: "Ground floor", Width: 1000, Height: 800, Rooms: []floorplanRoom{{ID: "r1", Name: "Office", Number: "001", X: 10, Y: 10, Width: 300, Height: 200}}, Placements: []floorplanPlacement{{AssetID: 1, RoomID: "r1", X: 50, Y: 50}}}
}

func TestFloorplanValidation(t *testing.T) {
	cases := []struct {
		name   string
		change func(*inventoryFloorplan)
	}{
		{"missing site", func(p *inventoryFloorplan) { p.Site = 0 }},
		{"blank name", func(p *inventoryFloorplan) { p.Name = " " }},
		{"oversize", func(p *inventoryFloorplan) { p.Width = 10001 }},
		{"nonfinite", func(p *inventoryFloorplan) { p.Width = math.NaN() }},
		{"duplicate rooms", func(p *inventoryFloorplan) { p.Rooms = append(p.Rooms, p.Rooms[0]) }},
		{"duplicate room numbers", func(p *inventoryFloorplan) { r := p.Rooms[0]; r.ID = "r2"; p.Rooms = append(p.Rooms, r) }},
		{"room overflow", func(p *inventoryFloorplan) { p.Rooms[0].X = 900 }},
		{"invalid room id", func(p *inventoryFloorplan) { p.Rooms[0].ID = "<svg>" }},
		{"duplicate device", func(p *inventoryFloorplan) { p.Placements = append(p.Placements, p.Placements[0]) }},
		{"unknown icon", func(p *inventoryFloorplan) { p.Placements[0].Icon = "<svg>" }},
		{"unknown room", func(p *inventoryFloorplan) { p.Placements[0].RoomID = "missing" }},
		{"outside room", func(p *inventoryFloorplan) { p.Placements[0].X = 500 }},
		{"outside plan", func(p *inventoryFloorplan) { p.Placements[0].RoomID = ""; p.Placements[0].Y = -1 }},
	}
	p := validFloorplan()
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			p := validFloorplan()
			tt.change(&p)
			if validateFloorplan(&p) == nil {
				t.Fatal("invalid document accepted")
			}
		})
	}
}

func TestFloorplanDeviceIcons(t *testing.T) {
	for _, icon := range []string{"", "computer", "server", "printer", "switch", "firewall", "display", "phone", "access_point", "router", "ups", "nas", "rack", "other"} {
		p := validFloorplan()
		p.Placements[0].Icon = icon
		if err := validateFloorplan(&p); err != nil {
			t.Fatalf("icon %q: %v", icon, err)
		}
	}
}

func TestFloorplanRoutesRejectAnonymous(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerInventoryFloorplans(app)
	for _, request := range []struct{ method, path string }{
		{"GET", "/qdt_inventory/plans/?site=1"},
		{"GET", "/qdt_inventory/plans/1/"},
		{"POST", "/qdt_inventory/plans/"},
		{"PUT", "/qdt_inventory/plans/1/"},
	} {
		response, err := app.Test(httptest.NewRequest(request.method, request.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 401 {
			t.Fatalf("%s %s: got %d", request.method, request.path, response.StatusCode)
		}
	}
}

func TestFloorplanWritePermissions(t *testing.T) {
	agentID := int64(1)
	for name, p := range map[string]*accounts.Principal{
		"readonly":  {Role: &accounts.Role{CanListSites: true}},
		"installer": {User: accounts.User{IsSuperuser: true, IsInstallerUser: true}},
		"agent":     {User: accounts.User{IsSuperuser: true, AgentID: &agentID}},
	} {
		t.Run(name, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
			s := &Server{}
			app.Post("/plans/", inventoryWritePermission, s.inventorySaveFloorplan)
			app.Put("/plans/:pk/", inventoryWritePermission, s.inventorySaveFloorplan)
			app.Post("/plans/:pk/backgrounds/", inventoryWritePermission, s.inventoryBackgroundUpload)
			app.Get("/plans/:pk/backgrounds/:background/", inventoryReadPermission, s.inventoryBackgroundDownload)
			for _, request := range []struct{ method, path string }{{"POST", "/plans/"}, {"PUT", "/plans/1/"}} {
				response, err := app.Test(httptest.NewRequest(request.method, request.path, nil))
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if response.StatusCode != 403 {
					t.Fatalf("%s: got%d", request.method, response.StatusCode)
				}
			}
		})
	}
}

func TestFloorplansPostgres(t *testing.T) {
	if os.Getenv("TRMM_INVENTORY_WRITES_TEST_POSTGRES") != "1" {
		t.Skip("requires disposable local PostgreSQL")
	}
	dsn := os.Getenv("TRMM_FLOORPLAN_TEST_DSN")
	if dsn == "" {
		dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("floorplan_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	migration, err := os.ReadFile("../../migrations/042_inventory_floorplans.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(string(migration))
	icons, err := os.ReadFile("../../migrations/043_inventory_placement_icon.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(icons))
	exec(string(icons))
	racks, err := os.ReadFile("../../migrations/044_inventory_racks.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(racks))
	exec(string(racks))
	backgrounds, err := os.ReadFile("../../migrations/061_floorplan_backgrounds.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(backgrounds))
	exec(string(backgrounds))
	portalPlans, err := os.ReadFile("../../migrations/113_portal_floorplans.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(`CREATE TABLE go_service_contact(id bigserial PRIMARY KEY)`)
	exec(string(portalPlans))
	exec(string(portalPlans))
	panels, err := os.ReadFile("../../migrations/117_floorplan_panels.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(panels))
	exec(string(panels))
	for _, name := range []string{"126_floorplan_symbol_scale.sql", "127_floorplan_meters_per_unit.sql"} {
		sql, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
		exec(string(sql))
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Test',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Visible',1,false,'{}'),(2,'Hidden',1,false,'{}')`)
	exec(`INSERT INTO accounts_user(id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
 VALUES(1,'!',true,'plans','','','',false,now(),true,false,false,false,'','',50,'',30,'','','','','',false,false)`)
	exec("SET CONSTRAINTS ALL IMMEDIATE")
	role := accounts.Role{Name: "Scoped plans", CanManageSites: true, CanListSites: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard", "CanManageTickets").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)`, role.ID)
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 1, Username: "plans", IsSuperuser: true}}
		switch c.Get("Authorization") {
		case "limited":
			p.User.IsSuperuser = false
			p.Role = &role
		case "readonly":
			p.User.IsSuperuser = false
			p.Role = &accounts.Role{CanListSites: true}
		case "installer":
			p.User.IsInstallerUser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Post("/assets/", inventoryWritePermission, s.inventoryWriteAsset)
	app.Get("/assets/", inventoryReadPermission, s.inventoryAssets)
	app.Put("/assets/:pk/", inventoryWritePermission, s.inventoryWriteAsset)
	app.Delete("/assets/:pk/", inventoryWritePermission, s.inventoryWriteAsset)
	app.Get("/plans/", inventoryReadPermission, s.inventoryFloorplans)
	app.Post("/plans/", inventoryWritePermission, s.inventorySaveFloorplan)
	app.Get("/plans/:pk/", inventoryReadPermission, s.inventoryFloorplanDetail)
	app.Put("/plans/:pk/", inventoryWritePermission, s.inventorySaveFloorplan)
	app.Post("/plans/:pk/backgrounds/", inventoryWritePermission, s.inventoryBackgroundUpload)
	app.Get("/plans/:pk/backgrounds/:background/", inventoryReadPermission, s.inventoryBackgroundDownload)
	call := func(method, path, body, token string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", token)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d want%d %s", method, path, resp.StatusCode, want, raw)
		}
		return raw
	}
	var asset struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(call("POST", "/assets/", `{"site":1,"name":"PC","inventory_number":"P1"}`, "root", 201), &asset); err != nil {
		t.Fatal(err)
	}
	p := polygonFloorplan()
	p.Rooms[0].Fixtures = []floorplanFixture{{ID: "socket1", Kind: "network_socket", Label: "D-101", X: 10, Y: 50}, {ID: "power1", Kind: "power_socket", Label: "P-101", X: 50, Y: 50}}
	p.Placements[0].AssetID = asset.ID
	p.Placements[0].Icon = "firewall"
	p.Racks = []floorplanRack{{ID: "cabinet1", Name: "Rack A", Units: 42, RoomID: "r1", X: 50, Y: 50}}
	p.Placements[0].RackID = "cabinet1"
	p.Placements[0].UStart = 10
	p.Placements[0].UHeight = 2
	body := func(p inventoryFloorplan) string {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	call("POST", "/plans/", body(p), "readonly", 403)
	call("POST", "/plans/", body(p), "installer", 403)
	raw := call("POST", "/plans/", body(p), "limited", 201)
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/plans/%d/", p.ID)
	var persisted inventoryFloorplan
	if err := json.Unmarshal(call("GET", path, "", "limited", 200), &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted.Rooms[0].Vertices) != 6 || len(persisted.Rooms[0].Openings) != 2 || persisted.Placements[0].Icon != "firewall" {
		t.Fatal("room geometry or device icon did not persist")
	}
	if len(persisted.Rooms[0].Fixtures) != 2 || persisted.Rooms[0].Fixtures[0].Label != "D-101" {
		t.Fatal("socket fixtures did not persist")
	}
	if len(persisted.Racks) != 1 || persisted.Racks[0].Units != 42 || persisted.Placements[0].RackID != "cabinet1" || persisted.Placements[0].UStart != 10 || persisted.Placements[0].UHeight != 2 {
		t.Fatal("rack population did not persist")
	}
	for _, filter := range []struct {
		query string
		count int
	}{
		{fmt.Sprintf("plan=%d&room=r1", p.ID), 1},
		{fmt.Sprintf("plan=%d&room=r2", p.ID), 0},
		{fmt.Sprintf("plan=%d&site=2", p.ID), 0},
	} {
		var result struct {
			Count   int
			Results []struct{ ID int64 }
		}
		raw := call("GET", "/assets/?"+filter.query, "", "limited", 200)
		if err := json.Unmarshal(raw, &result); err != nil || result.Count != filter.count || len(result.Results) != filter.count ||
			(filter.count == 1 && result.Results[0].ID != asset.ID) {
			t.Fatalf("inventory filter %s returned %s, err=%v", filter.query, raw, err)
		}
	}
	call("GET", "/assets/?room=r1", "", "limited", 400)
	call("PUT", path, body(p), "limited", 409)
	p.ExpectedVersion = p.Version
	// An access point may only link an asset of the plan's site.
	var foreign struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(call("POST", "/assets/", `{"site":2,"name":"AP","inventory_number":"AP1"}`, "root", 201), &foreign); err != nil {
		t.Fatal(err)
	}
	var linked inventoryFloorplan
	if err := json.Unmarshal([]byte(body(p)), &linked); err != nil {
		t.Fatal(err)
	}
	linked.Rooms[0].Fixtures = append(linked.Rooms[0].Fixtures, floorplanFixture{ID: "ap1", Kind: "access_point", X: 30, Y: 50, AssetID: foreign.ID, Radius: 150})
	call("PUT", path, body(linked), "root", 400)
	p.Name = "Edited"
	// A pre-rack editor must not silently dismantle an occupied cabinet.
	var legacy map[string]any
	if err := json.Unmarshal([]byte(body(p)), &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy, "racks")
	for _, entry := range legacy["placements"].([]any) {
		placement := entry.(map[string]any)
		delete(placement, "rack_id")
		delete(placement, "u_start")
		delete(placement, "u_height")
	}
	legacyBody, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", path, string(legacyBody), "limited", 409)
	legacy["racks"] = nil
	legacyBody, err = json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", path, string(legacyBody), "limited", 409)
	if err := json.Unmarshal(call("PUT", path, body(p), "limited", 200), &p); err != nil {
		t.Fatal(err)
	}
	if p.Version != 2 {
		t.Fatalf("version=%d", p.Version)
	}
	// A formerly visible linked profile must not turn a normal save into silent unplacement.
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(2,'Other client',false,'{}')`)
	exec(`INSERT INTO qdt_inventory_deviceprofile(id,client_id,name,category,manufacturer,model_name,documentation_url,notes,defaults,version,updated_at) VALUES(1,2,'Hidden profile','computer','','','','','{}',1,now())`)
	exec(`UPDATE qdt_inventory_asset SET profile_id=1 WHERE id=?`, asset.ID)
	hidden := p
	hidden.ExpectedVersion = 2
	hidden.Placements = nil
	call("PUT", path, body(hidden), "limited", 409)
	exec(`UPDATE qdt_inventory_asset SET profile_id=NULL WHERE id=?`, asset.ID)
	p.ExpectedVersion = 2
	p.Site = 2
	call("PUT", path, body(p), "root", 400)
	p.Site = 1
	call("POST", "/plans/", body(p), "root", 409)
	// Moving an asset clears the old physical placement, including for an already-open plan.
	exec("UPDATE qdt_inventory_asset SET site_id=2 WHERE id=?", asset.ID)
	var loaded inventoryFloorplan
	if err := json.Unmarshal(call("GET", path, "", "limited", 200), &loaded); err != nil {
		t.Fatal(err)
	}
	if len(loaded.Placements) != 0 {
		t.Fatal("moved asset leaked through plan")
	}
	call("PUT", path, body(p), "root", 400)
	p.Site = 2
	p.ExpectedVersion = 0
	if err := json.Unmarshal(call("POST", "/plans/", body(p), "root", 201), &p); err != nil {
		t.Fatal(err)
	}
	call("GET", fmt.Sprintf("/plans/%d/", p.ID), "", "limited", 404)
	if got := string(call("GET", "/plans/?site=2", "", "limited", 200)); got != "[]" {
		t.Fatal(got)
	}
	call("DELETE", fmt.Sprintf("/assets/%d/", asset.ID), `{"expected_version":1}`, "root", 204)
	var count int64
	if err := tx.Table("go_inventory_placement").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("asset cascade failed")
	}
	exec("DELETE FROM clients_site WHERE id=2")
	if err := tx.Table("go_inventory_floorplan").Where("site_id=2").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("site cascade failed")
	}
	// Backgrounds use the same site scope and encrypted document store.
	keyFile := t.TempDir() + "/attachment.key"
	if err := os.WriteFile(keyFile, []byte(attachmentFixtureKey), 0600); err != nil {
		t.Fatal(err)
	}
	s.InventoryAttachmentKeyFile = keyFile
	var preview bytes.Buffer
	if err := png.Encode(&preview, image.NewRGBA(image.Rect(0, 0, 320, 200))); err != nil {
		t.Fatal(err)
	}
	multipartBody, kind := attachmentMultipart(t, "ground-floor.png", preview.Bytes())
	backgroundPath := fmt.Sprintf("/plans/%d/backgrounds/", loaded.ID)
	upload := func(token string, want int) []byte {
		req := httptest.NewRequest("POST", backgroundPath, bytes.NewReader(multipartBody))
		req.Header.Set("Content-Type", kind)
		req.Header.Set("Authorization", token)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("background upload %d: %s", resp.StatusCode, raw)
		}
		return raw
	}
	upload("readonly", 403)
	var background floorplanBackground
	if err := json.Unmarshal(upload("limited", 201), &background); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := tx.Table("go_inventory_planbackground").Select("encrypted_content").Where("id=?", background.ID).Row().Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, preview.Bytes()) {
		t.Fatal("background stored in plaintext")
	}
	downloadPath := fmt.Sprintf("%s%d/", backgroundPath, background.ID)
	if raw := call("GET", downloadPath, "", "limited", 200); !bytes.Equal(raw, preview.Bytes()) {
		t.Fatal("background round-trip differs")
	}
	call("GET", fmt.Sprintf("/plans/999999/backgrounds/%d/", background.ID), "", "limited", 404)
	loaded.BackgroundID = &background.ID
	loaded.BackgroundOpacity = 0.45
	loaded.ExpectedVersion = loaded.Version
	if err := json.Unmarshal(call("PUT", fmt.Sprintf("/plans/%d/", loaded.ID), body(loaded), "limited", 200), &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.BackgroundID == nil || *loaded.BackgroundID != background.ID || loaded.BackgroundOpacity != 0.45 {
		t.Fatal("background settings lost")
	}
	loaded.ExpectedVersion = loaded.Version
	var oldEditor map[string]any
	json.Unmarshal([]byte(body(loaded)), &oldEditor)
	delete(oldEditor, "background_id")
	oldJSON, _ := json.Marshal(oldEditor)
	call("PUT", fmt.Sprintf("/plans/%d/", loaded.ID), string(oldJSON), "limited", 409)
	foreignID := int64(999999)
	loaded.BackgroundID = &foreignID
	call("PUT", fmt.Sprintf("/plans/%d/", loaded.ID), body(loaded), "limited", 400)
	// Sharing is a plan property; editors that predate it keep the current share.
	loaded.BackgroundID = &background.ID
	loaded.CustomerShared = true
	if err := json.Unmarshal(call("PUT", fmt.Sprintf("/plans/%d/", loaded.ID), body(loaded), "limited", 200), &loaded); err != nil || !loaded.CustomerShared {
		t.Fatalf("share not saved: %v", err)
	}
	loaded.ExpectedVersion = loaded.Version
	var unaware map[string]any
	json.Unmarshal([]byte(body(loaded)), &unaware)
	delete(unaware, "customer_shared")
	unawareJSON, _ := json.Marshal(unaware)
	call("PUT", fmt.Sprintf("/plans/%d/", loaded.ID), string(unawareJSON), "limited", 200)
	var stillShared bool
	if err := tx.Table("go_inventory_floorplan").Select("customer_shared").Where("id=?", loaded.ID).Scan(&stillShared).Error; err != nil || !stillShared {
		t.Fatal("legacy save revoked the customer share")
	}
}

func TestFloorplanSymbolScale(t *testing.T) {
	for scale, ok := range map[float64]bool{0: true, 0.25: true, 1: true, 4: true, 0.2: false, 4.5: false, math.NaN(): false} {
		p := inventoryFloorplan{Site: 1, Name: "EG", Width: 1200, Height: 800, BackgroundOpacity: 1, SymbolScale: scale}
		err := validateFloorplan(&p)
		if (err == nil) != ok {
			t.Fatalf("scale %v: err=%v", scale, err)
		}
		if scale == 0 && p.SymbolScale != 1 {
			t.Fatalf("zero scale must default to 1, got %v", p.SymbolScale)
		}
	}
}

func TestFloorplanMetersPerUnit(t *testing.T) {
	for _, c := range []struct {
		value *float64
		ok    bool
	}{{nil, true}, {ptr(0.0001), true}, {ptr(0.025), true}, {ptr(1000.0), true}, {ptr(0.0), false}, {ptr(-1.0), false}, {ptr(1000.5), false}, {ptr(math.Inf(1)), false}, {ptr(math.NaN()), false}} {
		p := inventoryFloorplan{Site: 1, Name: "EG", Width: 1200, Height: 800, BackgroundOpacity: 1, SymbolScale: 1, MetersPerUnit: c.value}
		if err := validateFloorplan(&p); (err == nil) != c.ok {
			t.Fatalf("meters_per_unit %v: err=%v", c.value, err)
		}
	}
}

func TestFloorplanDoorsAndMarkers(t *testing.T) {
	room := func(openings []floorplanOpening, fixtures ...floorplanFixture) inventoryFloorplan {
		return inventoryFloorplan{Site: 1, Name: "EG", Width: 1200, Height: 800, BackgroundOpacity: 1, SymbolScale: 1,
			Rooms: []floorplanRoom{{ID: "r1", Name: "Büro", X: 0, Y: 0, Width: 300, Height: 200, Openings: openings, Fixtures: fixtures}}}
	}
	p := room([]floorplanOpening{{ID: "d1", Kind: "door", WallIndex: 0, Offset: 0.1, Width: 80, Hinge: "end", Swing: "out"}, {ID: "d2", Kind: "door", WallIndex: 1, Offset: 0.1, Width: 80, Hinge: "left", Swing: "sideways"}, {ID: "w1", Kind: "window", WallIndex: 2, Offset: 0.1, Width: 80, Hinge: "end", Swing: "out"}})
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	if o := p.Rooms[0].Openings; o[0].Hinge != "end" || o[0].Swing != "out" || o[1].Hinge != "" || o[1].Swing != "" || o[2].Hinge != "" || o[2].Swing != "" {
		t.Fatalf("door direction not normalized: %+v", o)
	}
	for name, c := range map[string]struct {
		fixture floorplanFixture
		ok      bool
	}{
		"smoke detector":     {floorplanFixture{ID: "f1", Kind: "smoke_detector", X: 50, Y: 50}, true},
		"camera":             {floorplanFixture{ID: "f1", Kind: "camera", X: 50, Y: 50}, true},
		"unknown kind":       {floorplanFixture{ID: "f1", Kind: "sprinkler", X: 50, Y: 50}, false},
		"other needs label":  {floorplanFixture{ID: "f1", Kind: "other", Label: " ", X: 50, Y: 50}, false},
		"other with label":   {floorplanFixture{ID: "f1", Kind: "other", Label: "Wasserhahn", X: 50, Y: 50}, true},
		"access point":       {floorplanFixture{ID: "f1", Kind: "access_point", X: 50, Y: 50, AssetID: 7, Radius: 150, SSID: "Büro"}, true},
		"radius too large":   {floorplanFixture{ID: "f1", Kind: "access_point", X: 50, Y: 50, Radius: 10001}, false},
		"radius negative":    {floorplanFixture{ID: "f1", Kind: "access_point", X: 50, Y: 50, Radius: -1}, false},
		"radius NaN":         {floorplanFixture{ID: "f1", Kind: "access_point", X: 50, Y: 50, Radius: math.NaN()}, false},
		"asset on a socket":  {floorplanFixture{ID: "f1", Kind: "network_socket", X: 50, Y: 50, AssetID: 7}, false},
		"radius on a marker": {floorplanFixture{ID: "f1", Kind: "smoke_detector", X: 50, Y: 50, Radius: 10}, false},
		"marker with panel":  {floorplanFixture{ID: "f1", Kind: "fire_alarm", X: 50, Y: 50, PanelID: "pp"}, false},
	} {
		p := room(nil, c.fixture)
		p.Panels = []floorplanPanel{{ID: "pp", Name: "PP-01", Kind: "patch", Ports: 24}}
		if err := validateFloorplan(&p); (err == nil) != c.ok {
			t.Fatalf("%s: err=%v", name, err)
		}
	}
}
