package httpapi

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func TestRemoteConsentResolution(t *testing.T) {
	str := func(v string) *string { return &v }
	num := func(v int) *int { return &v }
	policy, source := resolveRemoteConsent(nil)
	if policy != (remoteConsent{"off", "deny", "allow", 30}) || source["mode"] != "default" {
		t.Fatal(policy, source)
	}
	// Reihenfolge der Zeilen ist egal; NULL übernimmt je Feld einzeln.
	policy, source = resolveRemoteConsent([]remoteConsentRow{
		{Scope: "agent", OnTimeout: str("allow")},
		{Scope: "site", Mode: str("off")},
		{Scope: "client", Mode: str("ask"), TimeoutSeconds: num(60)},
		{Scope: "global", Mode: str("off"), OnNoUser: str("deny"), TimeoutSeconds: num(20)},
	})
	if policy != (remoteConsent{"off", "allow", "deny", 60}) {
		t.Fatal(policy)
	}
	if source["mode"] != "site" || source["on_timeout"] != "agent" || source["on_no_user"] != "global" || source["timeout_seconds"] != "client" {
		t.Fatal(source)
	}
	for _, bad := range []remoteConsentValues{{Mode: str("inherit")}, {OnTimeout: str("ask")}, {OnNoUser: str("")}, {TimeoutSeconds: num(9)}, {TimeoutSeconds: num(121)}} {
		if bad.validate() == nil {
			t.Fatal("ungültiger Wert angenommen", bad)
		}
	}
}

func TestRemoteConsentResultMatchesPolicy(t *testing.T) {
	deny := remoteConsent{Mode: "ask", OnTimeout: "deny", OnNoUser: "deny"}
	allow := remoteConsent{Mode: "ask", OnTimeout: "allow", OnNoUser: "allow"}
	for _, test := range []struct {
		reply           any
		strict, lenient bool
	}{
		{map[string]any{"consent": "granted"}, true, true},
		{map[string]any{"consent": "denied"}, false, false},
		{map[string]any{"consent": "timeout"}, false, true},
		{map[string]any{"consent": "no_user"}, false, true},
		{map[string]any{"status": "started"}, false, false},
		{map[string]any{"consent": true}, false, false},
		{"ok", false, false},
	} {
		if _, ok := deny.result(test.reply); ok != test.strict {
			t.Fatal("deny", test.reply)
		}
		if _, ok := allow.result(test.reply); ok != test.lenient {
			t.Fatal("allow", test.reply)
		}
	}
}

// Startet eine Sitzung gegen einen Agent, der auf health und start wie angegeben antwortet, und schickt
// dabei wie ein fehlerhafter Agent schon vor der Antwort ein Bild.
func remoteConsentSession(t *testing.T, policy remoteConsent, lookup error, capabilities []any, start map[string]any) (frames []map[string]any, calls []string, startPayload map[string]any, audits []string) {
	t.Helper()
	broker := fakeBroker(t)
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	called := make(chan map[string]any, 16)
	publish := func(m *nats.Msg, subject string, value any) {
		var raw []byte
		_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(value)
		if m != nil {
			_ = m.Respond(raw)
		} else {
			_ = nc.Publish(subject, raw)
		}
		_ = nc.Flush()
	}
	if _, err = nc.Subscribe(wsTestAgent, func(m *nats.Msg) {
		var call map[string]any
		if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&call) != nil {
			return
		}
		called <- call
		switch call["func"] {
		case "health":
			publish(m, "", map[string]any{"remote_control": map[string]any{"available": true, "capabilities": capabilities}})
		case "remote_session_start":
			publish(nil, wsTestAgent+".remote.consent-test", map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": uint64(1)})
			publish(m, "", start)
		}
	}); err != nil {
		t.Fatal(err)
	}
	_ = nc.Flush()
	s := testServer(broker)
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "consent-test", requester: "alice",
			consent: func(context.Context) (remoteConsent, error) { return policy, lookup },
			record:  func(context.Context) error { audits = append(audits, "session"); return nil },
			recordAction: func(_ context.Context, action string, _ map[string]any) error {
				audits = append(audits, action)
				return nil
			}})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	for {
		frame := recvJSON(t, ws)
		frames = append(frames, frame)
		if frame["action"] == "error" || frame["action"] == "frame" {
			break
		}
	}
	if frames[len(frames)-1]["action"] == "frame" {
		sendJSON(t, ws, map[string]any{"action": "stop"})
	}
	waitDone(t, done)
	for len(calls) == 0 || calls[len(calls)-1] != "remote_session_stop" {
		select {
		case call := <-called:
			calls = append(calls, call["func"].(string))
			if call["func"] == "remote_session_start" {
				startPayload = call["payload"].(map[string]any)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Stop fehlt", calls)
		}
	}
	return
}

