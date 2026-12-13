package httpapi

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMCPNativeRouteContract(t *testing.T) {
	app := New(nil, nil, Config{AutomationFlowsEnabled: true})
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	legacy := strings.Fields(`list_clients list_alerts list_snmp_devices get_snmp_readings list_agents get_agent ping_agent list_processes list_services list_checks get_event_log list_software list_windows_updates list_pending_actions get_agent_history list_scripts get_script list_automation_policies get_automation_policy get_automation_overview save_automation_policy delete_automation_policy get_automation_item save_automation_item delete_automation_item run_automation_task list_alert_templates get_alert_template save_alert_template delete_alert_template get_alert update_alert run_command run_script run_script_code save_script create_snmp_device update_snmp_device discover_snmp_device scan_snmp_subnet list_snmp_device_presets kill_process control_service run_checks reboot_agent`)
	present := map[string]bool{}
	for _, definition := range catalog {
		present[definition.Name] = true
		t.Run(definition.Name, func(t *testing.T) {
			agent := "agent-visible-abcdefghijklmnop"
			args := map[string]any{
				"profile_id": float64(1), "run_id": float64(1), "restore_id": float64(1), "destination_id": float64(1), "target_agent": agent, "source_agent": agent, "paths": []any{"C:/test"}, "path": "C:/test", "agent": agent, "mode": "server",
				"agent_id": agent, "script_id": float64(1), "policy_id": float64(1), "template_id": float64(1), "item_id": float64(1), "task_id": float64(1), "flow_id": float64(1), "draft_revision": float64(1), "enabled": true,
				"alert_id": float64(1), "device_id": float64(1), "site_id": float64(11), "asset_id": float64(1), "article_id": float64(1), "revision": float64(1), "pid": float64(123), "expected_version": float64(1),
				"ticket_id": float64(1), "plan_id": float64(1), "room_id": "room-1", "wazuh_id": "001", "op": "assign_group", "group": "default", "entry_id": float64(1), "from": "2026-12-01", "to": "2026-12-13", "vmid": float64(100),
				"name": "test", "title": "test", "body": "test", "inventory_number": "test", "ip": "192.0.2.1", "cidr": "192.0.2.0/24", "community": "public", "port": float64(161),
				"kind": "check", "command": "whoami", "code": "whoami", "script_body": "whoami", "shell": "cmd", "action": "start", "service_name": "Spooler", "log_type": "System", "days": float64(1),
				"data": map[string]any{"name": "test", "policy": float64(1), "check_type": "cpuload", "task_type": "scheduled"}, "changes": map[string]any{"notes": "test"},
				"graph": map[string]any{"schema_version": 1, "nodes": []any{}, "edges": []any{}}, "layout": map[string]any{}, "agent_ids": []any{agent}, "node_id": "task", "outcome": "success",
				"media_id": float64(1), "svg": "<svg/>", "upload_id": "1:1", "part_number": float64(1), "data_base64": "AAAA", "segments": []any{map[string]any{"start": 0.0, "end": 1.0}}, "duration": 1.0,
				"filename": "a.mp4", "size": float64(1), "mime": "video/mp4", "position": float64(0),
				"sensor": "disk_usage", "metric": "used_percent", "scope": "global", "threshold_id": float64(1), "probe_id": float64(1), "type": "tcp", "target": "example.com",
				"skill_id": float64(1), "slug": "test-skill", "instructions": "test",
			}
			calls := 0
			call := func(method, path string, query url.Values, body any) (any, error) {
				t.Helper()
				calls++
				req := httptest.NewRequest(method, "http://localhost"+path+"?"+query.Encode(), nil)
				res, err := app.Test(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				// Every native target must exist and enforce authentication before
				// consulting data or carrying out any operation, including writes.
				if res.StatusCode != 401 {
					t.Errorf("%s %s: anonymous status %d, want401", method, path, res.StatusCode)
				}
				if path == "/agents/" {
					return []any{map[string]any{"profile_id": float64(1), "run_id": float64(1), "restore_id": float64(1), "destination_id": float64(1), "target_agent": agent, "source_agent": agent, "paths": []any{"C:/test"}, "path": "C:/test", "agent": agent, "mode": "server",
						"agent_id": agent, "id": float64(21), "site": float64(11)}}, nil
				}
				if path == "/agents/"+agent+"/" {
					return map[string]any{"agent_id": agent, "plat": "windows"}, nil
				}
				if path == "/scripts/" && definition.Name == "install_wazuh_agent" {
					return []any{map[string]any{"id": float64(7), "name": mcpWazuhInstallScripts["windows"]}}, nil
				}
				if (path == "/service_desk/articles/1/" || path == "/service_desk/tickets/1/") && method == "GET" {
					return map[string]any{"record": map[string]any{"site_id": float64(11), "title": "test", "body": `{"type":"doc","content":[]}`, "body_format": "tiptap", "status": "open", "priority": "normal"}}, nil
				}
				if path == "/service_desk/articles/1/media/" {
					status := "ready"
					if definition.Name == "abort_video_upload" {
						status = "uploading"
					}
					return map[string]any{"videos": []any{map[string]any{"id": float64(1), "kind": "video", "status": status}}, "svgs": []any{}}, nil
				}
				if path == "/qdt_inventory/plans/1/" && method == "GET" {
					rooms := []any{}
					if definition.Name == "update_inventory_room" {
						rooms = append(rooms, map[string]any{"id": "room-1"})
					}
					return map[string]any{"rooms": rooms}, nil
				}
				return []any{}, nil
			}
			if _, err := executeMCPTool(definition.Name, args, call); errors.Is(err, mcpBackupLegacyLocked) {
				// Legacy backup profiles are read-only; the controller variant must reach the API.
				args["profile_id"] = "0b6f3c1e-7a51-4c55-9a7e-2f8f8f1d0a11"
				if _, err = executeMCPTool(definition.Name, args, call); err != nil && definition.Name == "start_backup" {
					t.Fatal(err)
				}
				return
			} else if err != nil {
				t.Fatal(err)
			}
			if calls == 0 {
				t.Fatal("tool never reached native API")
			}
			// Mutations have separate collection/create and detail/update paths.
			if definition.Name == "save_automation_policy" || definition.Name == "save_alert_template" || definition.Name == "save_automation_item" || definition.Name == "save_script" {
				for _, key := range []string{"policy_id", "template_id", "item_id", "script_id"} {
					delete(args, key)
				}
				if _, err := executeMCPTool(definition.Name, args, call); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Contains(definition.Name, "automation_item") {
				args["kind"], args["item_id"] = "task", float64(1)
				if _, err := executeMCPTool(definition.Name, args, call); err != nil {
					t.Fatal(err)
				}
				if definition.Name == "get_automation_item" {
					args["status"] = true
					if _, err := executeMCPTool(definition.Name, args, call); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
	for _, name := range legacy {
		if !present[name] {
			t.Errorf("legacy tool %s missing", name)
		}
	}
}
