package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestAlertDashboardScopePostgres(t *testing.T) {
	tx := healthReportTestDB(t)
	for _, sql := range []string{
		`ALTER TABLE alerts_alert ADD COLUMN hidden bool DEFAULT false, ADD COLUMN snoozed bool DEFAULT false, ADD COLUMN assigned_check_id bigint, ADD COLUMN assigned_task_id bigint`,
		`CREATE TABLE qdt_snmp_alert_context (alert_id bigint PRIMARY KEY, site_id bigint NOT NULL)`,
		// A moved fallback agent must not expose its alert's original site.
		`INSERT INTO qdt_snmp_alert_context VALUES (1,12),(2,11),(3,999)`,
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx}
	p := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanListAlerts: true}}
	app := fiber.New()
	app.Patch("/alerts/", func(c fiber.Ctx) error { c.Locals("principal", p); return s.queryAlerts(c) })
	for _, tc := range []struct {
		name  string
		super bool
		top   int
		count int
		first int
	}{
		{"scoped", false, 2, 499, 2},
		{"superuser", true, 2, 501, 1},
		{"zero limit retains count", false, 0, 499, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.User.IsSuperuser = tc.super
			body, _ := json.Marshal(map[string]int{"top": tc.top})
			req := httptest.NewRequest("PATCH", "/alerts/", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			res, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var result struct {
				Count  int `json:"alerts_count"`
				Alerts []struct {
					ID int `json:"id"`
				} `json:"alerts"`
			}
			if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != 200 || result.Count != tc.count || len(result.Alerts) != tc.top {
				t.Fatalf("status=%d result=%+v", res.StatusCode, result)
			}
			if tc.top > 0 && result.Alerts[0].ID != tc.first {
				t.Fatalf("wrong first alert: %+v", result)
			}
		})
	}
}
