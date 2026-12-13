package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func TestSuperuserGuardsPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	for _, sql := range []string{
		"UPDATE accounts_role SET name='owner' WHERE id=1",
		"SELECT setval(pg_get_serial_sequence('accounts_role','id'), 100)",
		"CREATE TABLE clients_client (id bigint, name text)",
		"CREATE TABLE clients_site (id bigint, name text)",
		"CREATE TABLE accounts_role_can_view_clients (role_id bigint, client_id bigint)",
		"CREATE TABLE accounts_role_can_view_sites (role_id bigint, site_id bigint)",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	password := securityPassword
	hash, err := accounts.PasswordHash(&password)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []accounts.Role{
		{ID: 2, Name: "manager", CanListAccounts: true, CanManageAccounts: true, CanListRoles: true, CanManageRoles: true},
		{ID: 3, Name: "super", IsSuperuser: true},
		{ID: 4, Name: "plain"},
	} {
		if err := db.Create(&role).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []accounts.User{
		{ID: 4, Username: "manager", IsActive: true, Password: hash, TOTPKey: ptrSecurity(securityTOTP), RoleID: ptrInt64(2)},
		{ID: 5, Username: "plain", IsActive: true, Password: hash, RoleID: ptrInt64(4)},
		{ID: 6, Username: "role-super", IsActive: true, Password: hash, RoleID: ptrInt64(3)},
	} {
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/accounts/users/", s.authenticate, s.addAccount)
	app.Put("/accounts/:pk/users/", s.authenticate, s.updateAccount)
	app.Delete("/accounts/:pk/users/", s.authenticate, s.deleteUser)
	app.Post("/accounts/users/reset/", s.authenticate, s.userAction)
	app.Post("/accounts/roles/", s.authenticate, s.addRole)
	app.Add([]string{"PUT", "DELETE"}, "/accounts/roles/:pk/", s.authenticate, s.mutateRole)
	s.registerSSO(app)
	manager, admin := securitySession(t, db, 4, false), securitySession(t, db, 2, false)
	reauth := func(id int) map[string]any {
		return map[string]any{"id": id, "password": "Another-test-password", "current_password": securityPassword, "twofactor": securityCode(securityTOTP)}
	}
	for _, step := range []struct {
		name, method, path, token string
		input                     any
		status                    int
	}{
		{"assign superuser role", "PUT", "/accounts/5/users/", manager, map[string]any{"role": 3}, 403},
		{"assign ordinary role", "PUT", "/accounts/5/users/", manager, map[string]any{"role": 2}, 200},
		{"edit superuser flag account", "PUT", "/accounts/2/users/", manager, map[string]any{"first_name": "x"}, 403},
		{"edit superuser role account", "PUT", "/accounts/6/users/", manager, map[string]any{"role": 4}, 403},
		{"change own role", "PUT", "/accounts/4/users/", manager, map[string]any{"role": 4}, 403},
		{"resubmit own role", "PUT", "/accounts/4/users/", manager, map[string]any{"role": 2, "first_name": "m"}, 200},
		{"delete superuser", "DELETE", "/accounts/2/users/", manager, nil, 403},
		{"reset superuser password", "POST", "/accounts/users/reset/", manager, reauth(2), 403},
		{"reset role superuser password", "POST", "/accounts/users/reset/", manager, reauth(6), 403},
		{"create with superuser role", "POST", "/accounts/users/", manager, map[string]any{"username": "x", "email": "x@example.com", "password": "p", "role": 3}, 403},
		{"create superuser role", "POST", "/accounts/roles/", manager, map[string]any{"name": "r", "is_superuser": true}, 403},
		{"create ordinary role", "POST", "/accounts/roles/", manager, map[string]any{"name": "r2"}, 200},
		{"widen own role", "PUT", "/accounts/roles/2/", manager, map[string]any{"name": "manager", "can_manage_api_keys": true}, 403},
		{"promote role", "PUT", "/accounts/roles/4/", manager, map[string]any{"name": "plain", "is_superuser": true}, 403},
		{"edit superuser role", "PUT", "/accounts/roles/3/", manager, map[string]any{"name": "super"}, 403},
		{"delete superuser role", "DELETE", "/accounts/roles/3/", manager, nil, 403},
		{"edit ordinary role", "PUT", "/accounts/roles/4/", manager, map[string]any{"name": "plain2"}, 200},
		{"sso default superuser role", "POST", "/accounts/ssoproviders/", manager, map[string]any{"name": "x", "client_id": "c", "server_url": "https://x", "role": 3}, 403},
		{"sso default superuser role as text", "POST", "/accounts/ssoproviders/", manager, map[string]any{"name": "x", "client_id": "c", "server_url": "https://x", "role": "3"}, 403},
		{"superuser assigns superuser role", "PUT", "/accounts/5/users/", admin, map[string]any{"role": 3}, 200},
		{"superuser changes own role", "PUT", "/accounts/2/users/", admin, map[string]any{"role": 3}, 403},
		{"superuser promotes role", "PUT", "/accounts/roles/4/", admin, map[string]any{"name": "plain2", "is_superuser": true}, 200},
	} {
		t.Run(step.name, func(t *testing.T) {
			securityCall(t, app, step.method, step.path, step.token, "", step.input, step.status)
		})
	}
	var role accounts.Role
	if err := db.First(&role, 2).Error; err != nil || role.CanManageApiKeys || role.IsSuperuser {
		t.Fatalf("manager role changed: %+v %v", role, err)
	}
}

func ptrInt64(v int64) *int64 { return &v }

// Account managers may only hand out and act on roles within their own role.
func TestAccountManagerLimitedToOwnRolePostgres(t *testing.T) {
	db := accountSecurityDB(t)
	for _, sql := range []string{
		"SELECT setval(pg_get_serial_sequence('accounts_role','id'), 100)",
		"CREATE TABLE clients_client (id bigint, name text)",
		"CREATE TABLE clients_site (id bigint, client_id bigint, name text)",
		"CREATE TABLE accounts_role_can_view_clients (role_id bigint, client_id bigint)",
		"CREATE TABLE accounts_role_can_view_sites (role_id bigint, site_id bigint)",
		"INSERT INTO clients_client VALUES (1,'own'),(2,'foreign')",
		"INSERT INTO clients_site VALUES (10,1,'own'),(20,2,'foreign')",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	password := securityPassword
	hash, err := accounts.PasswordHash(&password)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []accounts.Role{
		{ID: 2, Name: "manager", CanListAgents: true, CanListAccounts: true, CanManageAccounts: true, CanListRoles: true, CanManageRoles: true},
		{ID: 3, Name: "scripter", CanListAgents: true, CanRunScripts: true},
		{ID: 4, Name: "viewer", CanListAgents: true},
		{ID: 5, Name: "viewer-foreign", CanListAgents: true},
		{ID: 6, Name: "viewer-all", CanListAgents: true},
	} {
		if err := db.Create(&role).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, sql := range []string{
		"INSERT INTO accounts_role_can_view_clients VALUES (2,1),(4,1),(5,2)",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []accounts.User{
		{ID: 4, Username: "manager", IsActive: true, Password: hash, TOTPKey: ptrSecurity(securityTOTP), RoleID: ptrInt64(2)},
		{ID: 5, Username: "plain", IsActive: true, Password: hash},
		{ID: 6, Username: "scripter", IsActive: true, Password: hash, RoleID: ptrInt64(3)},
	} {
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/accounts/users/", s.authenticate, s.addAccount)
	app.Put("/accounts/:pk/users/", s.authenticate, s.updateAccount)
	app.Delete("/accounts/:pk/users/", s.authenticate, s.deleteUser)
	app.Add([]string{"POST", "PUT"}, "/accounts/users/reset/", s.authenticate, s.userAction)
	app.Post("/accounts/roles/", s.authenticate, s.addRole)
	app.Add([]string{"PUT", "DELETE"}, "/accounts/roles/:pk/", s.authenticate, s.mutateRole)
	s.registerSSO(app)
	manager := securitySession(t, db, 4, false)
	// Each TOTP code is accepted once: hand out increasing steps.
	step := int64(-1)
	reauth := func(id int) map[string]any {
		step++
		return map[string]any{"id": id, "password": "Another-test-password", "current_password": securityPassword, "twofactor": securityCodeAt(securityTOTP, step-1)}
	}
	for _, step := range []struct {
		name, method, path string
		input              any
		status             int
	}{
		{"assign broader permissions", "PUT", "/accounts/5/users/", map[string]any{"role": 3}, 403},
		{"assign unrestricted scope", "PUT", "/accounts/5/users/", map[string]any{"role": 6}, 403},
		{"assign foreign client", "PUT", "/accounts/5/users/", map[string]any{"role": 5}, 403},
		{"create user with broader role", "POST", "/accounts/users/", map[string]any{"username": "x", "email": "x@example.com", "password": "p", "role": 3}, 403},
		{"edit broader user", "PUT", "/accounts/6/users/", map[string]any{"first_name": "x"}, 403},
		{"reset broader user password", "POST", "/accounts/users/reset/", reauth(6), 403},
		{"reset broader user totp", "PUT", "/accounts/users/reset/", reauth(6), 403},
		{"delete broader user", "DELETE", "/accounts/6/users/", nil, 403},
		{"create broader role", "POST", "/accounts/roles/", map[string]any{"name": "r", "can_run_scripts": true, "can_view_clients": []int{1}}, 403},
		{"create unrestricted role", "POST", "/accounts/roles/", map[string]any{"name": "r"}, 403},
		{"widen other role", "PUT", "/accounts/roles/4/", map[string]any{"name": "viewer", "can_run_scripts": true}, 403},
		{"edit broader role", "PUT", "/accounts/roles/3/", map[string]any{"name": "scripter2"}, 403},
		{"move role to foreign site", "PUT", "/accounts/roles/4/", map[string]any{"name": "viewer", "can_view_sites": []int{20}}, 403},
		{"create sso provider", "POST", "/accounts/ssoproviders/", map[string]any{"name": "x", "client_id": "c", "server_url": "https://x", "role": 4}, 403},
		{"assign subset role", "PUT", "/accounts/5/users/", map[string]any{"role": 4}, 200},
		{"create subset role", "POST", "/accounts/roles/", map[string]any{"name": "r2", "can_list_agents": true, "can_view_sites": []int{10}}, 200},
		{"reset subset user password", "POST", "/accounts/users/reset/", reauth(5), 200},
	} {
		t.Run(step.name, func(t *testing.T) {
			securityCall(t, app, step.method, step.path, manager, "", step.input, step.status)
		})
	}
	// N4: sessions of superusers and broader roles stay out of reach.
	app.Delete("/accounts/users/:pk/sessions/", s.authenticate, s.deleteSessions)
	app.Delete("/accounts/sessions/:digest/", s.authenticate, s.deleteSession)
	for _, step := range []struct {
		user   int64
		status int
	}{{2, 403}, {6, 403}, {5, 200}} {
		digest := mustDigest(t, securitySession(t, db, step.user, false))
		securityCall(t, app, "DELETE", "/accounts/sessions/"+digest+"/", manager, "", nil, step.status)
		securityCall(t, app, "DELETE", fmt.Sprintf("/accounts/users/%d/sessions/", step.user), manager, "", nil, step.status)
	}
	securityCall(t, app, "DELETE", "/accounts/sessions/unknown/", manager, "", nil, 404)
}

func TestOAuthGrantsRevokedOnLogoutPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/logoutall/", s.tokenAuthentication, s.logoutAll)
	app.Delete("/accounts/users/:pk/sessions/", s.authenticate, s.deleteSessions)
	if err := db.Create(&mcpOAuthClient{ID: "client", Name: "test", RedirectURIs: json.RawMessage(`[]`)}).Error; err != nil {
		t.Fatal(err)
	}
	userID := int64(1)
	grants := func() (*mcpOAuthGrant, *rustDeskOIDCGrant) {
		t.Helper()
		suffix := fmt.Sprint(time.Now().UnixNano())
		mcp := &mcpOAuthGrant{ID: "mcp" + suffix, ClientID: "client", UserID: &userID, Approved: true, ExpiresAt: time.Now().Add(time.Hour)}
		rustdesk := &rustDeskOIDCGrant{ID: "rd" + suffix, UserID: &userID, Approved: true, ExpiresAt: time.Now().Add(30 * 24 * time.Hour)}
		for _, row := range []any{mcp, rustdesk} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
		return mcp, rustdesk
	}
	revoked := func(mcp *mcpOAuthGrant, rustdesk *rustDeskOIDCGrant) {
		t.Helper()
		if err := db.First(mcp, "id=?", mcp.ID).Error; err != nil || !mcp.Revoked {
			t.Fatal("MCP grant survived", err)
		}
		if err := db.First(rustdesk, "id=?", rustdesk.ID).Error; err != nil || !rustdesk.Revoked {
			t.Fatal("RustDesk grant survived", err)
		}
	}
	mcp, rustdesk := grants()
	securityCall(t, app, "POST", "/logoutall/", securitySession(t, db, 1, false), "", nil, 204)
	revoked(mcp, rustdesk)

	mcp, rustdesk = grants()
	securityCall(t, app, "DELETE", "/accounts/users/1/sessions/", securitySession(t, db, 2, false), "", nil, 200)
	revoked(mcp, rustdesk)
}

func TestUserUIIgnoresDashboardBlock(t *testing.T) {
	values, err := validateUserUI(nil, map[string]json.RawMessage{"block_dashboard_login": json.RawMessage("false"), "dark_mode": json.RawMessage("true")})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := values["block_dashboard_login"]; ok || values["dark_mode"] != true {
		t.Fatalf("self-service values %v", values)
	}
}

func TestLoginThrottleAuthenticatedAndPerUsername(t *testing.T) {
	trustTestPeer(t)
	addr := os.Getenv("QDT_SECURITY_TEST_REDIS")
	if addr == "" {
		t.Skip("set QDT_SECURITY_TEST_REDIS to a disposable local Redis address")
	}
	cache := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { cache.Close() })
	s := &Server{Login: LoginConfig{SecretKey: "test", Redis: cache, ThrottlePrefix: fmt.Sprintf("throttle-test:%d:", time.Now().UnixNano()),
		LoginMinute: 2, LoginDay: 10, CheckMinute: 2, CheckDay: 10}}
	app := fiber.New()
	signedIn := func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 7}})
		return c.Next()
	}
	ok := func(c fiber.Ctx) error { return c.SendStatus(200) }
	for _, path := range []string{"/v2/login/", "/v2/checkcreds/", "/accounts/resetpw/"} {
		app.Post(path, signedIn, s.loginThrottle, ok)
	}
	call := func(path, ip, username string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"x"}`, username)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", ip)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s from %s as %q: %d, want %d", path, ip, username, res.StatusCode, want)
		}
	}
	for _, path := range []string{"/v2/login/", "/v2/checkcreds/"} {
		// A principal no longer lifts the per-IP limit.
		call(path, "10.0.0.1", "a", 200)
		call(path, "10.0.0.1", "b", 200)
		call(path, "10.0.0.1", "c", 429)
		// One username is limited across IPs and case variants.
		call(path, "10.0.1.1", "Target", 200)
		call(path, "10.0.1.2", " target ", 200)
		call(path, "10.0.1.3", "TARGET", 429)
	}
	// Other authenticated paths keep the per-user reauth scope, independent of IP.
	call("/accounts/resetpw/", "10.0.2.1", "", 200)
	call("/accounts/resetpw/", "10.0.2.2", "", 200)
	call("/accounts/resetpw/", "10.0.2.3", "", 429)
}

func TestCoreSettingsSecretsMaskedPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	if err := db.Exec(`ALTER TABLE core_coresettings ADD sso_enabled boolean DEFAULT false, ADD created_by text, ADD modified_by text,
 ADD modified_time timestamptz, ADD workstation_policy_id bigint, ADD server_policy_id bigint, ADD alert_template_id bigint,
 ADD smtp_host_password text DEFAULT 'smtp-pass-9876', ADD twilio_auth_token text DEFAULT 'tw-token-5555',
 ADD twilio_account_sid text DEFAULT 'AC-sid-4444', ADD open_ai_token text DEFAULT 'sk-openai-1234'`).Error; err != nil {
		t.Fatal(err)
	}
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Get("/core/settings/", s.authenticate, s.getCoreSettings)
	app.Put("/core/settings/", s.authenticate, s.updateCoreSettings)
	admin := securitySession(t, db, 2, false)
	body, _ := securityCall(t, app, "GET", "/core/settings/", admin, "", nil, 200)
	for _, secret := range []string{"smtp-pass", "9876", "tw-token", "AC-sid", "sk-openai"} {
		if strings.Contains(body, secret) {
			t.Fatalf("secret %q leaked: %s", secret, body)
		}
	}
	var shown map[string]any
	if err := json.Unmarshal([]byte(body), &shown); err != nil {
		t.Fatal(err)
	}
	input := map[string]any{}
	for _, field := range coreSecretFields {
		if value := shown[field]; value != nil {
			input[field] = value
		}
	}
	securityCall(t, app, "PUT", "/core/settings/", admin, "", input, 200)
	var stored []string
	if err := db.Raw("SELECT unnest(ARRAY[smtp_host_password, twilio_auth_token, twilio_account_sid, open_ai_token]) FROM core_coresettings").Scan(&stored).Error; err != nil ||
		strings.Join(stored, ",") != "smtp-pass-9876,tw-token-5555,AC-sid-4444,sk-openai-1234" {
		t.Fatalf("stored secrets %v err=%v", stored, err)
	}
}

// block_dashboard_login ends Knox sessions but keeps API keys; blocking,
// deactivating or changing the role deletes the user's tokens.
func TestDashboardBlockEndsSessionsPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Get("/probe", s.authenticate, func(c fiber.Ctx) error { return c.SendStatus(200) })
	app.Put("/accounts/:pk/users/", s.authenticate, s.updateAccount)
	if err := db.Create(&accounts.APIKey{Name: "k", UserID: 1, Key: accounts.HashAPIKey("block-test-key")}).Error; err != nil {
		t.Fatal(err)
	}
	session := securitySession(t, db, 1, false)
	securityCall(t, app, "GET", "/probe", session, "", nil, 200)
	if err := db.Model(&accounts.User{}).Where("id = 1").Update("block_dashboard_login", true).Error; err != nil {
		t.Fatal(err)
	}
	securityCall(t, app, "GET", "/probe", session, "", nil, 401)
	securityCall(t, app, "GET", "/probe", "", "block-test-key", nil, 200)
	if err := db.Model(&accounts.User{}).Where("id = 1").Updates(map[string]any{"block_dashboard_login": false, "is_installer_user": true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&accounts.User{}).Where("id = 1").Update("block_dashboard_login", true).Error; err != nil {
		t.Fatal(err)
	}
	securityCall(t, app, "GET", "/probe", session, "", nil, 200) // installer user keeps its Knox token
	if err := db.Model(&accounts.User{}).Where("id = 1").Updates(map[string]any{"block_dashboard_login": false, "is_installer_user": false}).Error; err != nil {
		t.Fatal(err)
	}
	admin := securitySession(t, db, 2, false)
	for _, change := range []map[string]any{{"first_name": "x"}, {"block_dashboard_login": true}, {"block_dashboard_login": false, "role": nil}} {
		target := securitySession(t, db, 1, false)
		securityCall(t, app, "PUT", "/accounts/1/users/", admin, "", change, 200)
		var tokens int64
		if err := db.Model(&accounts.Token{}).Where("user_id = 1 AND digest = ?", mustDigest(t, target)).Count(&tokens).Error; err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int64{true: 1, false: 0}[len(change) == 1 && change["first_name"] != nil]; tokens != want {
			t.Fatalf("%v: %d tokens left, want %d", change, tokens, want)
		}
	}
}

func mustDigest(t *testing.T, raw string) string {
	t.Helper()
	digest, err := accounts.TokenDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}
