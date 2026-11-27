package deploy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAgentReleaseGate(t *testing.T) {
	for _, tool := range []string{"bash", "jq", "shasum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("release gate requires " + tool)
		}
	}
	for _, scenario := range []string{"valid", "valid-386", "legacy", "non-windows", "missing", "checksum", "signature", "download", "manifest", "install-only", "update-only", "payload-mismatch", "payload-missing", "metadata-file", "metadata-hash", "metadata-incomplete", "extract-failed", "unversioned", "wrong-version", "unsupported-arch"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(name, content string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(name, []byte(content), mode); err != nil {
					t.Fatal(err)
				}
			}
			arch := "amd64"
			if scenario == "valid-386" {
				arch = "386"
			}
			if scenario == "unsupported-arch" {
				arch = "arm64"
			}
			client := "qdt-rmm-agent-2.11.1-qdt10-windows-" + arch + ".exe"
			update := "tacticalagent-v2.11.1-qdt10-windows-" + arch + ".exe"
			if scenario == "unversioned" {
				client = "qdt-rmm-agent-windows-amd64.exe"
				update = "tacticalagent-vwindows-amd64.exe"
			}
			if scenario == "wrong-version" {
				client = "qdt-rmm-agent-2.11.1-qdt9-windows-amd64.exe"
				update = "tacticalagent-v2.11.1-qdt9-windows-amd64.exe"
			}
			content := "signed client fixture (signature verification mocked)"
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
			setup := "signed Inno fixture (extraction mocked)"
			setupSum := fmt.Sprintf("%x", sha256.Sum256([]byte(setup)))
			clientArtifact := map[string]string{"file": client, "sha256": sum}
			updateArtifact := map[string]string{"file": update, "sha256": setupSum, "payload_file": client, "payload_sha256": sum}
			if scenario == "checksum" {
				clientArtifact["sha256"] = fmt.Sprintf("%064d", 0)
			}
			if scenario == "legacy" {
				delete(updateArtifact, "payload_file")
				delete(updateArtifact, "payload_sha256")
			}
			switch scenario {
			case "metadata-file":
				updateArtifact["payload_file"] = "wrong-client.exe"
			case "metadata-hash":
				updateArtifact["payload_sha256"] = fmt.Sprintf("%064d", 0)
			case "metadata-incomplete":
				delete(updateArtifact, "payload_sha256")
			}
			artifacts := []map[string]string{clientArtifact, updateArtifact}
			switch scenario {
			case "install-only":
				artifacts = artifacts[:1]
			case "update-only":
				artifacts = artifacts[1:]
			case "non-windows":
				artifacts = []map[string]string{{"file": "qdt-rmm-agent-linux-amd64", "sha256": sum}}
				write(filepath.Join(dir, "qdt-rmm-agent-linux-amd64"), content, 0600)
			}
			manifest, err := json.Marshal(map[string]any{"version": "2.11.1-qdt10", "artifacts": artifacts})
			if err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(dir, "manifest.json"), string(manifest), 0600)
			if scenario != "missing" {
				write(filepath.Join(dir, client), content, 0600)
			}
			write(filepath.Join(dir, update), setup, 0600)
			write(filepath.Join(dir, "payload.exe"), content, 0600)
			write(filepath.Join(dir, "ca.pem"), "test CA", 0600)
			write(filepath.Join(bin, "osslsigncode"), "#!/bin/sh\n[ \"$TEST_CASE\" != signature ]\n", 0700)
			write(filepath.Join(bin, "curl"), `#!/usr/bin/env bash
url=${!#}
file=${url##*/}
if [[ "$file" == manifest.json && "$TEST_CASE" == manifest ]]; then echo '{}'
elif [[ "$file" != manifest.json && "$TEST_CASE" == download ]]; then echo corrupt
else cat "$TEST_RELEASE_DIR/$file"
fi
`, 0700)
			write(filepath.Join(bin, "innoextract"), `#!/usr/bin/env bash
[[ "$TEST_CASE" != extract-failed ]] || exit 1
[[ "$TEST_CASE" != non-windows ]] || exit 1
[[ "$1" == --test && "$2" == --extract ]] || exit 1
out=$5
mkdir -p "$out/app"
if [[ "$TEST_CASE" == payload-mismatch ]]; then echo wrong > "$out/app/tacticalrmm.exe"
elif [[ "$TEST_CASE" != payload-missing ]]; then cp "$TEST_RELEASE_DIR/payload.exe" "$out/app/tacticalrmm.exe"
fi
`, 0700)
			cmd := exec.Command("bash", "verify-agent-release.sh", dir, "https://release.invalid/2.11.1-qdt10", filepath.Join(dir, "ca.pem"))
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "TEST_CASE="+scenario, "TEST_RELEASE_DIR="+dir)
			output, err := cmd.CombinedOutput()
			wantSuccess := scenario == "valid" || scenario == "valid-386" || scenario == "legacy" || scenario == "non-windows"
			if (err == nil) != wantSuccess {
				t.Fatalf("unexpected gate result: %v %s", err, output)
			}
		})
	}
}
