package httpapi

import (
	"encoding/json"
	"testing"
)

func TestBackupHookValidation(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `{"pre":{"script_id":1,"timeout":0}}`, `{"post":{"script_id":1,"timeout":181}}`, `{"pre":{"script_id":-1,"timeout":90}}`, `{"pre":{"script_id":1,"timeout":90,"code":"ignored?"}}`, `{"pre_failure":"ignore"}`, `{"post_when":"never"}`} {
		if _, err := parseBackupHooks(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{}`, `{"pre":{"script_id":1,"timeout":90},"post":{"script_id":2,"timeout":180},"pre_failure":"continue","post_when":"always"}`} {
		if _, err := parseBackupHooks(json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if backupHasHooks(json.RawMessage(`{}`)) || !backupHasHooks(json.RawMessage(`{"pre":{"script_id":1,"timeout":90}}`)) {
		t.Fatal("incorrect capability requirement")
	}
	for _, raw := range []string{`null`, `[{"phase":"bad","script_id":1,"status":"success"}]`, `[{"phase":"pre","script_id":1,"status":"success"},{"phase":"pre","script_id":1,"status":"success"}]`} {
		if _, err := backupHookResults(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted result %s", raw)
		}
	}
	result, err := backupHookResults(json.RawMessage(`[{"phase":"post","script_id":1,"status":"failed","exit_code":-1,"stdout":"secret"}]`))
	if err != nil || string(result) != `[{"phase":"post","script_id":1,"name":"","status":"failed","exit_code":-1}]` {
		t.Fatalf("unsafe results: %s %v", result, err)
	}
}
