package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/ugorji/go/codec"
	"gorm.io/gorm"
)

func TestModelBool(t *testing.T) {
	for raw, want := range map[string][2]bool{
		`true`: {true, true}, `false`: {false, false}, `1`: {true, true}, `0`: {false, false}, `1.0`: {true, true},
		`"t"`: {true, true}, `"True"`: {true, true}, `"1"`: {true, true}, `"f"`: {false, true}, `"0"`: {false, true}, `"False"`: {false, true},
	} {
		value, truthy, ok := modelBool(json.RawMessage(raw))
		if !ok || value != want[0] || truthy != want[1] {
			t.Errorf("%s -> %v %v %v", raw, value, truthy, ok)
		}
	}
	for _, raw := range []string{`null`, `2`, `"yes"`, `"true"`, `[]`, ``} {
		if _, _, ok := modelBool(json.RawMessage(raw)); ok {
			t.Errorf("%s accepted", raw)
		}
	}
}

// bulkPeer is a minimal NATS protocol peer that records every PUB.
func bulkPeer(t *testing.T) (string, <-chan map[string]any) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	received := make(chan map[string]any, 64)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				fmt.Fprint(conn, "INFO {\"server_id\":\"fixture\",\"version\":\"2.10.0\",\"proto\":1,\"max_payload\":1048576}\r\n")
				reader := bufio.NewReader(conn)
				subs := map[string]string{}
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					parts := strings.Fields(line)
					if len(parts) == 0 {
						continue
					}
					switch parts[0] {
					case "PING":
						fmt.Fprint(conn, "PONG\r\n")
					case "SUB":
						if len(parts) >= 3 {
							subs[parts[1]] = parts[len(parts)-1]
						}
					case "PUB":
						n, err := strconv.Atoi(parts[len(parts)-1])
						if err != nil {
							return
						}
						body := make([]byte, n+2)
						if _, err := io.ReadFull(reader, body); err != nil {
							return
						}
						payload := map[string]any{}
						if codec.NewDecoderBytes(body[:n], stringMsgpack()).Decode(&payload) != nil {
							return
						}
						payload["subject"] = parts[1]
						received <- payload
						if len(parts) == 4 {
							replySubject := parts[2]
							sid := subs[replySubject]
							for subject, candidate := range subs {
								if strings.HasSuffix(subject, ".*") && strings.HasPrefix(replySubject, strings.TrimSuffix(subject, "*")) {
									sid = candidate
									break
								}
							}
							if sid == "" {
								return
							}
							var value any = "ok"
							if payload["func"] == "wol_send" {
								value = map[string]any{"status": "ok", "sent": int64(1), "targets": []any{"192.0.2.255"}}
							} else if payload["func"] == "agent_recovery" {
								inner, _ := payload["payload"].(map[any]any)
								if inner["action"] == "status" {
									value = map[string]any{"status": "ok", "health": map[string]any{"status": "ok"}}
								} else {
									value = map[string]any{"status": "restarting"}
								}
							}
							var response []byte
							if codec.NewEncoderBytes(&response, stringMsgpack()).Encode(value) != nil {
								return
							}
							fmt.Fprintf(conn, "MSG %s %s %d\r\n", replySubject, sid, len(response))
							conn.Write(response)
							fmt.Fprint(conn, "\r\n")
						}
					}
				}
			}()
		}
	}()
	return "nats://" + listener.Addr().String(), received
}

func drain(ch <-chan map[string]any, want int, t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for len(out) < want {
		select {
		case p := <-ch:
			out = append(out, p)
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d publications, want %d", len(out), want)
		}
	}
	select {
	case p := <-ch:
		t.Fatalf("unexpected extra publication %v", p)
	case <-time.After(100 * time.Millisecond):
	}
	return out
}

type bulkFixture struct {
	t   *testing.T
	tx  *gorm.DB
	s   *Server
	app *fiber.App
}

func (f bulkFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if err := f.tx.Exec(sql, args...).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f bulkFixture) call(method, path, body string, want int) string {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-API-KEY", "bulk-test-key")
	res, err := f.app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		f.t.Fatalf("%s %s status %d want %d: %s", method, path, res.StatusCode, want, out)
	}
	return string(out)
}