func TestRemoteConsentEnforcement(t *testing.T) {
	ask := remoteConsent{Mode: "ask", OnTimeout: "deny", OnNoUser: "allow", TimeoutSeconds: 30}
	supported := []any{"desktop_frames", remoteConsentCapability}
	started := func(consent any) map[string]any {
		reply := map[string]any{"status": "started", "session_id": "consent-test"}
		if consent != nil {
			reply["consent"] = consent
		}
		return reply
	}
	refused := func(consent string) map[string]any {
		return map[string]any{"status": "error", "code": "consent_" + consent, "message": "x", "consent": consent}
	}
	for _, test := range []struct {
		name         string
		policy       remoteConsent
		lookup       error
		capabilities []any
		start        map[string]any
		code         string // "" = Bild freigegeben
		audits       []string
		agentStarted bool
	}{
		{"aus", remoteConsent{Mode: "off"}, nil, nil, started(nil), "", []string{"session", "session_ended"}, true},
		{"zugelassen", ask, nil, supported, started("granted"), "", []string{"consent_granted", "session", "session_ended"}, true},
		{"kein Benutzer", ask, nil, supported, started("no_user"), "", []string{"consent_no_user", "session", "session_ended"}, true},
		{"abgelehnt", ask, nil, supported, refused("denied"), "consent_denied", []string{"consent_denied"}, true},
		{"Zeitlimit", ask, nil, supported, refused("timeout"), "consent_timeout", []string{"consent_timeout"}, true},
		{"Agent missachtet Zeitlimit", ask, nil, supported, started("timeout"), "consent_timeout", []string{"consent_timeout"}, true},
		{"Agent startet ohne Bestätigung", ask, nil, supported, started(nil), "consent_unconfirmed", []string{"consent_unconfirmed"}, true},
		{"alter Agent", ask, nil, []any{"desktop_frames"}, nil, "consent_unsupported", []string{"consent_unsupported"}, false},
		{"Einstellung nicht lesbar", ask, errors.New("db"), supported, nil, "consent_unavailable", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			frames, calls, payload, audits := remoteConsentSession(t, test.policy, test.lookup, test.capabilities, test.start)
			last := frames[len(frames)-1]
			if test.code == "" && last["action"] != "frame" || test.code != "" && last["code"] != test.code {
				t.Fatal(frames)
			}
			if slices.Contains(calls, "remote_session_start") != test.agentStarted {
				t.Fatal(calls)
			}
			if !slices.Equal(audits, test.audits) {
				t.Fatal(audits)
			}
			if test.policy.Mode == "off" {
				if _, sent := payload["consent"]; sent || slices.Contains(calls, "health") {
					t.Fatal("Einwilligung trotz aus", payload, calls)
				}
			} else if test.agentStarted {
				if payload["consent"] != "ask" || payload["consent_requester"] != "alice" || payload["consent_timeout"] != "30" || payload["consent_on_timeout"] != "deny" || payload["consent_on_no_user"] != "allow" {
					t.Fatal(payload)
				}
				if frames[0]["state"] != "consent_pending" || frames[0]["timeout_seconds"] != float64(30) {
					t.Fatal(frames)
				}
			}
		})
	}
}

