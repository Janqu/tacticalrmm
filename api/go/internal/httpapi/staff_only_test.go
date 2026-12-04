package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const staffTenant = "ab94d1cc-92a2-42ef-895f-b72727f011cd"

func staffApp(role string) *ssoApp {
	return &ssoApp{ProviderID: "Microsoft", Settings: json.RawMessage(`{"server_url":"https://login.microsoftonline.com/` + staffTenant + `/v2.0","role":` + role + `}`)}
}

// staffMember is what Entra issues for a QDT tenant member.
func staffMember(email string) *ssoIdentity {
	return &ssoIdentity{Subject: "sub-" + email, Email: email, EmailVerified: true,
		IDClaims: map[string]any{"iss": "https://login.microsoftonline.com/" + staffTenant + "/v2.0", "tid": staffTenant, "preferred_username": email, "acct": float64(0)},
		Claims:   map[string]any{"sub": "sub-" + email, "email": email}, Raw: json.RawMessage(`{}`)}
}

// staffRefusals are identities SSO must never turn into an RMM login.
func staffRefusals() map[string]*ssoIdentity {
	cases := map[string]*ssoIdentity{}
	add := func(name string, change func(*ssoIdentity)) {
		identity := staffMember("kunde@qdt.computer")
		change(identity)
		cases[name] = identity
	}
	add("guest acct id token", func(i *ssoIdentity) { i.IDClaims["acct"] = float64(1) })
	add("guest acct userinfo", func(i *ssoIdentity) { i.Claims["acct"] = json.Number("1") })
	add("guest idp", func(i *ssoIdentity) {
		i.IDClaims["idp"] = "https://sts.windows.net/11111111-2222-3333-4444-555555555555/"
	})
	add("guest ext upn", func(i *ssoIdentity) {
		i.IDClaims["preferred_username"] = "kunde_firma.de#EXT#@qdtcomputer.onmicrosoft.com"
	})
	add("guest ext upn claim", func(i *ssoIdentity) { i.IDClaims["upn"] = "kunde_firma.de#ext#@qdtcomputer.onmicrosoft.com" })
	add("foreign tenant", func(i *ssoIdentity) { i.IDClaims["tid"] = "11111111-2222-3333-4444-555555555555" })
	add("foreign domain", func(i *ssoIdentity) { i.Email = "kunde@firma.de"; i.IDClaims["preferred_username"] = "kunde@firma.de" })
	add("lookalike domain", func(i *ssoIdentity) { i.Email = "kunde@evilqdt.computer"; i.IDClaims["preferred_username"] = "" })
	add("subdomain", func(i *ssoIdentity) { i.Email = "kunde@mail.qdt.computer"; i.IDClaims["preferred_username"] = "" })
	add("missing email", func(i *ssoIdentity) { i.Email = ""; delete(i.IDClaims, "preferred_username") })
	add("username without domain", func(i *ssoIdentity) { i.Email = ""; i.IDClaims["preferred_username"] = "kunde" })
	return cases
}

