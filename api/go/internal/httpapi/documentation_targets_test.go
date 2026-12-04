package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestArticleTargetValidation(t *testing.T) {
	base := serviceRecord{Kind: "articles", SiteID: 1, Title: "Guide", Body: "Useful text", Status: "open", Priority: "normal"}
	r := base
	r.PortalVisible = true
	r.PortalSiteIDs = json.RawMessage(`[ 4 ]`)
	if err := validateServiceRecord(&r); err != nil || string(r.PortalSiteIDs) != "[4]" || string(r.PortalAgentIDs) != "[]" || string(r.PortalClientIDs) != "[]" {
		t.Fatalf("site-only release: %v %s %s %s", err, r.PortalClientIDs, r.PortalSiteIDs, r.PortalAgentIDs)
	}
	for _, change := range []func(*serviceRecord){
		func(r *serviceRecord) { r.PortalAgentIDs = json.RawMessage(`[1,1]`) },
		func(r *serviceRecord) { r.PortalSiteIDs = json.RawMessage(`[0]`) },
		func(r *serviceRecord) { r.PortalAgentIDs = json.RawMessage(`{"id":1}`) },
		func(r *serviceRecord) { r.PortalSiteIDs = json.RawMessage(`[` + strings.Repeat("1,", 200) + `1]`) },
	} {
		candidate := base
		change(&candidate)
		if validateServiceRecord(&candidate) == nil {
			t.Fatalf("accepted invalid targets %s %s", candidate.PortalSiteIDs, candidate.PortalAgentIDs)
		}
	}
	ticket := serviceRecord{Kind: "tickets", SiteID: 1, Title: "T", Body: "B", Status: "open", Priority: "normal", PortalSiteIDs: json.RawMessage(`[1]`)}
	if err := validateServiceRecord(&ticket); err != nil || string(ticket.PortalSiteIDs) != "[]" {
		t.Fatalf("tickets never carry article targets: %v %s", err, ticket.PortalSiteIDs)
	}
}

type articleTestCall func(method, path, body, actor string, want int) []byte

