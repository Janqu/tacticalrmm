package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestWOLRouteRequiresAuthentication(t *testing.T) {
	app := New(nil, nil, Config{})
	res, err := app.Test(httptest.NewRequest("POST", "/agents/BMyfUhLMLXxOOrTGOnRPXJqubskaRgrAUBRGWqDn/wol/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("POST WOL status%d want401", res.StatusCode)
	}
}

func TestWOLMAC(t *testing.T) {
	raw := json.RawMessage(`{"network_config":[[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"]},{"MACAddress":"AA:BB:CC:DD:EE:FF"}]]}`)
	if got := wolTargets(raw); len(got) != 1 || got[0].MAC != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("targets %v", got)
	}
	if got := wolLANPrefixes(raw); len(got) != 1 || got[0].String() != "192.0.2.0/24" {
		t.Fatalf("prefix %v", got)
	}
	if got := wolBroadcasts(raw); len(got) != 1 || got[0] != "192.0.2.255" {
		t.Fatalf("broadcasts %v", got)
	}
	for _, raw := range []json.RawMessage{
		nil,
		json.RawMessage(`{"network_config":[{"MACAddress":"not-a-mac"}]}`),
		json.RawMessage(`{"other":[]}`),
	} {
		if got := wolTargets(raw); len(got) != 0 {
			t.Fatalf("bad inventory accepted: %v", got)
		}
	}
	for _, raw := range []json.RawMessage{
		nil,
		json.RawMessage(`{"network_config":[{"IPAddress":["192.0.2.10"]}]}`),
		json.RawMessage(`{"network_config":[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.0.255.0"]}]}`),
	} {
		if got := wolLANPrefixes(raw); len(got) != 0 {
			t.Fatalf("bad prefix accepted: %v", got)
		}
	}
}

func TestWOLReplyConfirmed(t *testing.T) {
	for _, reply := range []any{map[string]any{"status": "ok", "sent": int64(1)}, map[string]any{"status": "partial", "sent": uint64(2)}} {
		if !wolReplyConfirmed(reply, nil) {
			t.Fatalf("confirmed reply rejected: %#v", reply)
		}
	}
	for _, reply := range []any{nil, "ok", map[string]any{"status": "ok", "sent": int64(0)}, map[string]any{"status": "error", "sent": int64(1)}} {
		if wolReplyConfirmed(reply, nil) {
			t.Fatalf("unconfirmed reply accepted: %#v", reply)
		}
	}
}

func TestWOLRelaySelectionIsPreferredAndBounded(t *testing.T) {
	local := json.RawMessage(`{"network_config":[{"IPAddress":["192.0.2.20"],"IPSubnet":["255.255.255.0"]}]}`)
	other := json.RawMessage(`{"network_config":[{"IPAddress":["198.51.100.20"],"IPSubnet":["255.255.255.0"]}]}`)
	relays := []wolRelay{
		{AgentID: "recent-other", WMIDetail: other},
		{AgentID: "same-lan", WMIDetail: local},
		{AgentID: "same-public", PublicIP: "203.0.113.1", WMIDetail: other},
		{AgentID: "advertised", WMIDetail: other, RemoteControl: json.RawMessage(`{"available":true,"capabilities":["wol_relay"]}`)},
		{AgentID: "excluded", PublicIP: "203.0.113.1", RemoteControl: json.RawMessage(`{"available":true,"capabilities":["terminal"]}`)},
		{AgentID: "four", WMIDetail: other}, {AgentID: "five", WMIDetail: other},
		{AgentID: "six", WMIDetail: other}, {AgentID: "seven", WMIDetail: other},
	}
	target := json.RawMessage(`{"network_config":[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"]}]}`)
	got := prioritizeWOLRelays(relays, "203.0.113.1", target)
	if len(got) != 5 || got[0].AgentID != "same-lan" || got[1].AgentID != "same-public" || got[2].AgentID != "advertised" {
		t.Fatalf("relay order/bound: %#v", got)
	}
	for _, relay := range got {
		if relay.AgentID == "excluded" {
			t.Fatal("explicitly incapable relay selected")
		}
	}
}

