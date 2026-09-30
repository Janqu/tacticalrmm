package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBackupVSSValidation(t *testing.T) {
	for _, mode := range []string{`"auto"`, `null`, `true`, `"required\n"`} {
		if _, problems := backupProfileValues(map[string]json.RawMessage{"vss_mode": json.RawMessage(mode)}, false); len(problems) == 0 {
			t.Fatal("accepted", mode)
		}
	}
	values, problems := backupProfileValues(map[string]json.RawMessage{"vss_mode": json.RawMessage(`"required"`)}, false)
	if len(problems) != 0 || values["vss_mode"] != "required" {
		t.Fatal(values, problems)
	}
	if err := (&Server{}).backupRequireVSS(context.Background(), "agent", "required"); err == nil {
		t.Fatal("old/offline agent accepted")
	}
	raw := json.RawMessage(`{"mode":"required","status":"released","created_at":"2026-09-30T12:00:00Z","volumes":[{"volume":"C:\\","id":"00000000-0000-0000-0000-000000000001","device":"internal device path"}]}`)
	normalized, err := backupVSSResults(raw)
	if err != nil || strings.Contains(string(normalized), "device") {
		t.Fatal(string(normalized), err)
	}
	if _, err := backupVSSResults(json.RawMessage(`{"mode":"required","status":"released"}`)); err == nil {
		t.Fatal("accepted missing snapshot")
	}
}
