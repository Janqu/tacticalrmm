package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestServiceTemplateValidation(t *testing.T) {
	r := serviceRecord{Kind: "templates", SiteID: 1, Title: "Antwort", Body: "Text", Status: "open", Priority: "urgent", PortalVisible: true, TemplatePublic: true}
	if err := validateServiceRecord(&r); err != nil {
		t.Fatal(err)
	}
	if r.PortalVisible || r.Priority != "normal" || !r.TemplatePublic {
		t.Fatalf("template flags: %+v", r)
	}
	r.Body = strings.Repeat("a", 10001)
	if validateServiceRecord(&r) == nil {
		t.Fatal("oversized reply template accepted")
	}
	r.Kind = "tickets"
	r.Body = "Text"
	r.TemplatePublic = true
	if err := validateServiceRecord(&r); err != nil || r.TemplatePublic {
		t.Fatal("template mode must not be assignable on a ticket")
	}
}
func testServiceTemplatesPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	role := accounts.Role{Name: "Templates scope", CanManageSites: true, CanListSites: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,31)`, role.ID).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{Username: "template tester", IsSuperuser: true}}
		switch c.Get("Authorization") {
		case "limited":
			p.User.IsSuperuser = false
			p.Role = &role
		case "readonly":
			p.User.IsSuperuser = false
			r := role
			r.CanManageSites = false
			p.Role = &r
		case "installer":
			p.User.IsInstallerUser = true
		case "agent":
			id := int64(1)
			p.User.AgentID = &id
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/desk/:kind/", serviceReadPermission, s.serviceList)
	app.Get("/desk/:kind/:pk/", serviceReadPermission, s.serviceDetail)
	app.Post("/desk/:kind/", inventoryWritePermission, s.serviceSave)
	app.Put("/desk/:kind/:pk/", inventoryWritePermission, s.serviceSave)
	app.Post("/desk/:kind/:pk/comments/", inventoryWritePermission, s.serviceAddComment)
	call := func(method, path, body, actor string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", actor)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): %d want %d: %s", method, path, actor, res.StatusCode, want, b)
		}
		return b
	}
	create := func(site int, public bool) serviceRecord {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"site_id": site, "title": "template-fixture Antwort", "body": "Bestätigung – wir kümmern uns.", "status": "open", "priority": "urgent", "template_public": public, "portal_visible": true, "requester_id": 999999})
		var r serviceRecord
		json.Unmarshal(call("POST", "/desk/templates/", string(body), "admin", 201), &r)
		return r
	}
	internal := create(31, false)
	public := create(31, true)
	hidden := create(32, true)
	if public.PortalVisible || public.RequesterID != nil || public.AgentID != nil || public.Priority != "normal" || !public.TemplatePublic {
		t.Fatalf("record: %+v", public)
	}
	for _, test := range []struct {
		query string
		want  int
	}{{"", 2}, {"&mode=public", 1}, {"&mode=internal", 1}, {"&site=32", 0}} {
		b := call("GET", "/desk/templates/?search=template-fixture"+test.query, "", "limited", 200)
		var list struct {
			Results []serviceRecord `json:"results"`
		}
		json.Unmarshal(b, &list)
		if len(list.Results) != test.want {
			t.Fatalf("list %s: %s", test.query, b)
		}
	}
	call("GET", "/desk/templates/?mode=bad", "", "limited", 400)
	path := fmt.Sprintf("/desk/templates/%d/", public.ID)
	raw := call("GET", path, "", "readonly", 200)
	if !strings.Contains(string(raw), "kümmern") {
		t.Fatalf("preview: %s", raw)
	}
	call("GET", fmt.Sprintf("/desk/templates/%d/", hidden.ID), "", "limited", 404)
	call("GET", fmt.Sprintf("/desk/tickets/%d/", public.ID), "", "admin", 404)
	call("GET", fmt.Sprintf("/desk/articles/%d/", public.ID), "", "admin", 404)
	call("POST", path+"comments/", `{"body":"no"}`, "limited", 405)
	public.Body = "Überarbeitete Vorlage"
	public.ExpectedVersion = public.Version
	payload, _ := json.Marshal(public)
	call("PUT", path, string(payload), "limited", 403) // shared templates are admin-managed
	call("PUT", path, string(payload), "admin", 200)
	call("PUT", path, string(payload), "admin", 409)
	public.ExpectedVersion = 2
	public.SiteID = 32
	payload, _ = json.Marshal(public)
	call("PUT", path, string(payload), "admin", 400)
	for _, actor := range []string{"readonly", "installer", "agent"} {
		call("POST", "/desk/templates/", string(payload), actor, 403)
		call("PUT", path, string(payload), actor, 403)
	}
	for _, actor := range []string{"installer", "agent"} {
		call("GET", path, "", actor, 403)
	}
	migration, err := os.ReadFile("../../migrations/060_service_desk_templates.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	var persisted serviceRecord
	if err := tx.Table("go_service_record").First(&persisted, internal.ID).Error; err != nil || persisted.Body != internal.Body {
		t.Fatalf("repeat migration lost template: %v", err)
	}
	var outgoing int64
	if err := tx.Table("go_service_outbound").Where("record_id IN ?", []int64{internal.ID, public.ID, hidden.ID}).Count(&outgoing).Error; err != nil || outgoing != 0 {
		t.Fatal("templates must not queue customer messages")
	}
}