func TestWOLRelayCapability(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"", 1}, {`{"mode":"go_agent"}`, 1}, {`not-json`, 1},
		{`{"available":true,"capabilities":["wol_relay"]}`, 2},
		{`{"available":true,"capabilities":["terminal"]}`, 0},
		{`{"available":false,"capabilities":["wol_relay"]}`, 1},
		{`{"available":true,"capabilities":[]}`, 0},
	} {
		if got := wolRelayCapability(json.RawMessage(tc.raw)); got != tc.want {
			t.Fatalf("%s: tier %d want %d", tc.raw, got, tc.want)
		}
	}
	excluded := []wolRelay{{RemoteControl: json.RawMessage(`{"available":true,"capabilities":["terminal"]}`)}}
	if got := prioritizeWOLRelays(excluded, "", nil); len(got) != 0 {
		t.Fatalf("explicitly incapable relays retained: %#v", got)
	}
}

func TestAgentRecoveryReply(t *testing.T) {
	if !validAgentRecoveryReply(map[string]any{"status": "restarting"}, "restarting") {
		t.Fatal("valid recovery reply rejected")
	}
	for _, reply := range []any{nil, "restarting", map[string]any{"status": "ok"}} {
		if validAgentRecoveryReply(reply, "restarting") {
			t.Fatalf("invalid recovery reply accepted: %#v", reply)
		}
	}
}

