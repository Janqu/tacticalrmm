package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"golang.org/x/net/websocket"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const securityPassword = "Local-security-test-only-2026"
const securityTOTP = "JBSWY3DPEHPK3PXP"

func accountSecurityDB(t *testing.T) *gorm.DB {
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
	schema := fmt.Sprintf("security_test_%d", time.Now().UnixNano())
	for _, sql := range []string{"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.Token{}, &accounts.APIKey{}, &accounts.Session{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"CREATE TABLE socialaccount_socialaccount (user_id bigint)",
		"CREATE TABLE core_coresettings (id bigint,block_local_user_logon boolean)",
		"INSERT INTO core_coresettings VALUES(1,false)",
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"046_mcp_oauth.sql", "091_rustdesk_oidc.sql", "152_totp_last_counter.sql"} {
		migration, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(string(migration)).Error; err != nil {
			t.Fatal(err)
		}
	}
	password := securityPassword
	hash, err := accounts.PasswordHash(&password)
	if err != nil {
		t.Fatal(err)
	}
	role := accounts.Role{ID: 1, CanListApiKeys: true, CanManageApiKeys: true, CanUseMCP: true}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	for _, user := range []accounts.User{
		{ID: 1, Username: "owner", IsActive: true, Password: hash, TOTPKey: ptrSecurity(securityTOTP), RoleID: &role.ID},
		{ID: 2, Username: "admin", IsActive: true, Password: hash, TOTPKey: ptrSecurity(securityTOTP), IsSuperuser: true},
		{ID: 3, Username: "new-user", IsActive: true, Password: hash, IsSuperuser: true},
	} {
		if err := tx.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

func ptrSecurity(s string) *string { return &s }

func securitySession(t *testing.T, db *gorm.DB, user int64, setup bool) string {
	t.Helper()
	raw := fmt.Sprintf("%064x", time.Now().UnixNano())
	digest, _ := accounts.TokenDigest(raw)
	expiry := time.Now().Add(time.Minute)
	if err := db.Create(&accounts.Token{Digest: digest, TokenKey: raw[:8], UserID: user, SetupOnly: setup, Created: time.Now(), Expiry: &expiry}).Error; err != nil {
		t.Fatal(err)
	}
	return raw
}

func securityCall(t *testing.T, app *fiber.App, method, path, token, key string, input any, status int) (string, *fiber.Cookie) {
	t.Helper()
	raw, _ := json.Marshal(input)
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Token "+token)
	}
	if key != "" {
		req.Header.Set("X-API-KEY", key)
	}
	res, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != status {
		t.Fatalf("%s %s: got %d %s, want %d", method, path, res.StatusCode, body, status)
	}
	if strings.Contains(res.Header.Get("Set-Cookie"), "sessionid=") {
		return string(body), &fiber.Cookie{Name: "sessionid"}
	}
	return string(body), nil
}

func securityCode(secret string) string { return securityCodeAt(secret, 0) }

// securityCodeAt returns the code steps 30-second steps away from now.
func securityCodeAt(secret string, steps int64) string {
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(time.Now().Unix()/30+steps))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:offset+4])&0x7fffffff)%1000000)
}