func TestRemoteConsentSettingsAndBlockedPaths(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerRemoteConsent(f.app)
	f.s.registerRustDesk(f.app)
	agent := "/agents/" + writeVisible + "/remote-consent/"

	got := f.call("GET", agent, "admin-key", "", 200)
	for _, want := range []string{`"mode":"off"`, `"mode":"default"`, `"agent_supported":false`, `"blocked_methods":[]`, `"can_edit":true`} {
		if !strings.Contains(got, want) {
			t.Fatal(want, got)
		}
	}
	// Rolle mit Verbinden und Gerät bearbeiten darf nicht abschalten; fremde Geräte bleiben unsichtbar.
	f.exec(`UPDATE accounts_role SET can_list_agents=true, can_list_clients=true WHERE id=7`)
	f.call("PUT", agent, "scoped-key", `{"mode":"off"}`, 403)
	f.call("GET", "/agents/"+writeHidden+"/remote-consent/", "scoped-key", "", 403)
	f.call("GET", "/clients/999/remote-consent/", "admin-key", "", 404)
	f.call("PUT", agent, "admin-key", `{"mode":"maybe"}`, 400)
	f.call("PUT", agent, "admin-key", `{"modus":"ask"}`, 400)

	f.call("PUT", "/clients/1/remote-consent/", "admin-key", `{"mode":"ask","timeout_seconds":45}`, 200)
	got = f.call("GET", agent, "admin-key", "", 200)
	for _, want := range []string{`"mode":"client"`, `"timeout_seconds":45`, `"mode":"ask"`, `"own":{"mode":null`, `"rustdesk"`} {
		if !strings.Contains(got, want) {
			t.Fatal(want, got)
		}
	}
	if got := f.call("GET", "/core/remote-consent/agents/", "admin-key", "", 200); !strings.Contains(got, writeVisible) || strings.Contains(got, writeHidden) {
		t.Fatal(got)
	}
	if got := f.call("GET", "/agents/"+writeHidden+"/remote-consent/", "admin-key", "", 200); !strings.Contains(got, `"mode":"off"`) {
		t.Fatal("anderer Kunde betroffen", got)
	}
	// Ungesicherte Wege sind gesperrt.
	f.exec(`UPDATE agents_agent SET plat='darwin' WHERE agent_id=?`, writeVisible)
	if got := f.call("POST", "/agents/"+writeVisible+"/rustdesk/", "admin-key", `{"action":"connect"}`, 409); !strings.Contains(got, "Einwilligung") {
		t.Fatal(got)
	}
	// Gerät übersteuert den Kunden, Standort liegt dazwischen.
	f.call("PUT", agent, "admin-key", `{"mode":"off"}`, 200)
	f.exec(`UPDATE agents_agent SET remote_control='{"capabilities":["remote_consent_v1"]}' WHERE agent_id=?`, writeVisible)
	if got := f.call("GET", agent, "admin-key", "", 200); !strings.Contains(got, `"mode":"agent"`) || !strings.Contains(got, `"agent_supported":true`) {
		t.Fatal(got)
	}
	f.call("PUT", agent, "admin-key", `{}`, 200)
	f.call("PUT", "/clients/sites/11/remote-consent/", "admin-key", `{"mode":"off"}`, 200)
	if got := f.call("GET", agent, "admin-key", "", 200); !strings.Contains(got, `"mode":"site"`) {
		t.Fatal(got)
	}
	if f.count("logs_auditlog", "action='remote_consent_settings'") != 4 {
		t.Fatal("Änderungen nicht protokolliert")
	}
}

// Ist die Einstellung nicht lesbar, gibt kein RustDesk-Weg ID oder Link heraus.
func TestRemoteConsentUnreadableBlocksRustDesk(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerRustDesk(f.app)
	f.exec(`UPDATE agents_agent SET plat='darwin' WHERE agent_id=?`, writeVisible)
	f.exec(`INSERT INTO qdt_rustdesk_device(agent_id,rustdesk_id,status) VALUES(?,'123456789','{}')`, writeVisible)
	f.exec(`ALTER TABLE qdt_remote_consent RENAME TO qdt_remote_consent_weg`)
	for _, call := range [][3]string{
		{"GET", "/rustdesk/devices/", ""},
		{"GET", "/agents/" + writeVisible + "/rustdesk/", ""},
		{"POST", "/agents/" + writeVisible + "/rustdesk/", `{"action":"connect"}`},
	} {
		f.exec("SAVEPOINT unreadable")
		if body := f.call(call[0], call[1], "admin-key", call[2], 500); strings.Contains(body, "123456789") {
			t.Fatal(body)
		}
		f.exec("ROLLBACK TO SAVEPOINT unreadable")
	}
}

