package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestBackupControlRecoveryRequiresExplicitAbsolutePath(t *testing.T) {
	for _, path := range []string{"", "relative", `C:relative`, "/a/../b", `\\nas`, "/bad\x00path"} {
		if backupControlRestorePath(path) {
			t.Fatalf("accepted %q", path)
		}
	}
	for _, path := range []string{"/srv/restore", `D:\Restore`, `\\nas\restore`} {
		if !backupControlRestorePath(path) {
			t.Fatalf("rejected %q", path)
		}
	}
	s := &Server{}
	app := fiber.New()
	app.Post("/recovery/", s.backupControlRecovery)
	for _, body := range []string{`{"kind":"restore","agent_id":"a","source_location":"online","restore_path":""}`, `{"kind":"verify","agent_id":"a","source_location":"online","paths":["file"]}`} {
		req := httptest.NewRequest("POST", "/recovery/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("invalidpath beforeDB: %d", res.StatusCode)
		}
	}
}

func TestBackupControlRecoverySelection(t *testing.T) {
	for _, tc := range []struct {
		name, status, mode, location, target string
		task, valid                          bool
	}{
		{"online same", "uploaded", "online", "online", "source", false, true},
		{"online other", "uploaded", "online", "online", "target", false, true},
		{"local same", "local_complete", "local", "local", "source", false, true},
		{"combined local", "uploaded", "local_then_online", "local", "source", false, true},
		{"local other", "local_complete", "local", "local", "target", false, false},
		{"local not online", "local_complete", "local", "online", "source", false, false},
		{"online not local", "uploaded", "online", "local", "source", false, false},
		{"failed", "failed", "local_then_online", "local", "source", false, false},
		{"recovery not backup", "uploaded", "online", "online", "target", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := backupControlRun{AgentID: "source", Status: tc.status, ProfileSnapshot: backupControlProfile{AgentID: "source", StorageMode: tc.mode, DestinationPath: "/mnt/backup"}}
			if tc.task {
				run.Task = &backupControlRecoveryTask{Kind: "restore"}
			}
			err := backupControlRecoverySelection(run, tc.target, tc.location)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}

func TestBackupControlRecoveryScopeAndProjection(t *testing.T) {
	raw := []byte(`{"id":7,"agent_id":"target","status":"restored","profile_snapshot":{"agent_id":"target"},"task":{"kind":"restore","source_run_id":3,"source_agent_id":"source","source_location":"online","restore_path":"/srv/restore","paths":["data/file"]},"recovery_result":{"destination":"/srv/restore/run7","files":1,"bytes":9}}`)
	var run backupControlRun
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatal(err)
	}
	if backupControlRunAllowed(run, map[string]bool{"target": true}) {
		t.Fatal("hidden source run exposed")
	}
	if backupControlRunAllowed(run, map[string]bool{"source": true}) {
		t.Fatal("hidden target run exposed")
	}
	if !backupControlRunAllowed(run, map[string]bool{"source": true, "target": true}) {
		t.Fatal("same-site recovery hidden")
	}
	encoded, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var again backupControlRun
	if err = json.Unmarshal(encoded, &again); err != nil {
		t.Fatal(err)
	}
	if again.Task == nil || again.Task.SourceRunID != 3 || again.Task.SourceAgentID != "source" || again.Task.Paths[0] != "data/file" || again.RecoveryResult == nil || again.RecoveryResult.Destination != "/srv/restore/run7" || again.RecoveryResult.Files != 1 || again.RecoveryResult.Bytes != 9 {
		t.Fatalf("lost task/result: %s", encoded)
	}
}

func TestBackupControlCommittedLocalRecovery(t *testing.T) {
	hash := strings.Repeat("a", 64)
	for _, status := range []string{"failed", "canceled"} {
		run := backupControlRun{Status: status, AgentID: "source", LocalManifestSHA256: hash, ProfileSnapshot: backupControlProfile{AgentID: "source", StorageMode: "local_then_online", DestinationPath: "/mnt/backup"}}
		if !backupControlLocalProof(run) {
			t.Fatal("valid local proof missing")
		}
		if err := backupControlRecoverySelection(run, "source", "local"); err != nil {
			t.Fatal(err)
		}
		if err := backupControlRecoverySelection(run, "target", "local"); err == nil {
			t.Fatal("foreign local target accepted")
		}
		if err := backupControlRecoverySelection(run, "source", "online"); err == nil {
			t.Fatal("failed online exposed")
		}
		for _, bad := range []string{"", strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("z", 64)} {
			run.LocalManifestSHA256 = bad
			if err := backupControlRecoverySelection(run, "source", "local"); err == nil {
				t.Fatalf("accepted proof %q", bad)
			}
		}
	}
	run := backupControlRun{Status: "running", AgentID: "source", LocalManifestSHA256: hash, ProfileSnapshot: backupControlProfile{AgentID: "source", StorageMode: "local", DestinationPath: "/mnt/backup"}}
	if err := backupControlRecoverySelection(run, "source", "local"); err == nil {
		t.Fatal("active capture eligible")
	}
	run.Task = &backupControlRecoveryTask{Kind: "restore", SourceManifestSHA256: hash}
	raw, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var again backupControlRun
	if err = json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
	if again.LocalManifestSHA256 != hash || again.Task.SourceManifestSHA256 != hash {
		t.Fatal("manifest proof lost through projection")
	}
}
