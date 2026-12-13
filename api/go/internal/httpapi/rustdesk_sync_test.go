package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func TestRustDeskMatchingAndVersions(t *testing.T) {
	agents := []rustDeskAgentRef{
		{AgentID: "reported", Hostname: "PC-1", ReportedID: "111111111"},
		{AgentID: "by-host", Hostname: "pc-2"},
		{AgentID: "twin-a", Hostname: "TWIN"},
		{AgentID: "twin-b", Hostname: "twin"},
		{AgentID: "dup-device", Hostname: "dup"},
		{AgentID: "claimed-host", Hostname: "PC-1"},
	}
	devices := []rustDeskDevice{
		{ID: "111111111", Hostname: "PC-1"},
		{ID: "222222222", Hostname: "PC-2 "},
		{ID: "333333333", Hostname: "twin"},
		{ID: "444444444", Hostname: "dup"},
		{ID: "555555555", Hostname: "DUP"},
	}
	got := matchRustDeskDevices(agents, devices)
	want := map[string]rustDeskMatch{"reported": {"111111111", "agent"}, "by-host": {"222222222", "hostname"}}
	if len(got) != len(want) {
		t.Fatalf("got %#v", got)
	}
	for id, m := range want {
		if got[id] != m {
			t.Fatalf("%s: got %#v want %#v", id, got[id], m)
		}
	}
	// Laut Agent nicht installiert: nur vermuten, wenn der Server das Gerät danach gesehen hat.
	checked := time.Now()
	for offset, want := range map[time.Duration]int{-time.Minute: 0, time.Minute: 1} {
		seen := checked.Add(offset)
		if got := matchRustDeskDevices([]rustDeskAgentRef{{AgentID: "a", Hostname: "pc", AbsentSince: &checked}}, []rustDeskDevice{{ID: "222222222", Hostname: "pc", LastSeen: &seen}}); len(got) != want {
			t.Fatalf("%s: %#v", offset, got)
		}
	}
	if !rustDeskOutdated("1.4.9", "1.5.1") || rustDeskOutdated("1.5.1", "1.5.1") || rustDeskOutdated("1.6.0", "1.5.1") || rustDeskOutdated("", "1.5.1") {
		t.Fatal("version comparison")
	}
	rel := []rustDeskRelease{{Target: "windows-x86_64-msi"}, {Target: "windows-x86_64-exe"}, {Target: "linux-aarch64-deb"}}
	if r, _ := rustDeskReleaseFor(rel, "windows", "amd64"); r.Target != "windows-x86_64-exe" {
		t.Fatal(r)
	}
	if r, ok := rustDeskReleaseFor(rel, "linux", "arm64"); !ok || r.Target != "linux-aarch64-deb" {
		t.Fatal(r)
	}
	if _, ok := rustDeskReleaseFor(rel, "linux", "amd64"); ok {
		t.Fatal("wrong architecture accepted")
	}
	if rustDeskLinkPattern.MatchString("https://rd.example/x'; rm -rf /") {
		t.Fatal("unsafe link accepted")
	}
	code, shell := rustDeskInstallScript("windows", "https://rd.example/p/rustdesk.msi", strings.Repeat("a", 64), "rustdesk.msi")
	if shell != "powershell" || !strings.Contains(code, "msiexec.exe") || !strings.Contains(code, "Get-FileHash") {
		t.Fatal(code)
	}
}

func TestRustDeskSyncPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerRustDesk(f.app)
	sha := strings.Repeat("b", 64)
	clientID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	version := "1.4.0"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/integration/devices" || r.Header.Get("Authorization") != "Bearer sync-token-1234" {
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"devices": []map[string]any{{"id": "987654321", "hostname": "WIN-HOST", "version": version, "online": true}},
			"clients": []map[string]any{{"id": clientID, "name": "QDT", "releases": []map[string]any{{"target": "windows-x86_64-exe", "version": "1.5.1", "sha256": sha,
				"filename": "rustdesk-1.5.1-x86_64.exe", "path": "/api/client-updates/" + clientID + "/" + strings.Repeat("c", 64) + "/" + strings.Repeat("d", 64) + "/windows-x86_64-exe/" + sha + "/rustdesk-1.5.1-x86_64.exe"}}}},
		})
	}))
	defer srv.Close()
	previous := rustDeskHTTPClient
	rustDeskHTTPClient = srv.Client()
	defer func() { rustDeskHTTPClient = previous }()
	cfg, _ := json.Marshal(rustDeskSettings{API: srv.URL, APIToken: "sync-token-1234", RequiredSites: []int64{11}})
	f.exec(`INSERT INTO qdt_rustdesk_settings (id,config) VALUES (1,?::jsonb)`, string(cfg))

	// Deadlock nach dem ersten Alarm: einmal wiederholen, nichts doppelt.
	f.exec(`CREATE SEQUENCE rd_deadlock`)
	f.exec(`CREATE FUNCTION rd_deadlock() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF nextval('rd_deadlock')=1 THEN RAISE EXCEPTION 'deadlock' USING ERRCODE='40P01'; END IF; RETURN NEW; END$$`)
	f.exec(`CREATE TRIGGER rd_deadlock BEFORE UPDATE OF alert_id ON qdt_rustdesk_device FOR EACH ROW WHEN (NEW.alert_id IS NOT NULL) EXECUTE FUNCTION rd_deadlock()`)
	stats, err := f.s.SyncRustDesk(context.Background(), time.Now().UTC(), false)
	if err != nil {
		t.Fatal(err)
	}
	if f.count("alerts_alert", "message LIKE 'RustDesk%'") != 2 {
		t.Fatal("alerts duplicated after retry")
	}
	if stats["matched"] != 1 || stats["outdated"] != 1 || stats["missing"] != 2 || stats["alerts_created"] != 2 {
		t.Fatalf("%#v", stats)
	}
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id='987654321' AND match_source='hostname' AND sync_state='outdated' AND alert_id IS NOT NULL", writeVisible) != 1 {
		t.Fatal("hostname match not stored")
	}
	if f.count("qdt_rustdesk_device", "agent_id=? AND alert_id IS NULL", writeHidden) != 1 {
		t.Fatal("alert raised outside the opted-in site")
	}
	version = "1.5.1"
	if stats, err = f.s.SyncRustDesk(context.Background(), time.Now().UTC(), false); err != nil || stats["alerts_resolved"] != 1 || stats["alerts_created"] != 0 {
		t.Fatalf("%#v %v", stats, err)
	}

	f.call("GET", "/rustdesk/devices/", "scoped-key", "", 403)
	f.exec(`UPDATE accounts_role SET can_list_agents=true WHERE id=7`)
	if body := f.call("GET", "/rustdesk/devices/", "scoped-key", "", 200); strings.Contains(body, writeHidden) || !strings.Contains(body, writeVisible) {
		t.Fatal(body)
	}
	f.exec(`UPDATE qdt_rustdesk_settings SET config = config || '{"host":"rd.example.test","key":"pubkey"}'`)
	if body := f.call("GET", "/rustdesk/devices/", "admin-key", "", 200); !strings.Contains(body, "rustdesk://987654321/") {
		t.Fatal(body)
	}
	f.exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES('site',11,'ask','test')`)
	if body := f.call("GET", "/rustdesk/devices/", "admin-key", "", 200); strings.Contains(body, "987654321") || strings.Contains(body, "rustdesk://") || !strings.Contains(body, `"consent_required":true`) {
		t.Fatal(body)
	}
	if body := f.call("GET", "/core/rustdesk/", "admin-key", "", 200); strings.Contains(body, "sync-token") {
		t.Fatal("token returned unmasked")
	}
	two := `{"agents":["` + writeVisible + `","` + writeLinux + `"]}`
	f.call("POST", "/rustdesk/deploy/", "scoped-key", two, 403)
	f.exec(`UPDATE accounts_role SET can_run_scripts=true WHERE id=7`)
	f.call("POST", "/rustdesk/deploy/", "scoped-key", two, 403)
	f.call("POST", "/rustdesk/deploy/", "scoped-key", `{"agents":["`+writeHidden+`"]}`, 403)
	f.call("POST", "/rustdesk/deploy/", "admin-key", two, 503)
}

func TestRustDeskReportsPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	broker := fakeBroker(t)
	f.s.NATS = testServer(broker).NATS
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	health := rustDeskHealth{Installed: true, Running: true, Configured: true, ID: "123456789"}
	var asked atomic.Int32
	replies := map[string]any{writeVisible: health, writeLinux: rustDeskHealth{Installed: true, ID: "987654321"}, writeHidden: "kaputt"}
	for id := range replies {
		if _, err := nc.Subscribe(id, func(message *nats.Msg) {
			if strings.Contains(string(message.Data), "sync-token") || strings.Contains(string(message.Data), "password") || !strings.Contains(string(message.Data), "status") {
				t.Errorf("unexpected RPC: %q", message.Data)
			}
			var raw []byte
			if err := codec.NewEncoderBytes(&raw, new(codec.MsgpackHandle)).Encode(replies[id]); err != nil {
				t.Error(err)
			}
			asked.Add(1)
			message.Respond(raw)
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	// Reported IDs count only when the inventory lists them under the agent's hostname.
	var inventoryMu sync.Mutex
	inventory := []map[string]any{{"id": "111222333", "hostname": "WIN-HOST"}}
	setInventory := func(devices ...map[string]any) { inventoryMu.Lock(); inventory = devices; inventoryMu.Unlock() }
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inventoryMu.Lock()
		defer inventoryMu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"devices": inventory})
	}))
	defer srv.Close()
	previous := rustDeskHTTPClient
	rustDeskHTTPClient = srv.Client()
	defer func() { rustDeskHTTPClient = previous }()
	cfg, _ := json.Marshal(rustDeskSettings{Host: "rd.example", Relay: "rd.example", Key: "key", URL: "https://rd.example/c.exe", SHA256: strings.Repeat("a", 64), API: srv.URL, APIToken: "sync-token-1234", SessionPassword: true})
	f.exec(`INSERT INTO qdt_rustdesk_settings (id,config) VALUES (1,?::jsonb)`, string(cfg))
	now := time.Now().UTC()
	run := func(at time.Time, dryRun bool, requests int32, stored, failed any) {
		t.Helper()
		asked.Store(0)
		f.exec(`UPDATE agents_agent SET last_seen=? WHERE last_seen IS NOT NULL`, at)
		stats, err := f.s.SyncRustDesk(context.Background(), at, dryRun)
		if err != nil || asked.Load() != requests || stats["reports_stored"] != stored || stats["reports_failed"] != failed {
			t.Fatalf("%d %#v %v", asked.Load(), stats, err)
		}
	}
	// Zu alt, ohne QDT-Stand oder offline: keine Anfrage.
	f.exec(`UPDATE agents_agent SET version='2.11.1-qdt9', last_seen=? WHERE agent_id=?`, now, writeVisible)
	f.exec(`UPDATE agents_agent SET version='kaputt', last_seen=? WHERE agent_id=?`, now, writeLinux)
	f.exec(`UPDATE agents_agent SET version='2.11.1-qdt21', last_seen=NULL WHERE agent_id=?`, writeHidden)
	run(now, false, 0, 0, 0)
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id='111222333' AND match_source='hostname'", writeVisible) != 1 {
		t.Fatal("hostname match missing")
	}
	f.exec(`UPDATE agents_agent SET version='2.11.1-qdt21', last_seen=?`, now)
	setInventory(map[string]any{"id": "123456789", "hostname": "WIN-HOST"}, map[string]any{"id": "987654321", "hostname": "lin-host"}, map[string]any{"id": "555666777", "hostname": "hidden-host"})
	run(now, true, 0, nil, nil)
	run(now, false, 3, 2, 1)
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id='123456789' AND match_source='agent'", writeVisible) != 1 || f.count("qdt_rustdesk_device", "agent_id=? AND status->>'attempted_at' IS NOT NULL", writeHidden) != 1 {
		t.Fatal("report or failed attempt not stored")
	}
	run(now, false, 0, 0, 0)
	// Doppelte ID: gezählt, Abgleich läuft weiter, die vorhandene Zuordnung bleibt.
	replies[writeHidden] = health
	run(now.Add(3*time.Hour), false, 1, 0, 1)
	if f.count("qdt_rustdesk_device", "rustdesk_id='123456789' AND agent_id=?", writeVisible) != 1 {
		t.Fatal("duplicate replaced the mapping")
	}
	// Deinstalliert: ID weg und nicht über den Hostnamen zurück.
	replies[writeVisible] = rustDeskHealth{}
	replies[writeHidden] = rustDeskHealth{Installed: true, ID: "555666777"} // unabhängig von der Antwortreihenfolge
	run(now.Add(25*time.Hour), false, 3, 3, 0)
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id IS NULL", writeVisible) != 1 {
		t.Fatal("hostname guess resurrected")
	}
	f.exec(`UPDATE qdt_rustdesk_device SET checked_at=?, status=status-'attempted_at'`, now)
	run(now.Add(time.Hour), false, 0, 0, 0)
	run(now.Add(3*time.Hour), false, 1, 1, 0) // "nicht installiert" schon nach zwei Stunden

	// Gerätelimit je Lauf; nicht antwortende Agents rücken ans Ende.
	for i := range rustDeskReportLimit {
		f.exec(`INSERT INTO agents_agent (id, agent_id, hostname, site_id, plat, version, last_seen, monitoring_type, overdue_email_alert, overdue_text_alert, overdue_dashboard_alert,
 offline_time, overdue_time, check_interval, needs_reboot, choco_installed, maintenance_mode, block_policy_inheritance, default_shell, default_shell_custom, created_time, modified_time)
 SELECT ?, ?, 'dead', site_id, plat, '2.12.0', last_seen, monitoring_type, false, false, false, 4, 30, 120, false, false, false, false, '', '', now(), now() FROM agents_agent WHERE agent_id=?`, 100+i, fmt.Sprint("dead-", i), writeVisible)
	}
	f.exec(`UPDATE qdt_rustdesk_device SET checked_at=checked_at-interval '48 hours'`)
	f.exec(`UPDATE agents_agent SET last_seen=?`, now)
	f.s.NATS.URL = "nats://127.0.0.1:1"
	stats := map[string]any{}
	settings, err := f.s.loadRustDeskConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.s.collectRustDeskReports(context.Background(), settings, nil, now, stats)
	if stats["reports_requested"] != rustDeskReportLimit || stats["reports_failed"] != rustDeskReportLimit || f.count("qdt_rustdesk_device", "agent_id LIKE 'dead-%'") != 0 {
		t.Fatalf("broker failure charged to agents: %#v", stats)
	}
	f.exec(`INSERT INTO qdt_rustdesk_device(agent_id,status) SELECT agent_id, jsonb_build_object('attempted_at',?::text) FROM agents_agent WHERE agent_id LIKE 'dead-%'`, now.Format(time.RFC3339))
	f.s.NATS.URL = broker
	asked.Store(0)
	f.s.collectRustDeskReports(context.Background(), settings, nil, now, stats)
	if asked.Load() != 3 {
		t.Fatalf("%d %#v", asked.Load(), stats)
	}
}
