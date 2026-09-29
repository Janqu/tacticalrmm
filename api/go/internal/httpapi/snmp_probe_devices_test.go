package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func TestSNMPProbeRejectsDashboardToken(t *testing.T) {
	s := &Server{Auth: accounts.Authenticator{}}
	app := fiber.New()
	s.registerSnmpProbeDevices(app)
	for _, method := range []string{"GET", "HEAD", "POST"} {
		req := httptest.NewRequest(method, "/qdt_snmp/probe/test-agent/devices/", nil)
		req.Header.Set("Authorization", "Token dashboard-token")
		response, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 403 {
			t.Fatalf("%s status=%d", method, response.StatusCode)
		}
	}
}
