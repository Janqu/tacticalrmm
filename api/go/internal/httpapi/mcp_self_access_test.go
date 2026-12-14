package httpapi

import (
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

func TestMCPSelfAccess(t *testing.T) {
	role := func(r accounts.Role) *accounts.Principal {
		return &accounts.Principal{User: accounts.User{ID: 5}, Role: &r}
	}
	reader := role(accounts.Role{CanUseMCP: true})
	full := role(accounts.Role{CanUseMCP: true, CanWriteMCP: true, CanMCPRunCommands: true, CanMCPRunScripts: true})
	for name, tc := range map[string]struct {
		p                       *accounts.Principal
		phone, owner            bool
		tools                   int
		use, write, cmds, scrip bool
	}{
		"none":            {p: role(accounts.Role{}), tools: 3},
		"reader":          {p: reader, tools: 3, use: true},
		"full":            {p: full, tools: 3, use: true, write: true, cmds: true, scrip: true},
		"no write tools":  {p: full, tools: 0, use: true},
		"phone not owner": {p: full, phone: true, tools: 3},
		"phone owner":     {p: full, phone: true, owner: true, tools: 3, use: true, write: true, cmds: true, scrip: true},
	} {
		got := mcpSelfAccess(tc.p, tc.phone, tc.owner, tc.tools)
		if got["use"] != tc.use || got["write"] != tc.write || got["run_commands"] != tc.cmds || got["run_scripts"] != tc.scrip {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	t.Setenv("QDT_MCP_WRITE_USER_IDS", "9")
	if got := mcpSelfAccess(full, false, false, 3); got["write"] != false || got["use"] != true {
		t.Fatalf("write allowlist: %+v", got)
	}
}
