package accounts

import (
	"reflect"
	"testing"
)

// Every permission column must be reachable through Allows, otherwise the
// subset and privilege checks would silently ignore it.
func TestEveryPermissionColumnIsAllowed(t *testing.T) {
	names := PermissionNames()
	if len(names) < 80 {
		t.Fatalf("only %d permissions found", len(names))
	}
	for _, name := range names {
		var role Role
		v := reflect.ValueOf(&role).Elem()
		for i := 0; i < v.NumField(); i++ {
			if reflect.TypeOf(role).Field(i).Tag.Get("json") != name {
				continue
			}
			yes := true
			switch f := v.Field(i); f.Kind() {
			case reflect.Bool:
				f.SetBool(true)
			case reflect.Pointer:
				f.Set(reflect.ValueOf(&yes))
			}
		}
		role.CanUseMesh = true // remote input/clipboard depend on it
		if !role.Allows(name) {
			t.Errorf("Allows(%q) ignores its column", name)
		}
	}
}

func TestWithinPermissionsAndPrivileged(t *testing.T) {
	manager := &Role{CanManageAccounts: true, CanListAgents: true}
	if _, ok := (&Role{CanListAgents: true}).WithinPermissions(manager); !ok {
		t.Fatal("subset refused")
	}
	if name, ok := (&Role{CanRunScripts: true}).WithinPermissions(manager); ok || name != "can_run_scripts" {
		t.Fatalf("superset accepted: %q", name)
	}
	if _, ok := (&Role{IsSuperuser: true}).WithinPermissions(manager); ok {
		t.Fatal("superuser role within manager")
	}
	if (&Role{CanListAgents: true, CanViewAuditlogs: true, CanUseMCP: true}).Privileged() {
		t.Fatal("read-only role privileged")
	}
	for _, r := range []Role{{CanRunScripts: true}, {CanViewGlobalKeystore: true}, {CanRunServerScripts: true}, {CanMCPRunCommands: true}, {CanUseTerminal: true}} {
		if !r.Privileged() {
			t.Errorf("%+v not privileged", r)
		}
	}
}