func (f bulkFixture) count(table, where string) int64 {
	f.t.Helper()
	var n int64
	if err := f.tx.Table(table).Where(where).Count(&n).Error; err != nil {
		f.t.Fatal(err)
	}
	return n
}

const (
	bulkVisibleWin   = "agent-visible-win-abcdefghij"
	bulkVisibleLinux = "agent-visible-lin-abcdefghij"
	bulkHidden       = "agent-hidden-abcdefghijklmn"
)

func newBulkFixture(t *testing.T) bulkFixture {
	tx := wolTestDB(t)
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.APIKey{}, &audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	f := bulkFixture{t: t, tx: tx}
	f.exec(`DELETE FROM agents_agent`)
	f.exec(`ALTER TABLE agents_agent ADD COLUMN plat text, ADD COLUMN version text, ADD COLUMN monitoring_type text, ADD COLUMN maintenance_mode boolean NOT NULL DEFAULT false, ADD COLUMN mesh_node_id text, ADD COLUMN goarch text, ADD COLUMN tags text[] NOT NULL DEFAULT '{}'`)
	f.exec(`CREATE TABLE clients_client (id bigint PRIMARY KEY, name text)`)
	f.exec(`ALTER TABLE clients_site ADD COLUMN name text`)
	f.exec(`INSERT INTO clients_client VALUES (1,'Acme')`)
	f.exec(`UPDATE clients_site SET name='Site '||id`)
	f.exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,plat,version,monitoring_type,maintenance_mode,mesh_node_id,goarch) VALUES (21,?,'win-host',11,'windows','2.0.0','server',false,?, 'amd64'),(23,?,'lin-host',11,'linux','2.0.0','workstation',false,?,'arm64'),(22,?,'hidden-host',12,'windows','2.0.0','server',false,NULL,'amd64')`,
		bulkVisibleWin, strings.Repeat("ab", 48), bulkVisibleLinux, strings.Repeat("cd", 48), bulkHidden)
	f.exec(`CREATE TABLE agents_agenthistory (id bigserial PRIMARY KEY, agent_id bigint, time timestamptz, type text, command text, username text, script_id bigint, custom_field_id bigint, collector_all_output boolean, save_to_agent_note boolean)`)
	f.exec(`CREATE TABLE scripts_script (id bigint PRIMARY KEY, name text, shell text, script_body text, run_as_user boolean)`)
	f.exec(`CREATE TABLE scripts_scriptsnippet (name text, code text)`)
	f.exec(`INSERT INTO scripts_script VALUES (5,'Cleanup','powershell','{{snip}} run',true)`)
	f.exec(`INSERT INTO scripts_scriptsnippet VALUES ('snip','echo hi')`)
	f.exec(`CREATE TABLE winupdate_winupdate (id bigserial PRIMARY KEY, agent_id bigint, kb text, title text, guid text, action text, installed boolean)`)
	f.exec(`ALTER TABLE core_coresettings ADD COLUMN mesh_site text, ADD COLUMN mesh_username text, ADD COLUMN mesh_token text, ADD COLUMN agent_debug_level text`)
	f.exec(`UPDATE core_coresettings SET mesh_site='https://mesh.example.test:8443',mesh_username='meshadmin',mesh_token='never-log-this-key',agent_debug_level='info'`)
	f.exec(`CREATE TABLE core_codesigntoken (id bigint PRIMARY KEY, token text)`)
	roleID := int64(7)
	for _, row := range []any{
		&accounts.Role{ID: roleID, CanRunBulk: true, CanEditAgent: true, CanRecoverAgents: true, CanUseMesh: true},
		&accounts.User{ID: 9, Username: "bulk-test", RoleID: &roleID, IsActive: true},
		&accounts.APIKey{ID: 1, UserID: 9, Key: accounts.HashAPIKey("bulk-test-key")},
	} {
		if err := tx.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.s = &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		LatestAgentVersion: "2.11.0", AgentArtifactBaseURL: "https://artifacts.example.test/agents"}
	f.app = fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	f.s.registerAgentBulk(f.app)
	return f
}

func TestBulkMaintenancePostgres(t *testing.T) {
	f := newBulkFixture(t)
	path := "/agents/maintenance/bulk/"
	if got := f.call("POST", path, `{"type":"Client","id":1,"action":true}`, 200); got != `"Maintenance mode has been enabled on 2 agents"` {
		t.Fatal(got)
	}
	if f.count("agents_agent", "maintenance_mode") != 2 || f.count("agents_agent", "id=22 AND maintenance_mode") != 0 {
		t.Fatal("update escaped role scope")
	}
	// Python truthiness: "0" stores False but reports "enabled".
	if got := f.call("POST", path, `{"type":"Site","id":11,"action":"0"}`, 200); got != `"Maintenance mode has been enabled on 2 agents"` || f.count("agents_agent", "maintenance_mode") != 0 {
		t.Fatal(got)
	}
	if got := f.call("POST", path, `{"type":"Site","id":11,"action":false}`, 200); got != `"Maintenance mode has been disabled on 2 agents"` {
		t.Fatal(got)
	}
	f.call("POST", path, `{"type":"Site","id":12,"action":true}`, 403)
	f.call("POST", path, `{"type":"Site","id":999,"action":true}`, 404)
	if got := f.call("POST", path, `{"type":"Agent","id":1,"action":true}`, 400); got != `"Invalid data"` {
		t.Fatal(got)
	}
	f.call("POST", path, `{"type":"Client","id":1,"action":"yes"}`, 400)
	f.call("GET", path, "", 403)
	f.exec("UPDATE accounts_role SET can_list_agents=true")
	f.call("GET", path, "", 405)
	f.exec("UPDATE accounts_role SET can_edit_agent=false")
	f.call("POST", path, `{"type":"Client","id":1,"action":true}`, 403)
	f.exec("DELETE FROM accounts_role_can_view_sites")
	f.exec("UPDATE accounts_role SET can_edit_agent=true")
	f.exec("UPDATE agents_agent SET site_id=99 WHERE id=22")
	if got := f.call("POST", path, `{"type":"Site","id":11,"action":true}`, 200); !strings.Contains(got, "2 agents") {
		t.Fatal(got)
	}
	if got := f.call("POST", path, `{"type":"Site","id":12,"action":true}`, 200); !strings.HasPrefix(got, `"No agents have been put`) {
		t.Fatal(got)
	}
	if f.count("logs_auditlog", "true") != 0 {
		t.Fatal("QuerySet.update must not audit")
	}
}

