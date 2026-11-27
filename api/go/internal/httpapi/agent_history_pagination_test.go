package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestAgentHistoryPaginationPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, q := range []string{
		`INSERT INTO clients_client(id,name) VALUES(2,'Other')`,
		`INSERT INTO clients_site(id,name,client_id) VALUES(2,'Other',2)`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id) VALUES(1,'history-agent-000000001','first',1),(2,'history-agent-000000002','other',2)`,
		`INSERT INTO scripts_script(id,name) VALUES(1,'Alpha script'),(2,'Zulu script')`,
		`INSERT INTO accounts_role(id,name) VALUES(1,'history scoped')`,
		`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(1,1)`,
		`INSERT INTO agents_agenthistory(id,agent_id,time,type,command,username,results,script_results)
 VALUES(1,1,'2026-10-29T12:00:00Z','cmd_run','Zulu command','alice','out','null'),
       (2,1,'2026-10-29T12:00:00Z','cmd_run','100%_ready','bob','out','null'),
       (3,2,'2026-10-29T13:00:00Z','cmd_run','100%_ready secret','bob','secret','null'),
       (4,1,'2026-10-29T11:00:00Z','script_run',NULL,'alice','out','null'),
       (5,1,'2026-10-29T11:00:00Z','script_run',NULL,'alice','out','null')`,
		`UPDATE agents_agenthistory SET script_id=1 WHERE id=4`,
		`UPDATE agents_agenthistory SET script_id=2 WHERE id=5`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	p := &accounts.Principal{Role: &accounts.Role{ID: 1, CanListAgentHistory: true}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() })
	app.Get("/agents/v2/history/", s.agentHistory(true))
	app.Get("/agents/v2/:agent_id/history/", s.agentHistory(true))
	app.Get("/agents/:agent_id/history/", s.agentHistory(false))
	call := func(path string, want int) []byte {
		t.Helper()
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s: status %d, want %d: %s", path, res.StatusCode, want, body)
		}
		return body
	}
	type historyPage struct {
		Count    int64   `json:"count"`
		Next     *string `json:"next"`
		Previous *string `json:"previous"`
		Results  []struct {
			ID int64 `json:"id"`
		} `json:"results"`
	}
	read := func(path string) historyPage {
		t.Helper()
		var page historyPage
		if err := json.Unmarshal(call(path, 200), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	base := "/agents/v2/history/"
	t.Run("stable ordering, links and scoped counts", func(t *testing.T) {
		page := read(base + "?page_size=2")
		if page.Count != 4 || len(page.Results) != 2 || page.Results[0].ID != 2 || page.Results[1].ID != 1 || page.Previous != nil || page.Next == nil {
			t.Fatalf("first page: %+v", page)
		}
		page = read(*page.Next)
		if len(page.Results) != 2 || page.Results[0].ID != 5 || page.Results[1].ID != 4 || page.Previous == nil || page.Next != nil {
			t.Fatalf("second page: %+v", page)
		}
	})
	t.Run("global search includes script name and escapes wildcards", func(t *testing.T) {
		for search, wantID := range map[string]int64{"ALPHA": 4, "100%_": 2, "bob": 2} {
			page := read(base + "?page_size=1&search=" + url.QueryEscape(search))
			if page.Count != 1 || len(page.Results) != 1 || page.Results[0].ID != wantID {
				t.Fatalf("search %q: %+v", search, page)
			}
		}
		page := read(base + "?search=alice&page_size=1")
		if page.Count != 3 || page.Next == nil || !strings.Contains(*page.Next, "search=alice") {
			t.Fatalf("search lost on next page: %+v", page)
		}
	})
	t.Run("sort displayed script or command across pages", func(t *testing.T) {
		page := read(base + "?ordering=command&page_size=2")
		if len(page.Results) != 2 || page.Results[0].ID != 2 || page.Results[1].ID != 4 {
			t.Fatalf("command order: %+v", page)
		}
	})
	t.Run("agent and history permissions", func(t *testing.T) {
		read("/agents/v2/history-agent-000000001/history/?page_size=1")
		call("/agents/v2/history-agent-000000002/history/", 403)
		p.Role.CanListAgentHistory = false
		call(base, 403)
		p.Role.CanListAgentHistory = true
	})
	t.Run("invalid and empty pages", func(t *testing.T) {
		for _, query := range []string{"page=0", "page=-1", "page=9999", "page=oops"} {
			call(base+"?"+query, 404)
		}
		call(base+"?search="+strings.Repeat("a", 257), 400)
		call(base+"?search=%00", 400)
		page := read(base + "?search=does-not-exist")
		if page.Count != 0 || len(page.Results) != 0 || page.Next != nil || page.Previous != nil {
			t.Fatalf("empty page: %+v", page)
		}
	})
	t.Run("default and maximum response bounds", func(t *testing.T) {
		if err := db.Exec(`INSERT INTO agents_agenthistory(id,agent_id,time,type,username,script_results)
 SELECT i,1,'2026-10-28T00:00:00Z','cmd_run','bulk','null' FROM generate_series(10,1019) AS i`).Error; err != nil {
			t.Fatal(err)
		}
		for raw, want := range map[string]int{"": 100, "&page_size=0": 100, "&page_size=-1": 100, "&page_size=25": 25, "&page_size=999999": 1000} {
			page := read(base + "?ordering=-time" + raw)
			if len(page.Results) != want || page.Count != 1014 {
				t.Fatalf("size %q: %d results, count %d", raw, len(page.Results), page.Count)
			}
		}
		page := read(base + "?page=last&page_size=1000")
		if len(page.Results) != 14 || page.Next != nil || page.Previous == nil {
			t.Fatalf("last page: %+v", page)
		}
		var legacy []map[string]any
		if err := json.Unmarshal(call("/agents/history-agent-000000001/history/", 200), &legacy); err != nil || len(legacy) != 1014 {
			t.Fatalf("legacy array contract changed: %v (%d rows)", err, len(legacy))
		}
	})
}
