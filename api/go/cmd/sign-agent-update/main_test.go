package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Shared with rmmagent/agent/update_signature_test.go: both sides must agree
// on these bytes. Test-only key from a fixed seed, never used for releases.
const (
	vectorSeedByte  = 7
	vectorSHA256    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	vectorPublic    = "6kpsY+KcUgq+9VB7Ey7F+ZVHdq6+vnuSQh7qaRRG0iw="
	vectorSignature = "mrgVLCCsXWbiAQpy7wm1pLHXcwmy7Upo9hs2cRlb3A6/Am4iMByF1nZonYDVU/+C26Zz0NzkhqeFC8I9p4pvDg=="
)

func TestCanonicalMessageVector(t *testing.T) {
	message := updateMessage("2.11.1-qdt22", "windows", "amd64", strings.ToUpper(vectorSHA256), "tacticalagent-v2.11.1-qdt22-windows-amd64.exe")
	if string(message) != "qdt-agent-update-v1\n2.11.1-qdt22\nwindows\namd64\n"+vectorSHA256+"\ntacticalagent-v2.11.1-qdt22-windows-amd64.exe\n" {
		t.Fatalf("message: %q", message)
	}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{vectorSeedByte}, ed25519.SeedSize))
	public := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(key, message))
	if public != vectorPublic || signature != vectorSignature {
		t.Fatalf("vector changed: public %s signature %s", public, signature)
	}
}

func TestKeygenAndSignRelease(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "update.key")
	var out bytes.Buffer
	if code := run([]string{"keygen", "-out", keyPath}, &out); code != 0 {
		t.Fatalf("keygen: %d %s", code, &out)
	}
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("key file must be 0600")
	}
	if code := run([]string{"keygen", "-out", keyPath}, &out); code == 0 {
		t.Fatal("existing key overwritten")
	}
	public, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(out.String()[:strings.Index(out.String(), "\n")], "Public key (QDT_AGENT_UPDATE_PUBKEYS):")))
	if err != nil || len(public) != ed25519.PublicKeySize {
		t.Fatalf("public key output: %q", out.String())
	}

	release := filepath.Join(dir, "2.11.1-qdt22")
	if err := os.Mkdir(release, 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{"qdt-rmm-agent-linux-amd64", "tacticalagent-v2.11.1-qdt22-windows-386.exe", "qdt-rmm-agent-2.11.1-qdt22-windows-386.exe"}
	var artifacts []map[string]string
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(release, file), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(file))
		artifacts = append(artifacts, map[string]string{"file": file, "sha256": hex.EncodeToString(sum[:]), "payload_file": "kept"})
	}
	writeManifest := func() {
		data, _ := json.Marshal(map[string]any{"version": "2.11.1-qdt22", "artifacts": artifacts})
		if err := os.WriteFile(filepath.Join(release, "manifest.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest()
	out.Reset()
	if code := run([]string{"sign", "-key", keyPath, "-release", release}, &out); code != 0 || !strings.Contains(out.String(), "Signed 2 update artifacts") {
		t.Fatalf("sign: %d %s", code, &out)
	}
	var signed struct {
		Artifacts []map[string]string `json:"artifacts"`
	}
	data, _ := os.ReadFile(filepath.Join(release, "manifest.json"))
	if err := json.Unmarshal(data, &signed); err != nil {
		t.Fatal(err)
	}
	targets := map[string][2]string{files[0]: {"linux", "amd64"}, files[1]: {"windows", "386"}}
	for _, a := range signed.Artifacts {
		if a["payload_file"] != "kept" {
			t.Fatal("unknown manifest fields dropped")
		}
		target, update := targets[a["file"]]
		if !update {
			if a["signature"] != "" {
				t.Fatal("installer executable must not carry an update signature")
			}
			continue
		}
		sig, _ := base64.StdEncoding.DecodeString(a["signature"])
		if !ed25519.Verify(public, updateMessage("2.11.1-qdt22", target[0], target[1], a["sha256"], a["file"]), sig) {
			t.Fatalf("%s: signature does not verify", a["file"])
		}
	}

	// A manifest hash that differs from the file on disk is never signed.
	artifacts[0]["sha256"] = strings.Repeat("0", 64)
	writeManifest()
	if code := run([]string{"sign", "-key", keyPath, "-release", release}, &out); code == 0 {
		t.Fatal("stale manifest hash signed")
	}
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"sign", "-key", keyPath, "-release", release}, &out); code == 0 {
		t.Fatal("group-readable key accepted")
	}
}
