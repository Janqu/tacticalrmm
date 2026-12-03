package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func TestRustDeskSettingsValidation(t *testing.T) {
	good := rustDeskSettings{Host: "rd.example:21116", Relay: "rd.example:21117", API: "https://rd.example", Key: "public-key", URL: "https://rd.example/client.exe", SHA256: strings.Repeat("a", 64)}
	if err := good.validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*rustDeskSettings){
		func(c *rustDeskSettings) { c.URL = "http://rd.example/client.exe" },
		func(c *rustDeskSettings) { c.URL = "https://rd.example/client.exe?token=secret" },
		func(c *rustDeskSettings) { c.API = "https://secret@rd.example" },
		func(c *rustDeskSettings) { c.Host = "rd.example/path" },
		func(c *rustDeskSettings) { c.SHA256 = "bad" },
		func(c *rustDeskSettings) { c.Key = "" },
		func(c *rustDeskSettings) { c.MacARM64URL = "https://example/mac.dmg" },
		func(c *rustDeskSettings) { c.MacAMD64SHA256 = strings.Repeat("a", 64) },
		func(c *rustDeskSettings) { c.LinuxAMD64URL = "https://example/rd.deb" },
		func(c *rustDeskSettings) { c.LinuxARM64SHA256 = strings.Repeat("a", 64) },
		func(c *rustDeskSettings) {
			c.LinuxARM64URL = "http://example/rd.deb"
			c.LinuxARM64SHA256 = strings.Repeat("a", 64)
		},
		func(c *rustDeskSettings) {
			c.MacARM64URL = "http://example/mac.dmg"
			c.MacARM64SHA256 = strings.Repeat("a", 64)
		},
	} {
		c := good
		change(&c)
		if c.validate() == nil {
			t.Fatalf("accepted invalid settings: %#v", c)
		}
	}
	good.LinuxAMD64URL, good.LinuxAMD64SHA256, good.APIToken = "https://rd.example/rd.deb", strings.Repeat("a", 64), "secret"
	raw, err := good.agentJSON()
	if good.validate() != nil || err != nil || !strings.Contains(raw, `"linux_amd64_url":"https://rd.example/rd.deb"`) || strings.Contains(raw, "secret") {
		t.Fatal(raw)
	}
}

