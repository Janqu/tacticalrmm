package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func TestBackupControlADPostgres(t *testing.T) {
	x := newBrowseTest(t)
	x.caps["active_directory"], x.caps["active_directory_owner"], x.caps["active_directory_objects"] = true, true, true
	// newBrowseTest answers the capabilities; this one everything else.
	nc, err := nats.Connect(x.s.NATS.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if _, err = nc.Subscribe("agent-new", func(m *nats.Msg) {
		var v map[string]any
		if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&v) != nil {
			return
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		reply := x.caps
		if v["func"] == "backup_ad" {
			x.sent = append(x.sent, v)
			reply = x.reply
		}
		var raw []byte
		_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(reply)
		_ = m.Respond(raw)
	}); err != nil {
		t.Fatal(err)
	}
	nc.Flush()
	const base = "/sites/:site_id/"
	x.app.Get(base+"agents/:agent_id/ad/", backupControlReadPermission, x.s.backupControlADStatus)
	x.app.Post(base+"agents/:agent_id/runs/:run_id/ad/open/", require("can_restore_backups"), x.s.auditBackupControl("ad-open"), x.s.backupControlADOpen)
	for name := range backupControlADFields {
		x.app.Post(base+backupControlADPath(name), require("can_restore_backups"), x.s.auditBackupControl("ad-"+name), x.s.backupControlAD(name))
	}
	const agent = "/sites/11/agents/agent-new/ad/"
	const point = "/sites/11/agents/agent-new/runs/7/ad/"
	x.set(func() { x.reply = map[string]any{"status": map[string]any{"is_dc": true, "domain": "example.test"}} })
	if got := x.call("GET", agent, "", 200); !strings.Contains(got, `"domain":"example.test"`) || !strings.Contains(got, `"objects_released":true`) {
		t.Fatal(got)
	}
	if p := x.sent[0]["payload"].(map[string]any); p["operation"] != "status" {
		t.Fatal(p)
	}
	x.call("POST", point+"gpo-export/", `{"session":"s","guid":"g","confirm":"example.test"}`, 200)
	if p := x.sent[1]["payload"].(map[string]any); p["operation"] != "gpo_export" || p["guid"] != "g" || p["user"] != "9" || p["override"] != nil || fmt.Sprint(x.sent[1]["id"]) != "7" {
		t.Fatal(p)
	}
	x.call("POST", point+"apply/", `{"session":"s","guid":"SECRET","confirm":"example.test","action":"attributes","names":"SECRET"}`, 200)

	const open = point + "open/"
	body := func(location string) string {
		return fmt.Sprintf(`{"source_location":%q,"confirm":"example.test"}`, location)
	}
	x.call("POST", open, body("online"), 200)
	last := x.sent[len(x.sent)-1]
	if p := last["payload"].(map[string]any); p["operation"] != "open" || p["data_token"] != x.token || p["user"] != "9" || p["confirm"] != "example.test" || p["destination_path"] != nil || last["repo_id"] != keyTestRepo || fmt.Sprint(last["id"]) != "7" {
		t.Fatal(last)
	}
	before := len(x.sent)
	// Nothing of this reaches the device.
	for path, bodies := range map[string][]string{
		point + "apply/":  {`{"session":"s","guid":"g","action":"attributes"}`, `{"session":"s","confirm":" ","action":"attributes"}`, `{"session":"s","confirm":"x","action":"delete"}`, `{"operation":"apply","confirm":"x","action":"reanimate"}`, `null`, `[]`, `{"session":1}`},
		agent + "guide/":  {`{"kind":"rebuild"}`},
		point + "search/": {`{"query":"` + strings.Repeat("a", 17<<10) + `"}`, `{"confirm":"x","names":"y"}`, `{}`},
		agent + "close/":  {`{"session":"s"}`},
		open:              {body("tape"), body("local"), `{"source_location":"online","confirm":"x","user":"1"}`, `{"source_location":"online"}`, `{"source_location":"online","confirm":" "}`},
	} {
		for _, b := range bodies {
			x.call("POST", path, b, 400)
		}
	}
	x.call("GET", "/sites/11/agents/agent-foreign/ad/", "", 404)
	x.call("GET", "/sites/12/agents/agent-foreign/ad/", "", 404)
	x.call("POST", "/sites/11/agents/agent-foreign/runs/7/ad/list/", `{"confirm":"x"}`, 404)
	x.call("POST", "/sites/11/agents/agent-new/runs/8/ad/open/", body("online"), 404)
	x.call("POST", "/sites/11/agents/agent-foreign/runs/7/ad/open/", body("online"), 404)
	x.call("POST", "/sites/11/agents/agent-new/runs/x/ad/list/", `{"confirm":"x"}`, 404)
	x.set(func() { x.token = browseToken(keyTestRepo, "7", "read", "write") })
	x.call("POST", open, body("online"), 502)
	x.set(func() { x.token, x.caps["secure_transport"] = browseToken(keyTestRepo, "7", "read"), false })
	x.call("GET", agent, "", 409)
	x.set(func() { x.caps["secure_transport"] = true; delete(x.caps, "active_directory") })
	if got := x.call("POST", point+"list/", `{"confirm":"x"}`, 409); !strings.Contains(got, "zu alt") {
		t.Fatal(got)
	}
	x.set(func() { x.caps["active_directory"] = true; delete(x.caps, "active_directory_owner") })
	for _, path := range []string{open, point + "list/"} {
		if got := x.call("POST", path, body("online"), map[bool]int{true: 409, false: 400}[path == open]); path == open && !strings.Contains(got, "Benutzer") {
			t.Fatal(got)
		}
	}
	x.call("POST", point+"list/", `{"confirm":"x"}`, 409)
	x.set(func() { x.caps["active_directory_owner"] = true })
	if len(x.sent) != before {
		t.Fatal("device asked")
	}
	// Locked, or an agent that does not say: no grant, no token, nothing to the device.
	for _, flag := range []any{false, nil, "true"} {
		x.set(func() {
			x.caps["active_directory_objects"], x.granted = flag, 0
			x.reply = map[string]any{"status": map[string]any{"is_dc": true}, "objects_released": true}
		})
		if flag == nil {
			x.set(func() { delete(x.caps, "active_directory_objects") })
		}
		asked := len(x.sent)
		for _, name := range []string{"list", "search", "compare", "gpos", "gpo-export", "apply"} {
			body := `{"session":"s","confirm":"example.test"}`
			if name == "apply" {
				body = `{"session":"s","confirm":"example.test","action":"reanimate"}`
			}
			if got := x.call("POST", point+name+"/", body, 409); !strings.Contains(got, "ad_objects_locked") || !strings.Contains(got, "noch nicht freigegeben") {
				t.Fatal(name, got)
			}
		}
		if got := x.call("POST", open, body("online"), 409); !strings.Contains(got, "ad_objects_locked") {
			t.Fatal(got)
		}
		if x.granted != 0 || len(x.sent) != asked {
			t.Fatal("grant issued or device asked", x.granted)
		}
		if got := x.call("GET", agent, "", 200); !strings.Contains(got, `"objects_released":false`) {
			t.Fatal(got)
		}
		x.call("POST", agent+"guide/", `{"kind":"rebuild","confirm":"example.test"}`, 200)
		x.call("POST", agent+"close/", `{}`, 200)
	}
	x.set(func() { x.caps["active_directory_objects"] = true })
	x.set(func() { x.reply = map[string]any{"error": "Ungültige Objektkennung."} })
	if got := x.call("POST", point+"compare/", `{"session":"s","guid":"g","confirm":"x"}`, 409); !strings.Contains(got, "Ungültige Objektkennung.") {
		t.Fatal(got)
	}
	for _, reply := range []map[string]any{{"error": strings.Repeat("a", 301)}, {"error": "a\nb"}, {"error": 5}, {"entries": strings.Repeat("a", backupControlADReply)}} {
		x.set(func() { x.reply = reply })
		x.call("POST", point+"list/", `{"confirm":"x"}`, 502)
	}
	// Ending someone else's session is for administrators; the page cannot claim it.
	x.set(func() { x.reply = map[string]any{"closed": true} })
	x.call("POST", agent+"close/", `{"override":"1"}`, 400)
	for _, admin := range []bool{false, true} {
		x.p.Role.CanEditCoreSettings = admin
		x.call("POST", agent+"close/", `{}`, 200)
		if p := x.sent[len(x.sent)-1]["payload"].(map[string]any); (p["override"] == "1") != admin || p["user"] != "9" {
			t.Fatal(p)
		}
	}
	x.p.Role.CanRestoreBackups = false
	for name := range backupControlADFields {
		x.call("POST", "/sites/11/"+strings.NewReplacer(":agent_id", "agent-new", ":run_id", "7").Replace(backupControlADPath(name)), `{}`, 403)
	}
	x.call("POST", open, body("online"), 403)
	x.p.Role.CanListSites, x.p.Role.CanEditCoreSettings = false, false
	x.call("GET", agent, "", 403)
	var audit []map[string]any
	if err := x.db.Table("logs_auditlog").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(audit)
	if !strings.Contains(string(raw), `agent-new`) || !strings.Contains(string(raw), `run_id`) || !strings.Contains(string(raw), `"username":"op"`) {
		t.Fatal("audit does not name user, device and point", string(raw))
	}
	if strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), "e30.") || !strings.Contains(string(raw), "control ad-apply") || !strings.Contains(string(raw), "control ad-open") {
		t.Fatal(string(raw))
	}
}