func securityServer(db *gorm.DB) *Server {
	return &Server{DB: db, Auth: accounts.Authenticator{DB: db}, TOTPIssuer: "test.local", Login: LoginConfig{SecretKey: "local-test-signing-key"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestAccountSecuritySetupPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	testSecretKeys(t) // the TOTP key is sealed on setup (migration 151)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/v2/checkcreds/", s.login)
	app.Post("/v2/login/", s.login)
	app.Post("/setup", s.setupAuthentication, s.setupTOTP)
	app.Get("/protected", s.authenticate, func(c fiber.Ctx) error { return c.SendStatus(200) })
	app.Get("/ws", s.wsAuthenticate, func(c fiber.Ctx) error { return c.SendStatus(200) })
	body, cookie := securityCall(t, app, "POST", "/v2/checkcreds/", "", "", map[string]string{"username": "new-user", "password": securityPassword}, 200)
	var ticket struct {
		Setup string `json:"setup_token"`
		Token string `json:"token"`
	}
	json.Unmarshal([]byte(body), &ticket)
	if ticket.Setup == "" || ticket.Token != "" || cookie != nil {
		t.Fatal("setup issued a full session")
	}
	digest, _ := accounts.TokenDigest(ticket.Setup)
	var before accounts.Token
	if err := db.First(&before, "digest=?", digest).Error; err != nil {
		t.Fatal(err)
	}
	if !before.SetupOnly || before.Expiry == nil || before.Expiry.After(time.Now().Add(3*time.Minute)) {
		t.Fatal("invalid setup expiry/purpose")
	}
	securityCall(t, app, "GET", "/protected", ticket.Setup, "", nil, 401)
	securityCall(t, app, "GET", "/ws?access_token="+ticket.Setup, "", "", nil, 401)
	body, _ = securityCall(t, app, "POST", "/setup", ticket.Setup, "", nil, 200)
	var setup struct {
		Secret string `json:"totp_key"`
	}
	json.Unmarshal([]byte(body), &setup)
	if setup.Secret == "" {
		t.Fatal("missing provisioning secret")
	}
	var after accounts.Token
	if err := db.First(&after, "digest=?", digest).Error; err != nil {
		t.Fatal(err)
	}
	if !before.Expiry.Equal(*after.Expiry) {
		t.Fatal("setup ticket auto-refreshed")
	}
	securityCall(t, app, "GET", "/protected", ticket.Setup, "", nil, 401)
	body, _ = securityCall(t, app, "POST", "/v2/login/", "", "", map[string]string{"username": "new-user", "password": securityPassword, "twofactor": securityCode(setup.Secret)}, 200)
	json.Unmarshal([]byte(body), &ticket)
	if ticket.Token == "" {
		t.Fatal("confirmed MFA did not issue session")
	}
	securityCall(t, app, "GET", "/protected", ticket.Token, "", nil, 200)
	securityCall(t, app, "POST", "/setup", ticket.Setup, "", nil, 401)
	expired := securitySession(t, db, 3, true)
	d, _ := accounts.TokenDigest(expired)
	if err := db.Model(&accounts.Token{}).Where("digest=?", d).Update("expiry", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	securityCall(t, app, "POST", "/setup", expired, "", nil, 401)
	stale := securitySession(t, db, 3, true)
	p, err := s.Auth.AuthenticateSetup(context.Background(), "Token "+stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Where("digest=?", p.Token.Digest).Delete(&accounts.Token{}).Error; err != nil {
		t.Fatal(err)
	}
	app.Post("/stale-setup", func(c fiber.Ctx) error { c.Locals("principal", p); return s.setupTOTP(c) })
	securityCall(t, app, "POST", "/stale-setup", "", "", nil, 401)
}

func TestAccountSecurityKeysPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := New(db, s.Logger, Config{})
	owner := securitySession(t, db, 1, false)
	admin := securitySession(t, db, 2, false)
	if err := db.Create(&accounts.APIKey{Name: "admin-key", UserID: 2, Key: accounts.HashAPIKey("private-admin-key")}).Error; err != nil {
		t.Fatal(err)
	}
	body, _ := securityCall(t, app, "GET", "/accounts/apikeys/", owner, "", nil, 200)
	if strings.Contains(body, "private-admin-key") || strings.Contains(body, "sha256:") || strings.Contains(body, `"key":`) {
		t.Fatal("list disclosed credentials")
	}
	securityCall(t, app, "POST", "/accounts/apikeys/", owner, "", map[string]any{"name": "foreign", "user": 2}, 403)
	securityCall(t, app, "PUT", "/accounts/apikeys/1/", owner, "", map[string]any{"user": 1}, 403)
	securityCall(t, app, "DELETE", "/accounts/apikeys/1/", owner, "", nil, 403)
	body, _ = securityCall(t, app, "POST", "/accounts/apikeys/", owner, "", map[string]any{"name": "own", "user": 1}, 200)
	var created struct {
		Key string `json:"key"`
	}
	json.Unmarshal([]byte(body), &created)
	if len(created.Key) != 32 {
		t.Fatal("new key was not shown once")
	}
	var key accounts.APIKey
	if err := db.Where("name=?", "own").First(&key).Error; err != nil {
		t.Fatal(err)
	}
	if key.Key != accounts.HashAPIKey(created.Key) {
		t.Fatal("stored raw credential")
	}
	if _, err := s.Auth.Authenticate(context.Background(), "", created.Key, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Auth.Authenticate(context.Background(), "", key.Key, false); err == nil {
		t.Fatal("stored hash was replayable")
	}
	securityCall(t, app, "PUT", fmt.Sprintf("/accounts/apikeys/%d/", key.ID), owner, "", map[string]any{"user": 2}, 403)
	securityCall(t, app, "PUT", fmt.Sprintf("/accounts/apikeys/%d/", key.ID), owner, "", map[string]any{"name": "renamed"}, 200)
	securityCall(t, app, "POST", "/accounts/apikeys/", admin, "", map[string]any{"name": "admin-managed", "user": 1}, 200)
}

func TestAccountSecurityResetPostgres(t *testing.T) {
	for _, path := range []string{"/accounts/resetpw/", "/accounts/reset2fa/", "/accounts/users/reset/", "/accounts/users/reset_totp/"} {
		t.Run(path, func(t *testing.T) {
			db := accountSecurityDB(t)
			s := securityServer(db)
			app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
			if path == "/accounts/resetpw/" {
				app.Put(path, s.tokenAuthentication, s.resetPassword)
			} else if path == "/accounts/reset2fa/" {
				app.Put(path, s.tokenAuthentication, s.resetTwoFactor)
			} else {
				app.Add([]string{"POST", "PUT"}, path, s.tokenAuthentication, s.userAction)
			}
			token := securitySession(t, db, 1, false)
			stolen := securitySession(t, db, 1, false)
			securitySession(t, db, 1, true)
			other := securitySession(t, db, 2, false)
			if err := db.Create(&accounts.APIKey{Name: "own", UserID: 1, Key: accounts.HashAPIKey("own-api-key")}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&mcpOAuthClient{ID: "client", Name: "test", RedirectURIs: json.RawMessage(`[]`)}).Error; err != nil {
				t.Fatal(err)
			}
			userID := int64(1)
			grant := mcpOAuthGrant{ID: "grant", ClientID: "client", UserID: &userID, Approved: true, ExpiresAt: time.Now().Add(time.Hour)}
			if err := db.Create(&grant).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&mcpOAuthToken{Hash: mcpOAuthHash("oauth-access"), GrantID: grant.ID, Kind: "access", ExpiresAt: grant.ExpiresAt}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := s.authenticateMCPCredential(context.Background(), "Bearer oauth-access"); err != nil {
				t.Fatal("OAuth fixture is not usable", err)
			}
			rustdesk := rustDeskOIDCGrant{ID: "rustdesk", UserID: &userID, Approved: true, ExpiresAt: time.Now().Add(30 * 24 * time.Hour)}
			if err := db.Create(&rustdesk).Error; err != nil {
				t.Fatal(err)
			}
			method := "PUT"
			if path == "/accounts/users/reset/" {
				method = "POST"
			}
			input := map[string]any{"id": 1, "password": "New-test-password", "current_password": "wrong", "twofactor": securityCode(securityTOTP)}
			securityCall(t, app, method, path, "", "own-api-key", input, 401)
			securityCall(t, app, method, path, token, "", input, 403)
			input["current_password"] = securityPassword
			input["twofactor"] = "invalid"
			securityCall(t, app, method, path, token, "", input, 403)
			if _, err := s.Auth.Authenticate(context.Background(), "Token "+stolen, "", true); err != nil {
				t.Fatal("failed reset revoked session")
			}
			input["twofactor"] = securityCode(securityTOTP)
			securityCall(t, app, method, path, token, "", input, 200)
			for _, raw := range []string{token, stolen} {
				if _, err := s.Auth.Authenticate(context.Background(), "Token "+raw, "", true); err == nil {
					t.Fatal("reset left session usable")
				}
			}
			if _, err := s.Auth.Authenticate(context.Background(), "Token "+other, "", true); err != nil {
				t.Fatal("reset revoked another user's session")
			}
			if err := db.First(&grant, "id=?", grant.ID).Error; err != nil || !grant.Revoked {
				t.Fatal("OAuth family not revoked", err)
			}
			if _, err := s.authenticateMCPCredential(context.Background(), "Bearer oauth-access"); err == nil {
				t.Fatal("OAuth access survived reset")
			}
			if err := db.First(&rustdesk, "id=?", rustdesk.ID).Error; err != nil || !rustdesk.Revoked {
				t.Fatal("RustDesk OIDC family not revoked", err)
			}
			var count int64
			if err := db.Model(&accounts.Token{}).Where("user_id=1").Count(&count).Error; err != nil || count != 0 {
				t.Fatal("setup/session survived reset", err)
			}
		})
	}
}

func TestAccountSecurityMigrationPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	old := securitySession(t, db, 1, false)
	if err := db.Model(&accounts.User{}).Where("id=3").Update("is_installer_user", true).Error; err != nil {
		t.Fatal(err)
	}
	installer := securitySession(t, db, 3, false)
	installerDigest, _ := accounts.TokenDigest(installer)
	if err := db.Exec("CREATE TABLE deployment_fixture (token text REFERENCES knox_authtoken(digest))").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO deployment_fixture VALUES(?)", installerDigest).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE knox_authtoken DROP COLUMN setup_only").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&accounts.APIKey{Name: "legacy", UserID: 1, Key: "legacy-original-key"}).Error; err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/052_account_security.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	s := securityServer(db)
	if _, err := s.Auth.Authenticate(context.Background(), "Token "+old, "", true); err == nil {
		t.Fatal("ambiguous old token survived migration")
	}
	if _, err := s.Auth.Authenticate(context.Background(), "", "legacy-original-key", false); err != nil {
		t.Fatal("migration broke existing integration key", err)
	}
	if _, err := s.Auth.Authenticate(context.Background(), "Token "+installer, "", true); err != nil {
		t.Fatal("migration broke installer token", err)
	}
	newToken := securitySession(t, db, 1, false)
	if err := db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.Auth.Authenticate(context.Background(), "Token "+newToken, "", true); err != nil {
		t.Fatal("replayed migration revoked new session", err)
	}
}

func TestAccountSecurityReauthenticationThrottlePostgres(t *testing.T) {
	db := accountSecurityDB(t)
	addr := os.Getenv("QDT_SECURITY_TEST_REDIS")
	if addr == "" {
		t.Skip("set QDT_SECURITY_TEST_REDIS to a disposable local Redis address")
	}
	cache := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { cache.Close() })
	app := New(db, securityServer(db).Logger, Config{Login: LoginConfig{SecretKey: "test", Redis: cache, ThrottlePrefix: fmt.Sprintf("security-test:%d:", time.Now().UnixNano()), LoginMinute: 2, LoginDay: 10}})
	tokens := []string{securitySession(t, db, 1, false), securitySession(t, db, 1, false)}
	input := map[string]any{"id": 1, "password": nil, "current_password": "", "twofactor": ""}
	securityCall(t, app, "PUT", "/accounts/resetpw/", tokens[0], "", input, 403)
	securityCall(t, app, "PUT", "/accounts/users/reset_totp/", tokens[1], "", input, 403)
	securityCall(t, app, "PUT", "/accounts/reset2fa/", tokens[0], "", input, 429)
}

func TestAccountSecuritySocketRevocationPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	token := securitySession(t, db, 1, false)
	url, done := serveWS(t, func(w *wsConn) {
		stop := watchWSAuthorization(w, func(ctx context.Context) error {
			_, err := s.Auth.Authenticate(ctx, "Token "+token, "", true)
			return err
		})
		defer stop()
		w.receive()
	})
	ws := dialWS(t, url)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Put("/reset", s.tokenAuthentication, s.resetPassword)
	securityCall(t, app, "PUT", "/reset", token, "", map[string]string{"password": "new-password", "current_password": securityPassword, "twofactor": securityCode(securityTOTP)}, 200)
	ws.SetReadDeadline(time.Now().Add(7 * time.Second))
	var frame string
	err := websocket.Message.Receive(ws, &frame)
	if err == nil {
		t.Fatal("revoked socket stayed open")
	}
	if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatal("revocation did not close idle socket")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("socket watcher did not stop")
	}
}

func TestAccountSecurityResetRollbackPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Put("/reset", s.tokenAuthentication, s.resetPassword)
	token := securitySession(t, db, 1, false)
	if err := db.Exec(`CREATE FUNCTION reject_revocation() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected revocation failure'; END $$;
        CREATE TRIGGER reject_revocation BEFORE DELETE ON knox_authtoken FOR EACH ROW EXECUTE FUNCTION reject_revocation()`).Error; err != nil {
		t.Fatal(err)
	}
	securityCall(t, app, "PUT", "/reset", token, "", map[string]string{"password": "new-password", "current_password": securityPassword, "twofactor": securityCode(securityTOTP)}, 500)
	var user accounts.User
	if err := db.First(&user, 1).Error; err != nil {
		t.Fatal(err)
	}
	if valid, _ := accounts.VerifyPassword(securityPassword, user.Password); !valid {
		t.Fatal("failed revocation left changed password")
	}
	if _, err := s.Auth.Authenticate(context.Background(), "Token "+token, "", true); err != nil {
		t.Fatal("failed reset lost original session", err)
	}
}

func TestMobileSessionLifetimePostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/v2/checkcreds/", s.login)
	app.Post("/v2/login/", s.login)
	app.Post("/logout/", s.setupAuthentication, s.logout)
	app.Get("/protected", s.authenticate, func(c fiber.Ctx) error { return c.SendStatus(200) })
	for _, tc := range []struct {
		name   string
		mobile any
		ttl    time.Duration
	}{
		{"browser", false, accounts.TokenTTL},
		{"mobile", true, 30 * 24 * time.Hour},
		{"invalid flag", "true", accounts.TokenTTL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Every TOTP code works once; allow the same code for each case.
			if err := db.Exec("UPDATE accounts_user SET totp_last_counter = NULL").Error; err != nil {
				t.Fatal(err)
			}
			body, _ := securityCall(t, app, "POST", "/v2/login/", "", "", map[string]any{"username": "owner", "password": securityPassword, "twofactor": securityCode(securityTOTP), "mobile": tc.mobile}, 200)
			var response struct {
				Token string `json:"token"`
			}
			if err := json.Unmarshal([]byte(body), &response); err != nil || response.Token == "" {
				t.Fatal("missing token", err)
			}
			digest, _ := accounts.TokenDigest(response.Token)
			var token accounts.Token
			if err := db.First(&token, "digest=?", digest).Error; err != nil {
				t.Fatal(err)
			}
			if token.SetupOnly || token.Expiry == nil || token.Expiry.Sub(token.Created) != tc.ttl {
				t.Fatal("incorrect token lifetime/purpose")
			}
			securityCall(t, app, "GET", "/protected", response.Token, "", nil, 200)
			var after accounts.Token
			if err := db.First(&after, "digest=?", digest).Error; err != nil {
				t.Fatal(err)
			}
			if !after.Expiry.Equal(*token.Expiry) {
				t.Fatal("request shortened session lifetime")
			}
			securityCall(t, app, "POST", "/logout/", response.Token, "", nil, 204)
			securityCall(t, app, "GET", "/protected", response.Token, "", nil, 401)
		})
	}
	securityCall(t, app, "POST", "/v2/login/", "", "", map[string]any{"username": "owner", "password": securityPassword, "twofactor": "invalid", "mobile": true}, 400)
	body, _ := securityCall(t, app, "POST", "/v2/checkcreds/", "", "", map[string]any{"username": "new-user", "password": securityPassword, "mobile": true}, 200)
	var setup struct {
		Token string `json:"setup_token"`
	}
	json.Unmarshal([]byte(body), &setup)
	digest, _ := accounts.TokenDigest(setup.Token)
	var token accounts.Token
	if err := db.First(&token, "digest=?", digest).Error; err != nil {
		t.Fatal(err)
	}
	if !token.SetupOnly || token.Expiry == nil || token.Expiry.Sub(token.Created) != 3*time.Minute {
		t.Fatal("mobile flag extended setup token")
	}
	securityCall(t, app, "GET", "/protected", setup.Token, "", nil, 401)
}

// N5: a TOTP code is accepted once, only within +/-1 step, and never for an
// older step than the last accepted one.
func TestTOTPReplayRejectedPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/v2/login/", s.login)
	login := func(code string, status int) {
		t.Helper()
		securityCall(t, app, "POST", "/v2/login/", "", "", map[string]any{"username": "owner", "password": securityPassword, "twofactor": code}, status)
	}
	login(securityCodeAt(securityTOTP, -2), 400) // outside the window
	login(securityCodeAt(securityTOTP, 0), 200)
	login(securityCodeAt(securityTOTP, 0), 400)  // replay
	login(securityCodeAt(securityTOTP, -1), 400) // older step than the last one
	login(securityCodeAt(securityTOTP, 1), 200)
}
