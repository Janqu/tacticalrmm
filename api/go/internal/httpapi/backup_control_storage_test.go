package httpapi

import (
	"encoding/json"
	"testing"
)

func TestBackupControlKeyStorageTargets(t *testing.T) {
	const repo = "00000000-0000-0000-0000-000000000001"
	for _, tc := range []struct {
		mode, path    string
		online, valid bool
	}{
		{"", "", true, true}, {"online", "", true, true},
		{"local", "/mnt/nas", false, true}, {"local", `D:\Backup`, false, true}, {"local", `\\nas\backup`, false, true},
		{"local_then_online", "/mnt/nas", true, true},
		{"local", "relative", false, false}, {"local", "", false, false}, {"local", `C:relative`, false, false}, {"local", `\\nas`, false, false},
		{"local", "/mnt/\x00bad", false, false}, {"online", "/mnt/nas", false, false}, {"", "/mnt/nas", false, false}, {"bogus", "/mnt/nas", false, false},
	} {
		t.Run(tc.mode+tc.path, func(t *testing.T) {
			profile := backupControlProfile{RepoID: repo, StorageMode: tc.mode, DestinationPath: tc.path}
			payload, online, err := backupControlKeyPayload(profile, "setup", "private-password")
			if (err == nil) != tc.valid {
				t.Fatalf("valid %v error %v", tc.valid, err)
			}
			if err != nil {
				return
			}
			if online != tc.online || payload["key_package_path"] != tc.path || payload["operation"] != "setup" || payload["password"] != "private-password" {
				t.Fatalf("wrong target: %#v online %v", payload, online)
			}
			if payload["key_package_token"] != "" || payload["key_package_url"] != "" {
				t.Fatal("unscoped credential created")
			}
		})
	}
}

func TestBackupControlStorageSnapshotPreserved(t *testing.T) {
	raw := []byte(`{"id":1,"agent_id":"agent-a","status":"local_complete","profile_snapshot":{"storage_mode":"local","destination_path":"/mnt/nas","agent_id":"agent-a"}}`)
	var run backupControlRun
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err = json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	snapshot := result["profile_snapshot"].(map[string]any)
	if result["status"] != "local_complete" || snapshot["storage_mode"] != "local" || snapshot["destination_path"] != "/mnt/nas" {
		t.Fatalf("lost local completion: %s", encoded)
	}
}
