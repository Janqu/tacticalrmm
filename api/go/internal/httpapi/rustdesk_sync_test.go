package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

	stats, err := f.s.SyncRustDesk(context.Background(), time.Now().UTC(), false)
	if err != nil {
		t.Fatal(err)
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
