package httpapi

import (
	"bytes"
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

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// portalUsersFixture is a rolled-back schema with two clients: Kunde (sites 1
// Zentrale, 2 Lager) and Fremd (site 3), four contacts with sessions and a staff
// role that may only see Kunde's sites.
type portalUsersFixture struct {
	tx       *gorm.DB
	s        *Server
	contacts map[string]serviceContact
	sessions map[string]string
	role     accounts.Role
}

func newPortalUsersFixture(t *testing.T) *portalUsersFixture {
	t.Helper()
	dsn := os.Getenv("TRMM_SERVICE_DESK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	t.Cleanup(func() {
		tx.Rollback()
		conn, _ := db.DB()
		conn.Close()
	})
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("portal_users_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	for _, f := range []string{"051_service_desk", "055_service_desk_portal", "059_service_desk_workflow", "060_service_desk_templates", "061_service_desk_whatsapp", "062_service_desk_providers", "063_documentation_revisions", "064_service_desk_media", "065_service_desk_reply_channel", "064_documentation_word", "067_service_portal_screenshots", "068_service_desk_work_time", "069_service_portal_registration", "071_service_rmm_tickets", "075_service_time_entries", "076_documentation_visibility", "077_ticket_manager_role", "083_service_desk_sla", "084_service_desk_links", "085_service_desk_assignment", "086_service_desk_watchers_csat", "049_rustdesk", "087_service_desk_rustdesk", "088_service_desk_macros", "089_service_desk_recurring", "092_service_desk_closed_at", "042_inventory_floorplans", "043_inventory_placement_icon", "044_inventory_racks", "061_floorplan_backgrounds", "101_documentation_audience", "102_service_attachments", "103_service_attachment_s3", "104_service_ticket_plus", "113_portal_floorplans", "114_portal_users", "115_avatars", "116_portal_photo_source", "117_floorplan_panels", "118_agent_tags", "119_portal_device_power", "120_toner_report", "121_portal_power_lock", "124_portal_tags"} {
		m, err := os.ReadFile("../../migrations/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		exec(string(m))
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Kunde',false,'{}'),(2,'Fremd',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Zentrale',1,false,'{}'),(2,'Lager',1,false,'{}'),(3,'Fremdsitz',2,false,'{}')`)
	f := &portalUsersFixture{tx: tx, contacts: map[string]serviceContact{}, sessions: map[string]string{}}
	for _, p := range []serviceContact{
		{Email: "admin@kunde.test", Name: "Anna Admin", SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true},
		{Email: "user@kunde.test", Name: "Udo User", SiteID: 1, ClientID: 1, Enabled: true},
		{Email: "lager@kunde.test", Name: "Lara Lager", SiteID: 2, ClientID: 1, Enabled: true},
		{Email: "admin@fremd.test", Name: "Fritz Fremd", SiteID: 3, ClientID: 2, Enabled: true, CustomerAdmin: true},
	} {
		if err := tx.Table("go_service_contact").Create(&p).Error; err != nil {
			t.Fatal(err)
		}
		f.contacts[strings.Split(p.Email, "@")[0]+"@"+strings.Split(strings.Split(p.Email, "@")[1], ".")[0]] = p
		f.sessions[p.Email] = f.session(t, p.ID)
	}
	f.role = accounts.Role{Name: "Kundenbetreuung", CanManageSites: true, CanListSites: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard", "CanSendDeviceMessages", "CanViewCustomerPrivateNotes", "CanViewDeviceCredentials").Create(&f.role).Error; err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1),(?,2)`, f.role.ID, f.role.ID)
	f.s = &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}}
	return f
}

