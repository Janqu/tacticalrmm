package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"
)

func testPortalListFilters(t *testing.T, db *gorm.DB, call func(string, string, string, string, bool, int) ([]byte, *http.Response), alice, other string) {
	t.Helper()
	for _, row := range []struct {
		site, client int
		status       string
		visible      bool
	}{{1, 1, "open", true}, {2, 1, "waiting", true}, {1, 1, "closed", true}, {1, 1, "open", false}, {3, 2, "open", true}} {
		if err := db.Exec(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,portal_visible,portal_client_id)
			VALUES('tickets',?,'portal-search-fixture','Literal %_ Zeichen',?,'normal','tester',?,?)`, row.site, row.status, row.visible, row.client).Error; err != nil {
			t.Fatal(err)
		}
	}
	var page struct {
		Rows []struct {
			Status string `json:"status"`
		} `json:"results"`
		More   bool `json:"has_more"`
		Counts struct {
			Total                   int `json:"all"`
			Active, Waiting, Closed int
		} `json:"counts"`
	}
	for _, test := range []struct {
		status string
		want   int
	}{{"all", 3}, {"active", 2}, {"open", 1}, {"waiting", 1}, {"closed", 1}, {"progress", 0}} {
		data, _ := call("GET", "tickets/?search=portal-search-fixture&status="+test.status, "", alice, true, 200)
		if err := json.Unmarshal(data, &page); err != nil || len(page.Rows) != test.want {
			t.Fatalf("status %s: %s %v", test.status, data, err)
		}
		if page.Counts.Total != 3 || page.Counts.Active != 2 || page.Counts.Waiting != 1 || page.Counts.Closed != 1 || page.More {
			t.Fatalf("counts leak other firms or depend on status: %s", data)
		}
		for _, secret := range []string{"site_id", "assignee", "team", "minutes", "portal_client_id"} {
			if strings.Contains(string(data), secret) {
				t.Fatalf("internal field leaked: %s", secret)
			}
		}
	}
	data, _ := call("GET", "tickets/?search=portal-search-fixture&page=2", "", alice, true, 200)
	json.Unmarshal(data, &page)
	if len(page.Rows) != 0 || page.More {
		t.Fatal("pagination did not apply after filters")
	}
	data, _ = call("GET", "tickets/?search=portal-search-fixture", "", other, true, 200)
	json.Unmarshal(data, &page)
	if len(page.Rows) != 1 {
		t.Fatal("other company saw foreign tickets")
	}
	data, _ = call("GET", "tickets/?search=%25_&status=open", "", alice, true, 200)
	json.Unmarshal(data, &page)
	if len(page.Rows) != 1 {
		t.Fatal("search treated percent or underscore as wildcards")
	}
	call("GET", "tickets/?status=invalid", "", alice, true, 400)
	call("GET", "tickets/?search="+strings.Repeat("a", 201), "", alice, true, 400)
	call("GET", "tickets/?search=%00", "", alice, true, 400)
}
