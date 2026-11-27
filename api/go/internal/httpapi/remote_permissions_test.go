package httpapi

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

func TestRemotePermissionMigrationPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, query := range []string{
		`ALTER TABLE accounts_role DROP COLUMN IF EXISTS can_remote_input, DROP COLUMN IF EXISTS can_remote_clipboard`,
		`INSERT INTO accounts_role(id,name,can_use_mesh) VALUES(77,'remote legacy',true)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	var legacy accounts.Role
	if err := db.First(&legacy, 77).Error; err != nil || !legacy.Allows("can_remote_input") || !legacy.Allows("can_remote_clipboard") {
		t.Fatal("legacy missing columns denied", err, legacy)
	}
	migration, err := os.ReadFile("../../migrations/048_remote_permissions.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	role, _, _, err := validateRole(db, map[string]json.RawMessage{"name": json.RawMessage(`"remote legacy"`), "can_remote_input": json.RawMessage(`false`), "can_remote_clipboard": json.RawMessage(`false`)}, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&accounts.Role{}).Where("id = ?", 77).Select("can_remote_input", "can_remote_clipboard").Updates(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	var restricted accounts.Role
	if err = db.First(&restricted, 77).Error; err != nil || restricted.Allows("can_remote_input") || restricted.Allows("can_remote_clipboard") {
		t.Fatal("repeat migration reset restrictions", err, restricted)
	}
}

func TestRemoteGranularPermissions(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		role                       accounts.Role
		input, clipboard, vnc, rdp bool
	}{
		{accounts.Role{}, false, false, false, false},
		{accounts.Role{CanUseMesh: true}, true, true, true, true},
		{accounts.Role{CanUseMesh: true, CanRemoteInput: &no}, false, true, false, false},
		{accounts.Role{CanUseMesh: true, CanRemoteClipboard: &no}, true, false, false, true},
		{accounts.Role{CanRemoteInput: &yes, CanRemoteClipboard: &yes}, false, false, false, false},
		{accounts.Role{IsSuperuser: true, CanRemoteInput: &no, CanRemoteClipboard: &no}, true, true, true, true},
	} {
		p := &accounts.Principal{Role: &tc.role}
		if p.Can("can_remote_input") != tc.input || p.Can("can_remote_clipboard") != tc.clipboard || remoteProxyPermissions(p, "vnc") != tc.vnc || remoteProxyPermissions(p, "rdp") != tc.rdp {
			t.Fatalf("role mismatch: %+v", tc)
		}
	}
}

func TestRemoteReleaseInputException(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"type":"release"}`, true},
		{`{"type":"key","key":"A"}`, false},
		{`{"type":"release","type":"key"}`, false},
		{`null`, false},
		{`[]`, false},
	} {
		if got := remoteReleaseInput(json.RawMessage(tc.raw)); got != tc.want {
			t.Fatal(tc.raw, got)
		}
	}
}

func TestRemoteRoleFlagValidation(t *testing.T) {
	for _, key := range []string{"can_remote_input", "can_remote_clipboard"} {
		role, _, _, _ := validateRole(nil, map[string]json.RawMessage{key: json.RawMessage("false")}, accounts.Role{})
		if key == "can_remote_input" && (role.CanRemoteInput == nil || *role.CanRemoteInput) || key == "can_remote_clipboard" && (role.CanRemoteClipboard == nil || *role.CanRemoteClipboard) {
			t.Fatal(role)
		}
		_, _, _, err := validateRole(nil, map[string]json.RawMessage{key: json.RawMessage("null")}, accounts.Role{})
		if validation, ok := err.(validationError); !ok || len(validation[key]) == 0 {
			t.Fatalf("null accepted: %v", err)
		}
	}
}

func TestRemoteDeniedActionsNeverReachAgent(t *testing.T) {
	for _, action := range []string{"input", "shortcut", "clipboard"} {
		t.Run(action, func(t *testing.T) {
			broker := fakeBroker(t)
			agent := newFakeAgent(t, broker)
			s := testServer(broker)
			audits := make(chan map[string]any, 1)
			url, done := serveWS(t, func(w *wsConn) {
				s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "denied-test", authorize: func(string) bool { return false }, recordAction: func(_ context.Context, name string, metadata map[string]any) error {
					if name == "action_denied" {
						audits <- metadata
					}
					return nil
				}})
			})
			ws := dialWS(t, url)
			sendJSON(t, ws, map[string]any{"action": action, "text": "secret clipboard", "event": map[string]any{"type": "key", "key": "secret"}})
			if frame := recvJSON(t, ws); frame["code"] != "permission_denied" {
				t.Fatal(frame)
			}
			if call := agent.next(); call["func"] != "remote_session_stop" {
				t.Fatalf("denied action dispatched: %v", call)
			}
			waitDone(t, done)
			select {
			case metadata := <-audits:
				if len(metadata) != 1 || metadata["action"] != action {
					t.Fatal(metadata)
				}
			default:
				t.Fatal("denial not audited")
			}
		})
	}
}
