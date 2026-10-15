package httpapi

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// ssoIcons is ee.sso.middleware.set_provider_icon's server_url mapping.
var ssoIcons = [][2]string{
	{"google.com", "mdi-google"}, {"microsoft", "mdi-microsoft"}, {"discord.com", "fa-brands fa-discord"},
	{"github.com", "fa-brands fa-github"}, {"slack.com", "fa-brands fa-slack"}, {"facebook.com", "fa-brands fa-facebook"},
	{"linkedin.com", "fa-brands fa-linkedin"}, {"apple.com", "fa-brands fa-apple"}, {"amazon.com", "fa-brands fa-amazon"},
	{"auth0.com", "mdi-lock"}, {"gitlab.com", "fa-brands fa-gitlab"}, {"twitter.com", "fa-brands fa-twitter"},
	{"paypal.com", "fa-brands fa-paypal"}, {"yahoo.com", "fa-brands fa-yahoo"},
}

func ssoIcon(serverURL string) string {
	for _, entry := range ssoIcons {
		if strings.Contains(strings.ToLower(serverURL), entry[0]) {
			return entry[1]
		}
	}
	return "mdi-key"
}

// allauthConfig is the headless browser config as rewritten by SSOIconMiddleware:
// the "account" block, client IDs and flows are removed and icons added. Like
// allauth's browser views it sets the CSRF cookie the provider redirect needs.
func (s *Server) allauthConfig(c fiber.Ctx) error {
	c.Set("Cache-Control", "max-age=0, no-cache, no-store, must-revalidate, private")
	providers := []fiber.Map{}
	if s.DB != nil {
		var core struct{ SSOEnabled bool }
		if err := s.DB.WithContext(c.Context()).Table(coreSettingsTable).Select("sso_enabled").Order("id").Take(&core).Error; err != nil {
			return err
		}
		var apps []ssoApp
		if core.SSOEnabled {
			if err := s.DB.WithContext(c.Context()).Where("provider = ?", "openid_connect").Find(&apps).Error; err != nil {
				return err
			}
		}
		sort.SliceStable(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
		for _, app := range apps {
			var settings struct {
				ServerURL string `json:"server_url"`
			}
			_ = json.Unmarshal(app.Settings, &settings)
			providers = append(providers, fiber.Map{"id": app.ProviderID, "name": app.Name, "icon": ssoIcon(settings.ServerURL)})
		}
		if err := s.ensureCSRFCookie(c); err != nil {
			return err
		}
	}
	return c.JSON(fiber.Map{"status": fiber.StatusOK, "data": fiber.Map{"socialaccount": fiber.Map{"providers": providers}}})
}
