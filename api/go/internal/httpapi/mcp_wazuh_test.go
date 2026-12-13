package httpapi

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

// install_wazuh_agent must pick the platform script, pass keystore templates
// (never a literal secret) and refuse delete through run_wazuh_command.
func TestMCPWazuhInstallAndDelete(t *testing.T) {
	for plat, wantArgs := range map[string][]string{"windows": {"-Group", "web"}, "darwin": {"web"}} {
		var sent map[string]any
		call := func(method, path string, _ url.Values, body any) (any, error) {
			switch path {
			case "/agents/a1/":
				return map[string]any{"plat": plat}, nil
			case "/scripts/":
				return []any{map[string]any{"id": float64(3), "name": "other"}, map[string]any{"id": float64(9), "name": mcpWazuhInstallScripts[plat]}}, nil
			}
			sent = body.(map[string]any)
			return map[string]any{"retcode": 0}, nil
		}
		if _, err := executeMCPTool("install_wazuh_agent", map[string]any{"agent_id": "a1", "group": "web"}, call); err != nil {
			t.Fatal(plat, err)
		}
		env := strings.Join(sent["env_vars"].([]string), " ")
		if sent["script"] != float64(9) || !slices.Equal(sent["args"].([]string), wantArgs) || !strings.Contains(env, "{{global.wazuh_registration_password}}") {
			t.Fatalf("%s: unexpected run request %v", plat, sent)
		}
	}
	duplicate := func(method, path string, query url.Values, _ any) (any, error) {
		switch path {
		case "/agents/a1/":
			return map[string]any{"plat": "linux"}, nil
		case "/scripts/":
			if query.Get("showHiddenScripts") != "true" {
				t.Fatal("hidden duplicates must be listed")
			}
			name := mcpWazuhInstallScripts["linux"]
			return []any{map[string]any{"id": float64(4), "name": name}, map[string]any{"id": float64(5), "name": name}}, nil
		}
		t.Fatal("ambiguous script must not run")
		return nil, nil
	}
	if _, err := executeMCPTool("install_wazuh_agent", map[string]any{"agent_id": "a1"}, duplicate); err == nil || !strings.Contains(err.Error(), "not unique") {
		t.Fatalf("duplicate script name accepted: %v", err)
	}
	if _, err := executeMCPTool("run_wazuh_command", map[string]any{"wazuh_id": "001", "op": "delete"}, func(string, string, url.Values, any) (any, error) {
		t.Fatal("delete must not reach the API")
		return nil, nil
	}); err == nil {
		t.Fatal("delete must be refused")
	}
}
