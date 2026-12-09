package httpapi

import (
	"os"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

// Production created go_service_portal_client in 101 (articles_enabled) before
// 114 added ticket_visibility. Both settings share the row and must not clobber
// each other; the fixture applies 101 before 114 like production did.
func TestPortalClientArticlesAndVisibilityPostgres(t *testing.T) {
	f := newPortalUsersFixture(t)
	staff := portalStaffApp(f, &accounts.Principal{User: accounts.User{Username: "tech"}, Role: &f.role})
	// Same upsert as the documentation target handler.
	articles := func(enabled bool) {
		t.Helper()
		if err := f.tx.Exec(`INSERT INTO go_service_portal_client(client_id,articles_enabled,updated_at) VALUES(?,?,?)
			ON CONFLICT (client_id) DO UPDATE SET articles_enabled=EXCLUDED.articles_enabled, updated_at=EXCLUDED.updated_at`, 1, enabled, time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantArticles bool, wantVisibility string) {
		t.Helper()
		got, err := portalArticlesEnabled(f.tx, 1)
		if err != nil || got != wantArticles {
			t.Fatalf("articles %v %v, want %v", got, err, wantArticles)
		}
		var visibility string
		if err := f.tx.Raw(`SELECT ticket_visibility FROM go_service_portal_client WHERE client_id=1`).Scan(&visibility).Error; err != nil || visibility != wantVisibility {
			t.Fatalf("visibility %q %v, want %q", visibility, err, wantVisibility)
		}
	}
	articles(false)
	check(false, "company")
	portalUsersCall(t, staff, "PUT", "/clients/1/", `{"ticket_visibility":"own"}`, 200)
	check(false, "own")
	articles(true)
	check(true, "own")
	if err := f.tx.Exec(`UPDATE go_service_portal_client SET ticket_visibility='all' WHERE client_id=1`).Error; err == nil {
		t.Fatal("visibility CHECK constraint missing")
	}
}

// Running 114 again (upgrade-database reapplies every migration) keeps both columns.
func TestPortalUsersMigrationIdempotentPostgres(t *testing.T) {
	f := newPortalUsersFixture(t)
	if err := f.tx.Exec(`INSERT INTO go_service_portal_client(client_id,articles_enabled,ticket_visibility) VALUES(1,false,'site')`).Error; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"101_documentation_audience.sql", "114_portal_users.sql"} {
		m, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.tx.Exec(string(m)).Error; err != nil {
			t.Fatal(name, err)
		}
	}
	var row struct {
		ArticlesEnabled  bool
		TicketVisibility string
	}
	if err := f.tx.Raw(`SELECT articles_enabled, ticket_visibility FROM go_service_portal_client WHERE client_id=1`).Scan(&row).Error; err != nil || row.ArticlesEnabled || row.TicketVisibility != "site" {
		t.Fatalf("%+v %v", row, err)
	}
}