func (f *portalUsersFixture) session(t *testing.T, contactID int64) string {
	t.Helper()
	raw, token, err := newPortalToken(contactID, "session", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tx.Table("go_service_portal_token").Create(&token).Error; err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *portalUsersFixture) count(t *testing.T, table, where string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := f.tx.Table(table).Where(where, args...).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// portal calls the customer portal as the contact owning session.
func (f *portalUsersFixture) portal(t *testing.T, app *fiber.App, method, path, body, session string, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, "https://api.example.test/service_desk/portal/"+path, strings.NewReader(body))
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

func portalStaffApp(f *portalUsersFixture, p *accounts.Principal) *fiber.App {
	app := fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	app.Get("/users/", ticketReadPermission, f.s.portalUsers)
	app.Put("/users/:pk/", inventoryWritePermission, f.s.portalUserSave)
	app.Post("/users/actions/", inventoryWritePermission, f.s.portalUserActions)
	app.Put("/clients/:pk/", inventoryWritePermission, f.s.portalClientSave)
	return app
}

func portalUsersCall(t *testing.T, app *fiber.App, method, path, body string, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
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

func TestPortalUsersStaffPostgres(t *testing.T) {
	f := newPortalUsersFixture(t)
	staff := portalStaffApp(f, &accounts.Principal{User: accounts.User{Username: "tech"}, Role: &f.role})
	var list struct {
		Results []portalUserRow
		Count   int64
		Clients []struct {
			ID               int64
			TicketVisibility string `json:"ticket_visibility"`
		}
	}
	load := func(query string) {
		t.Helper()
		list.Results = nil
		if err := json.Unmarshal(portalUsersCall(t, staff, "GET", "/users/?"+query, "", 200), &list); err != nil {
			t.Fatal(err)
		}
	}
	// Site scope: Fremd's contact and client never appear.
	load("")
	if list.Count != 3 || len(list.Clients) != 1 || list.Clients[0].TicketVisibility != "company" {
		t.Fatalf("scoped list: %+v", list)
	}
	for _, r := range list.Results {
		if r.ClientID != 1 || r.ClientName != "Kunde" || r.SiteName == "" {
			t.Fatalf("row: %+v", r)
		}
	}
	load("search=LARA")
	if list.Count != 1 || list.Results[0].Email != "lager@kunde.test" {
		t.Fatalf("search: %+v", list)
	}
	load("site=2")
	if list.Count != 1 {
		t.Fatalf("site filter: %+v", list)
	}
	load("admin=1")
	if list.Count != 1 || list.Results[0].Email != "admin@kunde.test" {
		t.Fatalf("admin filter: %+v", list)
	}
	load("client=2")
	if list.Count != 0 {
		t.Fatal("foreign client visible through filter")
	}
	load("sort=-email")
	if list.Results[0].Email != "user@kunde.test" {
		t.Fatalf("sort: %+v", list.Results)
	}
	portalUsersCall(t, staff, "GET", "/users/?sort=password", "", 400)
	portalUsersCall(t, staff, "GET", "/users/?status=deleted", "", 400)

	user, lager, foreign := f.contacts["user@kunde"], f.contacts["lager@kunde"], f.contacts["admin@fremd"]
	edit := func(p serviceContact, email string, site int64, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"email": email, "name": p.Name, "site_id": site, "customer_admin": p.CustomerAdmin, "enabled": true})
		portalUsersCall(t, staff, "PUT", fmt.Sprintf("/users/%d/", p.ID), string(body), want)
	}
	// Out-of-scope contact and foreign or cross-client sites are refused.
	edit(foreign, foreign.Email, 3, 404)
	edit(user, user.Email, 3, 404)
	edit(user, "admin@kunde.test", 1, 409)
	edit(user, "not-an-address", 1, 400)
	if f.count(t, "go_service_portal_token", "contact_id=?", user.ID) != 1 {
		t.Fatal("rejected edits touched sessions")
	}
	// The device power flag is set only when sent; rows without it keep it.
	portalUsersCall(t, staff, "PUT", fmt.Sprintf("/users/%d/", user.ID), fmt.Sprintf(`{"email":%q,"name":%q,"site_id":1,"enabled":true,"device_power":true}`, user.Email, user.Name), 200)
	edit(user, user.Email, 1, 200)
	if f.count(t, "go_service_contact", "id=? AND device_power", user.ID) != 1 {
		t.Fatal("device power flag lost or not stored")
	}
	// Site change within the client keeps sessions; a new e-mail revokes them.
	edit(user, user.Email, 2, 200)
	if f.count(t, "go_service_portal_token", "contact_id=?", user.ID) != 1 {
		t.Fatal("site change revoked sessions")
	}
	f.tx.Exec(`INSERT INTO go_service_portal_identity(tenant_id,object_id,contact_id) VALUES(gen_random_uuid(),gen_random_uuid(),?)`, user.ID)
	edit(user, user.Email, 2, 200)
	if f.count(t, "go_service_portal_identity", "contact_id=?", user.ID) != 1 {
		t.Fatal("unchanged address dropped Microsoft link")
	}
	edit(user, " Neu@Kunde.Test ", 2, 200)
	if f.count(t, "go_service_portal_identity", "contact_id=?", user.ID) != 0 {
		t.Fatal("Microsoft link survived e-mail change")
	}
	if f.count(t, "go_service_portal_token", "contact_id=?", user.ID) != 0 || f.count(t, "go_service_contact", "id=? AND email='neu@kunde.test' AND site_id=2", user.ID) != 1 {
		t.Fatal("e-mail change not normalized or sessions kept")
	}

	// Bulk: rows outside the scope are skipped, one audit entry per affected user.
	var result struct{ Affected, Skipped int }
	body := fmt.Sprintf(`{"action":"lock","ids":[%d,%d,%d]}`, lager.ID, foreign.ID, lager.ID)
	if err := json.Unmarshal(portalUsersCall(t, staff, "POST", "/users/actions/", body, 200), &result); err != nil || result.Affected != 1 || result.Skipped != 1 {
		t.Fatalf("bulk lock: %+v %v", result, err)
	}
	if f.count(t, "go_service_contact", "id=? AND NOT enabled", lager.ID) != 1 || f.count(t, "go_service_contact", "id=? AND enabled", foreign.ID) != 1 || f.count(t, "go_service_portal_token", "contact_id=?", lager.ID) != 0 {
		t.Fatal("bulk lock applied wrongly")
	}
	if f.count(t, "go_service_contact", "id=? AND locked_by='staff'", lager.ID) != 1 {
		t.Fatal("staff lock not marked")
	}
	if f.count(t, "logs_auditlog", "message='Customer portal user locked' AND username='tech'") != 1 {
		t.Fatal("bulk lock audit")
	}
	portalUsersCall(t, staff, "POST", "/users/actions/", fmt.Sprintf(`{"action":"logout","ids":[%d]}`, foreign.ID), 200)
	if f.count(t, "go_service_portal_token", "contact_id=?", foreign.ID) != 1 {
		t.Fatal("foreign sessions revoked")
	}
	portalUsersCall(t, staff, "POST", "/users/actions/", `{"action":"delete","ids":[1]}`, 400)
	portalUsersCall(t, staff, "POST", "/users/actions/", `{"action":"lock","ids":[]}`, 400)
	portalUsersCall(t, staff, "POST", "/users/actions/", fmt.Sprintf(`{"action":"login_link","ids":[%d]}`, lager.ID), 503)

	// Ticket visibility is per client and limited to clients in scope.
	portalUsersCall(t, staff, "PUT", "/clients/2/", `{"ticket_visibility":"own"}`, 404)
	portalUsersCall(t, staff, "PUT", "/clients/1/", `{"ticket_visibility":"all"}`, 400)
	portalUsersCall(t, staff, "PUT", "/clients/1/", `{"ticket_visibility":"site"}`, 200)
	load("")
	if list.Clients[0].TicketVisibility != "site" {
		t.Fatalf("visibility not stored: %+v", list.Clients)
	}

	// Read-only staff may list but not change anything.
	reader := accounts.Role{Name: "Leser", CanListSites: true}
	if err := f.tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard", "CanSendDeviceMessages", "CanViewCustomerPrivateNotes", "CanViewDeviceCredentials").Create(&reader).Error; err != nil {
		t.Fatal(err)
	}
	ro := portalStaffApp(f, &accounts.Principal{User: accounts.User{Username: "leser"}, Role: &reader})
	if !strings.Contains(string(portalUsersCall(t, ro, "GET", "/users/", "", 200)), `"can_manage":false`) {
		t.Fatal("reader can_manage")
	}
	portalUsersCall(t, ro, "POST", "/users/actions/", fmt.Sprintf(`{"action":"unlock","ids":[%d]}`, lager.ID), 403)
}

