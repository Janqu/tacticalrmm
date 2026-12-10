package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestOfflineAgentRemovalWithoutPushTokensPostgres(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprintf("queued=%v", queued), func(t *testing.T) {
			f := newAgentWritesFixture(t)
			f.exec("DROP TABLE agents_pushtoken CASCADE")
			if err := f.tx.Create(&accounts.User{ID: 30, Username: "old-agent", AgentID: ptr(int64(21)), IsActive: true}).Error; err != nil {
				t.Fatal(err)
			}
			if queued {
				err := finishAgentRemoval(f.tx, agentRemoval{AgentPK: 21, AgentID: writeVisible, Hostname: "win-host", RequestedBy: "scoped"})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				f.call("DELETE", "/agents/"+writeVisible+"/?force=true", "scoped-key", "", 200)
			}
			if f.count("agents_agent", "id=21") != 0 || f.count("accounts_user", "id=30") != 0 {
				t.Fatal("agent or agent credentials remain")
			}
			if f.count("agents_agent", "id IN (22,23)") != 2 || f.count("logs_auditlog", "action='delete'") != 1 {
				t.Fatal("unrelated agents changed or deletion audit missing")
			}
		})
	}
}

func TestUninstallScriptsMatchDjango(t *testing.T) {
	for file, embedded := range map[string]string{"agent_linux.sh": linuxAgentScript, "mac_uninstall.sh": macUninstallScript} {
		source, err := os.ReadFile("../../../tacticalrmm/core/" + file)
		if errors.Is(err, os.ErrNotExist) {
			t.Skip("Django source tree not available")
		}
		if err != nil || string(source) != embedded {
			t.Fatalf("%s differs from the Django copy (%v)", file, err)
		}
	}
}

const (
	writeVisible = "agent-writes-visible-abcdefghij"
	writeLinux   = "agent-writes-linux-abcdefghijkl"
	writeHidden  = "agent-writes-hidden-abcdefghij"
)

type agentWritesFixture struct {
	t   *testing.T
	tx  *gorm.DB
	s   *Server
	app *fiber.App
}

