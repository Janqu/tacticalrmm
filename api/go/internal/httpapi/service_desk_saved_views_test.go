package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSavedViewsAuthentication(t *testing.T) {
	app := NewServiceDesk(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	for _, method := range []string{"GET", "PUT"} {
		res, e := app.Test(httptest.NewRequest(method, "/service_desk/saved-views/", nil))
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(res.StatusCode)
		}
	}
}
func TestSavedViewsPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SAVED_VIEWS_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable loopback saved_views_test PostgreSQL")
	}
	u, e := url.Parse(dsn)
	if e != nil || u.Hostname() != "127.0.0.1" || !strings.HasSuffix(u.Path, "_test") {
		t.Fatal("only disposable loopback test DB permitted")
	}
	admin, e := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	pool, _ := admin.DB()
	defer pool.Close()
	schema := fmt.Sprintf("saved_views_%d", time.Now().UnixNano())
	if e = admin.Exec("CREATE SCHEMA " + schema).Error; e != nil {
		t.Fatal(e)
	}
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, e := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	conn, _ := db.DB()
	defer conn.Close()
	exec := func(query string) {
		t.Helper()
		if e := db.Exec(query).Error; e != nil {
			t.Fatal(e)
		}
	}
	exec("CREATE TABLE accounts_user(id bigint PRIMARY KEY)")
	exec("INSERT INTO accounts_user VALUES(1),(2)")
	migration, e := os.ReadFile("../../migrations/066_service_desk_saved_views.sql")
	if e != nil {
		t.Fatal(e)
	}
	exec(string(migration))
	exec(string(migration))
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 1}, Role: &accounts.Role{CanListSites: true}}
		switch c.Get("Authorization") {
		case "bob":
			p.User.ID = 2
		case "agent":
			id := int64(9)
			p.User.AgentID = &id
		case "installer":
			p.User.IsInstallerUser = true
		case "denied":
			p.Role = &accounts.Role{}
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/views/", serviceReadPermission, s.serviceSavedViews)
	app.Put("/views/", serviceReadPermission, s.serviceSavedViews)
	call := func(method, body, actor string) (int, []byte) {
		req := httptest.NewRequest(method, "/views/?user_id=2", strings.NewReader(body))
		req.Header.Set("Authorization", actor)
		req.Header.Set("Content-Type", "application/json")
		res, e := app.Test(req)
		if e != nil {
			t.Error(e)
			return 0, nil
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.Header.Get("Cache-Control") != "no-store" && res.StatusCode == 200 {
			t.Error("missing no-store")
		}
		return res.StatusCode, data
	}
	must := func(method, body, actor string, status int) accountTicketViews {
		t.Helper()
		got, raw := call(method, body, actor)
		if got != status {
			t.Fatalf("%s %s: %d want %d: %s", method, actor, got, status, raw)
		}
		var value accountTicketViews
		if got == 200 {
			if e := json.Unmarshal(raw, &value); e != nil {
				t.Fatal(e)
			}
		}
		return value
	}
	initial := must("GET", "", "alice", 200)
	if initial.Version != 0 || len(initial.Views) != 0 {
		t.Fatal(initial)
	}
	body := `{"version":0,"views":[{"id":"view-a","name":"Support","version":1,"filters":{"site":"31","status":"waiting","priority":"urgent","channel":"whatsapp","team":"Support","tag":"vpn","search":"VPN","sort":"due","view":"mine"}}]}`
	must("PUT", strings.Replace(body, `"version":0`, `"version":0,"user_id":2`, 1), "alice", 400)
	must("PUT", strings.Replace(body, `"channel":"whatsapp"`, `"channel":"bad"`, 1), "alice", 400)
	must("PUT", strings.Replace(body, `"name":"Support"`, `"name":"bad\nname"`, 1), "alice", 400)
	first := must("PUT", body, "alice", 200)
	if first.Version != 1 || first.Views[0].Filters.Channel != "whatsapp" {
		t.Fatal(first)
	}
	if bob := must("GET", "", "bob", 200); len(bob.Views) != 0 || bob.Version != 0 {
		t.Fatal("account leaked", bob)
	}
	must("PUT", body, "alice", 409)
	updated := strings.Replace(body, `"version":0`, `"version":1`, 1)
	// Both browsers submit the same revision: exactly one may win.
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); code, _ := call("PUT", updated, "alice"); codes <- code }()
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for code := range codes {
		counts[code]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
	current := must("GET", "", "alice", 200)
	if current.Version != 2 || len(current.Views) != 1 {
		t.Fatal(current)
	}
	duplicate := current
	duplicate.Views = append(append([]namedTicketView{}, current.Views...), current.Views[0])
	raw, _ := json.Marshal(duplicate)
	must("PUT", string(raw), "alice", 400)
	for _, actor := range []string{"agent", "installer", "denied"} {
		must("GET", "", actor, 403)
		must("PUT", updated, actor, 403)
	}
	must("PUT", `{"version":2,"views":[]}`, "alice", 200)
	must("PUT", updated, "alice", 409)
	empty := must("GET", "", "alice", 200)
	if empty.Version != 3 || len(empty.Views) != 0 {
		t.Fatal("delete tombstone missing", empty)
	}
	must("PUT", body, "bob", 200)
	exec("DELETE FROM accounts_user WHERE id=2")
	var count int64
	db.Table("go_service_saved_views").Where("user_id=2").Count(&count)
	if count != 0 {
		t.Fatal("account deletion did not cascade")
	}
}