// Der Dateibrowser erzwingt keine Einwilligung am Gerät: bei "ask" und bei
// unlesbarer Einstellung ist jeder Weg gesperrt, nur Abbrechen bleibt möglich.
func TestRemoteConsentBlocksFileBrowser(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerAgentFileBrowser(f.app)
	base := "/agents/" + writeVisible + "/files/"
	transfer := base + "upload/0f8fad5b-d9cb-469f-a165-70867728950e/"
	calls := [][3]string{
		{"GET", base + "?path=C:/", ""},
		{"GET", base + "download/?path=C:/a.txt", ""},
		{"POST", base + "upload/start/", `{"directory":"C:/","name":"a.txt","size":1}`},
		{"PUT", transfer + "chunk/", "x"},
		{"POST", transfer + "finish/", ""},
		{"POST", base + "mkdir/", `{"directory":"C:/","name":"neu"}`},
		{"PATCH", base + "entry/", `{"path":"C:/a.txt","new_name":"b.txt"}`},
		{"DELETE", base + "entry/", `{"path":"C:/a.txt"}`},
	}
	// Ohne Pflicht greift die Sperre nicht (kein NATS: 501).
	f.call("GET", base+"?path=C:/", "admin-key", "", 501)
	f.exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES('client',1,'ask','test')`)
	for _, call := range calls {
		if body := f.call(call[0], call[1], "admin-key", call[2], 409); !strings.Contains(body, "Einwilligung") {
			t.Fatal(call, body)
		}
	}
	f.call("DELETE", transfer, "admin-key", "", 501)
	f.exec(`UPDATE qdt_remote_consent SET mode='off'`)
	f.exec(`ALTER TABLE qdt_remote_consent RENAME TO qdt_remote_consent_weg`)
	for _, call := range calls {
		f.exec("SAVEPOINT unreadable")
		f.call(call[0], call[1], "admin-key", call[2], 500)
		f.exec("ROLLBACK TO SAVEPOINT unreadable")
	}
}

// Befehle, Skripte und das Kommando-WS fragen am Gerät nicht nach: bei verlangter
// Einwilligung sind sie je Gerät gesperrt; Sammelaufträge überspringen nur diese Geräte.
func TestRemoteConsentBlocksCommandsAndScripts(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerRawCommands(f.app)
	f.s.registerScriptExecution(f.app)
	f.s.registerScriptTestDownload(f.app)
	f.s.registerSoftwareUninstall(f.app)
	f.s.registerAgentBulk(f.app)
	f.app.Get("/ws/agent/:agent_id/cmd/", f.s.authenticate, func(c fiber.Ctx) error { return f.s.agentCmdWS(c, []string{wsTestOrigin}) })
	f.s.NATS = &agentbus.Client{URL: fakeBroker(t)}
	f.exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES('agent',21,'ask','test')`)
	agent := "/agents/" + writeVisible + "/"
	for _, call := range [][3]string{
		{"POST", agent + "cmd/", `{"cmd":"whoami","shell":"cmd","timeout":30}`},                                              // Befehl
		{"POST", "/software/" + writeVisible + "/uninstall/", `{"name":"x","command":"x","timeout":60,"run_as_user":false}`}, // Befehl
		{"POST", agent + "runscript/", `{"script":1,"output":"wait","args":[],"env_vars":[],"timeout":30}`},                  // Skript
		{"POST", "/scripts/" + writeVisible + "/test/", `{"code":"whoami","shell":"cmd","args":[],"env_vars":[],"timeout":30}`},
		{"GET", "/ws/agent/" + writeVisible + "/cmd/", ""}, // WS: vor dem Upgrade
	} {
		if body := f.call(call[0], call[1], "admin-key", call[2], 409); !strings.Contains(body, "Einwilligung") {
			t.Fatal(call, body)
		}
	}
	if f.count("agents_agenthistory", "agent_id = 21") != 0 {
		t.Fatal("history written despite consent")
	}
	// Offene Kommando- und Terminalsitzungen enden, sobald die Einwilligung verlangt ist.
	validate := f.s.withRemoteConsent(writeVisible, func(context.Context) error { return nil })
	if err := validate(context.Background()); err == nil {
		t.Fatal("session validator ignores consent")
	}
	if err := f.s.withRemoteConsent(writeLinux, func(context.Context) error { return nil })(context.Background()); err != nil {
		t.Fatal("session validator blocks an agent without consent", err)
	}

	bulk := func(agents string, want int) string {
		return f.call("POST", "/agents/actions/bulk/", "admin-key", `{"target":"agents","agents":`+agents+`,"monType":"all","osType":"all",
			"mode":"command","cmd":"whoami","shell":"cmd","timeout":30,"run_as_user":false}`, want)
	}
	got := bulk(`["`+writeVisible+`","`+writeLinux+`"]`, 200)
	if !strings.Contains(got, "run on 1 agents") || !strings.Contains(got, "consent_required: win-host") {
		t.Fatal(got)
	}
	if f.count("agents_agenthistory", "agent_id = 21") != 0 || f.count("agents_agenthistory", "agent_id = 23") != 1 {
		t.Fatal("bulk skipped the wrong agents")
	}
	if got := bulk(`["`+writeVisible+`"]`, 409); !strings.Contains(got, `"consent_required":["win-host"]`) {
		t.Fatal(got)
	}
}