func TestWOLPermissionScopeAndAuditPostgres(t *testing.T) {
	tx := wolTestDB(t)
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.APIKey{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	visible, hidden := "agent-visible-abcdefghijklmnop", "agent-hidden-abcdefghijklmnop"
	exec("ALTER TABLE agents_agent ADD COLUMN mesh_node_id text")
	exec("UPDATE agents_agent SET agent_id=?,mesh_node_id='',public_ip='203.0.113.1',wmi_detail=? WHERE id=21", visible, `{"network_config":[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"],"MACAddress":"AA:BB:CC:DD:EE:FF"}]}`)
	exec("UPDATE agents_agent SET agent_id=?,mesh_node_id=? WHERE id=22", hidden, strings.Repeat("cd", 48))
	exec("INSERT INTO agents_agent(id,agent_id,hostname,site_id,public_ip,wmi_detail,last_seen,offline_time) VALUES(23,'relay-agent-abcdefghijklmnop','Relay',11,'203.0.113.1',?,now(),30)", `{"network_config":[{"IPAddress":["192.0.2.20"],"IPSubnet":["255.255.255.0"]}]}`)
	roleID := int64(7)
	role := accounts.Role{ID: roleID, CanSendWol: true}
	user := accounts.User{ID: 9, Username: "wol-test", RoleID: &roleID, IsActive: true}
	key := accounts.APIKey{ID: 1, UserID: 9, Key: accounts.HashAPIKey("wol-test-key")}
	for _, row := range []any{&role, &user, &key} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	url, received := bulkPeer(t)
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, NATS: &agentbus.Client{URL: url}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/agents/:agent_id/wol/", s.authenticate, require("can_send_wol"), s.agentWOL)
	call := func(id, credential string, want int, observe ...bool) string {
		t.Helper()
		path := "/agents/" + id + "/wol/"
		if len(observe) > 0 && observe[0] {
			path += "?observe=1"
		}
		req := httptest.NewRequest("POST", path, nil)
		if credential != "" {
			req.Header.Set("X-API-KEY", credential)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("WOL status%d want%d body%s", res.StatusCode, want, body)
		}
		return string(body)
	}
	call(visible, "", 401)
	call(hidden, "wol-test-key", 403)
	call("nonexistent-agent-abcdefghijklmnop", "wol-test-key", 404)
	exec("UPDATE accounts_role SET can_send_wol=false WHERE id=7")
	call(visible, "wol-test-key", 403)
	exec("UPDATE accounts_role SET can_send_wol=true WHERE id=7")
	if result := call(visible, "wol-test-key", 200); !strings.Contains(result, "Wake-on-LAN sent to Visible agent") {
		t.Fatal("frontend response contract changed")
	}
	msg := drain(received, 1, t)[0]
	if msg["subject"] != "relay-agent-abcdefghijklmnop" || msg["func"] != "wol_send" {
		t.Fatalf("native WOL not dispatched: %v", msg)
	}
	start := time.Now()
	var observed struct {
		Message   string    `json:"message"`
		SentAfter time.Time `json:"sent_after"`
	}
	if err := json.Unmarshal([]byte(call(visible, "wol-test-key", 200, true)), &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Message != "Wake-on-LAN sent to Visible agent" || observed.SentAfter.Before(start) || observed.SentAfter.After(time.Now()) {
		t.Fatalf("invalid timestamped WOL reply: %+v", observed)
	}
	drain(received, 1, t)
	exec("UPDATE agents_agent SET wmi_detail='{}' WHERE id=21")
	call(visible, "wol-test-key", 400)
	var rows []audit.Entry
	if err := tx.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Username != "wol-test" || rows[0].AgentID == nil || *rows[0].AgentID != visible || rows[2].DebugInfo["outcome"] != "target_inventory_missing" {
		t.Fatal("missing scoped WOL audit")
	}
	exec("UPDATE agents_agent SET wmi_detail=? WHERE id=21", `{"network_config":[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"],"MACAddress":"AA:BB:CC:DD:EE:FF"}]}`)
	exec("ALTER TABLE logs_auditlog ADD CONSTRAINT reject_wol_audit CHECK(action<>'wake_on_lan') NOT VALID")
	call(visible, "wol-test-key", 500)
}

func TestWOLNativeRelayPostgres(t *testing.T) {
	tx := wolTestDB(t)
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.APIKey{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	visible := "agent-visible-abcdefghijklmnop"
	relay := "agent-relay-abcdefghijklmnop"
	otherRelay := "agent-relay-other-abcdefghij"
	exec("ALTER TABLE agents_agent ADD COLUMN mesh_node_id text")
	exec("UPDATE agents_agent SET agent_id=?,mesh_node_id='',wmi_detail=? WHERE id=21", visible, `{"network_config":[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"],"MACAddress":"AA:BB:CC:DD:EE:FF"}]}`)
	exec("INSERT INTO agents_agent(id,agent_id,hostname,site_id,wmi_detail,last_seen,offline_time) VALUES(23,?,'Relay',11,?,now() - interval '1 minute',30)", relay, `{"network_config":[{"IPAddress":["192.0.2.20"],"IPSubnet":["255.255.255.0"]}]}`)
	exec("INSERT INTO agents_agent(id,agent_id,hostname,site_id,wmi_detail,last_seen,offline_time) VALUES(24,?,'Other relay',11,?,now(),30)", otherRelay, `{"network_config":[{"IPAddress":["198.51.100.20"],"IPSubnet":["255.255.255.0"]}]}`)
	roleID := int64(7)
	for _, row := range []any{
		&accounts.Role{ID: roleID, CanSendWol: true},
		&accounts.User{ID: 9, Username: "wol-test", RoleID: &roleID, IsActive: true},
		&accounts.APIKey{ID: 1, UserID: 9, Key: accounts.HashAPIKey("wol-test-key")},
	} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	url, received := bulkPeer(t)
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, NATS: &agentbus.Client{URL: url}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/agents/:agent_id/wol/", s.authenticate, require("can_send_wol"), s.agentWOL)
	req := httptest.NewRequest("POST", "/agents/"+visible+"/wol/", nil)
	req.Header.Set("X-API-KEY", "wol-test-key")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	messages := drain(received, 2, t)
	msg := messages[0]
	if msg["subject"] != relay {
		msg = messages[1]
	}
	payload := msg["payload"].(map[any]any)
	if msg["subject"] != relay || msg["func"] != "wol_send" || payload["mac"] != "AA:BB:CC:DD:EE:FF" || payload["broadcasts"] != "192.0.2.255" {
		t.Fatalf("native wol payload %v", msg)
	}
}

func wolTestDB(t testing.TB) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TRMM_WOL_TEST_POSTGRES")
	if dsn == "" && os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for local test container")
	}
	if dsn == "" {
		dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	t.Cleanup(func() { tx.Rollback() })
	schema := fmt.Sprintf("wol_test_%d", time.Now().UnixNano())
	for _, statement := range []string{
		"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema,
		`CREATE TABLE clients_site (id bigint PRIMARY KEY,client_id bigint)`,
		`CREATE TABLE agents_agent (id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint,public_ip text,wmi_detail jsonb DEFAULT '{}'::jsonb,remote_control jsonb,last_seen timestamptz,offline_time bigint DEFAULT 30,operating_system text DEFAULT 'Windows 11 Pro (build 22631)')`,
		`CREATE TABLE accounts_role_can_view_clients (role_id bigint,client_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites (role_id bigint,site_id bigint)`,
		`CREATE TABLE core_coresettings (id bigint)`,
		`INSERT INTO clients_site VALUES (11,1),(12,1)`,
		`INSERT INTO accounts_role_can_view_sites VALUES (7,11)`,
		`INSERT INTO core_coresettings VALUES (1)`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id,wmi_detail,last_seen,offline_time) VALUES (21,'agent-visible','Visible agent',11,'{}',now(),30),(22,'agent-hidden','Hidden agent',12,'{}',now(),30)`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	return tx
}

func TestWOLTargetsKeepAdapterNetworks(t *testing.T) {
	raw := json.RawMessage(`{"network_config":[
 {"MACAddress":"00:00:00:00:00:00"},
 {"MACAddress":"ff:ff:ff:ff:ff:ff"},
 {"MACAddress":"aa-bb-cc-dd-ee-ff","IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"]},
 {"MACAddress":"AA:BB:CC:DD:EE:FF","IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"]},
 {"MACAddress":"02:11:22:33:44:55","IPAddress":["198.51.100.10"],"IPSubnet":["255.255.255.0"]}
 ]}`)
	want := []wolTarget{{"AA:BB:CC:DD:EE:FF", []string{"192.0.2.255"}}, {"02:11:22:33:44:55", []string{"198.51.100.255"}}}
	if got := wolTargets(raw); !reflect.DeepEqual(got, want) {
		t.Fatalf("targets %#v", got)
	}
}

func TestWOLBroadcastsRejectUnusableNetworksAndKeepPositions(t *testing.T) {
	raw := json.RawMessage(`{"network_config":[
 {"IPAddress":["127.0.0.1","169.254.1.2","224.0.0.1","0.0.0.0","192.0.2.2"],"IPSubnet":["255.0.0.0","255.255.0.0","255.255.255.0","255.255.255.0","255.255.255.254"]},
 {"IPAddress":["","192.0.2.10"],"IPSubnet":["255.255.0.0","255.255.255.0"]}
 ]}`)
	if got := wolBroadcasts(raw); !reflect.DeepEqual(got, []string{"192.0.2.255"}) {
		t.Fatalf("broadcasts %v", got)
	}
}

func TestWOLRelayMatchesSecondaryAdapterBeyondFirst25(t *testing.T) {
	var relays []wolRelay
	for i := 0; i < 30; i++ {
		relays = append(relays, wolRelay{AgentID: fmt.Sprint(i)})
	}
	inventory := json.RawMessage(`{"network_config":[{"IPAddress":["198.51.100.2","192.0.2.2"],"IPSubnet":["255.255.255.0","255.255.255.0"]}]}`)
	relays = append(relays, wolRelay{AgentID: "local", WMIDetail: inventory})
	target := json.RawMessage(`{"network_config":[{"IPAddress":["192.0.2.10"],"IPSubnet":["255.255.255.0"]}]}`)
	if got := prioritizeWOLRelays(relays, "", target); len(got) != 5 || got[0].AgentID != "local" {
		t.Fatalf("relays %v", got)
	}
}

func TestWOLDispatchContinuesAfterSuccess(t *testing.T) {
	targets := []wolTarget{{"AA:BB:CC:DD:EE:FF", []string{"192.0.2.255"}}, {"02:11:22:33:44:55", []string{"198.51.100.255"}}}
	var mu sync.Mutex
	calls := map[string]int{}
	request := func(ctx context.Context, subject string, payload map[string]any, timeout time.Duration) (any, error) {
		data := payload["payload"].(map[string]string)
		mu.Lock()
		calls[subject+"/"+data["mac"]]++
		mu.Unlock()
		if data["mac"] == targets[0].MAC && data["broadcasts"] != "192.0.2.255" {
			t.Error("adapter network lost")
		}
		if subject == "missing" {
			return map[string]any{"error": "broadcast target required"}, nil
		}
		return map[string]any{"status": "partial", "sent": int64(1)}, nil
	}
	confirmed, missing := dispatchWOLRequests(context.Background(), []wolRelay{{AgentID: "one"}, {AgentID: "two"}, {AgentID: "missing"}}, targets, request)
	if confirmed != 4 || missing != 2 || len(calls) != 6 {
		t.Fatalf("confirmed %d missing %d calls %v", confirmed, missing, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if confirmed, _ := dispatchWOLRequests(ctx, []wolRelay{{AgentID: "cancelled"}}, targets, request); confirmed != 0 || len(calls) != 6 {
		t.Fatal("cancelled request dispatched")
	}
}
