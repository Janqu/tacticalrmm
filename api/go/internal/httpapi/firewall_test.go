package httpapi

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func firewallStatusCode(err error) int {
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return fe.Code
	}
	return 0
}

// firewallTestConfig is the agent's firewallconfig reply for xml.
func firewallTestConfig(xml string) (map[string]any, string) {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(xml))
	w.Close()
	sum := sha256.Sum256([]byte(xml))
	sha := hex.EncodeToString(sum[:])
	return map[string]any{"supported": true, "sha256": sha, "modified": "2026-12-13T10:00:00Z", "size": int64(len(xml)),
		"unchanged": false, "data_b64": base64.StdEncoding.EncodeToString(gz.Bytes()), "error": ""}, sha
}

func TestDecodeFirewallStatus(t *testing.T) {
	reply := map[string]any{"supported": true, "appliance": "opnsense", "version": "25.7.3", "checked_at": "2026-12-13T10:00:00Z",
		"gateways": []any{map[string]any{"name": "WAN_DHCP", "interface": "wan", "status": "online", "delay_ms": 3.2, "loss_pct": int64(0)}},
		"carp":     map[string]any{"enabled": true, "demotion": int64(0)},
		"tunnels":  []any{map[string]any{"kind": "wireguard", "name": "wg0", "peer": "abc", "status": "up", "last_handshake": "2026-12-13T09:59:00Z", "rx_bytes": int64(12)}},
		"services": []any{map[string]any{"id": "unbound", "name": "unbound", "running": true}},
		"firmware": map[string]any{"updates_available": true, "packages": int64(3)}, "config_sha256": "ab", "errors": nil}
	st, err := decodeFirewallStatus(reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Gateways[0].DelayMS == nil || *st.Gateways[0].DelayMS != 3.2 || st.Gateways[0].StddevMS != nil || *st.Tunnels[0].RxBytes != 12 ||
		st.Tunnels[0].LastHandshake == nil || st.CARP.VHIDs == nil || st.Errors == nil || !st.Firmware.UpdatesAvailable || st.Firmware.Packages != 3 {
		t.Fatalf("unexpected status %+v", st)
	}
	if st, err := decodeFirewallStatus(map[string]any{"supported": false}, nil); err != nil || st.Supported || st.Gateways == nil {
		t.Fatalf("unsupported: %+v %v", st, err)
	}
	for name, c := range map[string]struct {
		reply any
		err   error
		code  int
	}{
		"no checked_at": {map[string]any{"supported": true}, nil, 502},
		"not a map":     {[]any{}, nil, 502},
		"bad type":      {map[string]any{"supported": "yes"}, nil, 502},
		"timeout":       {nil, agentbus.ErrTimeout, 504},
		"unavailable":   {nil, agentbus.ErrUnavailable, 503},
	} {
		if _, err := decodeFirewallStatus(c.reply, c.err); firewallStatusCode(err) != c.code {
			t.Errorf("%s: %v, want %d", name, err, c.code)
		}
	}
}

func TestDecodeFirewallConfig(t *testing.T) {
	reply, sha := firewallTestConfig("<opnsense>\n</opnsense>\n")
	got, err := decodeFirewallConfig(reply, nil, "")
	if err != nil || !got.Supported || got.Unchanged || got.SHA256 != sha || len(got.gz) == 0 || got.Modified.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := decodeFirewallConfig(map[string]any{"supported": true, "sha256": strings.ToUpper(sha), "unchanged": true}, nil, sha); err != nil || !got.Unchanged || got.gz != nil {
		t.Fatalf("unchanged: %+v %v", got, err)
	}
	if got, err := decodeFirewallConfig(map[string]any{"supported": false}, nil, ""); err != nil || got.Supported {
		t.Fatalf("unsupported: %+v %v", got, err)
	}
	bad := func(mutate func(map[string]any), known string) {
		t.Helper()
		r, _ := firewallTestConfig("<opnsense/>")
		mutate(r)
		if _, err := decodeFirewallConfig(r, nil, known); firewallStatusCode(err) != 502 {
			t.Fatalf("accepted %v: %v", r, err)
		}
	}
	bad(func(r map[string]any) { r["sha256"] = strings.Repeat("0", 64) }, "")
	bad(func(r map[string]any) { r["sha256"] = "x" }, "")
	bad(func(r map[string]any) { r["size"] = int64(1) }, "")
	bad(func(r map[string]any) { r["data_b64"] = "!!" }, "")
	bad(func(r map[string]any) { r["data_b64"] = base64.StdEncoding.EncodeToString([]byte("plain")) }, "")
	bad(func(r map[string]any) { r["unchanged"] = true }, "") // unchanged without a known hash
	bad(func(r map[string]any) { r["error"] = "config.xml too large" }, "")

	big := strings.Repeat("a", firewallConfigMax+1)
	r, _ := firewallTestConfig(big)
	if _, err := decodeFirewallConfig(r, nil, ""); err == nil || !strings.Contains(err.Error(), "10 MiB") {
		t.Fatalf("oversized config: %v", err)
	}
}

func TestUnifiedDiff(t *testing.T) {
	from := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\nm\n"
	to := "a\nB\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\nm\nn\n"
	want := `--- old
+++ new
@@ -1,5 +1,5 @@
 a
-b
+B
 c
 d
 e
@@ -11,3 +11,4 @@
 k
 l
 m
+n
`
	if got := unifiedDiff("old", "new", from, to, 1<<20); got != want {
		t.Fatalf("diff:\n%s", got)
	}
	if got := unifiedDiff("old", "new", from, from, 1<<20); got != "--- old\n+++ new\n" {
		t.Fatalf("identical:\n%s", got)
	}
	if got := unifiedDiff("old", "new", "", "x\n", 1<<20); !strings.Contains(got, "@@ -0,0 +1,1 @@\n+x\n") {
		t.Fatalf("from empty:\n%s", got)
	}
	if got := unifiedDiff("old", "new", from, to, 40); !strings.HasSuffix(got, "... diff truncated\n") {
		t.Fatalf("not truncated:\n%s", got)
	}
	// The edit script must turn a into b, including when Myers gives up.
	for _, c := range []struct{ a, b []string }{
		{strings.Split("x a b c y a b", " "), strings.Split("c b a b a c", " ")},
		{strings.Split(strings.Repeat("p ", 3000), " "), strings.Split(strings.Repeat("q ", 3000), " ")},
	} {
		var gotA, gotB []string
		for _, e := range diffLines(c.a, c.b) {
			if e.op != '+' {
				gotA = append(gotA, e.text)
			}
			if e.op != '-' {
				gotB = append(gotB, e.text)
			}
		}
		if strings.Join(gotA, " ") != strings.Join(c.a, " ") || strings.Join(gotB, " ") != strings.Join(c.b, " ") {
			t.Fatalf("edit script does not reproduce inputs")
		}
	}
	// Myers' paper example: ABCABBA -> CBABAC needs 5 edits.
	edits := 0
	for _, e := range diffLines(strings.Split("a b c a b b a", " "), strings.Split("c b a b a c", " ")) {
		if e.op != ' ' {
			edits++
		}
	}
	if edits != 5 {
		t.Fatalf("Myers found %d edits, want 5", edits)
	}
}

func TestFirewallActionValidation(t *testing.T) {
	s := &Server{}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		role := &accounts.Role{ID: 2}
		if c.Get("X-Svc") != "" {
			role.CanManageWinsvcs = true
		}
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, Username: "tech"}, Role: role})
		return c.Next()
	})
	app.Post("/agents/:agent_id/firewall/actions/", s.firewallAction)
	app.Get("/agents/:agent_id/firewall/configs/", s.firewallConfigs)
	for _, c := range []struct {
		body string
		svc  bool
		want int
	}{
		{`{"action":"reboot"}`, true, 400},
		{`{"action":"service_restart"}`, true, 400},
		{`{"action":"service_restart","service":"a;b"}`, true, 400},
		{`{"action":"service_restart","service":"unbound","service_id":"x y"}`, true, 400},
		{`{"action":"firmware_check","service":"unbound"}`, true, 400},
		{`{"action":"service_restart","service":"unbound"}`, false, 403},
		{`{"action":"firmware_update"}`, true, 403},
		{`not json`, true, 400},
	} {
		req := httptest.NewRequest("POST", "/agents/agent-visible-abcdefghijklmnop/firewall/actions/", strings.NewReader(c.body))
		if c.svc {
			req.Header.Set("X-Svc", "1")
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", c.body, res.StatusCode, c.want)
		}
	}
	res, err := app.Test(httptest.NewRequest("GET", "/agents/agent-visible-abcdefghijklmnop/firewall/configs/", nil))
	if err != nil || res.StatusCode != 403 {
		t.Fatalf("non-admin config list: %v %v", res.StatusCode, err)
	}
}

func TestFirewallConfigPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SIEM_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_SIEM_TEST_POSTGRES to a disposable local PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	migration, err := os.ReadFile("../../migrations/139_firewall_config.sql")
	if err != nil {
		t.Fatal(err)
	}
	const fw = "fw-agent-abcdefghijklmnopq"
	nonce := time.Now().UnixNano()
	for _, statement := range []string{
		fmt.Sprintf("CREATE SCHEMA firewall_%d", nonce),
		fmt.Sprintf("SET LOCAL search_path TO firewall_%d", nonce),
		`CREATE TABLE agents_agent(id integer PRIMARY KEY, agent_id text, site_id bigint, plat text, last_seen timestamptz)`,
		`CREATE TABLE logs_auditlog(id bigserial PRIMARY KEY, username text, agent text, agent_id text, entry_time timestamptz,
			action text, object_type text, before_value jsonb, after_value jsonb, message text, debug_info jsonb)`,
		`INSERT INTO agents_agent VALUES (1,'` + fw + `',1,'freebsd',now()),(2,'other-agent-abcdefghijklmn',1,'freebsd',now())`,
		string(migration),
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	store := func(agentPK int64, xml string, at time.Time) (int64, bool) {
		t.Helper()
		reply, _ := firewallTestConfig(xml)
		capture, err := decodeFirewallConfig(reply, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		id, created, err := storeFirewallConfig(tx, agentPK, capture, "schedule", at)
		if err != nil {
			t.Fatal(err)
		}
		return id, created
	}
	first, created := store(1, "<opnsense>\n<rev>0</rev>\n</opnsense>\n", base)
	if !created {
		t.Fatal("first version not created")
	}
	for i := 1; i <= firewallConfigKeep+4; i++ {
		store(1, fmt.Sprintf("<opnsense>\n<rev>%d</rev>\n</opnsense>\n", i), base.Add(time.Duration(i)*time.Minute))
	}
	store(2, "<opnsense/>\n", base)
	var count int64
	tx.Raw("SELECT count(*) FROM qdt_firewall_config WHERE agent_id=1").Scan(&count)
	if count != firewallConfigKeep {
		t.Fatalf("kept %d versions, want %d", count, firewallConfigKeep)
	}
	tx.Raw("SELECT count(*) FROM qdt_firewall_config WHERE id=?", first).Scan(&count)
	if count != 0 {
		t.Fatal("oldest version not pruned")
	}
	// A config that returns to a stored state moves that row to the top.
	again, created := store(1, "<opnsense>\n<rev>10</rev>\n</opnsense>\n", base.Add(time.Hour))
	if created {
		t.Fatal("reverted config duplicated")
	}
	newest, _ := newestFirewallSHA(tx, 1)
	_, wantSHA := firewallTestConfig("<opnsense>\n<rev>10</rev>\n</opnsense>\n")
	if newest != wantSHA {
		t.Fatal("reverted config is not the newest")
	}

	s := &Server{DB: tx}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		user := accounts.User{ID: 1, Username: "admin", IsSuperuser: c.Get("X-Admin") != ""}
		c.Locals("principal", &accounts.Principal{User: user, Role: &accounts.Role{ID: 2, CanListAgents: true}})
		return c.Next()
	})
	app.Get("/agents/:agent_id/firewall/configs/", s.firewallConfigs)
	app.Get("/agents/:agent_id/firewall/configs/:id/", s.firewallConfig)
	app.Get("/agents/:agent_id/firewall/configs/:id/diff/", s.firewallDiff)
	get := func(path string, admin bool, status int) string {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		if admin {
			req.Header.Set("X-Admin", "1")
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("GET %s: %d, want %d: %s", path, res.StatusCode, status, body)
		}
		if status == 200 && res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s: cacheable", path)
		}
		return string(body)
	}
	prefix := "/agents/" + fw + "/firewall/configs/"
	get(prefix, false, 403)
	list := get(prefix, true, 200)
	if !strings.HasPrefix(list, fmt.Sprintf(`[{"id":%d,`, again)) || strings.Contains(list, "data") {
		t.Fatalf("list: %.200s", list)
	}
	get(fmt.Sprintf("%s%d/", prefix, again), false, 403)
	body := get(fmt.Sprintf("%s%d/", prefix, again), true, 200)
	var config struct {
		Meta firewallConfigMeta `json:"meta"`
		XML  string             `json:"xml"`
	}
	if json.Unmarshal([]byte(body), &config) != nil || config.Meta.ID != again || config.Meta.SHA256 != wantSHA || config.Meta.CapturedBy != "schedule" ||
		config.XML != "<opnsense>\n<rev>10</rev>\n</opnsense>\n" {
		t.Fatalf("config: %s", body)
	}
	// Another agent's version is not reachable through this agent.
	var foreign int64
	tx.Raw("SELECT id FROM qdt_firewall_config WHERE agent_id=2").Scan(&foreign)
	get(fmt.Sprintf("%s%d/", prefix, foreign), true, 404)
	diff := get(fmt.Sprintf("%s%d/diff/", prefix, again), true, 200)
	if !strings.Contains(diff, "-<rev>54</rev>\n+<rev>10</rev>\n") {
		t.Fatalf("default diff (against previous):\n%s", diff)
	}
	get(fmt.Sprintf("%s%d/diff/?against=%d", prefix, again, foreign), true, 404)
	var audits int64
	tx.Raw("SELECT count(*) FROM logs_auditlog WHERE action='view' AND agent_id=? AND username='admin'", fw).Scan(&audits)
	if audits != 2 {
		t.Fatalf("%d audit entries, want 2", audits)
	}

	// The job only asks online FreeBSD agents; dry run touches nothing.
	tx.Exec("UPDATE agents_agent SET last_seen=? WHERE id=2", base.Add(-time.Hour))
	report, err := s.FirewallConfigBackup(t.Context(), time.Now(), true)
	if err != nil || report["agents"] != 1 {
		t.Fatalf("job dry run: %v %v", report, err)
	}
	if _, err := s.FirewallConfigBackup(t.Context(), time.Now(), false); err == nil {
		t.Fatal("job without NATS succeeded")
	}
}
