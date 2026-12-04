package httpapi

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

// Customers use the service portal (separate contacts and tokens); the RMM
// dashboard is for staff only.

// dashboardLoginAllowed reports whether a user may get a dashboard session:
// superusers or role holders, never installer, agent or blocked accounts.
func dashboardLoginAllowed(u *accounts.User) bool {
	return (u.IsSuperuser || u.RoleID != nil) && !u.IsInstallerUser && u.AgentID == nil && !u.BlockDashboardLogin
}

// ssoAllowedDomains parses QDT_SSO_ALLOWED_EMAIL_DOMAINS (comma-separated).
func ssoAllowedDomains(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		raw = "qdt.computer"
	}
	var domains []string
	for _, domain := range strings.Split(raw, ",") {
		if domain = strings.ToLower(strings.TrimSpace(domain)); domain != "" {
			domains = append(domains, domain)
		}
	}
	return domains
}

var ssoTenantID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ssoTenant is the tenant GUID in server_url, e.g. login.microsoftonline.com/<tid>/v2.0.
func ssoTenant(app *ssoApp) string {
	var settings struct {
		ServerURL string `json:"server_url"`
	}
	if json.Unmarshal(app.Settings, &settings) != nil {
		return ""
	}
	u, err := url.Parse(settings.ServerURL)
	if err != nil {
		return ""
	}
	segment, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if !ssoTenantID.MatchString(segment) {
		return ""
	}
	return strings.ToLower(segment)
}

// ssoIdentityRefusal says why an IdP identity must not reach an RMM account;
// "" allows it. Only tenant members with an address on an allowed domain pass.
func ssoIdentityRefusal(app *ssoApp, identity *ssoIdentity, domains []string) string {
	sources := []map[string]any{identity.IDClaims, identity.Claims}
	text := func(name string) string {
		for _, claims := range sources {
			if value, _ := claims[name].(string); value != "" {
				return value
			}
		}
		return ""
	}
	issuer, _ := identity.IDClaims["iss"].(string)
	tenant := ssoTenant(app)
	for _, claims := range sources {
		switch acct := claims["acct"].(type) { // Entra optional claim: 1 = guest
		case json.Number:
			if acct.String() == "1" {
				return "guest account (acct)"
			}
		case float64:
			if acct == 1 {
				return "guest account (acct)"
			}
		case string:
			if acct == "1" {
				return "guest account (acct)"
			}
		}
		if idp, _ := claims["idp"].(string); idp != "" && idp != issuer {
			return "guest account (idp)"
		}
		for _, name := range []string{"preferred_username", "upn", "unique_name", "email"} {
			if value, _ := claims[name].(string); strings.Contains(strings.ToUpper(value), "#EXT#") {
				return "guest account (#EXT#)"
			}
		}
		if tid, _ := claims["tid"].(string); tid != "" && tenant != "" && !strings.EqualFold(tid, tenant) {
			return "foreign tenant"
		}
	}
	address := strings.ToLower(strings.TrimSpace(identity.Email))
	if address == "" {
		address = strings.ToLower(strings.TrimSpace(text("preferred_username")))
	}
	at := strings.LastIndex(address, "@")
	if at <= 0 {
		return "email missing"
	}
	for _, domain := range domains {
		if address[at+1:] == domain {
			return ""
		}
	}
	return "email domain not allowed"
}