func TestSSOIdentityRefusal(t *testing.T) {
	domains := ssoAllowedDomains("")
	for name, identity := range staffRefusals() {
		if reason := ssoIdentityRefusal(staffApp("2"), identity, domains); reason == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, identity := range []*ssoIdentity{staffMember("tech@qdt.computer"), staffMember("Tech@QDT.Computer")} {
		if reason := ssoIdentityRefusal(staffApp("2"), identity, domains); reason != "" {
			t.Errorf("member %s refused: %s", identity.Email, reason)
		}
	}
	member := staffMember("tech@qdt.computer")
	member.Email = "" // Entra often omits email; preferred_username carries the UPN
	if reason := ssoIdentityRefusal(staffApp("2"), member, domains); reason != "" {
		t.Errorf("member by preferred_username refused: %s", reason)
	}
	member.IDClaims["idp"] = member.IDClaims["iss"]
	if reason := ssoIdentityRefusal(staffApp("2"), member, domains); reason != "" {
		t.Errorf("idp equal to issuer refused: %s", reason)
	}
	if ssoIdentityRefusal(staffApp("2"), staffMember("tech@qdt.computer"), nil) == "" {
		t.Error("no configured domain must refuse")
	}
	if got := ssoAllowedDomains(" QDT.computer, ,example.org "); strings.Join(got, ",") != "qdt.computer,example.org" {
		t.Errorf("domains %q", got)
	}
	if got := ssoTenant(&ssoApp{Settings: json.RawMessage(`{"server_url":"https://login.microsoftonline.com/organizations/v2.0"}`)}); got != "" {
		t.Errorf("non-GUID tenant %q", got)
	}
}

func TestSSOExchangeKeepsIDTokenClaims(t *testing.T) {
	idp := newFakeIdP(t)
	idp.claims["tid"], idp.claims["acct"] = staffTenant, 1
	identity, err := idp.exchange(t, "n0nce")
	if err != nil {
		t.Fatal(err)
	}
	if identity.IDClaims["tid"] != staffTenant || identity.IDClaims["acct"] != float64(1) {
		t.Fatalf("ID-token claims lost: %v", identity.IDClaims)
	}
}

func TestDashboardLoginAllowed(t *testing.T) {
	role, agent := int64(2), int64(7)
	for name, tc := range map[string]struct {
		user accounts.User
		want bool
	}{
		"superuser":           {accounts.User{IsSuperuser: true}, true},
		"role":                {accounts.User{RoleID: &role}, true},
		"roleless":            {accounts.User{}, false},
		"installer":           {accounts.User{IsSuperuser: true, IsInstallerUser: true}, false},
		"agent":               {accounts.User{RoleID: &role, AgentID: &agent}, false},
		"blocked snmp probe":  {accounts.User{RoleID: &role, BlockDashboardLogin: true}, false},
		"blocked superuser":   {accounts.User{IsSuperuser: true, BlockDashboardLogin: true}, false},
		"roleless installer":  {accounts.User{IsInstallerUser: true}, false},
		"roleless agent user": {accounts.User{AgentID: &agent}, false},
	} {
		if got := dashboardLoginAllowed(&tc.user); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestDashboardLoginStaffOnlyPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/v2/checkcreds/", s.login)
	app.Post("/v2/login/", s.login)
	password := securityPassword
	hash, _ := accounts.PasswordHash(&password)
	role, agent := int64(1), int64(9)
	for _, user := range []accounts.User{
		{ID: 10, Username: "roleless", IsActive: true, Password: hash, TOTPKey: ptrSecurity(securityTOTP)},
		{ID: 11, Username: "roleless-new", IsActive: true, Password: hash},
		{ID: 12, Username: "installer", IsActive: true, Password: hash, IsSuperuser: true, IsInstallerUser: true},
		{ID: 13, Username: "agent-user", IsActive: true, Password: hash, RoleID: &role, AgentID: &agent, TOTPKey: ptrSecurity(securityTOTP)},
		{ID: 14, Username: "snmp-probe-1", IsActive: true, Password: hash, RoleID: &role, BlockDashboardLogin: true},
	} {
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		creds := map[string]string{"username": user.Username, "password": securityPassword}
		securityCall(t, app, "POST", "/v2/checkcreds/", "", "", creds, 400)
		creds["twofactor"] = securityCode(securityTOTP)
		securityCall(t, app, "POST", "/v2/login/", "", "", creds, 400)
	}
	var issued int64
	if err := db.Model(&accounts.Token{}).Where("user_id >= 10").Count(&issued).Error; err != nil || issued != 0 {
		t.Fatalf("non-staff got %d tokens (%v)", issued, err)
	}
	// Staff with a role still log in.
	securityCall(t, app, "POST", "/v2/checkcreds/", "", "", map[string]string{"username": "owner", "password": securityPassword}, 200)
	securityCall(t, app, "POST", "/v2/login/", "", "", map[string]string{"username": "owner", "password": securityPassword, "twofactor": securityCode(securityTOTP)}, 200)
}

func staffSchemaDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("QDT_SECURITY_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set QDT_SECURITY_TEST_POSTGRES to a disposable local PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	t.Cleanup(func() { pool.Close() })
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	schema := fmt.Sprintf("staff_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	mesh, err := os.ReadFile("../../migrations/001_mesh_sync.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)),
		"SET LOCAL search_path TO " + schema,
		strings.NewReplacer("BEGIN;", "", "COMMIT;", "").Replace(string(mesh)),
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

func staffUser(t *testing.T, db *gorm.DB, username, email string, superuser bool, role, agent any) int64 {
	t.Helper()
	var id int64
	if err := db.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id,agent_id)
		VALUES ('',?,?,'','',?,false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?,?) RETURNING id`, superuser, username, email, role, agent).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSSOSignupStaffOnlyPostgres(t *testing.T) {
	db := staffSchemaDB(t)
	license := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer license.Close()
	previous := ssoCheckTokenURL
	ssoCheckTokenURL = license.URL
	defer func() { ssoCheckTokenURL = previous }()
	role := accounts.Role{Name: "Techniker"}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&role); err != nil {
		t.Fatal(err)
	}
	for _, field := range stmt.Schema.Fields { // role columns added by later migrations
		if field.DBName != "" && !db.Migrator().HasColumn(&role, field.DBName) {
			if err := db.Migrator().AddColumn(&role, field.Name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO core_codesigntoken(token) VALUES('license')").Error; err != nil {
		t.Fatal(err)
	}
	existing := staffUser(t, db, "jan", "jan@qdt.computer", false, role.ID, nil)
	staffUser(t, db, "norole", "norole@qdt.computer", false, nil, nil)
	h := &ssoHandlers{Server: &Server{DB: db, AgentAPIURL: "https://api.example.test", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, allowedDomains: ssoAllowedDomains("")}
	fiberApp := fiber.New()
	c := fiberApp.AcquireCtx(&fasthttp.RequestCtx{})
	defer fiberApp.ReleaseCtx(c)
	count := func(query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := db.Raw(query, args...).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	attempt := func(name string, app *ssoApp, identity *ssoIdentity, want string) *accounts.User {
		t.Helper()
		users, links, refusals := count("SELECT count(*) FROM accounts_user"), count("SELECT count(*) FROM socialaccount_socialaccount"), count("SELECT count(*) FROM logs_auditlog WHERE action='failed_login'")
		user, code, err := h.socialLogin(c, db, app, identity, time.Now().UTC())
		if err != nil || code != want {
			t.Fatalf("%s: code %q err %v, want %q", name, code, err, want)
		}
		if want == "" {
			return user
		}
		if count("SELECT count(*) FROM accounts_user") != users || count("SELECT count(*) FROM socialaccount_socialaccount") != links {
			t.Fatalf("%s: refused login created an account or link", name)
		}
		if want == "permission_denied" && count("SELECT count(*) FROM logs_auditlog WHERE action='failed_login'") != refusals+1 && !strings.Contains(name, "no role") {
			t.Fatalf("%s: refusal not audited", name)
		}
		return nil
	}
	app := staffApp(fmt.Sprint(role.ID))
	for name, identity := range staffRefusals() {
		attempt(name, app, identity, "permission_denied")
	}
	// A guest carrying a staff address must not attach to that staff account.
	guest := staffMember("jan@qdt.computer")
	guest.IDClaims["acct"] = float64(1)
	attempt("guest auto-connect", app, guest, "permission_denied")
	attempt("roleless auto-connect", app, staffMember("norole@qdt.computer"), "unknown")
	attempt("provider without role, no role", staffApp("null"), staffMember("neu@qdt.computer"), "permission_denied")
	if count("SELECT count(*) FROM logs_auditlog WHERE message LIKE '%' || ? || '%'", "eyJ") != 0 {
		t.Fatal("audit contains token material")
	}
	user := attempt("member signup", app, staffMember("tech@qdt.computer"), "")
	if user == nil || user.RoleID == nil || *user.RoleID != role.ID || user.IsSuperuser {
		t.Fatalf("member signup: %+v", user)
	}
	if user := attempt("member auto-connect", app, staffMember("jan@qdt.computer"), ""); user == nil || user.ID != existing {
		t.Fatal("member did not connect to own account")
	}
	// The linked account is still refused once the identity turns into a guest.
	linked := staffMember("jan@qdt.computer")
	linked.IDClaims["idp"] = "live.com"
	attempt("linked guest login", app, linked, "permission_denied")
}

// Portal contacts and RMM users share no credential: neither token type
// passes the other side's authentication.
func testPortalRMMSeparationPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	var staff, alice int64
	if err := db.Raw("SELECT id FROM accounts_user WHERE username='ticket-manager'").Scan(&staff).Error; err != nil || staff == 0 {
		t.Fatal("ticket-manager missing", err)
	}
	if err := db.Raw("SELECT id FROM go_service_contact WHERE email='alice@example.test'").Scan(&alice).Error; err != nil || alice == 0 {
		t.Fatal("alice missing", err)
	}
	knox := fmt.Sprintf("%064x", time.Now().UnixNano())
	digest, _ := accounts.TokenDigest(knox)
	if err := db.Exec("INSERT INTO knox_authtoken(digest,token_key,user_id,created,expiry) VALUES(?,?,?,now(),now()+interval '1 hour')", digest, knox[:8], staff).Error; err != nil {
		t.Fatal(err)
	}
	portal, token, err := newPortalToken(alice, "session", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Table("go_service_portal_token").Create(&token).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
		VALUES(41,'separation-device-41','Device41',1,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'','')`).Error; err != nil {
		t.Fatal(err)
	}
	agentUser := staffUser(t, db, "agent-separation", "", false, nil, 41)
	agentKey := strings.Repeat("ab", 20)
	if err := db.Exec("INSERT INTO authtoken_token(key,created,user_id) VALUES(?,now(),?)", agentKey, agentUser).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db, Auth: accounts.Authenticator{DB: db}, ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}, passwordExchange: &servicePasswordExchange{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	ok := func(c fiber.Ctx) error { return c.SendStatus(200) }
	app.Get("/rmm/token-only/", s.tokenAuthentication, ok)
	app.Get("/rmm/any/", s.authenticate, ok)
	call := func(path, authorization, apiKey, cookie string, want int) {
		t.Helper()
		req := httptest.NewRequest("GET", "https://api.example.test"+path, nil)
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		if apiKey != "" {
			req.Header.Set("X-API-KEY", apiKey)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: portalCookie, Value: cookie})
			req.AddCookie(&http.Cookie{Name: "sessionid", Value: cookie})
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("GET %s auth=%q key=%q cookie=%v: %d want %d", path, authorization, apiKey, cookie != "", res.StatusCode, want)
		}
	}
	me := "/service_desk/portal/me/"
	call(me, "", "", portal, 200)
	call("/rmm/token-only/", "Token "+knox, "", "", 200)
	for _, path := range []string{"/rmm/token-only/", "/rmm/any/"} {
		call(path, "", "", portal, 401)
		call(path, "Token "+portal, "", "", 401)
		call(path, "Bearer "+portal, "", "", 401)
		call(path, "", portal, "", 401)
		call(path, "Token "+agentKey, "", "", 401)
	}
	call(me, "", "", knox, 401)
	call(me, "Token "+knox, "", "", 401)
	call(me, "Bearer "+knox, "", "", 401)
	call(me, "Token "+agentKey, "", "", 401)
	call(me, "Bearer "+agentKey, "", "", 401)
	// The device session endpoint takes only agent tokens, never Knox tokens.
	req := httptest.NewRequest("POST", "https://api.example.test/api/v3/support/session/", nil)
	req.Header.Set("Authorization", "Token "+knox)
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("knox token opened a device session: %d", res.StatusCode)
	}
}
