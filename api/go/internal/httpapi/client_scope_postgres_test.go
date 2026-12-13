package httpapi

import (
	"errors"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
	"gorm.io/gorm"
)

// clientScopeDB holds client 1 (sites 10, 11) and a foreign client 2 (site 20).
// Role 7 may only see site 10, role 8 only client 1.
func clientScopeDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := accountSecurityDB(t)
	for _, sql := range []string{
		"CREATE TABLE clients_client (id bigint, name text)",
		"CREATE TABLE clients_site (id bigint, client_id bigint, name text)",
		"CREATE TABLE accounts_role_can_view_clients (role_id bigint, client_id bigint)",
		"CREATE TABLE accounts_role_can_view_sites (role_id bigint, site_id bigint)",
		"INSERT INTO clients_client VALUES (1,'own'),(2,'foreign')",
		"INSERT INTO clients_site VALUES (10,1,'own-a'),(11,1,'own-b'),(20,2,'foreign')",
		"INSERT INTO accounts_role_can_view_sites VALUES (7,10)",
		"INSERT INTO accounts_role_can_view_clients VALUES (8,1)",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestSiteOnlyRoleCannotWriteForeignClientPostgres(t *testing.T) {
	db := clientScopeDB(t)
	s := securityServer(db)
	siteOnly := &accounts.Principal{Role: &accounts.Role{ID: 7, CanManageClients: true, CanManageSites: true}}
	clientRole := &accounts.Principal{Role: &accounts.Role{ID: 8, CanManageClients: true, CanManageSites: true}}
	var current *accounts.Principal
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", current); return c.Next() })
	ok := func(c fiber.Ctx) error { return c.SendStatus(200) }
	app.Put("/clients/:pk/", s.requireOnObject(false), ok)
	app.Delete("/clients/:pk/", s.requireOnObject(false), ok)
	app.Delete("/clients/sites/:pk/", s.requireOnObject(true), ok)
	for _, step := range []struct {
		name, method, path string
		p                  *accounts.Principal
		status             int
	}{
		{"site-only deletes foreign client and moves agents into own site", "DELETE", "/clients/2/?move_to_site=10", siteOnly, 403},
		{"site-only changes policy of foreign client", "PUT", "/clients/2/", siteOnly, 403},
		{"site-only changes policy of own parent client", "PUT", "/clients/1/", siteOnly, 403},
		{"site-only deletes sibling site", "DELETE", "/clients/sites/11/", siteOnly, 403},
		{"site-only deletes own site", "DELETE", "/clients/sites/10/", siteOnly, 200},
		{"client role edits own client", "PUT", "/clients/1/", clientRole, 200},
		{"client role edits foreign client", "PUT", "/clients/2/", clientRole, 403},
	} {
		t.Run(step.name, func(t *testing.T) {
			current = step.p
			securityCall(t, app, step.method, step.path, "", "", nil, step.status)
		})
	}
	// moveAgents checks the target site too: client role 8 may not move into site 20.
	if err := hasPermOnObject(db, fakeCtx(t, app, clientRole), true, 20); err == nil {
		t.Fatal("client role may move agents into a foreign site")
	}
}

func TestSiteOnlyRoleClientDetailScopePostgres(t *testing.T) {
	db := clientScopeDB(t)
	siteOnly := &accounts.Principal{Role: &accounts.Role{ID: 7}}
	for id, want := range map[int64]int64{1: 1, 2: 0} {
		var n int64
		if err := clientSiteScopeForPrincipal(db.Table("clients_client x"), siteOnly, true, true).Where("x.id = ?", id).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Errorf("client %d visible=%d, want %d", id, n, want)
		}
	}
}

// fakeCtx returns a request context carrying p for direct permission helpers.
func fakeCtx(t *testing.T, app *fiber.App, p *accounts.Principal) fiber.Ctx {
	t.Helper()
	c := app.AcquireCtx(&fasthttp.RequestCtx{})
	t.Cleanup(func() { app.ReleaseCtx(c) })
	c.Locals("principal", p)
	return c
}

func TestDeleteRefusedWhenRoleScopeWouldEmptyPostgres(t *testing.T) {
	db := clientScopeDB(t)
	for _, role := range []accounts.Role{{ID: 7, Name: "site-only"}, {ID: 8, Name: "client-only"}, {ID: 9, Name: "two-clients"}} {
		if err := db.Create(&role).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("INSERT INTO accounts_role_can_view_sites VALUES (9,10),(9,20)").Error; err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		site  bool
		id    int64
		roles string
	}{
		{true, 10, "site-only"},
		{true, 11, ""},
		{false, 1, "client-only, site-only"},
		{false, 2, ""},
	} {
		err := refuseEmptiedRoleScopes(db, step.site, step.id)
		var fe *fiber.Error
		switch {
		case step.roles == "" && err != nil:
			t.Errorf("%v %d refused: %v", step.site, step.id, err)
		case step.roles != "" && (!errors.As(err, &fe) || fe.Code != 409 || !strings.Contains(fe.Message, step.roles+".")):
			t.Errorf("%v %d: got %v, want 409 naming %s", step.site, step.id, err, step.roles)
		}
	}
}
