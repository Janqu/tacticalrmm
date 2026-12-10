package httpapi

import (
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestAgentTagPortalPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	// The real route order, strict like production: "tags" must not reach agentDetail.
	f.app = fiber.New(fiber.Config{ErrorHandler: f.s.handleError, StrictRouting: true})
	f.s.registerAgentReads(f.app)
	f.s.registerAgentWrites(f.app)
	f.exec(`UPDATE agents_agent SET tags='{Buero,Intern}' WHERE id=21`)
	f.exec(`UPDATE agents_agent SET tags='{Buero}' WHERE id=23`)
	f.exec(`UPDATE agents_agent SET tags='{buero,Fremd}' WHERE id=22`) // site 12, outside the scoped roles
	roleID := int64(8)
	for _, row := range []any{
		&accounts.Role{ID: roleID, Name: "Lister", CanListAgents: true},
		&accounts.User{ID: 11, Username: "lister", RoleID: &roleID, IsActive: true},
		&accounts.APIKey{ID: 3, Name: "lister", UserID: 11, Key: accounts.HashAPIKey("lister-key")},
	} {
		if err := f.tx.Omit("CanSendDeviceMessages", "CanViewCustomerPrivateNotes", "CanViewDeviceCredentials").Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.exec(`INSERT INTO accounts_role_can_view_sites (role_id, site_id) VALUES (8, 11)`)

	if got := f.call("GET", "/agents/tags/", "admin-key", "", 200); got != `[{"tag":"Buero","agents":3,"portal_visible":false},{"tag":"Fremd","agents":1,"portal_visible":false},{"tag":"Intern","agents":1,"portal_visible":false}]` {
		t.Fatalf("admin tags: %s", got)
	}
	if got := f.call("GET", "/agents/tags/", "lister-key", "", 200); got != `[{"tag":"Buero","agents":2,"portal_visible":false},{"tag":"Intern","agents":1,"portal_visible":false}]` {
		t.Fatalf("scoped tags: %s", got)
	}
	f.call("GET", "/agents/tags/", "scoped-key", "", 403) // can_edit_agent alone does not list

	put := func(key, body string, want int) string {
		t.Helper()
		return f.call("PUT", "/agents/tags/portal/", key, body, want)
	}
	put("lister-key", `{"tag":"Buero","visible":true}`, 403)
	put("scoped-key", `{"tag":"Fremd","visible":true}`, 404) // only on an agent outside the scope
	put("scoped-key", `{"tag":"Buero"}`, 400)
	put("scoped-key", `{"tag":"Bu\u0000ero","visible":true}`, 400)
	put("scoped-key", `{"tag":"`+strings.Repeat("x", 41)+`","visible":true}`, 400)
	put("scoped-key", `{"tag":" ","visible":true}`, 400)
	if n := f.count("go_portal_tag", "TRUE"); n != 0 {
		t.Fatalf("rejected writes stored %d rows", n)
	}
	put("scoped-key", `{"tag":" BUERO ","visible":true}`, 200)
	if n := f.count("go_portal_tag", "tag='buero' AND visible AND updated_by='scoped'"); n != 1 {
		t.Fatal("visibility not stored under the lowercased tag")
	}
	if got := f.call("GET", "/agents/tags/", "admin-key", "", 200); !strings.Contains(got, `{"tag":"Buero","agents":3,"portal_visible":true}`) {
		t.Fatalf("tags after switch: %s", got)
	}
	put("scoped-key", `{"tag":"buero","visible":false}`, 200)
	rows := f.audits()
	last := rows[len(rows)-1]
	if len(rows) != 2 || last.Action != "modify" || last.Message != "scoped set portal visibility of tag buero to hidden" ||
		decodeObject(t, last.BeforeValue)["portal_visible"] != true || decodeObject(t, last.AfterValue)["portal_visible"] != false {
		t.Fatalf("audit: %d %+v", len(rows), last)
	}
	f.call("GET", "/agents/"+writeVisible+"/", "lister-key", "", 200) // agent detail still routed
}
