package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// Widerrufbare Installer-Token: Widerruf, Ablauf und Nutzungslimit gelten sofort;
// Token ohne Nonce (vor dieser Änderung ausgestellt) bis zu ihrem Ablauf.
func TestInstallerTokensPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.Login.SecretKey = strings.Repeat("s", 32)
	f.s.registerAgentInstaller(f.app)
	f.s.registerAgentEnrollment(f.app)
	f.exec(`UPDATE accounts_role SET can_install_agents=true WHERE id=7`)

	issue := func(site int, maxUses any) (string, string) {
		t.Helper()
		nonce := uuid.NewString()
		f.exec(`INSERT INTO qdt_installer_token(id,user_id,site_id,client_id,monitoring_type,created_by,expires_at,max_uses) VALUES(?,9,?,1,'server','scoped',now()+interval '1 hour',?)`, nonce, site, maxUses)
		token, err := signInstaller(installerScope{User: 9, Site: int64(site), MonitoringType: "server", Expires: time.Now().Add(time.Hour).Unix(), Nonce: nonce}, f.s.Login.SecretKey)
		if err != nil {
			t.Fatal(err)
		}
		return nonce, token
	}
	enroll := func(token, path, body string, want int) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Token "+token)
		res, err := f.app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: status %d want %d", method, path, res.StatusCode, want)
		}
	}
	check := func(token string, want int) { t.Helper(); enroll(token, "/api/v3/installer/", "", want) }

	legacy, err := signInstaller(installerScope{User: 9, Site: 11, MonitoringType: "server", Expires: time.Now().Add(time.Hour).Unix()}, f.s.Login.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	check(legacy, 200)
	expiredLegacy, _ := signInstaller(installerScope{User: 9, Site: 11, MonitoringType: "server", Expires: time.Now().Add(-time.Second).Unix()}, f.s.Login.SecretKey)
	check(expiredLegacy, 401)
	unknown, _ := signInstaller(installerScope{User: 9, Site: 11, MonitoringType: "server", Expires: time.Now().Add(time.Hour).Unix(), Nonce: uuid.NewString()}, f.s.Login.SecretKey)
	check(unknown, 401)

	revoked, revokedToken := issue(11, nil)
	check(revokedToken, 200)
	expired, expiredToken := issue(11, nil)
	f.exec(`UPDATE qdt_installer_token SET expires_at=now()-interval '1 second' WHERE id=?`, expired)
	check(expiredToken, 401)

	// Nutzungslimit: zählt nur echte Registrierungen, atomar im selben UPDATE.
	limited, limitedToken := issue(11, 1)
	agent := func(i int) string {
		return `{"agent_id":"installer-token-agent-` + string(rune('a'+i)) + `-abcdef","hostname":"h","monitoring_type":"server","description":"","goarch":"amd64","plat":"linux","site":11}`
	}
	enroll(limitedToken, "/api/v3/newagent/", agent(0), 200)
	if f.count("qdt_installer_token", "id=? AND use_count=1 AND last_used_at IS NOT NULL", limited) != 1 {
		t.Fatal("enrollment not counted")
	}
	check(limitedToken, 401)
	if err := consumeInstallerToken(f.tx, limited, 9); err == nil || f.count("qdt_installer_token", "id=? AND use_count=1", limited) != 1 {
		t.Fatal("max_uses exceeded")
	}
	f.exec(`UPDATE qdt_installer_token SET max_uses=3 WHERE id=?`, limited)
	if err := consumeInstallerToken(f.tx, limited, 10); err == nil {
		t.Fatal("token consumed for another user")
	}
	for range 2 {
		if err := consumeInstallerToken(f.tx, limited, 9); err != nil {
			t.Fatal(err)
		}
	}
	if err := consumeInstallerToken(f.tx, limited, 9); err == nil || f.count("qdt_installer_token", "id=? AND use_count=3", limited) != 1 {
		t.Fatal("max_uses exceeded")
	}

	// Liste nach Kunde/Standort; Token selbst nie enthalten.
	hidden, _ := issue(12, nil)
	if body := f.call("GET", "/agents/installer/tokens/", "scoped-key", "", 200); strings.Contains(body, hidden) || !strings.Contains(body, revoked) || strings.Contains(body, "qdti1") {
		t.Fatal(body)
	}
	if body := f.call("GET", "/agents/installer/tokens/", "admin-key", "", 200); !strings.Contains(body, hidden) || !strings.Contains(body, `"max_uses":3`) {
		t.Fatal(body)
	}
	f.call("DELETE", "/agents/installer/tokens/"+hidden+"/", "scoped-key", "", 404)
	f.call("DELETE", "/agents/installer/tokens/"+revoked+"/", "scoped-key", "", 204)
	f.call("DELETE", "/agents/installer/tokens/"+revoked+"/", "scoped-key", "", 204)
	if f.count("logs_auditlog", "action='installer_token_revoke' AND username='scoped'") != 1 || f.count("qdt_installer_token", "id=? AND revoked_by='scoped' AND revoked_at IS NOT NULL", revoked) != 1 {
		t.Fatal("revocation not stored or audited once")
	}
	check(revokedToken, 401)
	enroll(revokedToken, "/api/v3/newagent/", agent(1), 401)
	if body := f.call("GET", "/agents/installer/tokens/", "scoped-key", "", 200); !strings.Contains(body, `"revoked_by":"scoped"`) {
		t.Fatal(body)
	}

	// Ohne Berechtigung weder Liste noch Widerruf; max_uses wird vor allem anderen geprüft.
	f.exec(`UPDATE accounts_role SET can_install_agents=false WHERE id=7`)
	f.call("GET", "/agents/installer/tokens/", "scoped-key", "", 403)
	f.call("DELETE", "/agents/installer/tokens/"+limited+"/", "scoped-key", "", 403)
	for _, n := range []string{"0", "10001"} {
		f.call("POST", "/agents/installer/", "admin-key", `{"installMethod":"bash","site":11,"client":1,"expires":1,"agenttype":"server","plat":"linux","goarch":"amd64","max_uses":`+n+`}`, 400)
	}
	f.call("POST", "/agents/installer/", "admin-key", `{"installMethod":"exe","site":11,"client":1,"expires":1,"agenttype":"server","plat":"windows","goarch":"amd64","max_uses":5}`, 400)
}