func testDocumentationAudiencePostgres(t *testing.T, db *gorm.DB, call articleTestCall) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(10,'Audience A',false,'{}'),(11,'Audience B',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(10,'A main',10,false,'{}'),(11,'A branch',10,false,'{}'),(12,'B main',11,false,'{}')`)
	for _, agent := range [][2]int64{{30, 10}, {31, 11}, {32, 12}} {
		exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
			VALUES(?,?,?,?,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'','')`, agent[0], fmt.Sprintf("audience-%d", agent[0]), fmt.Sprintf("PC-%d", agent[0]), agent[1])
	}
	exec(`INSERT INTO software_installedsoftware(agent_id,software) VALUES(30,'[{"name":"Viewer"}]'::jsonb)`)
	exec(`INSERT INTO go_service_record(kind,site_id,title,body,body_text,author,status,priority,portal_visible,portal_client_ids,portal_site_ids,portal_agent_ids,article_software_name) VALUES
		('articles',10,'Internal A','x','x','t','open','normal',false,'[10]','[10,11]','[30]',''),
		('articles',10,'Customer A','x','x','t','open','normal',true,'[10]','[]','[]',''),
		('articles',10,'Branch only','x','x','t','open','normal',true,'[]','[11]','[]',''),
		('articles',10,'Device 30','x','x','t','open','normal',true,'[]','[]','[30]',''),
		('articles',10,'Viewer help','x','x','t','open','normal',true,'[10]','[]','[]','Viewer'),
		('articles',12,'Customer B','x','x','t','open','normal',true,'[11]','[12]','[32]','')`)
	agent := func(id int64) *int64 { return &id }
	visible := func(contact serviceContact) []string {
		t.Helper()
		var titles []string
		if err := portalArticleVisible(db, contact).Where("r.title IN ?", []string{"Internal A", "Customer A", "Branch only", "Device 30", "Viewer help", "Customer B"}).Order("r.title").Pluck("r.title", &titles).Error; err != nil {
			t.Fatal(err)
		}
		return titles
	}
	for _, tc := range []struct {
		name    string
		contact serviceContact
		want    []string
	}{
		// A contact login has no device: device targets never match, the
		// software condition looks at all devices of the customer.
		{"contact main site", serviceContact{ClientID: 10, SiteID: 10}, []string{"Customer A", "Viewer help"}},
		{"contact branch", serviceContact{ClientID: 10, SiteID: 11}, []string{"Branch only", "Customer A", "Viewer help"}},
		{"device 30", serviceContact{ClientID: 10, SiteID: 10, AgentID: agent(30)}, []string{"Customer A", "Device 30", "Viewer help"}},
		// The software condition checks the device itself in a device session.
		{"device 31", serviceContact{ClientID: 10, SiteID: 11, AgentID: agent(31)}, []string{"Branch only", "Customer A"}},
		{"other customer", serviceContact{ClientID: 11, SiteID: 12}, []string{"Customer B"}},
	} {
		if got := visible(tc.contact); !slices.Equal(got, tc.want) {
			t.Fatalf("%s: %v want %v", tc.name, got, tc.want)
		}
	}
	// The same predicate backs list, search and direct reads.
	s := &Server{DB: db}
	portal := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	device := serviceContact{ClientID: 10, SiteID: 11, AgentID: agent(31)}
	portal.Use(func(c fiber.Ctx) error { c.Locals("service_contact", device); return c.Next() })
	portal.Get("/articles/", s.portalArticleList)
	portal.Get("/articles/:pk/", s.portalArticleDetail)
	get := func(path string, want int) string {
		t.Helper()
		res, err := portal.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s: %d want %d: %s", path, res.StatusCode, want, data)
		}
		return string(data)
	}
	id := func(title string) int64 {
		t.Helper()
		var value int64
		if err := db.Table("go_service_record").Where("title=?", title).Pluck("id", &value).Error; err != nil {
			t.Fatal(err)
		}
		return value
	}
	if list := get("/articles/?search=device", 200); strings.Contains(list, "Device 30") {
		t.Fatalf("other device's article listed: %s", list)
	}
	get(fmt.Sprintf("/articles/%d/", id("Device 30")), 404)
	get(fmt.Sprintf("/articles/%d/", id("Branch only")), 200)
	get(fmt.Sprintf("/articles/%d/", id("Internal A")), 404)

	// Switching the customer off hides everything for that customer only.
	exec(`INSERT INTO go_service_portal_client(client_id,articles_enabled) VALUES(10,false)`)
	if got := visible(serviceContact{ClientID: 10, SiteID: 10, AgentID: agent(30)}); len(got) != 0 {
		t.Fatalf("switched-off customer still sees %v", got)
	}
	get(fmt.Sprintf("/articles/%d/", id("Branch only")), 404)
	if got := visible(serviceContact{ClientID: 11, SiteID: 12}); !slices.Equal(got, []string{"Customer B"}) {
		t.Fatalf("other customer affected: %v", got)
	}
	if on, err := portalArticlesEnabled(db, 10); err != nil || on {
		t.Fatalf("switch not reported: %v %v", on, err)
	}
	exec(`DELETE FROM go_service_portal_client WHERE client_id=10`)

	// Editor: the "limited" role manages site 1 only; client 1 also has site 2.
	article := func(extra string) string {
		return `{"site_id":1,"title":"Audience","body":"Text","status":"open","priority":"normal"` + extra + `}`
	}
	call("POST", "/desk/articles/", article(`,"portal_visible":true,"portal_client_ids":[1]`), "limited", 403)
	call("POST", "/desk/articles/", article(`,"portal_visible":true,"portal_site_ids":[2]`), "limited", 403)
	call("POST", "/desk/articles/", article(`,"portal_visible":true,"portal_agent_ids":[30]`), "limited", 403)
	call("POST", "/desk/articles/", article(`,"portal_visible":true`), "limited", 400)
	var own serviceRecord
	json.Unmarshal(call("POST", "/desk/articles/", article(`,"portal_visible":true,"portal_site_ids":[1]`), "limited", 201), &own)
	var shared serviceRecord
	json.Unmarshal(call("POST", "/desk/articles/", article(`,"portal_visible":true,"portal_client_ids":[1,11],"portal_agent_ids":[32]`), "admin", 201), &shared)
	if detail := string(call("GET", fmt.Sprintf("/desk/articles/%d/", shared.ID), "", "admin", 200)); !strings.Contains(detail, `"portal_agents":[{"id":32,"hostname":"PC-32","site_id":12}]`) {
		t.Fatalf("device names missing: %s", detail)
	}
	if detail := string(call("GET", fmt.Sprintf("/desk/articles/%d/", shared.ID), "", "limited", 200)); !strings.Contains(detail, `"portal_agents":[]`) {
		t.Fatalf("device names leaked: %s", detail)
	}
	// Unchanged out-of-scope releases survive an edit by a site-scoped user;
	// changing them is refused. Older clients that omit the new arrays keep them.
	call("PUT", fmt.Sprintf("/desk/articles/%d/", shared.ID), article(`,"title":"Edited","portal_visible":true,"portal_client_ids":[1,11],"expected_version":1`), "limited", 200)
	call("PUT", fmt.Sprintf("/desk/articles/%d/", shared.ID), article(`,"portal_visible":true,"portal_client_ids":[1],"expected_version":2`), "limited", 403)
	var stored serviceRecord
	if err := db.Table("go_service_record").Where("id=?", shared.ID).Take(&stored).Error; err != nil || string(stored.PortalAgentIDs) != "[32]" || stored.Version != 2 {
		t.Fatalf("legacy update lost device targets: %s v%d %v", stored.PortalAgentIDs, stored.Version, err)
	}
	if list := string(call("GET", "/desk/articles/?audience=public&search=Audience", "", "limited", 200)); !strings.Contains(list, fmt.Sprintf(`"id":%d,`, own.ID)) || !strings.Contains(list, `"portal_site_ids":[1]`) {
		t.Fatalf("public filter: %s", list)
	}
	if list := string(call("GET", "/desk/articles/?audience=internal&search=Audience", "", "limited", 200)); strings.Contains(list, fmt.Sprintf(`"id":%d,`, own.ID)) {
		t.Fatalf("internal filter: %s", list)
	}
	call("GET", "/desk/articles/?audience=everyone", "", "limited", 400)

	// Customer view: same data, scoped to the caller's sites.
	var view struct {
		ArticlesEnabled bool `json:"articles_enabled"`
		CanManageClient bool `json:"can_manage_client"`
		Sites           []struct{ ID int64 }
		Articles        []struct {
			ID      int64
			Client  bool
			Sites   []int64
			Devices []struct{ ID int64 }
		}
	}
	json.Unmarshal(call("GET", "/desk/portal-articles/?client=1", "", "limited", 200), &view)
	if !view.ArticlesEnabled || view.CanManageClient || len(view.Sites) != 1 || view.Sites[0].ID != 1 {
		t.Fatalf("limited customer view: %+v", view)
	}
	found := map[int64]bool{}
	for _, a := range view.Articles {
		found[a.ID] = true
		if a.ID == own.ID && (a.Client || !slices.Equal(a.Sites, []int64{1})) {
			t.Fatalf("site release shown wrong: %+v", a)
		}
	}
	if !found[own.ID] || !found[shared.ID] {
		t.Fatalf("customer view misses articles: %+v", view.Articles)
	}
	call("GET", "/desk/portal-articles/?client=11", "", "limited", 404)
	json.Unmarshal(call("GET", "/desk/portal-articles/?client=11", "", "admin", 200), &view)
	if !view.CanManageClient || len(view.Articles) == 0 {
		t.Fatalf("admin customer view: %+v", view)
	}
	for _, a := range view.Articles {
		if a.ID == shared.ID && (!a.Client || len(a.Devices) != 1 || a.Devices[0].ID != 32) {
			t.Fatalf("customer/device release shown wrong: %+v", a)
		}
	}
	// Switch and target changes use the same scope rules as the editor.
	call("PUT", "/desk/portal-articles/?client=1", `{"articles_enabled":false}`, "limited", 403)
	call("PUT", "/desk/portal-articles/?client=11", `{}`, "admin", 400)
	call("PUT", "/desk/portal-articles/?client=11", `{"articles_enabled":false}`, "admin", 200)
	if on, _ := portalArticlesEnabled(db, 11); on {
		t.Fatal("switch not stored")
	}
	call("PUT", "/desk/portal-articles/?client=11", `{"articles_enabled":true}`, "admin", 200)
	target := func(kind string, targetID int64, released bool, actor string, want int) {
		t.Helper()
		call("POST", "/desk/portal-articles/targets/", fmt.Sprintf(`{"article_id":%d,"kind":%q,"id":%d,"released":%t}`, own.ID, kind, targetID, released), actor, want)
	}
	target("site", 2, true, "limited", 403)
	target("client", 1, true, "limited", 403)
	target("site", 1, false, "limited", 409) // last target of a public article
	target("site", 10, true, "admin", 200)
	target("site", 10, true, "admin", 200) // idempotent
	target("site", 1, false, "limited", 200)
	target("site", 10, false, "limited", 403) // outside the caller's sites
	stored = serviceRecord{}
	if err := db.Table("go_service_record").Where("id=?", own.ID).Take(&stored).Error; err != nil || string(stored.PortalSiteIDs) != "[10]" || stored.Version != 3 {
		t.Fatalf("target change: %s v%d %v", stored.PortalSiteIDs, stored.Version, err)
	}
	// A stale editor copy can no longer overwrite the customer-side change.
	call("PUT", fmt.Sprintf("/desk/articles/%d/", own.ID), article(`,"portal_visible":true,"portal_site_ids":[1],"expected_version":1`), "admin", 409)
	call("POST", "/desk/portal-articles/targets/", fmt.Sprintf(`{"article_id":%d,"kind":"site","id":1,"released":true}`, id("Customer B")), "limited", 404)
}