// Der Editor speichert an Ort und Stelle: Inhalt geht roh an den Agent, das Audit hält nur
// Pfad, Größe und Prüfsumme; die Einwilligungssperre und das 512-KiB-Limit gelten.
func TestReplaceAgentFileContentRoute(t *testing.T) {
	f := newAgentWritesFixture(t)
	f.s.registerAgentFileBrowser(f.app)
	url := fakeBroker(t)
	f.s.NATS = &agentbus.Client{URL: url}
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	got := make(chan map[string]any, 1)
	nc.Subscribe(writeVisible, func(m *nats.Msg) {
		var v map[string]any
		codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&v)
		got <- v
		var raw []byte
		codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(map[string]any{"status": "ok", "path": "C:/a.txt", "size": 9})
		m.Respond(raw)
	})
	nc.Flush()
	route := "/agents/" + writeVisible + "/files/content/?path=C:/a.txt"
	if body := f.call("PUT", route, "admin-key", "geheim\r\n", 200); !strings.Contains(body, `"backup_path":null`) {
		t.Fatal(body)
	}
	msg := <-got
	payload, _ := msg["payload"].(map[string]any)
	if msg["func"] != "file_replace_content" || payload["path"] != "C:/a.txt" || payload["content_base64"] != "Z2VoZWltDQo=" {
		t.Fatal(msg)
	}
	var after string
	f.tx.Raw(`SELECT after_value::text FROM logs_auditlog WHERE action='file_replace_content'`).Scan(&after)
	if !strings.Contains(after, `"sha256"`) || !strings.Contains(after, `"size": 8`) || strings.Contains(after, "geheim") || strings.Contains(after, "Z2Vo") {
		t.Fatal("audit", after)
	}
	f.call("PUT", "/agents/"+writeVisible+"/files/content/", "admin-key", "x", 400)
	f.call("PUT", route, "admin-key", strings.Repeat("a", 512<<10+1), 413)
	f.call("PUT", "/agents/"+writeHidden+"/files/content/?path=C:/a.txt", "scoped-key", "x", 403)
	f.exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,updated_by) VALUES('client',1,'ask','test')`)
	f.call("PUT", route, "admin-key", "x", 409)
}
