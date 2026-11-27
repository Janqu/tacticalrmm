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
	requests := make(chan []byte, 1)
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
	config := rustDeskSettings{Host: "rd.example:21116", Relay: "rd.example:21117", API: "https://rd.example", Key: "public-key", URL: "https://rd.example/client.exe", SHA256: strings.Repeat("a", 64)}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	f.call("PUT", "/core/rustdesk/", "admin-key", string(raw), 200)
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
	if request.Func != "rustdesk" || request.Payload["action"] != "status" {
		t.Fatalf("unexpected RPC: %#v", request)
	}
	if f.count("qdt_rustdesk_device", "agent_id=? AND rustdesk_id='123456789'", writeVisible) != 1 {
		t.Fatal("ID not linked to authenticated agent")
	}
	if f.count("logs_auditlog", "action='rustdesk_connect'") != 1 {
		t.Fatal("missing connection attempt audit")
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

	replies <- health
	f.call("POST", "/agents/"+writeHidden+"/rustdesk/", "admin-key", `{"action":"connect"}`, 409)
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
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "scoped-key", `{"action":"install"}`, 403)
	f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "scoped-key", `{"action":"connect"}`, 403)
	f.call("GET", "/agents/"+writeLinux+"/rustdesk/", "admin-key", "", 400)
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