func TestBulkActionsPostgres(t *testing.T) {
	f := newBulkFixture(t)
	path := "/agents/actions/bulk/"
	// No messaging configured: rejected before audit/history.
	f.call("POST", path, `{"target":"client","client":1,"monType":"all","osType":"all","mode":"command","cmd":"whoami","shell":"cmd","timeout":30,"run_as_user":false}`, 501)
	url, received := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}

	if got := f.call("POST", path, `{"target":"agents","agents":[],"monType":"all","osType":"all","mode":"command"}`, 400); got != `"Must select at least 1 agent"` {
		t.Fatal(got)
	}
	f.call("POST", path, `{"target":"site","site":12,"monType":"all","osType":"all","mode":"command"}`, 403)
	if got := f.call("POST", path, `{"target":"agents","agents":["`+bulkHidden+`"],"monType":"all","osType":"all","mode":"command"}`, 400); got != `"No agents were found meeting the selected criteria"` {
		t.Fatal(got)
	}
	f.call("POST", path, `{"target":"client","client":1,"monType":"all","osType":"all","mode":"command","cmd":"whoami","shell":"cmd","timeout":"30","run_as_user":false}`, 400)
	if f.count("logs_auditlog", "true") != 0 || f.count("agents_agenthistory", "true") != 0 {
		t.Fatal("rejected request left side effects")
	}

	got := f.call("POST", path, `{"target":"client","client":1,"monType":"all","osType":"all","mode":"command","cmd":"whoami","shell":"custom","custom_shell":"/bin/zsh","timeout":30,"run_as_user":true}`, 200)
	if got != `"Command will now be run on 2 agents. Check the History tab on the agent to view the results."` {
		t.Fatal(got)
	}
	msgs := drain(received, 2, t)
	for _, m := range msgs {
		inner := m["payload"].(map[any]any)
		if m["func"] != "rawcmd" || inner["command"] != "whoami" || inner["shell"] != "/bin/zsh" || m["run_as_user"] != true || m["subject"] == bulkHidden {
			t.Fatalf("payload %v", m)
		}
	}
	if f.count("agents_agenthistory", "type='cmd_run' AND username='bulk-test'") != 2 {
		t.Fatal("history missing")
	}
	var entry audit.Entry
	if err := f.tx.Last(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if entry.Action != "bulk_action" || entry.ObjectType != "bulk" || entry.Message != "bulk-test executed bulk command on all agents within client: Acme" {
		t.Fatalf("audit %+v", entry)
	}

	// Script to selected agents: hidden ids are filtered, hostnames audited.
	got = f.call("POST", path, `{"target":"agents","agents":["`+bulkVisibleWin+`","`+bulkHidden+`"],"monType":"servers","osType":"windows","mode":"script","script":5,"args":["-x"],"env_vars":null,"timeout":45,"run_as_user":false}`, 200)
	if got != `"Cleanup will now be run on 1 agents. Check the History tab on the agent to view the results."` {
		t.Fatal(got)
	}
	m := drain(received, 1, t)[0]
	inner := m["payload"].(map[any]any)
	if m["func"] != "runscriptfull" || m["subject"] != bulkVisibleWin || inner["code"] != "echo hi run" || m["run_as_user"] != true || fmt.Sprint(m["timeout"]) != "45" {
		t.Fatalf("script payload %v", m)
	}
	entry = audit.Entry{}
	if err := f.tx.Last(&entry).Error; err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(entry.AfterValue)
	if entry.Message != "bulk-test executed bulk script: Cleanup on multiple agents" || !strings.Contains(string(after), `"agent_hostnames":["win-host","hidden-host"]`) {
		t.Fatalf("script audit %s %s", entry.Message, after)
	}
	// Combined collector+note is supported, but needs the note completion table.
	if got := f.call("POST", path, `{"target":"all","monType":"all","osType":"all","mode":"script","script":5,"args":[],"env_vars":[],"timeout":45,"run_as_user":false,"custom_field":3,"collector_all_output":false,"save_to_agent_note":true}`, 501); !strings.Contains(got, "storage is not installed") {
		t.Fatal(got)
	}

	// Patch scan: only Windows agents >= 1.3.0 are contacted.
	f.exec(`INSERT INTO winupdate_winupdate (agent_id,kb,title) VALUES (21,'KB1','x'),(23,'KB2','y')`)
	got = f.call("POST", path, `{"target":"all","monType":"all","osType":"all","mode":"patch","patchMode":"scan"}`, 200)
	if got != `"Patch status scan will now run on 2 agents"` {
		t.Fatal(got)
	}
	if m := drain(received, 1, t)[0]; m["func"] != "getwinupdates" || m["subject"] != bulkVisibleWin {
		t.Fatalf("scan payload %v", m)
	}

	// Tag target: case-insensitive match, still limited to the caller's scope.
	f.exec(`UPDATE agents_agent SET tags='{Buchhaltung}' WHERE id IN (21,22)`)
	f.call("POST", path, `{"target":"tag","tag":" ","monType":"all","osType":"all","mode":"command"}`, 400)
	got = f.call("POST", path, `{"target":"tag","tag":"buchhaltung","monType":"all","osType":"all","mode":"command","cmd":"whoami","shell":"cmd","timeout":30,"run_as_user":false}`, 200)
	if got != `"Command will now be run on 1 agents. Check the History tab on the agent to view the results."` {
		t.Fatal(got)
	}
	if m := drain(received, 1, t)[0]; m["subject"] != bulkVisibleWin {
		t.Fatalf("tag payload %v", m)
	}

	// Unknown mode is audited then rejected, as in Django.
	before := f.count("logs_auditlog", "true")
	if got := f.call("POST", path, `{"target":"all","monType":"all","osType":"all","mode":"patch","patchMode":"bogus"}`, 400); got != `"Something went wrong"` {
		t.Fatal(got)
	}
	if f.count("logs_auditlog", "true") != before+1 {
		t.Fatal("unknown mode must still be audited")
	}
	drain(received, 0, t)
	f.exec("UPDATE accounts_role SET can_run_bulk=false")
	f.call("POST", path, `{}`, 403)
	f.exec("UPDATE accounts_role SET can_run_bulk=true")
	f.call("GET", path, "", 405)
}