func TestPortalUsersCustomerAdminPostgres(t *testing.T) {
	f := newPortalUsersFixture(t)
	app := fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	f.s.registerServicePortal(app)
	admin, user, lager, foreign := f.contacts["admin@kunde"], f.contacts["user@kunde"], f.contacts["lager@kunde"], f.contacts["admin@fremd"]
	as := f.sessions[admin.Email]
	if me := f.portal(t, app, "GET", "me/", "", as, 200); !strings.Contains(string(me), `"can_manage_users":true`) {
		t.Fatalf("me: %s", me)
	}
	// Ordinary users learn nothing; foreign admins see only their own client.
	for _, path := range []string{"users/", fmt.Sprintf("users/%d/", user.ID)} {
		method := "GET"
		if strings.Count(path, "/") > 1 {
			method = "PUT"
		}
		f.portal(t, app, method, path, `{"enabled":false}`, f.sessions[user.Email], 404)
	}
	var list struct {
		Results []portalUserRow
		Sites   []struct{ ID int64 }
		SelfID  int64 `json:"self_id"`
	}
	f.tx.Exec("UPDATE go_service_contact SET toner_report=true WHERE id=?", user.ID)
	if err := json.Unmarshal(f.portal(t, app, "GET", "users/", "", as, 200), &list); err != nil || len(list.Results) != 3 || len(list.Sites) != 2 || list.SelfID != admin.ID {
		t.Fatalf("admin list: %+v %v", list, err)
	}
	for _, row := range list.Results {
		if row.TonerReport != (row.ID == user.ID) {
			t.Fatalf("toner_report in admin list: %+v", row)
		}
	}
	if err := json.Unmarshal(f.portal(t, app, "GET", "users/", "", f.sessions[foreign.Email], 200), &list); err != nil || len(list.Results) != 1 {
		t.Fatalf("foreign list: %+v", list)
	}
	// Other clients' users and sites are out of reach.
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", foreign.ID), `{"enabled":false}`, as, 404)
	f.portal(t, app, "POST", fmt.Sprintf("users/%d/logout/", foreign.ID), "", as, 404)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", user.ID), `{"site_id":3}`, as, 404)
	// No admin grants and no self-lockout.
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", user.ID), `{"customer_admin":true}`, as, 403)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", admin.ID), `{"device_power":true}`, as, 403) // staff-only, even for oneself
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", admin.ID), `{"customer_admin":false}`, as, 403)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", admin.ID), `{"enabled":false}`, as, 400)
	if f.count(t, "go_service_contact", "customer_admin") != 2 || f.count(t, "go_service_contact", "NOT enabled") != 0 {
		t.Fatal("refused changes applied")
	}
	// Other admins are QDT's business; so is a lock QDT set.
	second := serviceContact{Email: "zweit@kunde.test", SiteID: 1, ClientID: 1, Enabled: true, CustomerAdmin: true}
	f.tx.Table("go_service_contact").Create(&second)
	for _, r := range []struct{ method, path, body string }{{"PUT", "users/%d/", `{"enabled":false}`}, {"PUT", "users/%d/", `{"site_id":2}`}, {"POST", "users/%d/logout/", ""}, {"DELETE", "users/%d/avatar/", ""}} {
		f.portal(t, app, r.method, fmt.Sprintf(r.path, second.ID), r.body, as, 403)
	}
	f.tx.Exec("UPDATE go_service_contact SET enabled=false, locked_by='staff' WHERE id=?", user.ID)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", user.ID), `{"enabled":true}`, as, 403)
	f.tx.Exec("UPDATE go_service_contact SET enabled=false, locked_by=NULL WHERE id=?", user.ID)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", user.ID), `{"enabled":true}`, as, 403)
	f.tx.Exec("UPDATE go_service_contact SET enabled=true WHERE id=?", user.ID)
	// Allowed: move, lock (revokes sessions), unlock, sign out.
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", user.ID), `{"site_id":2}`, as, 200)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", lager.ID), `{"enabled":false}`, as, 200)
	if f.count(t, "go_service_contact", "id=? AND site_id=2", user.ID) != 1 || f.count(t, "go_service_portal_token", "contact_id=?", lager.ID) != 0 {
		t.Fatal("admin edits not applied")
	}
	f.portal(t, app, "GET", "me/", "", f.sessions[lager.Email], 401)
	if f.count(t, "go_service_contact", "id=? AND locked_by='customer'", lager.ID) != 1 {
		t.Fatal("customer lock not marked")
	}
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", lager.ID), `{"enabled":true}`, as, 200)
	f.portal(t, app, "PUT", fmt.Sprintf("users/%d/", lager.ID), `{"enabled":false}`, as, 200)
	f.portal(t, app, "POST", fmt.Sprintf("users/%d/logout/", user.ID), "", as, 204)
	f.portal(t, app, "GET", "me/", "", f.sessions[user.Email], 401)
	var debug string
	if err := f.tx.Table("logs_auditlog").Select("debug_info::text").Where("username=? AND message=?", admin.Email, "Customer portal sessions revoked by customer admin").Scan(&debug).Error; err != nil || !strings.Contains(debug, fmt.Sprintf(`"portal_contact_id": %d`, admin.ID)) {
		t.Fatalf("audit actor: %q %v", debug, err)
	}
	// Invitations: own sites only, and only addresses on the client's own
	// approved portal domains; foreign or private addresses stay staff-only.
	f.tx.Exec(`INSERT INTO go_service_portal_domain(domain,site_id) VALUES('kunde.test',1),('fremd.test',3)`)
	f.portal(t, app, "POST", "users/", `{"email":"neu@kunde.test","name":"Neu","site_id":3}`, as, 404)
	f.portal(t, app, "POST", "users/", `{"email":"bob@fremd.test","name":"Bob","site_id":1}`, as, 400)
	f.portal(t, app, "POST", "users/", `{"email":"bob@gmail.test","name":"Bob","site_id":1}`, as, 400)
	if f.count(t, "go_service_contact", "email LIKE 'bob@%'") != 0 {
		t.Fatal("foreign address claimed")
	}
	// Existing and new addresses answer alike.
	existing := f.portal(t, app, "POST", "users/", `{"email":"user@kunde.test","name":"Doppelt","site_id":1}`, as, 202)
	out := f.portal(t, app, "POST", "users/", `{"email":"Neu@Kunde.test","name":"Nina Neu","site_id":2}`, as, 202)
	if string(existing) != string(out) || f.count(t, "go_service_contact", "email='neu@kunde.test' AND origin='invited' AND client_id=1 AND site_id=2 AND enabled AND NOT customer_admin AND created_at IS NOT NULL") != 1 {
		t.Fatalf("invite: %s / %s", existing, out)
	}
	// Daily cap per client (lowered here to stay below the IP rate limit).
	defer func(cap int64) { portalInviteDaily = cap }(portalInviteDaily)
	portalInviteDaily = 3
	for i := 1; i < 3; i++ {
		f.portal(t, app, "POST", "users/", fmt.Sprintf(`{"email":"n%d@kunde.test","name":"","site_id":1}`, i), as, 202)
	}
	f.portal(t, app, "POST", "users/", `{"email":"zuviel@kunde.test","name":"","site_id":1}`, as, 429)
	// Losing the flag closes the admin surface on the next request.
	f.tx.Exec("UPDATE go_service_contact SET customer_admin=false WHERE id=?", admin.ID)
	f.portal(t, app, "GET", "users/", "", as, 404)
}

