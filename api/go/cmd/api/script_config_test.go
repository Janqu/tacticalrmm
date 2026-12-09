package main

import (
	"os"
	"testing"
)

func TestBackgroundWorkersEnabled(t *testing.T) {
	for _, tc := range []struct {
		value       string
		want, fails bool
	}{{"", true, false}, {"true", true, false}, {"false", false, false}, {"invalid", false, true}} {
		t.Setenv("QDT_BACKGROUND_WORKERS_ENABLED", tc.value)
		if got, err := backgroundWorkersEnabled(); got != tc.want || (err != nil) != tc.fails {
			t.Fatalf("%q: %v %v", tc.value, got, err)
		}
	}
}

func TestScriptRuntimeConfig(t *testing.T) {
	// An explicit empty Deno policy must not regain the permissive default.
	t.Setenv("DENO_DEFAULT_PERMISSIONS", "")
	t.Setenv("NUSHELL_ENABLE_CONFIG", "true")
	config, err := scriptRuntimeConfig()
	if err != nil || !config.NushellEnableConfig || config.DenoDefaultPermissions == nil || *config.DenoDefaultPermissions != "" {
		t.Fatal("explicit runtime settings were not preserved")
	}
	t.Setenv("NUSHELL_ENABLE_CONFIG", "invalid")
	if _, err := scriptRuntimeConfig(); err == nil {
		t.Fatal("accepted invalid Nushell configuration")
	}
	if err := os.Unsetenv("NUSHELL_ENABLE_CONFIG"); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv("DENO_DEFAULT_PERMISSIONS"); err != nil {
		t.Fatal(err)
	}
	config, err = scriptRuntimeConfig()
	if err != nil || config.NushellEnableConfig || config.DenoDefaultPermissions != nil {
		t.Fatal("missing settings did not retain defaults")
	}
}

func TestServerScriptsDisabledByDefault(t *testing.T) {
	for _, tc := range []struct {
		disable, hosted string
		want, fails     bool
	}{{"", "", true, false}, {"false", "", false, false}, {"true", "", true, false}, {"false", "true", true, false}, {"nope", "", true, true}} {
		t.Setenv("TRMM_DISABLE_SERVER_SCRIPTS", tc.disable)
		t.Setenv("HOSTED", tc.hosted)
		t.Setenv("DEMO", "")
		if got, err := serverScriptsDisabled(); got != tc.want || (err != nil) != tc.fails {
			t.Fatalf("%+v: %v %v", tc, got, err)
		}
	}
}

func TestAPIWorkers(t *testing.T) {
	all, err := apiWorkers(" ")
	if err != nil || !all("service-desk-mail") || !all("task-dispatch") {
		t.Fatal("unset must keep every worker")
	}
	some, err := apiWorkers("task-dispatch, matrix,email,")
	if err != nil || !some("task-dispatch") || !some("matrix") || !some("email") || some("service-desk-mail") || some("attachment-scanner") {
		t.Fatal("only listed workers may start")
	}
	if _, err := apiWorkers("task-dispatch,mail"); err == nil {
		t.Fatal("unknown worker accepted")
	}
}
