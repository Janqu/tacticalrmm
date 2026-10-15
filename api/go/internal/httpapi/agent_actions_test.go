package httpapi

import (
	"encoding/json"
	"testing"
)

func TestActionTimeout(t *testing.T) {
	for raw, want := range map[string]int64{`1`: 1, `180`: 180, `"45"`: 45, `" 7 "`: 7} {
		if got, err := actionTimeout(json.RawMessage(raw), 180); err != nil || got != want {
			t.Fatalf("%s: %d %v", raw, got, err)
		}
	}
	for _, raw := range []string{`0`, `181`, `-1`, `1.5`, `true`, `null`, `"x"`, `[]`, ``} {
		if _, err := actionTimeout(json.RawMessage(raw), 180); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
	if got, err := actionTimeout(json.RawMessage(`1800`), 0); err != nil || got != 1800 {
		t.Fatalf("unbounded: %d %v", got, err)
	}
}

func TestParseTestScript(t *testing.T) {
	valid := `{"code":"x","shell":"cmd","args":null,"env_vars":["A=b"],"run_as_user":true,"timeout":"30"}`
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(valid), &input); err != nil {
		t.Fatal(err)
	}
	got, err := parseTestScript(input)
	if err != nil || got.Timeout != 30 || !got.RunAsUser || len(got.Args) != 0 || got.Env[0] != "A=b" {
		t.Fatalf("%+v %v", got, err)
	}
	for key, bad := range map[string]string{"code": `null`, "shell": `1`, "args": `"a"`, "env_vars": `[1]`, "run_as_user": `"no"`, "timeout": `0`} {
		copy := map[string]json.RawMessage{}
		for k, v := range input {
			copy[k] = v
		}
		copy[key] = json.RawMessage(bad)
		if _, err := parseTestScript(copy); err == nil {
			t.Fatalf("%s=%s accepted", key, bad)
		}
	}
	delete(input, "args")
	if _, err := parseTestScript(input); err == nil {
		t.Fatal("missing args accepted")
	}
}