func TestPortalTicketVisibilityPostgres(t *testing.T) {
	f := newPortalUsersFixture(t)
	app := fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	f.s.registerServicePortal(app)
	admin, user, lager := f.contacts["admin@kunde"], f.contacts["user@kunde"], f.contacts["lager@kunde"]
	ticket := func(site int64, requester int64) int64 {
		t.Helper()
		var id int64
		if err := f.tx.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,portal_visible,portal_client_id,requester_id)
			VALUES('tickets',?,'Drucker','kaputt','closed','normal','x',true,1,?) RETURNING id`, site, requester).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	own, colleague, warehouse := ticket(1, user.ID), ticket(1, admin.ID), ticket(2, lager.ID)
	f.tx.Exec(`INSERT INTO go_service_portal_screenshot(record_id,actor,name,mime,data,scan_status) VALUES(?,'x','a.png','image/png','\x89','clean')`, warehouse)
	var shot int64
	f.tx.Raw("SELECT id FROM go_service_portal_screenshot WHERE record_id=?", warehouse).Scan(&shot)
	visible := func(session string) []int64 {
		t.Helper()
		var list struct{ Results []struct{ ID int64 } }
		if err := json.Unmarshal(f.portal(t, app, "GET", "tickets/", "", session, 200), &list); err != nil {
			t.Fatal(err)
		}
		ids := []int64{}
		for _, r := range list.Results {
			ids = append(ids, r.ID)
		}
		return ids
	}
	// Default: unchanged firm-wide visibility.
	if got := visible(f.sessions[user.Email]); len(got) != 3 {
		t.Fatalf("default mode: %v", got)
	}
	f.portal(t, app, "GET", fmt.Sprintf("tickets/%d/", warehouse), "", f.sessions[user.Email], 200)

	// Every ticket path refuses a ticket outside the contact's scope with 404.
	denied := func(session string, id int64) {
		t.Helper()
		f.portal(t, app, "GET", fmt.Sprintf("tickets/%d/", id), "", session, 404)
		f.portal(t, app, "POST", fmt.Sprintf("tickets/%d/comments/", id), `{"body":"Hallo"}`, session, 404)
		f.portal(t, app, "GET", fmt.Sprintf("tickets/%d/screenshots/", id), "", session, 404)
		f.portal(t, app, "GET", fmt.Sprintf("tickets/%d/screenshots/%d/", id, shot), "", session, 404)
		f.portal(t, app, "POST", fmt.Sprintf("tickets/%d/rating/", id), `{"rating":5}`, session, 404)
	}
	f.tx.Exec(`INSERT INTO go_service_portal_client(client_id,ticket_visibility) VALUES(1,'site')`)
	if got := visible(f.sessions[user.Email]); len(got) != 2 || got[0] == warehouse || got[1] == warehouse {
		t.Fatalf("site mode: %v", got)
	}
	denied(f.sessions[user.Email], warehouse)

	f.tx.Exec(`UPDATE go_service_portal_client SET ticket_visibility='own' WHERE client_id=1`)
	if got := visible(f.sessions[user.Email]); len(got) != 1 || got[0] != own {
		t.Fatalf("own mode: %v", got)
	}
	denied(f.sessions[user.Email], colleague)
	f.portal(t, app, "POST", fmt.Sprintf("tickets/%d/comments/", own), `{"body":"Danke"}`, f.sessions[user.Email], 201)
	if f.count(t, "go_service_comment", "record_id IN ?", []int64{colleague, warehouse}) != 0 {
		t.Fatal("comment landed outside scope")
	}
	// Customer admins always see the firm.
	if got := visible(f.sessions[admin.Email]); len(got) != 3 {
		t.Fatalf("admin: %v", got)
	}
	f.portal(t, app, "GET", fmt.Sprintf("tickets/%d/screenshots/%d/", warehouse, shot), "", f.sessions[admin.Email], 200)
}