func TestRustDeskAgentRoundTrip(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.exec(`UPDATE agents_agent SET plat='darwin' WHERE agent_id=?`, writeVisible)
	f.s.registerRustDesk(f.app)
	broker := fakeBroker(t)
	f.s.NATS = testServer(broker).NATS
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	replies := make(chan any, 1)
	requests := make(chan []byte, 4)
	for _, id := range []string{writeVisible, writeHidden} {
		if _, err = nc.Subscribe(id, func(message *nats.Msg) {
			requests <- append([]byte(nil), message.Data...)
			var raw []byte
			if err := codec.NewEncoderBytes(&raw, new(codec.MsgpackHandle)).Encode(<-replies); err != nil {
				t.Error(err)
				return
			}
			if err := message.Respond(raw); err != nil {
				t.Error(err)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	config := rustDeskSettings{Host: "rd.example:21116", Relay: "rd.example:21117", API: "https://rd.example", Key: "public-key", URL: "https://rd.example/client.exe", SHA256: strings.Repeat("a", 64), APIToken: "secret-api-token-1234"}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if body := f.call("PUT", "/core/rustdesk/", "admin-key", string(raw), 200); strings.Contains(body, "secret-api-token") {
		t.Fatal("API token returned unmasked")
	}
	health := rustDeskHealth{Installed: true, Running: true, Configured: true, ID: "123456789", Version: "1.4.9"}
	replies <- health
	result := f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 200)
	if !strings.Contains(result, `rustdesk://123456789/r@rd.example:21116?key=public-key`) {
		t.Fatal(result)
	}
	var request struct {
		Func    string            `json:"func"`
		Payload map[string]string `json:"payload"`
	}
	h := new(codec.MsgpackHandle)
	h.RawToString = true
	if err := codec.NewDecoderBytes(<-requests, h).Decode(&request); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(request.Payload["config"], "secret-api-token") {
		t.Fatal("API token sent to agent")
	}
	if request.Func != "rustdesk" || request.Payload["action"] != "status" {
		t.Fatalf("unexpected RPC: %#v", request)
	}
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id='123456789'", writeVisible) != 1 {
		t.Fatal("ID not linked to authenticated agent")
	}
	if f.count("logs_auditlog", "action='rustdesk_connect'") != 1 {
		t.Fatal("missing connection attempt audit")
	}

	// Sitzungskennwort: aus = keins im Link (oben); ein = Agent setzt es, Link enthält es; Ablehnung = Link ohne.
	if strings.Contains(result, "password") {
		t.Fatal(result)
	}
	config.SessionPassword = true
	if raw, err = json.Marshal(config); err != nil {
		t.Fatal(err)
	}
	f.call("PUT", "/core/rustdesk/", "admin-key", string(raw), 200)
	go func() { replies <- health; replies <- health }()
	result = f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 200)
	<-requests
	var passwordRequest struct {
		Payload map[string]string `json:"payload"`
	}
	if err := codec.NewDecoderBytes(<-requests, h).Decode(&passwordRequest); err != nil {
		t.Fatal(err)
	}
	password := passwordRequest.Payload["password"]
	if passwordRequest.Payload["action"] != "password" || len(password) < 16 || strings.Contains(passwordRequest.Payload["config"], "secret-api-token") || !strings.Contains(result, "password="+password) {
		t.Fatal(result)
	}
	if f.count("logs_auditlog", "action='rustdesk_password'") != 1 || f.count("logs_auditlog", "message LIKE ?", "%"+password+"%") != 0 {
		t.Fatal("session password audit")
	}
	go func() { replies <- health; replies <- rustDeskHealth{Error: "Unsupported RustDesk action"} }()
	result = f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 200)
	<-requests
	<-requests
	if strings.Contains(result, "password=") || !strings.Contains(result, "password_error") || !strings.Contains(result, "rustdesk://123456789/r@") {
		t.Fatal(result)
	}

	replies <- rustDeskHealth{Busy: true}
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"install"}`, 200)
	if err := codec.NewDecoderBytes(<-requests, h).Decode(&request); err != nil {
		t.Fatal(err)
	}
	if request.Payload["action"] != "install" {
		t.Fatal(request)
	}
	if f.count("qdt_rustdesk_device", "rustdesk_id='123456789'") != 1 {
		t.Fatal("pending operation erased ID")
	}

	replies <- rustDeskHealth{Installed: true}
	f.call("GET", "/agents/"+writeVisible+"/rustdesk/", "admin-key", "", 200)
	<-requests
	if f.count("qdt_rustdesk_device", "rustdesk_id='123456789'") != 1 {
		t.Fatal("stopped service erased ID")
	}
	replies <- rustDeskHealth{Installed: true}
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 409)
	<-requests

	// Bei Einwilligungspflicht verrät auch der Status keine ID; die Zuordnung bleibt gespeichert.
	f.exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES('client',1,'ask','test')`)
	replies <- health
	if body := f.call("GET", "/agents/"+writeVisible+"/rustdesk/", "admin-key", "", 200); strings.Contains(body, "123456789") || !strings.Contains(body, `"can_connect":false`) || !strings.Contains(body, `"consent_required":true`) {
		t.Fatal(body)
	}
	<-requests
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 409)
	if len(requests) != 0 || f.count("qdt_rustdesk_device", "rustdesk_id='123456789'") != 1 {
		t.Fatal("blocked connect reached the agent or the ID was lost")
	}
	f.exec(`DELETE FROM qdt_remote_consent`)

	for _, action := range []string{"update", "uninstall"} {
		replies <- rustDeskHealth{Busy: true}
		f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"`+action+`"}`, 200)
		if err := codec.NewDecoderBytes(<-requests, h).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Payload["action"] != action || f.count("logs_auditlog", "action=?", "rustdesk_"+action) != 1 {
			t.Fatal(request)
		}
	}
	replies <- rustDeskHealth{Error: "failed"}
	f.call("GET", "/agents/"+writeVisible+"/rustdesk/", "admin-key", "", 200)
	<-requests
	if f.count("qdt_rustdesk_device", "rustdesk_id='123456789' AND match_source='agent'") != 1 {
		t.Fatal("busy or failed state erased ID")
	}
	replies <- rustDeskHealth{LastError: "Deinstallation fehlgeschlagen"}
	if body := f.call("GET", "/agents/"+writeVisible+"/rustdesk/", "admin-key", "", 200); !strings.Contains(body, `"last_error":"Deinstallation fehlgeschlagen"`) {
		t.Fatal(body)
	}
	<-requests
	if f.count("qdt_rustdesk_device", "rustdesk_id='123456789' AND status->>'last_error'<>''") != 1 {
		t.Fatal("failed operation erased ID or was not stored")
	}
	noted := health
	noted.LastError = "Update fehlgeschlagen"
	go func() { replies <- noted; replies <- health }()
	if body := f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 200); !strings.Contains(body, "rustdesk://123456789/") {
		t.Fatal(body)
	}
	<-requests
	<-requests
	replies <- rustDeskHealth{}
	f.call("GET", "/agents/"+writeVisible+"/rustdesk/", "admin-key", "", 200)
	<-requests
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id IS NULL AND match_source IS NULL", writeVisible) != 1 {
		t.Fatal("ID kept after RustDesk was removed")
	}

	// Eine gemeldete ID verdrängt eine Hostname-Vermutung, aber nie eine gemeldete.
	f.exec(`UPDATE qdt_rustdesk_device SET rustdesk_id='123456789', match_source='hostname'`)
	replies <- health
	f.call("GET", "/agents/"+writeHidden+"/rustdesk/", "admin-key", "", 200)
	<-requests
	replies <- health
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 409)
	<-requests
}

func TestRustDeskHealthTrustBoundary(t *testing.T) {
	valid := map[string]any{"installed": true, "running": true, "configured": true, "busy": false, "id": "123456789", "version": "1.4.9", "error": ""}
	if _, err := parseRustDeskHealth(valid); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{nil, "ok", map[string]any{}, map[string]any{"installed": "true"}} {
		if _, err := parseRustDeskHealth(bad); err == nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
	valid["last_error"] = strings.Repeat("x", 2049)
	if _, err := parseRustDeskHealth(valid); err == nil {
		t.Fatal("accepted oversized last_error")
	}
	delete(valid, "last_error")
	valid["id"] = "123?password=secret"
	if _, err := parseRustDeskHealth(valid); err == nil {
		t.Fatal("accepted unsafe ID")
	}
}

func TestRustDeskPermissionsAndMigration(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerRustDesk(f.app)
	f.exec(`UPDATE accounts_role SET can_remote_input=false WHERE id=7`)
	f.call("GET", "/core/rustdesk/", "scoped-key", "", 403)
	f.call("GET", "/agents/"+writeHidden+"/rustdesk/", "scoped-key", "", 403)
	for _, action := range []string{"install", "update", "uninstall"} {
		f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "scoped-key", `{"action":"`+action+`"}`, 403)
	}
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "scoped-key", `{"action":"connect"}`, 403)
	f.call("GET", "/agents/"+writeLinux+"/rustdesk/", "admin-key", "", 409)
	f.exec(`UPDATE agents_agent SET plat='darwin' WHERE agent_id=?`, writeVisible)
	config := rustDeskSettings{Host: "rd.example", Relay: "rd.example:21117", API: "https://rd.example", Key: "public-key", URL: "https://rd.example/client.exe", SHA256: strings.Repeat("a", 64)}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	f.call("PUT", "/core/rustdesk/", "admin-key", string(raw), 200)
	f.call("GET", "/agents/"+writeVisible+"/rustdesk/", "admin-key", "", 503)
	f.exec(`INSERT INTO qdt_rustdesk_device(agent_id,rustdesk_id,status) VALUES (?, '123456789', '{}')`, writeVisible)
	if got := f.count("qdt_rustdesk_device", "agent_id = ?", writeVisible); got != 1 {
		t.Fatal(got)
	}
}