func TestAgentRecoveryPostgres(t *testing.T) {
	f := newBulkFixture(t)
	var calls []string
	var runErr error
	f.app.Add(allMethods, "/agents/:agent_id/recover/", f.s.authenticate, require("can_recover_agents"), func(c fiber.Ctx) error {
		return f.s.recoverAgent(c, func(ctx context.Context, site, user, key, node, cmd string, shell int) error {
			if _, ok := ctx.Deadline(); !ok || site != "https://mesh.example.test:8443" || user != "meshadmin" {
				t.Error("unbounded or misconfigured mesh call")
			}
			calls = append(calls, fmt.Sprintf("%d|%s|%s", shell, node[:4], cmd))
			return runErr
		})
	})
	f.app.Add(allMethods, "/agents/:agent_id/:port/webvnc/", f.s.authenticate, require("can_use_mesh"), func(c fiber.Ctx) error {
		return f.s.agentWebVNC(c, func(ctx context.Context, site, user, key, node string, port int) (string, error) {
			if port != 5900 {
				t.Error("port", port)
			}
			return "C00KIE", runErr
		})
	})
	f.s.registerAgentRecovery(f.app) // freebsd + bulkrecovery use the real handlers

	rec := func(id string) string { return "/agents/" + id + "/recover/" }
	if got := f.call("POST", rec(bulkVisibleLinux), `{"mode":"tacagent"}`, 409); !strings.Contains(got, "offline_requires_reinstall") {
		t.Fatal(got)
	}
	f.call("POST", rec(bulkVisibleWin), `{"mode":"tacagent"}`, 409)
	if len(calls) != 0 {
		t.Fatalf("native recovery reached MeshCentral: %v", calls)
	}
	url, received := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}
	f.exec("UPDATE agents_agent SET mesh_node_id='' WHERE id=23")
	if got := f.call("POST", rec(bulkVisibleLinux), `{"mode":"tacagent"}`, 200); got != `"Recovery will be attempted shortly"` {
		t.Fatal(got)
	}
	messages := drain(received, 2, t)
	msg := messages[0]
	inner := msg["payload"].(map[any]any)
	second := messages[1]["payload"].(map[any]any)
	if msg["subject"] != bulkVisibleLinux || msg["func"] != "agent_recovery" || inner["action"] != "status" || second["action"] != "restart" || len(calls) != 0 {
		t.Fatalf("native recovery payload %v mesh calls %v", msg, calls)
	}
	f.exec("UPDATE agents_agent SET mesh_node_id=? WHERE id=23", strings.Repeat("cd", 48))
	if got := f.call("POST", rec(bulkVisibleLinux), `{"mode":"tacagent"}`, 200); got != `"Recovery will be attempted shortly"` {
		t.Fatal(got)
	}
	messages = drain(received, 2, t)
	msg = messages[0]
	inner = msg["payload"].(map[any]any)
	second = messages[1]["payload"].(map[any]any)
	if msg["subject"] != bulkVisibleLinux || msg["func"] != "agent_recovery" || inner["action"] != "status" || second["action"] != "restart" || len(calls) != 0 {
		t.Fatalf("native recovery with mesh node payload %v mesh calls %v", msg, calls)
	}
	f.s.NATS = nil
	f.call("POST", rec(bulkVisibleLinux), `{"mode":"tacagent"}`, 409)
	if got := f.call("POST", rec(bulkVisibleLinux), `{"mode":"other"}`, 200); got != `"Successfully completed recovery"` {
		t.Fatal(got)
	}
	f.s.NATS = &agentbus.Client{URL: "nats://127.0.0.1:1"}
	if got := f.call("POST", rec(bulkVisibleLinux), `{"mode":"mesh"}`, 409); !strings.Contains(got, "offline_requires_reinstall") {
		t.Fatal(got)
	}
	f.call("POST", rec(bulkHidden), `{"mode":"tacagent"}`, 403)
	f.call("GET", rec(bulkVisibleLinux), "", 405)
	f.call("POST", rec(bulkVisibleLinux), `{}`, 400)
	f.exec("UPDATE agents_agent SET plat='freebsd' WHERE id=23")
	f.call("POST", rec(bulkVisibleLinux), `{"mode":"tacagent"}`, 501)
	if len(calls) != 0 {
		t.Fatal("rejected recovery reached MeshCentral")
	}

	got := f.call("GET", "/agents/"+bulkVisibleWin+"/5900/webvnc/", "", 200)
	var vnc map[string]string
	_ = json.Unmarshal([]byte(got), &vnc)
	if vnc["vnc"] != "https://mesh.example.test:8443/novnc/vnc.html?ws=wss%3A%2F%2Fmesh.example.test:8443%2Fmeshrelay.ashx%3Fauth%3DC00KIE&show_dot=1&l=en&resize=scale&name=win-host" ||
		vnc["hostname"] != "win-host" || vnc["client"] != "Acme" || vnc["site"] != "Site 11" {
		t.Fatal(got)
	}
	f.call("GET", "/agents/"+bulkHidden+"/5900/webvnc/", "", 403)
	f.exec("UPDATE agents_agent SET mesh_node_id='zz' WHERE id=21")
	got = f.call("GET", "/agents/"+bulkVisibleWin+"/5900/webvnc/", "", 200)
	if !strings.Contains(got, `"remote_provider":"go_agent"`) || !strings.Contains(got, `"vnc":""`) || !strings.Contains(got, `"vnc_available":false`) {
		t.Fatal(got)
	}
	f.call("POST", "/agents/"+bulkVisibleWin+"/5900/webvnc/", "", 405)

	f.call("GET", "/agents/bulkrecovery/", "", 503)
	f.call("POST", "/agents/bulkrecovery/", "", 405)
	ddl, err := os.ReadFile("../../migrations/036_agent_recovery.sql")
	if err != nil {
		t.Fatal(err)
	}
	f.exec(string(ddl))
	f.exec(`CREATE TABLE IF NOT EXISTS accounts_role_can_view_clients(role_id bigint, client_id bigint)`)
	f.exec(`CREATE TABLE IF NOT EXISTS accounts_role_can_view_sites(role_id bigint, site_id bigint)`)
	f.exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,11)`)
	f.s.AgentRecoveriesEnabled = true
	f.s.NATS = &agentbus.Client{URL: "nats://127.0.0.1:1"}
	if got := f.call("GET", "/agents/bulkrecovery/", "", 200); got != `"Agents will now be recovered"` {
		t.Fatal(got)
	}
	if f.count("qdt_agent_recovery_queue", "state='pending'") != 2 {
		t.Fatal("expected tacagent for two scoped agents")
	}
	f.call("GET", "/agents/bulkrecovery/", "", 200)
	if f.count("qdt_agent_recovery_queue", "state='pending'") != 2 {
		t.Fatal("duplicate active recoveries inserted")
	}

	plain := func(path string, want int) {
		t.Helper()
		res, err := f.app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s status %v want %d", path, res.StatusCode, want)
		}
	}
	plain("/agents/freebsd-agent/amd64/?token=", 403)
	f.exec("INSERT INTO core_codesigntoken VALUES (1,'secret-token')")
	plain("/agents/freebsd-agent/amd64/?token=wrong", 403)
	plain("/agents/freebsd-agent/amd64/?token=secret-token", 501)
}

func stringMsgpack() *codec.MsgpackHandle {
	h := &codec.MsgpackHandle{}
	h.RawToString = true
	return h
}
