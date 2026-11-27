package httpapi

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
)

func TestRemoteDesktopServerScope(t *testing.T) {
	app := NewRemoteDesktop(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	for _, path := range []string{"/core/settings/", "/agents/", "/api/v3/newagent/", "/service_desk/settings/", "/agents/test/reboot/"} {
		response, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil || response.StatusCode != 404 {
			t.Fatalf("unexpected route %s: %v %v", path, response, err)
		}
		response.Body.Close()
	}
	for method, path := range map[string]string{"POST": "/agents/test/remote-control/session/", "GET": "/agents/test/remote-control/preflight/"} {
		response, err := app.Test(httptest.NewRequest(method, path, nil))
		if err != nil || response.StatusCode != 401 {
			t.Fatalf("route lacks authentication: %s %s: %v %v", method, path, response, err)
		}
		response.Body.Close()
	}
}

func TestRemoteWindowsToolProtocol(t *testing.T) {
	for _, name := range []string{
		"windows_task_manager", "windows_control_panel", "windows_registry_editor", "windows_device_manager",
		"windows_event_viewer", "windows_services", "windows_computer_management", "windows_disk_management",
		"windows_system_information", "windows_system_properties", "windows_network_connections",
		"windows_programs_features", "windows_settings", "windows_file_explorer", "windows_resource_monitor",
	} {
		if !remoteShortcutAllowed(name) {
			t.Fatalf("tool rejected: %s", name)
		}
	}
	for _, name := range []string{"windows_unknown", "windows_task_manager;cmd", "taskmgr.exe", "powershell"} {
		if remoteShortcutAllowed(name) {
			t.Fatalf("arbitrary command accepted: %s", name)
		}
	}
	for _, value := range []any{false, "true", 1, nil, true} {
		frame, ok := validRemoteAgentFrame(map[string]any{"action": "ready", "windows_tools": value})
		if !ok {
			t.Fatal("ready rejected")
		}
		_, advertised := frame["windows_tools"]
		if advertised != (value == true) {
			t.Fatalf("invalid capability: %#v", value)
		}
	}
	for _, action := range []string{"status", "error"} {
		input := map[string]any{"action": action, "state": "windows_tool_requested", "code": "windows_tool_unavailable", "message": "requested", "request_id": "00000000-0000-4000-8000-000000000001"}
		frame, ok := validRemoteAgentFrame(input)
		if !ok || frame["request_id"] != input["request_id"] {
			t.Fatal("request correlation lost")
		}
		for _, invalid := range []any{true, "arbitrary command", nil} {
			input["request_id"] = invalid
			if _, ok := validRemoteAgentFrame(input); ok {
				t.Fatalf("invalid request ID accepted: %#v", invalid)
			}
		}
	}
}
