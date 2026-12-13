package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

func TestMCPRolePermissions(t *testing.T) {
	agentID := int64(1)
	for _, tc := range []struct {
		name        string
		p           *accounts.Principal
		read, write bool
	}{
		{"missing principal", nil, false, false},
		{"missing role", &accounts.Principal{}, false, false},
		{"normal API permissions do not grant MCP", &accounts.Principal{Role: &accounts.Role{CanListAgents: true, CanSendCmd: true}}, false, false},
		{"read only", &accounts.Principal{Role: &accounts.Role{CanUseMCP: true}}, true, false},
		{"write requires access", &accounts.Principal{Role: &accounts.Role{CanWriteMCP: true}}, false, false},
		{"read and write", &accounts.Principal{Role: &accounts.Role{CanUseMCP: true, CanWriteMCP: true}}, true, true},
		{"superuser", &accounts.Principal{User: accounts.User{IsSuperuser: true}}, true, true},
		{"super role", &accounts.Principal{Role: &accounts.Role{IsSuperuser: true}}, true, true},
		{"installer never allowed", &accounts.Principal{User: accounts.User{IsSuperuser: true, IsInstallerUser: true}}, false, false},
		{"agent never allowed", &accounts.Principal{User: accounts.User{IsSuperuser: true, AgentID: &agentID}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcpRoleAllows(tc.p, true); got != tc.read {
				t.Fatalf("read=%v want %v", got, tc.read)
			}
			if got := mcpRoleAllows(tc.p, false); got != tc.write {
				t.Fatalf("write=%v want %v", got, tc.write)
			}
		})
	}
}

func TestMCPAuthorizesEveryToolBeforeDispatch(t *testing.T) {
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	api := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("denied tool reached API") })
	calls := 0
	var gotReadOnly bool
	var gotTool string
	handler := newMCPHandler(api, func(_ context.Context, key, tool string, readOnly bool) error {
		calls++
		if key != "scoped-key" {
			t.Fatal("wrong credential")
		}
		gotReadOnly = readOnly
		gotTool = tool
		return fmt.Errorf("role denied")
	})
	for _, def := range catalog {
		before := calls
		result := mcpPolicyCall(t, handler, def.Name, map[string]any{"allow_write": true, "can_use_mcp": true, "can_write_mcp": true})
		if calls != before+1 || gotReadOnly != def.ReadOnly || gotTool != def.Name || !strings.Contains(result, "role denied") {
			t.Fatalf("authorization missing for %s: %s", def.Name, result)
		}
	}
	result := mcpPolicyCall(t, newMCPHandler(api, nil), "list_clients", map[string]any{})
	if !strings.Contains(result, "authorization is not configured") {
		t.Fatal(result)
	}
}

func TestMCPExecutionPermissions(t *testing.T) {
	for _, tc := range []struct {
		name              string
		commands, scripts bool
	}{
		{"run_command", true, false}, {"run_script", false, true}, {"run_script_code", false, true},
		{"save_script", false, true}, {"discover_snmp_device", false, true}, {"scan_snmp_subnet", false, true},
		{"create_backup_profile", false, true}, {"add_backup_plan_member", false, true}, {"remove_backup_plan_member", false, true}, {"update_backup_profile", false, true}, {"start_backup", false, true},
		{"save_automation_policy", true, true}, {"save_automation_item", true, true}, {"save_alert_template", true, true},
		{"run_automation_task", true, true}, {"run_checks", true, true}, {"update_inventory_asset", false, false},
		{"install_wazuh_agent", false, true}, {"remove_backup_plan_member", false, true}, {"schedule_flow_run", true, true},
		{"create_flow", true, true}, {"publish_flow", true, true}, {"set_flow_enabled", true, true},
		{"delete_flow_draft", true, true}, {"run_flow", true, true}, {"pause_flow_run", true, true}, {"continue_flow_run", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, commands := range []bool{false, true} {
				for _, scripts := range []bool{false, true} {
					p := &accounts.Principal{Role: &accounts.Role{CanUseMCP: true, CanWriteMCP: true, CanMCPRunCommands: commands, CanMCPRunScripts: scripts}}
					want := (!tc.commands || commands) && (!tc.scripts || scripts)
					if got := mcpExecutionAllowed(p, tc.name, false); got != want {
						t.Fatalf("commands=%v scripts=%v got %v want %v", commands, scripts, got, want)
					}
				}
			}
		})
	}
}

// Every write tool of the registry needs an explicit gate; unknown ones fail closed.
func TestMCPEveryWriteToolHasExplicitGate(t *testing.T) {
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, def := range catalog {
		names[def.Name] = true
		if def.ReadOnly {
			continue
		}
		if mcpWriteGates[def.Name] == nil {
			t.Errorf("write tool %s has no gate in mcpWriteGates", def.Name)
		}
	}
	for name := range mcpWriteGates {
		if !names[name] {
			t.Errorf("gate for unknown tool %s", name)
		}
	}
	all := &accounts.Principal{User: accounts.User{IsSuperuser: true}}
	if mcpExecutionAllowed(all, "made_up_write_tool", false) {
		t.Fatal("unknown write tool allowed")
	}
	limited := &accounts.Principal{Role: &accounts.Role{CanUseMCP: true, CanWriteMCP: true, CanUseMesh: true, CanRemoteInput: new(bool), CanRemoteClipboard: new(bool)}}
	for tool, want := range map[string]bool{"remote_open": true, "remote_action": false, "remote_ui_action": false,
		"remote_clipboard_set": false, "restore_backup": false, "create_ticket": true} {
		if got := mcpExecutionAllowed(limited, tool, false); got != want {
			t.Errorf("%s: got %v want %v", tool, got, want)
		}
	}
}

func TestMCPWriteUserAllowlist(t *testing.T) {
	for _, tc := range []struct {
		value string
		id    int64
		want  bool
	}{
		{"", 29, true}, {"29", 29, true}, {" 29 , 42 ", 29, true}, {"29", 42, false},
		{"*", 29, false}, {"029", 29, false}, {"29x", 29, false}, {",", 29, false},
	} {
		t.Setenv("QDT_MCP_WRITE_USER_IDS", tc.value)
		if got := mcpWriteUserAllowed(tc.id); got != tc.want {
			t.Fatalf("%q id=%d got=%v", tc.value, tc.id, got)
		}
	}
}
