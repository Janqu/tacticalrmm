package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestTicketManagerPermissionIsLimitedToTickets(t *testing.T) {
	for _, tc := range []struct {
		name      string
		role      accounts.Role
		installer bool
		agent     bool
		ticket    int
		article   int
		inventory int
		settings  int
	}{
		{"ticket manager", accounts.Role{CanManageTickets: true}, false, false, 204, 403, 403, 403},
		{"site manager", accounts.Role{CanManageSites: true}, false, false, 204, 204, 204, 403},
		{"no rights", accounts.Role{}, false, false, 403, 403, 403, 403},
		{"installer", accounts.Role{CanManageTickets: true}, true, false, 403, 403, 403, 403},
		{"agent", accounts.Role{CanManageTickets: true}, false, true, 403, 403, 403, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				user := accounts.User{IsInstallerUser: tc.installer}
				if tc.agent {
					id := int64(1)
					user.AgentID = &id
				}
				c.Locals("principal", &accounts.Principal{User: user, Role: &tc.role})
				return c.Next()
			})
			app.Get("/service_desk/settings/", serviceDeskAdminPermission, func(c fiber.Ctx) error { return c.SendStatus(204) })
			app.Get("/service_desk/:kind/", serviceRecordReadPermission, func(c fiber.Ctx) error { return c.SendStatus(204) })
			app.Post("/service_desk/:kind/", serviceRecordWritePermission, func(c fiber.Ctx) error { return c.SendStatus(204) })
			app.Post("/qdt_inventory/assets/", inventoryWritePermission, func(c fiber.Ctx) error { return c.SendStatus(204) })
			for _, check := range []struct {
				method, path string
				want         int
			}{
				{"GET", "/service_desk/tickets/", tc.ticket},
				{"POST", "/service_desk/tickets/", tc.ticket},
				{"GET", "/service_desk/articles/", tc.article},
				{"POST", "/service_desk/articles/", tc.article},
				{"POST", "/qdt_inventory/assets/", tc.inventory},
				{"GET", "/service_desk/settings/", tc.settings},
			} {
				res, err := app.Test(httptest.NewRequest(check.method, check.path, nil))
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != check.want {
					t.Fatalf("%s %s: %d, want %d", check.method, check.path, res.StatusCode, check.want)
				}
			}
		})
	}
}