// newAgentWritesFixture loads the real Django schema into a throwaway schema
// inside a rolled-back transaction. Set TRMM_AGENT_WRITES_TEST_DSN to a
// disposable loopback PostgreSQL.
func newAgentWritesFixture(t *testing.T) *agentWritesFixture {
	dsn := os.Getenv("TRMM_AGENT_WRITES_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_AGENT_WRITES_TEST_DSN for disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	f := &agentWritesFixture{t: t, tx: tx}
	schema := fmt.Sprintf("agent_writes_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	f.exec(strings.ReplaceAll(string(initial), "public", schema))
	f.exec("SET LOCAL search_path TO " + schema)
	// Go-owned migrations too: their foreign keys take part in agent deletion.
	migrations, err := filepath.Glob("../../migrations/0*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range append(migrations[1:], "../../migrations/118_agent_tags.sql", "../../migrations/121_portal_power_lock.sql", "../../migrations/124_portal_tags.sql") {
		sql, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		f.exec(strings.NewReplacer("BEGIN;", "", "COMMIT;", "").Replace(string(sql)))
	}
	// Django fills these defaults in Python; the fixtures only set what matters.
	f.exec(`DO $$DECLARE r record; BEGIN FOR r IN SELECT table_name, column_name FROM information_schema.columns
 WHERE table_schema = current_schema() AND is_nullable = 'NO' AND column_name NOT IN ('id', 'digest')
 AND table_name IN ('core_coresettings','accounts_user','accounts_role','accounts_apikey','automation_policy','alerts_alerttemplate','core_customfield','qdt_snmp_snmpdevice','checks_check','alerts_matrixchannel','agents_note','agents_agenthistory','alerts_alert','knox_authtoken')
 LOOP EXECUTE format('ALTER TABLE %I ALTER COLUMN %I DROP NOT NULL', r.table_name, r.column_name); END LOOP; END$$`)
	f.exec(`INSERT INTO core_coresettings (id, mesh_site, mesh_username, mesh_token, sync_mesh_with_trmm, agent_debug_level) VALUES (1, 'https://mesh.example.test', 'meshadmin', ?, false, 'info')`, strings.Repeat("ab", 80))
	f.exec(`INSERT INTO clients_client (id,name,block_policy_inheritance,failing_checks) VALUES (1,'Acme',false,'{}'),(2,'Other',false,'{}')`)
	f.exec(`INSERT INTO clients_site (id,name,client_id,block_policy_inheritance,failing_checks) VALUES (11,'Main',1,false,'{}'),(12,'Hidden',2,false,'{}')`)
	f.exec(`INSERT INTO alerts_alerttemplate (id, name, is_active, exclude_workstations, exclude_servers) VALUES (41, 'Template', true, false, false)`)
	f.exec(`INSERT INTO automation_policy (id, name, active, enforced, alert_template_id) VALUES (5, 'Servers', true, false, 41)`)
	f.exec(`INSERT INTO core_customfield (id, "order", model, type, name, required, default_value_bool, hide_in_ui, hide_in_summary) VALUES (3, 0, 'agent', 'text', 'Owner', false, false, false, false)`)
	f.exec(`INSERT INTO alerts_matrixchannel (id, name, enabled, room_id) VALUES (8, 'Ops', true, '!r:example')`)
	insertAgent := func(id int, agentID, host string, site int, plat string) {
		f.exec(`INSERT INTO agents_agent (id, agent_id, hostname, site_id, plat, version, monitoring_type, overdue_email_alert, overdue_text_alert, overdue_dashboard_alert,
 offline_time, overdue_time, check_interval, needs_reboot, choco_installed, maintenance_mode, block_policy_inheritance, default_shell, default_shell_custom, mesh_node_id, created_time, modified_time)
 VALUES (?, ?, ?, ?, ?, '2.0.0', 'server', false, false, false, 4, 30, 120, false, false, false, false, 'use_global', '', ?, '2024-01-02T03:04:05.1234Z', '2024-01-02T03:04:05.1234Z')`,
			id, agentID, host, site, plat, strings.Repeat(fmt.Sprintf("%02x", id), 48))
		f.exec(`INSERT INTO winupdate_winupdatepolicy (agent_id, critical, important, moderate, low, other, run_time_hour, run_time_frequency, run_time_days, run_time_day, reboot_after_install, reprocess_failed_inherit, reprocess_failed, reprocess_failed_times, email_if_fail)
 VALUES (?, 'inherit', 'inherit', 'inherit', 'inherit', 'inherit', 3, 'inherit', '{}', 1, 'inherit', true, false, 5, false)`, id)
	}
	insertAgent(21, writeVisible, "win-host", 11, "windows")
	insertAgent(23, writeLinux, "lin-host", 11, "linux")
	insertAgent(22, writeHidden, "hidden-host", 12, "windows")
	roleID := int64(7)
	for _, row := range []any{
		&accounts.Role{ID: roleID, Name: "Scoped", CanEditAgent: true, CanUninstallAgents: true, CanUseMesh: true},
		&accounts.User{ID: 9, Username: "scoped", RoleID: &roleID, IsActive: true},
		&accounts.User{ID: 10, Username: "admin", IsSuperuser: true, IsActive: true},
		&accounts.APIKey{ID: 1, Name: "scoped", UserID: 9, Key: accounts.HashAPIKey("scoped-key")},
		&accounts.APIKey{ID: 2, Name: "admin", UserID: 10, Key: accounts.HashAPIKey("admin-key")},
	} {
		// The fixture applies only 0xx migrations; 109 adds can_send_device_messages.
		if err := tx.Omit("CanSendDeviceMessages", "CanViewCustomerPrivateNotes", "CanViewDeviceCredentials").Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	f.exec(`INSERT INTO accounts_role_can_view_sites (role_id, site_id) VALUES (7, 11)`)
	f.s = &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	f.app = fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	f.app.Delete("/agents/:agent_id/", f.s.authenticate, f.s.uninstallAgent)
	f.s.registerAgentWrites(f.app)
	f.s.registerAgentMeshCentral(f.app)
	return f
}

func (f *agentWritesFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if err := f.tx.Exec(sql, args...).Error; err != nil {
		f.t.Fatal(err)
	}
}

func (f *agentWritesFixture) count(table, where string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.tx.Table(table).Where(where, args...).Count(&n).Error; err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *agentWritesFixture) call(method, path, key, body string, want int) string {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-API-KEY", key)
	res, err := f.app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		f.t.Fatalf("%s %s %s: status %d want %d: %s", method, path, body, res.StatusCode, want, out)
	}
	return string(out)
}

type auditRow struct {
	Action, ObjectType, Message        string
	Agent                              *string
	BeforeValue, AfterValue, DebugInfo json.RawMessage
}

func (f *agentWritesFixture) audits() []auditRow {
	f.t.Helper()
	var rows []auditRow
	if err := f.tx.Raw("SELECT action, object_type, message, agent, before_value, after_value, debug_info FROM logs_auditlog ORDER BY id").Scan(&rows).Error; err != nil {
		f.t.Fatal(err)
	}
	return rows
}

func decodeObject(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAgentEditPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	path := "/agents/" + writeVisible + "/"
	f.call("PUT", "/agents/short/", "admin-key", `{}`, 404)
	f.call("PUT", "/agents/agent-writes-unknown-abcdefghij/", "admin-key", `{}`, 404)
	f.call("PUT", "/agents/"+writeHidden+"/", "scoped-key", `{}`, 403)
	f.exec("UPDATE accounts_role SET can_edit_agent=false")
	f.call("PUT", path, "scoped-key", `{}`, 403)
	f.exec("UPDATE accounts_role SET can_edit_agent=true")

	got := f.call("PUT", path, "scoped-key", `{"monitoring_type":"x","offline_time":-1,"site":999,"policy":"","matrix_channels":"8","maintenance_mode":null}`, 400)
	var problems map[string][]string
	if err := json.Unmarshal([]byte(got), &problems); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"monitoring_type": `"x" is not a valid choice.`, "offline_time": "Ensure this value is greater than or equal to 0.",
		"site": `Invalid pk "999" - object does not exist.`, "matrix_channels": `Expected a list of items but got type "str".`, "maintenance_mode": "This field may not be null."}
	for field, message := range want {
		if len(problems[field]) != 1 || problems[field][0] != message {
			t.Fatalf("%s: %v", field, problems)
		}
	}
	if len(problems) != len(want) {
		t.Fatalf("unexpected problems %v", problems)
	}
	if got := f.call("PUT", path, "scoped-key", `{"default_shell":"bash"}`, 400); got != `{"default_shell":["Invalid default shell for Windows agent. Use global default, 'cmd', 'powershell' or 'custom'."]}` {
		t.Fatal(got)
	}
	if got := f.call("PUT", path, "scoped-key", `{"default_shell":"custom","default_shell_custom":"  "}`, 400); got != `{"default_shell_custom":["Custom shell path must be provided."]}` {
		t.Fatal(got)
	}
	f.call("PUT", path, "scoped-key", `{"site":12}`, 403) // Go-only destination scope check
	if f.count("logs_auditlog", "true") != 0 || f.count("go_mesh_sync", "true") != 0 {
		t.Fatal("rejected edits left side effects")
	}

	// Plain edit: one audit with the pre-save modified_by; matrix channels are set after.
	if got := f.call("PUT", path, "scoped-key", `{"description":" New ","maintenance_mode":"true","matrix_channels":[8],"time_zone":"Europe/Berlin","hostname":"ignored"}`, 200); got != `"The agent was updated successfully"` {
		t.Fatal(got)
	}
	entries := f.audits()
	if len(entries) != 1 || entries[0].Action != "modify" || entries[0].ObjectType != "agent" || entries[0].Message != "scoped modified agent win-host" || *entries[0].Agent != "win-host" {
		t.Fatalf("audit %+v", entries)
	}
	before, after := decodeObject(t, entries[0].BeforeValue), decodeObject(t, entries[0].AfterValue)
	if before["description"] != nil || after["description"] != "New" || after["maintenance_mode"] != true || after["modified_by"] != nil ||
		fmt.Sprint(after["matrix_channels"]) != "[]" || after["created_time"] != "2024-01-02T03:04:05.123400Z" || after["site"] != float64(11) {
		t.Fatalf("audit values %v -> %v", before, after)
	}
	for _, field := range []string{"disks", "services", "wmi_detail", "site_id"} {
		if _, ok := after[field]; ok {
			t.Fatalf("audit contains %s", field)
		}
	}
	if f.count("agents_agent", "id=21 AND description='New' AND maintenance_mode AND time_zone='Europe/Berlin' AND modified_by='scoped' AND created_by='scoped' AND hostname='win-host'") != 1 ||
		f.count("agents_agent_matrix_channels", "agent_id=21 AND matrixchannel_id=8") != 1 || f.count("go_mesh_sync", "generation=1") != 1 {
		t.Fatal("edit not stored")
	}
	// Only the M2M changed: the model save audits nothing.
	f.call("PUT", path, "scoped-key", `{"matrix_channels":[]}`, 200)
	if len(f.audits()) != 1 || f.count("agents_agent_matrix_channels", "true") != 0 {
		t.Fatal("matrix-only edit")
	}

	// Policy change re-evaluates the alert template: inner and outer save audits.
	f.call("PUT", path, "scoped-key", `{"policy":5}`, 200)
	entries = f.audits()
	if len(entries) != 3 {
		t.Fatalf("want two policy audits, got %d", len(entries))
	}
	first, second := decodeObject(t, entries[1].AfterValue), decodeObject(t, entries[2].AfterValue)
	secondBefore := decodeObject(t, entries[2].BeforeValue)
	if first["alert_template"] != float64(41) || first["policy"] != float64(5) || first["modified_by"] != "scoped" ||
		secondBefore["alert_template"] != float64(41) || secondBefore["policy"] != nil || second["modified_by"] != "scoped" {
		t.Fatalf("policy audits %v / %v / %v", first, secondBefore, second)
	}
	if f.count("agents_agent", "id=21 AND policy_id=5 AND alert_template_id=41") != 1 {
		t.Fatal("alert template not re-evaluated")
	}
	f.call("PUT", path, "scoped-key", `{"policy":null}`, 200)
	if f.count("agents_agent", "id=21 AND policy_id IS NULL AND alert_template_id IS NULL") != 1 {
		t.Fatal("alert template not cleared")
	}

	// Patch policy and custom fields; a later validation error rolls back everything.
	auditCount := len(f.audits())
	got = f.call("PUT", path, "scoped-key", `{"description":"Rolled back","winupdatepolicy":[{"critical":"bad"}]}`, 400)
	if got != `{"critical":["\"bad\" is not a valid choice."]}` || f.count("agents_agent", "description='Rolled back'") != 0 || len(f.audits()) != auditCount {
		t.Fatal("policy validation not atomic", got)
	}
	f.call("PUT", path, "scoped-key", `{"description":"Rolled back","custom_fields":[{"field":999}]}`, 400)
	if f.count("agents_agent", "description='Rolled back'") != 0 {
		t.Fatal("custom field validation not atomic")
	}
	f.call("PUT", path, "scoped-key", `{"winupdatepolicy":[]}`, 500)
	f.call("PUT", path, "scoped-key", `{"winupdatepolicy":"x"}`, 400)
	f.call("PUT", path, "scoped-key", `{"winupdatepolicy":[{"agent":22}]}`, 403) // Go-only reassignment check
	f.call("PUT", path, "scoped-key", `{"winupdatepolicy":[{"critical":"approve","modified_by":"spoof","id":99}],"custom_fields":[{"field":3,"string_value":"Alice"}]}`, 200)
	entries = f.audits()
	last := entries[len(entries)-1]
	if last.ObjectType != "winupdatepolicy" || last.Message != "scoped modified winupdatepolicy win-host" || decodeObject(t, last.AfterValue)["critical"] != "approve" {
		t.Fatalf("policy audit %+v", last)
	}
	if f.count("winupdate_winupdatepolicy", "agent_id=21 AND critical='approve' AND modified_by='scoped'") != 1 ||
		f.count("agents_agentcustomfield", "agent_id=21 AND field_id=3 AND string_value='Alice' AND multiple_value='{}'") != 1 {
		t.Fatal("policy/custom field not stored")
	}
	f.call("PUT", path, "scoped-key", `{"custom_fields":[{"field":3,"string_value":"Bob"}]}`, 200)
	if f.count("agents_agentcustomfield", "agent_id=21 AND string_value='Bob'") != 1 || f.count("agents_agentcustomfield", "true") != 1 {
		t.Fatal("custom field not updated in place")
	}

	// Tags: trimmed, case-insensitively unique, stored as text[].
	f.call("PUT", path, "scoped-key", `{"tags":"server"}`, 400)
	f.call("PUT", path, "scoped-key", `{"tags":[" Server ","server","O'Brien"]}`, 200)
	if f.count("agents_agent", `id=21 AND tags='{Server,"O''Brien"}'`) != 1 {
		t.Fatal("tags not stored")
	}
	f.call("PUT", path, "scoped-key", `{"tags":[]}`, 200)
	if f.count("agents_agent", "id=21 AND tags='{}'") != 1 {
		t.Fatal("tags not cleared")
	}
	f.call("PUT", path, "scoped-key", `{"portal_power_locked":"maybe"}`, 400)
	f.call("PUT", path, "scoped-key", `{"portal_power_locked":true}`, 200)
	if f.count("agents_agent", "id=21 AND portal_power_locked") != 1 {
		t.Fatal("portal power lock not stored")
	}
}

func TestAgentUninstallPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	path := "/agents/" + writeVisible + "/"
	f.call("DELETE", path, "scoped-key", "", 501) // no agent messaging configured
	url, received := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}
	f.call("DELETE", "/agents/"+writeHidden+"/", "scoped-key", "", 403)
	f.exec("UPDATE accounts_role SET can_uninstall_agents=false")
	f.call("DELETE", path, "scoped-key", "", 403)
	f.exec("UPDATE accounts_role SET can_uninstall_agents=true")

	// PROTECT: an SNMP probe agent is neither uninstalled nor deleted.
	f.exec(`INSERT INTO qdt_snmp_snmpdevice (id, site_id, probe_agent_id, name) VALUES (1, 11, 21, 'switch')`)
	f.call("DELETE", path, "scoped-key", "", 409)
	select {
	case p := <-received:
		t.Fatalf("uninstall published for a protected agent: %v", p)
	case <-time.After(200 * time.Millisecond):
	}
	if f.count("agents_agent", "id=21") != 1 || f.count("logs_auditlog", "true") != 0 {
		t.Fatal("protected delete had side effects")
	}
	f.exec(`DELETE FROM qdt_snmp_snmpdevice`)

	// Dependents covered by Django's collector.
	f.exec(`INSERT INTO agents_note (agent_id, note, entry_time) VALUES (21, 'n', now())`)
	f.exec(`INSERT INTO agents_agenthistory (agent_id, time, type, username, collector_all_output, save_to_agent_note) VALUES (21, now(), 'cmd_run', 'x', false, false)`)
	f.exec(`INSERT INTO checks_check (id, agent_id, check_type) VALUES (71, 21, 'ping')`)
	f.exec(`INSERT INTO alerts_alert (id, agent_id, assigned_check_id) VALUES (81, 21, 71)`)
	f.exec(`INSERT INTO agents_agent_matrix_channels (agent_id, matrixchannel_id) VALUES (21, 8)`)
	if err := f.tx.Create(&accounts.User{ID: 30, Username: "agent-user", AgentID: ptr(int64(21)), IsActive: true}).Error; err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO knox_authtoken (digest, token_key, user_id, created) VALUES ('d', 'k', 30, now())`)

	if got := f.call("DELETE", path, "scoped-key", "", 200); got != `"win-host will now be uninstalled."` {
		t.Fatal(got)
	}
	msg := drain(received, 1, t)[0]
	if msg["subject"] != writeVisible || msg["func"] != "uninstall" || msg["code"] != "foo" {
		t.Fatalf("payload %v", msg)
	}
	for table, where := range map[string]string{"agents_agent": "id=21", "agents_note": "true", "agents_agenthistory": "true", "checks_check": "true",
		"alerts_alert": "true", "agents_agent_matrix_channels": "true", "accounts_user": "id=30", "knox_authtoken": "true", "winupdate_winupdatepolicy": "agent_id=21"} {
		if f.count(table, where) != 0 {
			t.Fatalf("%s not cascaded", table)
		}
	}
	entries := f.audits()
	if len(entries) != 1 || entries[0].Action != "delete" || entries[0].Message != "scoped deleted agent win-host" || string(entries[0].AfterValue) != "" && string(entries[0].AfterValue) != "null" {
		t.Fatalf("audit %+v", entries)
	}
	deleted := decodeObject(t, entries[0].BeforeValue)
	if deleted["id"] != nil || fmt.Sprint(deleted["matrix_channels"]) != "[]" || deleted["agent_id"] != writeVisible {
		t.Fatalf("delete audit %v", deleted)
	}
	if f.count("logs_debuglog", "true") != 0 || f.count("go_mesh_sync", "true") != 0 {
		t.Fatal("uninstall retained MeshCentral side effects")
	}

	// Linux keeps the legacy code field until the old-agent rollout floor moves.
	f.call("DELETE", "/agents/"+writeLinux+"/", "scoped-key", "", 200)
	if msg := drain(received, 1, t)[0]; msg["code"] != linuxAgentScript {
		t.Fatal("linux uninstall code")
	}
	if f.count("go_mesh_sync", "true") != 0 {
		t.Fatal("uninstall queued MeshCentral synchronization")
	}
	f.call("DELETE", "/agents/"+writeLinux+"/", "scoped-key", "", 404)
}

func TestAgentUninstallWithoutMeshNodeSkipsMeshCleanup(t *testing.T) {
	f := newAgentWritesFixture(t)
	url, received := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}
	f.exec("UPDATE agents_agent SET mesh_node_id='' WHERE agent_id=?", writeLinux)
	f.call("DELETE", "/agents/"+writeLinux+"/", "scoped-key", "", 200)
	if msg := drain(received, 1, t)[0]; msg["subject"] != writeLinux || msg["func"] != "uninstall" {
		t.Fatal(msg)
	}
	if f.count("logs_debuglog", "message LIKE '%meshcentral database:%'") != 0 {
		t.Fatal("mesh cleanup attempted")
	}
}

func TestAgentForcedOfflineDeletePostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	if got := f.call("DELETE", "/agents/"+writeLinux+"/?force=true", "scoped-key", "", 200); got != `"lin-host was forcibly removed without contacting the agent."` {
		t.Fatal(got)
	}
	if f.count("agents_agent", "id=23") != 0 || f.count("go_mesh_sync", "true") != 0 {
		t.Fatal("forced removal did not stay local")
	}
	entries := f.audits()
	if len(entries) != 1 || !strings.Contains(string(entries[0].DebugInfo), `"forced_offline_delete": true`) {
		t.Fatalf("forced removal audit missing marker: %+v", entries)
	}
	f.call("DELETE", "/agents/"+writeVisible+"/?force=yes", "scoped-key", "", 400)
}

func TestAgentRouteAliasesPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	notes := "/agents/" + writeVisible + "/notes/"
	f.call("POST", notes, "scoped-key", `{"note":"x"}`, 403)
	f.exec("UPDATE accounts_role SET can_manage_notes=true")
	f.call("POST", notes, "scoped-key", `{"note":"x"}`, 500) // Django: TypeError in GetAddNotes.post
	if f.count("agents_note", "true") != 0 {
		t.Fatal("note written")
	}
	got := f.call("GET", "/agents/"+writeVisible+"/meshcentral/recover/", "scoped-key", "", 200)
	if !strings.Contains(got, `"control":"https://mesh.example.test/?login=`) || !strings.Contains(got, `"hostname":"win-host"`) {
		t.Fatal(got)
	}
	f.exec("UPDATE agents_agent SET mesh_node_id='zz' WHERE agent_id=?", writeVisible)
	got = f.call("GET", "/agents/"+writeVisible+"/meshcentral/recover/", "scoped-key", "", 200)
	if !strings.Contains(got, `"remote_provider":"go_agent"`) || !strings.Contains(got, `"mesh_available":false`) || !strings.Contains(got, `"control":""`) {
		t.Fatal(got)
	}
	f.exec("UPDATE agents_agent SET mesh_node_id=? WHERE agent_id=?", strings.Repeat("15", 48), writeVisible)
	f.exec(`UPDATE agents_agent SET mesh_node_id='',remote_control='{"mode":"mesh_fallback","available":true,"transport":"nats"}'::jsonb WHERE agent_id=?`, writeLinux)
	got = f.call("GET", "/agents/"+writeLinux+"/meshcentral/recover/", "scoped-key", "", 200)
	if !strings.Contains(got, `"remote_provider":"go_agent"`) || !strings.Contains(got, `"control":""`) || !strings.Contains(got, `"hostname":"lin-host"`) || !strings.Contains(got, `"remote_control"`) {
		t.Fatal(got)
	}
	url, received := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}
	got = f.call("POST", "/agents/"+writeLinux+"/meshcentral/", "scoped-key", "", 200)
	if got != `"Restarted agent on lin-host"` {
		t.Fatal(got)
	}
	messages := drain(received, 2, t)
	msg := messages[0]
	payload := msg["payload"].(map[any]any)
	restart := messages[1]["payload"].(map[any]any)
	if msg["subject"] != writeLinux || msg["func"] != "agent_recovery" || payload["action"] != "status" || restart["action"] != "restart" {
		t.Fatalf("mesh recovery payload %v", msg)
	}
	f.s.NATS = nil
	f.call("POST", "/agents/"+writeVisible+"/meshcentral/", "scoped-key", "", 409) // offline native recovery; never Mesh fallback
	f.call("POST", "/agents/"+writeHidden+"/meshcentral/", "scoped-key", "", 403)
}

