package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestServiceValidation(t *testing.T) {
	valid := serviceRecord{Kind: "tickets", SiteID: 1, Title: "Test", Body: "Details", Status: "open", Priority: "normal"}
	for _, change := range []func(*serviceRecord){func(r *serviceRecord) { r.Title = " " }, func(r *serviceRecord) { r.SiteID = 0 }, func(r *serviceRecord) { r.Status = "bad" }, func(r *serviceRecord) { r.Priority = "bad" }, func(r *serviceRecord) { r.Body = "" }, func(r *serviceRecord) { r.Title = strings.Repeat("a", 201) }, func(r *serviceRecord) { r.Body = "bad\x00" }} {
		r := valid
		change(&r)
		if validateServiceRecord(&r) == nil {
			t.Fatal("invalid record accepted")
		}
	}
	if e := validateServiceRecord(&valid); e != nil {
		t.Fatal(e)
	}
}
func TestServiceRoutesRequireAuthentication(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServiceDesk(app)
	for _, route := range [][2]string{{"GET", "/service_desk/registration-domains/"}, {"POST", "/service_desk/registration-domains/"}, {"PUT", "/service_desk/registration-domains/1/"}, {"GET", "/service_desk/microsoft/setup/"}, {"POST", "/service_desk/microsoft/setup/"}, {"POST", "/service_desk/microsoft/setup/test/apply/"}, {"POST", "/service_desk/microsoft/setup/test/cancel/"}, {"GET", "/service_desk/tickets/1/screenshots/"}, {"GET", "/service_desk/tickets/1/screenshots/1/"}, {"GET", "/service_desk/tickets/1/reply-channel/"}, {"POST", "/service_desk/tickets/1/reply/"}, {"POST", "/service_desk/channels/telegram/tickets/1/files/"}, {"GET", "/service_desk/channels/telegram/messages/1/media/0/"}, {"GET", "/service_desk/channels/meta/templates/"}, {"GET", "/service_desk/channels/telegram/settings/"}, {"GET", "/service_desk/channels/twilio/settings/"}, {"POST", "/service_desk/channels/telegram/register/"}, {"GET", "/service_desk/channels/twilio/tickets/1/"}, {"POST", "/service_desk/channels/telegram/tickets/1/reply/"}, {"GET", "/service_desk/settings/"}, {"PUT", "/service_desk/settings/"}, {"GET", "/service_desk/context/?site=1"}, {"GET", "/service_desk/assignees/?site=1"}, {"GET", "/service_desk/options/"}, {"GET", "/service_desk/devices/?site=1"}, {"GET", "/service_desk/templates/"}, {"POST", "/service_desk/templates/"}, {"GET", "/service_desk/tickets/"}, {"POST", "/service_desk/articles/"}, {"GET", "/service_desk/portal-articles/?client=1"}, {"PUT", "/service_desk/portal-articles/?client=1"}, {"POST", "/service_desk/portal-articles/targets/"}, {"GET", "/service_desk/articles/1/revisions/"}, {"GET", "/service_desk/articles/1/revisions/1/"}, {"GET", "/service_desk/tickets/1/"}, {"PUT", "/service_desk/tickets/1/"}, {"POST", "/service_desk/tickets/1/comments/"}, {"GET", "/service_desk/sla/"}, {"PUT", "/service_desk/sla/"}, {"GET", "/service_desk/tickets/1/links/"}, {"POST", "/service_desk/tickets/1/links/"}, {"DELETE", "/service_desk/tickets/1/links/1/"}, {"POST", "/service_desk/tickets/1/merge/"}, {"GET", "/service_desk/assignment-rules/"}, {"PUT", "/service_desk/assignment-rules/"}, {"POST", "/service_desk/assignment-rules/test/"}, {"POST", "/service_desk/tickets/1/watchers/"}, {"DELETE", "/service_desk/tickets/1/watchers/1/"}, {"GET", "/service_desk/csat/"}, {"PUT", "/service_desk/csat/"}, {"GET", "/service_desk/macros/"}, {"POST", "/service_desk/macros/"}, {"PUT", "/service_desk/macros/1/"}, {"DELETE", "/service_desk/macros/1/"}, {"POST", "/service_desk/tickets/1/macro/"}, {"POST", "/service_desk/tickets/1/render/"}, {"GET", "/service_desk/recurrences/"}, {"POST", "/service_desk/recurrences/1/run/"}} {
		res, e := app.Test(httptest.NewRequest(route[0], route[1], nil))
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%v: %d", route, res.StatusCode)
		}
	}
}
func TestServiceDeskPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SERVICE_DESK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, e := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	exec := func(sql string, args ...any) {
		t.Helper()
		if e := tx.Exec(sql, args...).Error; e != nil {
			t.Fatal(e)
		}
	}
	schema := fmt.Sprintf("desk_test_%d", time.Now().UnixNano())
	initial, e := os.ReadFile("../../migrations/000_initial.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	migration, e := os.ReadFile("../../migrations/051_service_desk.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(migration))
	exec(string(migration))
	portalMigration, e := os.ReadFile("../../migrations/055_service_desk_portal.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(portalMigration))
	exec(string(portalMigration))
	// Portal contacts carry the customer-admin flag, which sits beside the plan share flag.
	for _, file := range []string{"042_inventory_floorplans.sql", "043_inventory_placement_icon.sql", "044_inventory_racks.sql", "061_floorplan_backgrounds.sql", "113_portal_floorplans.sql", "117_floorplan_panels.sql", "118_agent_tags.sql", "119_portal_device_power.sql", "120_toner_report.sql", "121_portal_power_lock.sql", "124_portal_tags.sql"} {
		sql, e := os.ReadFile("../../migrations/" + file)
		if e != nil {
			t.Fatal(e)
		}
		exec(string(sql))
	}
	workflowMigration, e := os.ReadFile("../../migrations/059_service_desk_workflow.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(workflowMigration))
	exec(string(workflowMigration))
	templateMigration, e := os.ReadFile("../../migrations/060_service_desk_templates.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(templateMigration))
	exec(string(templateMigration))
	whatsappMigration, e := os.ReadFile("../../migrations/061_service_desk_whatsapp.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(whatsappMigration))
	exec(string(whatsappMigration))
	providerMigration, e := os.ReadFile("../../migrations/062_service_desk_providers.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(providerMigration))
	exec(string(providerMigration))
	documentationMigration, e := os.ReadFile("../../migrations/063_documentation_revisions.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(documentationMigration))
	mediaMigration, e := os.ReadFile("../../migrations/064_service_desk_media.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(mediaMigration))
	replyMigration, e := os.ReadFile("../../migrations/065_service_desk_reply_channel.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(replyMigration))
	exec(string(replyMigration))
	exec(string(mediaMigration))
	revisionMigration, e := os.ReadFile("../../migrations/063_documentation_revisions.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(revisionMigration))
	exec(string(revisionMigration))
	wordMigration, e := os.ReadFile("../../migrations/064_documentation_word.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(wordMigration))
	exec(string(wordMigration))
	workMigration, e := os.ReadFile("../../migrations/068_service_desk_work_time.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(workMigration))
	exec(string(workMigration))
	registrationMigration, e := os.ReadFile("../../migrations/069_service_portal_registration.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(registrationMigration))
	exec(string(registrationMigration))
	rmmMigration, e := os.ReadFile("../../migrations/071_service_rmm_tickets.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(rmmMigration))
	exec(string(rmmMigration))
	timeMigration, e := os.ReadFile("../../migrations/075_service_time_entries.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(timeMigration))
	exec(string(timeMigration))
	visibilityMigration, e := os.ReadFile("../../migrations/076_documentation_visibility.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(visibilityMigration))
	exec(string(visibilityMigration))
	ticketRoleMigration, e := os.ReadFile("../../migrations/077_ticket_manager_role.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(ticketRoleMigration))
	exec(string(ticketRoleMigration))
	slaMigration, e := os.ReadFile("../../migrations/083_service_desk_sla.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(slaMigration))
	exec(string(slaMigration))
	linksMigration, e := os.ReadFile("../../migrations/084_service_desk_links.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(linksMigration))
	exec(string(linksMigration))
	assignMigration, e := os.ReadFile("../../migrations/085_service_desk_assignment.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(assignMigration))
	exec(string(assignMigration))
	watchMigration, e := os.ReadFile("../../migrations/086_service_desk_watchers_csat.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(watchMigration))
	exec(string(watchMigration))
	for _, file := range []string{"049_rustdesk.sql", "087_service_desk_rustdesk.sql", "088_service_desk_macros.sql", "089_service_desk_recurring.sql", "090_rustdesk_sync.sql", "092_service_desk_closed_at.sql", "093_remote_consent.sql", "101_documentation_audience.sql", "067_service_portal_screenshots.sql", "102_service_attachments.sql", "103_service_attachment_s3.sql", "104_service_ticket_plus.sql", "105_ai_provider_hetzner.sql", "107_ticket_ai.sql", "108_documentation_video.sql", "109_device_message_permission.sql", "114_portal_users.sql", "115_avatars.sql", "116_portal_photo_source.sql", "122_asset_notes.sql", "123_asset_credentials.sql", "124_portal_tags.sql", "136_service_mail_sender_verification.sql", "072_automation_flows.sql", "141_agent_sensors.sql", "153_ticket_collaboration.sql", "154_team_integration.sql"} {
		m, e := os.ReadFile("../../migrations/" + file)
		if e != nil {
			t.Fatal(e)
		}
		exec(string(m))
		exec(string(m))
	}
	var ticketRole accounts.Role
	if e := tx.Where("name=?", "Ticketverwaltung").Take(&ticketRole).Error; e != nil {
		t.Fatal(e)
	}
	if !ticketRole.CanManageTickets || ticketRole.CanManageSites || ticketRole.CanListAgents || ticketRole.CanManageAutotasks || ticketRole.IsSuperuser {
		t.Fatalf("ticket role grants unexpected access: %+v", ticketRole)
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Test',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Visible',1,false,'{}'),(2,'Hidden',1,false,'{}')`)
	var ticketManagerID int64
	if e := tx.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
		VALUES ('',false,'ticket-manager','','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?) RETURNING id`, ticketRole.ID).Scan(&ticketManagerID).Error; e != nil {
		t.Fatal(e)
	}
	role := accounts.Role{Name: "Service desk", CanManageSites: true, CanListSites: true}
	if e := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; e != nil {
		t.Fatal(e)
	}
	exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)`, role.ID)
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	agent := int64(1)
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{Username: "tester", IsSuperuser: true}}
		switch c.Get("Authorization") {
		case "limited":
			p.User.IsSuperuser = false
			p.Role = &role
		case "readonly":
			p.User.IsSuperuser = false
			p.Role = &accounts.Role{CanListSites: true}
		case "ticket-manager":
			p.User.IsSuperuser = false
			p.User.ID = ticketManagerID
			p.Role = &ticketRole
		case "installer":
			p.User.IsInstallerUser = true
		case "agent":
			p.User.AgentID = &agent
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/desk/portal-articles/", serviceReadPermission, s.portalArticleCustomer)
	app.Put("/desk/portal-articles/", inventoryWritePermission, s.portalArticleCustomerSwitch)
	app.Post("/desk/portal-articles/targets/", inventoryWritePermission, s.portalArticleTarget)
	base := "/desk/:kind/"
	app.Get(base, serviceRecordReadPermission, s.serviceList)
	app.Post(base, serviceRecordWritePermission, s.serviceSave)
	app.Get(base+":pk/", serviceRecordReadPermission, s.serviceDetail)
	app.Put(base+":pk/", serviceRecordWritePermission, s.serviceSave)
	app.Post(base+":pk/comments/", serviceRecordWritePermission, s.serviceAddComment)
	app.Get(base+":pk/time-entries/", serviceRecordReadPermission, s.serviceTimeList)
	app.Post(base+":pk/time-entries/", serviceRecordWritePermission, s.serviceTimeCreate)
	app.Put(base+":pk/time-entries/:entry/", serviceRecordWritePermission, s.serviceTimeUpdate)
	app.Delete(base+":pk/time-entries/:entry/", serviceRecordWritePermission, s.serviceTimeDelete)
	app.Get(base+":pk/revisions/", serviceReadPermission, s.serviceArticleRevisions)
	app.Get("/desk/tickets/:pk/links/", ticketReadPermission, s.serviceLinks)
	app.Post("/desk/tickets/:pk/links/", ticketWritePermission, s.serviceLinkCreate)
	app.Post("/desk/tickets/:pk/merge/", ticketWritePermission, s.serviceMerge)
	app.Put("/desk/assignment-rules/", serviceDeskAdminPermission, s.serviceAssignmentRules)
	app.Post("/desk/assignment-rules/test/", serviceDeskAdminPermission, s.serviceAssignmentTest)
	app.Get(base+":pk/revisions/:revision/", serviceReadPermission, s.serviceArticleRevision)
	call := func(method, path, body, actor string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", actor)
		res, e := app.Test(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): %d expected %d: %s", method, path, actor, res.StatusCode, want, data)
		}
		return data
	}
	body := `{"site_id":1,"title":"Printer offline","body":"Restart cable","status":"open","priority":"high"}`
	call("POST", "/desk/tickets/", strings.Replace(body, `"site_id":1`, `"site_id":1,"agent_id":999999`, 1), "admin", 400)
	call("GET", "/desk/tickets/?page=0", "", "limited", 400)
	call("GET", "/desk/unknown/", "", "limited", 404)
	exec(`INSERT INTO go_service_sla_policy(client_id,priority,response_minutes,resolution_minutes) VALUES(NULL,'high',60,240),(1,'high',30,120)`)
	var saved serviceRecord
	json.Unmarshal(call("POST", "/desk/tickets/", body, "limited", 201), &saved)
	if saved.ID == 0 || saved.Version != 1 {
		t.Fatal(saved)
	}
	if saved.ResponseDueAt == nil || saved.ResponseDueAt.Sub(saved.CreatedAt) != 30*time.Minute || saved.SLA == nil || saved.SLA.State != "ok" || saved.SLA.Target != "response" {
		t.Fatalf("client SLA override not applied: %+v %+v", saved.ResponseDueAt, saved.SLA)
	}
	path := fmt.Sprintf("/desk/tickets/%d/", saved.ID)
	exec("SAVEPOINT ticket_device_scope")
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
		VALUES(21,'ticket-device-21','Device',1,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'','')`)
	exec("UPDATE go_service_record SET agent_id=21 WHERE id=?", saved.ID)
	deviceID := int64(21)
	withDevice := saved
	withDevice.AgentID = &deviceID
	withDevice.ExpectedVersion = saved.Version
	devicePayload, _ := json.Marshal(withDevice)
	call("PUT", path, string(devicePayload), "ticket-manager", 200)
	withDevice.AgentID = nil
	withDevice.ExpectedVersion++
	devicePayload, _ = json.Marshal(withDevice)
	call("PUT", path, string(devicePayload), "ticket-manager", 403)
	exec("ROLLBACK TO SAVEPOINT ticket_device_scope")
	hidden := strings.Replace(body, `"site_id":1`, `"site_id":2`, 1)
	call("POST", "/desk/tickets/", hidden, "limited", 404)
	var secret serviceRecord
	json.Unmarshal(call("POST", "/desk/tickets/", hidden, "admin", 201), &secret)
	hiddenPath := fmt.Sprintf("/desk/tickets/%d/", secret.ID)
	call("GET", hiddenPath, "", "limited", 404)
	call("PUT", hiddenPath, hidden, "limited", 404)
	call("POST", hiddenPath+"comments/", `{"body":"hidden"}`, "limited", 404)
	list := call("GET", "/desk/tickets/?search=Printer", "", "limited", 200)
	var result struct {
		Results []serviceRecord `json:"results"`
	}
	json.Unmarshal(list, &result)
	if len(result.Results) != 1 {
		t.Fatalf("scope: %s", list)
	}
	call("POST", path+"comments/", `{"body":"Checked the cable"}`, "limited", 201)
	call("POST", path+"comments/", `{"body":"Premature public note","public":true}`, "limited", 409)
	saved.ExpectedVersion = 1
	saved.Status = "progress"
	payload, _ := json.Marshal(saved)
	call("PUT", path, string(payload), "limited", 409)
	saved.ExpectedVersion = 2
	saved.PortalVisible = true
	payload, _ = json.Marshal(saved)
	call("PUT", path, string(payload), "limited", 200)
	detail := call("GET", path, "", "limited", 200)
	if !strings.Contains(string(detail), "Checked the cable") || !strings.Contains(string(detail), `"version":3`) {
		t.Fatalf("detail: %s", detail)
	}
	var internal struct {
		Comments []serviceComment `json:"comments"`
	}
	if e := json.Unmarshal(detail, &internal); e != nil || len(internal.Comments) != 1 || internal.Comments[0].Public {
		t.Fatalf("comment must default to internal: %s", detail)
	}
	public := call("POST", path+"comments/", `{"body":"Customer reply","public":true}`, "limited", 201)
	var reply serviceComment
	if e := json.Unmarshal(public, &reply); e != nil || !reply.Public {
		t.Fatalf("explicit public reply not saved: %s", public)
	}
	detail = call("GET", path, "", "limited", 200)
	if e := json.Unmarshal(detail, &internal); e != nil || len(internal.Comments) != 2 || !internal.Comments[0].Public || internal.Comments[1].Public {
		t.Fatalf("comment visibility not preserved: %s", detail)
	}
	var sla struct {
		First, Paused *time.Time
		Sent          string
	}
	exec("UPDATE go_service_record SET status='waiting' WHERE id=?", saved.ID)
	if e := tx.Raw("SELECT first_response_at AS first,sla_paused_at AS paused FROM go_service_record WHERE id=?", saved.ID).Scan(&sla).Error; e != nil || sla.First == nil || sla.Paused == nil {
		t.Fatalf("first response or pause not recorded: %+v %v", sla, e)
	}
	exec("UPDATE go_service_record SET status='open' WHERE id=?", saved.ID)
	exec("UPDATE go_service_record SET resolution_due_at=now()-interval '1 minute' WHERE id=?", saved.ID)
	breached := call("GET", "/desk/tickets/?view=sla_breached", "", "limited", 200)
	if !strings.Contains(string(breached), `"sla_breached":1`) || !strings.Contains(string(breached), `"state":"breached"`) {
		t.Fatalf("SLA view: %s", breached)
	}
	for range 2 {
		if e := s.EscalateServiceSLA(context.Background(), time.Now().UTC()); e != nil {
			t.Fatal(e)
		}
	}
	var escalations int64
	if e := tx.Table("go_service_comment").Where("record_id=? AND source='sla' AND NOT public", saved.ID).Count(&escalations).Error; e != nil || escalations != 1 {
		t.Fatalf("escalation comments: %d %v", escalations, e)
	}
	if e := tx.Raw("SELECT array_to_string(sla_escalations,' ') AS sent FROM go_service_record WHERE id=?", saved.ID).Scan(&sla).Error; e != nil || sla.Sent != "resolution_breached" {
		t.Fatalf("escalation stage not recorded: %+v %v", sla, e)
	}
	for _, actor := range []string{"readonly", "installer", "agent"} {
		call("POST", "/desk/tickets/", body, actor, 403)
		call("PUT", path, string(payload), actor, 403)
		call("POST", path+"comments/", `{"body":"no"}`, actor, 403)
	}
	for _, actor := range []string{"installer", "agent"} {
		call("GET", path, "", actor, 403)
	}
	article := strings.Replace(body, `"title":"Printer offline"`, `"title":"Handbook","category":"Network"`, 1)
	var a serviceRecord
	json.Unmarshal(call("POST", "/desk/articles/", article, "limited", 201), &a)
	call("GET", fmt.Sprintf("/desk/tickets/%d/", a.ID), "", "limited", 404)
	call("POST", fmt.Sprintf("/desk/articles/%d/comments/", a.ID), `{"body":"no"}`, "limited", 405)
	call("GET", "/desk/articles/?search=cable&category=Network", "", "limited", 200)
	var count int64
	if e := tx.Table("logs_auditlog").Where("object_type=?", "service_desk").Count(&count).Error; e != nil {
		t.Fatal(e)
	}
	if count != 7 { // includes the SLA escalation
		t.Fatalf("audit entries: %d", count)
	}
	// Facets must never reveal categories from a site outside the caller's role,
	// and must cover the full result set rather than just its first page.
	exec(`INSERT INTO go_service_record(kind,site_id,title,body,category,author,status,priority) VALUES('articles',2,'Hidden article','Private body','Secret category','tester','open','normal')`)
	exec(`INSERT INTO go_service_record(kind,site_id,title,body,category,author,status,priority) SELECT 'articles',1,'Article ' || n,'Article preview ' || n,CASE WHEN n=55 THEN '' ELSE 'Guides' END,'tester','open','normal' FROM generate_series(1,55) n`)
	var articleList struct {
		Results    []serviceRecord `json:"results"`
		HasMore    bool            `json:"has_more"`
		Categories []struct {
			Name  string `json:"name"`
			Count int64  `json:"count"`
		} `json:"categories"`
	}
	if err := json.Unmarshal(call("GET", "/desk/articles/?sort=title", "", "limited", 200), &articleList); err != nil {
		t.Fatal(err)
	}
	if len(articleList.Results) != 50 || !articleList.HasMore || len(articleList.Categories) != 3 {
		t.Fatalf("article pagination/facets: %+v", articleList)
	}
	var facetTotal int64
	for _, c := range articleList.Categories {
		facetTotal += c.Count
		if c.Name == "Secret category" {
			t.Fatal("hidden article facet exposed")
		}
	}
	if facetTotal != 56 || articleList.Results[0].Title != "Article 1" || articleList.Results[0].Excerpt != "Article preview 1" || articleList.Results[0].Body != "" {
		t.Fatalf("article list metadata: %+v", articleList)
	}
	if err := json.Unmarshal(call("GET", "/desk/articles/?uncategorized=true", "", "limited", 200), &articleList); err != nil {
		t.Fatal(err)
	}
	if len(articleList.Results) != 1 || articleList.Results[0].Category != "" {
		t.Fatal("uncategorized filter ignored")
	}
	if err := json.Unmarshal(call("GET", "/desk/articles/?search=preview&category=Guides&page=2&sort=oldest", "", "limited", 200), &articleList); err != nil {
		t.Fatal(err)
	}
	if len(articleList.Results) != 4 || articleList.HasMore || len(articleList.Categories) != 2 {
		t.Fatal("filtered pagination or facets incorrect")
	}
	call("GET", "/desk/articles/?sort=unsafe", "", "limited", 400)
	testArticleRevisions(t, tx, call)
	testRichArticle(t, call)
	testArticlePreview(t, s, app, call)
	testServicePortalPostgres(t, tx)
	testPortalRMMSeparationPostgres(t, tx)
	testDocumentationAudiencePostgres(t, tx, call)
	testServicePortalRegistrationPostgres(t, tx)
	testServiceWorkflowPostgres(t, tx)
	testServiceRMMContextPostgres(t, tx)
	testServiceTemplatesPostgres(t, tx)
	testServiceChannelsPostgres(t, tx)
	testServiceProvidersPostgres(t, tx)
	testServiceMediaPostgres(t, tx)
	testServiceReplyPostgres(t, tx)
	testServiceCommentHistoryPostgres(t, tx, call, path, hiddenPath, saved.ID, secret.ID)
	testServiceWorkPostgres(t, tx, call)
	testServiceTimeEntriesPostgres(t, call)
	testServiceRMMTicketsPostgres(t, tx)
	testServiceLinksPostgres(t, tx, s, call, secret.ID)
	testServiceAssignmentPostgres(t, tx, call)
	testServiceWatchPostgres(t, tx)
	testServiceCollabPostgres(t, tx)
	testServiceTeamPostgres(t, tx)
	testServiceRustDeskPostgres(t, tx)
	testServiceMacrosPostgres(t, tx)
	testServiceBulkPostgres(t, tx)
	testServiceReportsPostgres(t, tx)
	testServiceTicketAIPostgres(t, tx)
	var managed serviceRecord
	json.Unmarshal(call("POST", "/desk/tickets/", body, "ticket-manager", 201), &managed)
	managedPath := fmt.Sprintf("/desk/tickets/%d/", managed.ID)
	call("GET", "/desk/tickets/", "", "ticket-manager", 200)
	call("GET", managedPath, "", "ticket-manager", 200)
	assignment := fmt.Sprintf(`{"site_id":1,"title":"Printer offline","body":"Restart cable","status":"open","priority":"high","assignee_id":%d,"expected_version":1}`, ticketManagerID)
	call("PUT", managedPath, assignment, "ticket-manager", 200)
	call("GET", "/desk/articles/", "", "ticket-manager", 403)
	call("POST", "/desk/articles/", body, "ticket-manager", 403)
	// Last, because its rows shift ids that earlier tests compare as substrings.
	testDocumentationMediaPostgres(t, tx)
	testMCPArticleMediaPostgres(t, tx, role)
}

func TestIsolatedServiceDeskRoutes(t *testing.T) {
	app := NewServiceDesk(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), []string{"https://rmm.q-dt.de"})
	for _, route := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/health/", 200}, {"GET", "/service_desk/tickets/", 401}, {"POST", "/service_desk/articles/", 401}, {"POST", "/service_desk/articles/preview/", 401},
		{"GET", "/agents/", 404}, {"POST", "/agents/1/cmd/", 404}, {"GET", "/mcp/", 404},
	} {
		res, err := app.Test(httptest.NewRequest(route.method, route.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != route.status {
			t.Fatalf("%s %s: %d", route.method, route.path, res.StatusCode)
		}
	}
	req := httptest.NewRequest("OPTIONS", "/service_desk/tickets/", nil)
	req.Header.Set("Origin", "https://rmm.q-dt.de")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 || res.Header.Get("Access-Control-Allow-Origin") != "https://rmm.q-dt.de" {
		t.Fatal("CORS preflight failed")
	}
}
