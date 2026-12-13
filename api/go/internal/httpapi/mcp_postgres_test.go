package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

func TestMCPRealRoleScopeAndRevocationPostgres(t *testing.T) {
	t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", "update_backup_profile,archive_backup_profile,run_command")
	tx := healthReportTestDB(t)
	visible, hidden := "agent-visible-abcdefghijklmnop", "agent-hidden-abcdefghijklmnop"
	if err := tx.Exec("UPDATE agents_agent SET agent_id=? WHERE id=21", visible).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("UPDATE agents_agent SET agent_id=? WHERE id=22", hidden).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.AutoMigrate(&accounts.User{}, &accounts.Role{}, &accounts.APIKey{}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`ALTER TABLE agents_agent ADD COLUMN maintenance_mode bool DEFAULT false`,
		`CREATE TABLE core_customfield (id bigint,type text)`,
		`CREATE TABLE clients_clientcustomfield (id bigint,field_id bigint,client_id bigint,multiple_value text[],bool_value bool,string_value text)`,
		`CREATE TABLE clients_sitecustomfield (id bigint,field_id bigint,site_id bigint,multiple_value text[],bool_value bool,string_value text)`,
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	roleID := int64(7)
	user := accounts.User{ID: 9, Username: "mcp-scoped", IsActive: true, RoleID: &roleID, BlockDashboardLogin: true}
	role := accounts.Role{ID: roleID, CanListClients: true, CanUseMCP: true, CanWriteMCP: true, CanMCPRunCommands: true, CanMCPRunScripts: true}
	key := accounts.APIKey{ID: 1, Key: accounts.HashAPIKey("mcp-scoped-key"), UserID: user.ID}
	for _, fixture := range []any{&user, &role, &key} {
		if err := tx.Create(fixture).Error; err != nil {
			t.Fatal(err)
		}
	}
	app := New(tx, nil, Config{AgentAPIURL: "https://api.example.test", Origins: []string{"https://rmm.example.test"}})
	direct := httptest.NewRequest("GET", "https://api.example.test/clients/", nil)
	direct.Header.Set("X-API-KEY", "mcp-scoped-key")
	directRes, directErr := app.Test(direct)
	if directErr != nil {
		t.Fatal(directErr)
	}
	directBody, _ := io.ReadAll(directRes.Body)
	directRes.Body.Close()
	if directRes.StatusCode != 200 || !bytes.Contains(directBody, []byte("Visible")) {
		t.Fatalf("fixture: %d %s", directRes.StatusCode, directBody)
	}
	rpc := func(method string, params any, wantStatus int) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req := httptest.NewRequest("POST", "https://api.example.test/mcp", bytes.NewReader(body))
		req.Header.Set("X-API-KEY", "mcp-scoped-key")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != wantStatus {
			t.Fatalf("status %d want %d: %s", res.StatusCode, wantStatus, raw)
		}
		return string(raw)
	}
	call := func(name string, args map[string]any) string {
		return rpc("tools/call", map[string]any{"name": name, "arguments": args}, 200)
	}
	if err := tx.Model(&role).Update("can_use_mcp", false).Error; err != nil {
		t.Fatal(err)
	}
	rpc("tools/list", map[string]any{}, 403)
	if err := tx.Model(&role).Update("can_use_mcp", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Model(&role).Update("can_write_mcp", false).Error; err != nil {
		t.Fatal(err)
	}
	if result := call("archive_backup_profile", map[string]any{"profile_id": "1"}); !strings.Contains(result, "MCP access denied") {
		t.Fatalf("MCP write denial: %s", result)
	}
	if err := tx.Model(&role).Update("can_write_mcp", true).Error; err != nil {
		t.Fatal(err)
	}
	listed := call("list_clients", map[string]any{})
	if !strings.Contains(listed, "Visible") || strings.Contains(listed, "Hidden") || strings.Contains(listed, "Empty") || strings.Contains(listed, `"isError":true`) {
		t.Fatalf("site scope failed: %s", listed)
	}
	for _, name := range []string{"012_backup.sql", "013_backup_chunk_limit.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql", "016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql", "019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(string(raw)).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Exec(`INSERT INTO qdt_backup_profile(id,agent_id,name,repo_id,site_id,source_agent,source_hostname) VALUES
	 (1,21,'Visible backup','00000000-0000-0000-0000-000000000001',11,?,'Visible'),
	 (2,22,'Hidden backup','00000000-0000-0000-0000-000000000002',12,?,'Hidden')`, visible, hidden).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Model(&role).Update("can_list_sites", true).Error; err != nil {
		t.Fatal(err)
	}
	if result := call("list_backup_profiles", map[string]any{}); !strings.Contains(result, "Visible backup") || strings.Contains(result, "Hidden backup") || strings.Contains(result, `"isError":true`) {
		t.Fatalf("backup scope: %s", result)
	}
	if result := call("archive_backup_profile", map[string]any{"profile_id": "1"}); !strings.Contains(result, "403") {
		t.Fatalf("read-only mutation: %s", result)
	}
	if err := tx.Model(&role).Update("can_manage_sites", true).Error; err != nil {
		t.Fatal(err)
	}
	if result := call("archive_backup_profile", map[string]any{"profile_id": "2"}); !strings.Contains(result, "404") {
		t.Fatalf("cross-site mutation: %s", result)
	}
	if result := call("update_backup_profile", map[string]any{"profile_id": "1", "expected_version": 99, "enabled": false}); !strings.Contains(result, "409") {
		t.Fatalf("lost-update protection: %s", result)
	}
	if result := call("archive_backup_profile", map[string]any{"profile_id": "1"}); strings.Contains(result, `"isError":true`) {
		t.Fatalf("authorized archive: %s", result)
	}
	var archived bool
	if err := tx.Raw("SELECT archived_at IS NOT NULL AND NOT enabled FROM qdt_backup_profile WHERE id=1").Scan(&archived).Error; err != nil || !archived {
		t.Fatalf("archive not persisted: %v", err)
	}
	command := map[string]any{"agent_id": visible, "command": "whoami", "shell": "cmd"}
	assertDenied := func(want string) {
		t.Helper()
		result := call("run_command", command)
		if !strings.Contains(result, `"isError":true`) || !strings.Contains(result, want) {
			t.Fatalf("permission result: %s", result)
		}
	}
	assertDenied("403")
	if err := tx.Model(&role).Update("can_send_cmd", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Model(&role).Update("can_mcp_run_commands", false).Error; err != nil {
		t.Fatal(err)
	}
	assertDenied("MCP access denied")
	if err := tx.Model(&role).Update("can_mcp_run_commands", true).Error; err != nil {
		t.Fatal(err)
	}
	// Visible agent reaches the unconfigured messaging boundary; hidden one cannot.
	assertDenied("501")
	command["agent_id"] = hidden
	assertDenied("403")
	if err := tx.Model(&role).Update("can_list_clients", false).Error; err != nil {
		t.Fatal(err)
	}
	if result := call("list_clients", map[string]any{}); !strings.Contains(result, "403") {
		t.Fatalf("permission revocation ignored: %s", result)
	}
	for _, tc := range []struct {
		column       string
		value, reset any
		status       int
	}{
		{"is_active", false, true, 401}, {"is_installer_user", true, false, 403}, {"agent_id", int64(21), nil, 403},
	} {
		if err := tx.Model(&user).Update(tc.column, tc.value).Error; err != nil {
			t.Fatal(err)
		}
		rpc("tools/list", map[string]any{}, tc.status)
		if err := tx.Model(&user).Update(tc.column, tc.reset).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Model(&key).Update("expiration", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	rpc("tools/list", map[string]any{}, 401)
	if err := tx.Delete(&key).Error; err != nil {
		t.Fatal(err)
	}
	rpc("prompts/list", map[string]any{}, 401)
}
