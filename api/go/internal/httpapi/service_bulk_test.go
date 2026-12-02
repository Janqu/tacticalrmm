package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Runs after the portal fixtures: client 1 (sites 1, 2) and client 2 (site 3) exist.
func testServiceBulkPostgres(t *testing.T, tx *gorm.DB) {
	t.Helper()
	scalar := func(query string, args ...any) (out string) {
		t.Helper()
		if err := tx.Raw(query, args...).Scan(&out).Error; err != nil {
			t.Fatal(err)
		}
		return out
	}
	users := map[string]*accounts.Principal{}
	for _, u := range []struct {
		name string
		bulk bool
	}{{"bulk-yes", true}, {"bulk-no", false}} {
		role := accounts.Role{Name: u.name, CanManageTickets: true, CanListSites: true, CanRunBulk: u.bulk}
		if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
			t.Fatal(err)
		}
		for _, site := range []int{1, 2} {
			if err := tx.Exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,?)`, role.ID, site).Error; err != nil {
				t.Fatal(err)
			}
		}
		var id int64
		if err := tx.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
		VALUES ('',false,?,'','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?) RETURNING id`, u.name, role.ID).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		users[u.name] = &accounts.Principal{User: accounts.User{ID: id, Username: u.name, RoleID: &role.ID}, Role: &role}
	}
	ticket := func(site int, title string) (id int64) {
		t.Helper()
		if err := tx.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,version) VALUES('tickets',?,?,'Body','open','normal','test',1) RETURNING id`, site, title).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b, hidden, merged := ticket(1, "Bulk A"), ticket(2, "Bulk B"), ticket(3, "Bulk hidden"), ticket(2, "Bulk merged")
	if err := tx.Exec("UPDATE go_service_record SET merged_into_id=? WHERE id=?", a, merged).Error; err != nil {
		t.Fatal(err)
	}

	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", users[c.Get("X-User")])
		return c.Next()
	})
	app.Post("/bulk/", ticketWritePermission, require("can_run_bulk"), s.serviceBulk)
	call := func(body, user string, want int) []serviceBulkResult {
		t.Helper()
		req := httptest.NewRequest("POST", "/bulk/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("bulk %s as %s: %d want %d %s", body, user, res.StatusCode, want, data)
		}
		var out struct{ Results []serviceBulkResult }
		json.Unmarshal(data, &out)
		return out.Results
	}
	ids := func(list ...int64) string { j, _ := json.Marshal(list); return string(j) }

	// Permission: ticket write alone is not enough.
	call(fmt.Sprintf(`{"ids":%s,"actions":[{"type":"status","value":"closed"}]}`, ids(a)), "bulk-no", 403)
	// Limits and up-front validation; nothing is touched.
	tooMany := make([]int64, serviceBulkMax+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	call(fmt.Sprintf(`{"ids":%s,"actions":[{"type":"status","value":"closed"}]}`, ids(tooMany...)), "bulk-yes", 400)
	call(fmt.Sprintf(`{"ids":%s,"actions":[{"type":"reply","value":"Hallo"}]}`, ids(a)), "bulk-yes", 400)
	call(fmt.Sprintf(`{"ids":%s,"actions":[{"type":"status","value":"gone"}]}`, ids(a)), "bulk-yes", 400)
	call(fmt.Sprintf(`{"ids":%s}`, ids(a)), "bulk-yes", 400)

	audits := func() string {
		return scalar(`SELECT count(*) FROM logs_auditlog WHERE message='Ticket actions applied' AND after_value->>'label' LIKE 'Massenänderung%'`)
	}
	before := audits()
	results := call(fmt.Sprintf(`{"ids":%s,"actions":[{"type":"status","value":"progress"},{"type":"add_tag","value":"bulk"}]}`, ids(a, b, hidden, merged, 999999999)), "bulk-yes", 200)
	want := map[int64]string{a: "", b: "", hidden: "Nicht gefunden", 999999999: "Nicht gefunden"}
	if len(results) != 5 {
		t.Fatalf("results %+v", results)
	}
	for _, r := range results {
		if r.ID == merged {
			if r.OK || !strings.Contains(r.Error, "zusammengeführt") {
				t.Fatalf("merged ticket: %+v", r)
			}
		} else if r.OK != (want[r.ID] == "") || r.Error != want[r.ID] {
			t.Fatalf("ticket %d: %+v", r.ID, r)
		}
	}
	for _, id := range []int64{a, b} {
		if got := scalar("SELECT status || ' ' || tags::text || ' ' || version FROM go_service_record WHERE id=?", id); got != `progress ["bulk"] 2` {
			t.Fatalf("ticket %d after bulk: %s", id, got)
		}
	}
	for _, id := range []int64{hidden, merged} {
		if got := scalar("SELECT status || ' ' || version FROM go_service_record WHERE id=?", id); got != "open 1" {
			t.Fatalf("untouched ticket %d changed: %s", id, got)
		}
	}
	if n := scalar("SELECT ?::int - ?::int", audits(), before); n != "2" {
		t.Fatalf("want one audit entry per changed ticket, got %s", n)
	}

	// Macro path: shared macros apply; macros with a customer reply or owned by someone else do not.
	macro := func(owner *int64, actions string) (id int64) {
		t.Helper()
		if err := tx.Raw(`INSERT INTO go_service_macro(name,owner_id,actions,updated_at) VALUES('Bulk macro',?,?::jsonb,now()) RETURNING id`, owner, actions).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	shared := macro(nil, `[{"type":"priority","value":"urgent"},{"type":"remove_tag","value":"bulk"}]`)
	withReply := macro(nil, `[{"type":"reply","value":"Hallo"}]`)
	foreign := macro(&users["bulk-no"].User.ID, `[{"type":"priority","value":"low"}]`)
	call(fmt.Sprintf(`{"ids":%s,"macro_id":%d}`, ids(a), withReply), "bulk-yes", 400)
	call(fmt.Sprintf(`{"ids":%s,"macro_id":%d}`, ids(a), foreign), "bulk-yes", 404)
	call(fmt.Sprintf(`{"ids":%s,"macro_id":%d,"actions":[{"type":"status","value":"open"}]}`, ids(a), shared), "bulk-yes", 400)
	for _, r := range call(fmt.Sprintf(`{"ids":%s,"macro_id":%d}`, ids(a, b, a), shared), "bulk-yes", 200) {
		if !r.OK {
			t.Fatalf("macro bulk: %+v", r)
		}
	}
	if got := scalar("SELECT string_agg(priority || tags::text || version, ',' ORDER BY id) FROM go_service_record WHERE id IN (?,?)", a, b); got != "urgent[]3,urgent[]3" {
		t.Fatalf("macro bulk result: %s", got)
	}
}