func ptr[T any](v T) *T { return &v }

func TestRecoverTimeout(t *testing.T) {
	if got := timeoutForRequest("POST", "/agents/"+writeVisible+"/recover/"); got != 65*time.Second {
		t.Fatal(got)
	}
	if got := timeoutForRequest("PUT", "/agents/"+writeVisible+"/recover/"); got != 30*time.Second {
		t.Fatal(got)
	}
}

// reload_nats(): the deleted agent's NATS credentials leave the authorization
// include before the DELETE responds (not by the two-second poll).
func TestAgentUninstallRevokesNATSPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	url, received := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}
	for i, agent := range []struct {
		pk int64
		id string
	}{{21, writeVisible}, {23, writeLinux}} {
		user := int64(30 + i)
		if err := f.tx.Create(&accounts.User{ID: user, Username: agent.id, AgentID: &agent.pk, IsActive: true}).Error; err != nil {
			t.Fatal(err)
		}
		f.exec(`INSERT INTO authtoken_token (key, user_id, created) VALUES (?, ?, now())`, fmt.Sprintf("token-%d", user), user)
	}
	conf := filepath.Join(t.TempDir(), "auth.conf")
	p, err := agentbus.NewProvisioner(conf, "service", "service-password")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := p.Sync(ctx, f.tx); err != nil {
		t.Fatal(err)
	}
	go p.Run(ctx, f.tx, nil)
	f.s.NATSAuth = p
	users := func() string {
		data, err := os.ReadFile(conf)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if u := users(); !strings.Contains(u, `"user":"`+writeVisible+`"`) || !strings.Contains(u, `"user":"`+writeLinux+`"`) {
		t.Fatal("initial include lacks agents")
	}
	f.call("DELETE", "/agents/"+writeVisible+"/", "scoped-key", "", 200)
	drain(received, 1, t)
	if u := users(); strings.Contains(u, writeVisible) || !strings.Contains(u, `"user":"`+writeLinux+`"`) {
		t.Fatal("deleted agent still authorized")
	}
	if f.count("logs_debuglog", "true") != 0 {
		t.Fatal("unexpected debug log")
	}

	// A failed regeneration keeps the previous include and is recorded.
	broken, err := agentbus.NewProvisioner(filepath.Join(t.TempDir(), "missing", "auth.conf"), "service", "service-password")
	if err != nil {
		t.Fatal(err)
	}
	go broken.Run(ctx, f.tx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	f.s.NATSAuth = broken
	f.call("DELETE", "/agents/"+writeLinux+"/", "scoped-key", "", 200)
	drain(received, 1, t)
	if f.count("logs_debuglog", "agent_id IS NULL AND log_level='error' AND log_type='agent_issues' AND message LIKE 'Unable to reload the NATS authorization configuration%'") != 1 {
		t.Fatal("reload failure not recorded")
	}
}
