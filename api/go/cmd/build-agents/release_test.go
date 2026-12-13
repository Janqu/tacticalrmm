package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func releaseTools(t *testing.T) (string, string) {
	t.Helper()
	dir := fakeTools(t)
	signingFiles(t, dir)
	t.Setenv("QDT_TEST_PACKAGE_FAILURE", "")
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	if err := os.Mkdir(filepath.Join(dir, "build"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "build", "setup.iss"), "template", 0o600)
	writeFile(t, filepath.Join(dir, "osslsigncode"), `#!/bin/sh
printf '%s\n' "$@" >> "$QDT_TEST_DIR/calls"
action=$1
shift
while [ "$#" -gt 0 ]; do
  case "$1" in
    -in) shift; input=$1 ;;
    -out) shift; output=$1 ;;
  esac
  shift
done
if [ "$action" = sign ]; then
  case "$input" in
    */tacticalagent-v*) printf signed-update > "$output" ;;
    *) printf signed > "$output" ;;
  esac
fi
`, 0o700)
	writeFile(t, filepath.Join(dir, "iscc"), `#!/bin/sh
printf '%s\n' "$@" >> "$QDT_TEST_DIR/inno-calls"
[ "$QDT_TEST_PACKAGE_FAILURE" != compile ] || exit 1
for arg in "$@"; do
  case "$arg" in
    /DOutputDir=*) output=${arg#*=} ;;
    /DOutputBaseFilename=*) name=${arg#*=} ;;
    /DAgentSource=*) client=${arg#*=} ;;
    /DSNMPProbeSource=*) probe=${arg#*=} ;;
  esac
done
[ -z "$probe" ] || { /bin/cat "$probe"; echo; } >> "$QDT_TEST_DIR/inno-probes"
[ "$QDT_TEST_PACKAGE_FAILURE" != mutate ] || printf changed > "$client"
printf package > "$output/$name.exe"
`, 0o700)
	// Absolute mkdir keeps the fixture independent of the fake tool PATH.
	writeFile(t, filepath.Join(dir, "innoextract"), `#!/bin/sh
[ "$QDT_TEST_PACKAGE_FAILURE" != extract ] || exit 1
while [ "$#" -gt 0 ]; do
  if [ "$1" = -e ]; then extract=yes; fi
  if [ "$1" = -t ]; then check=yes; fi
  if [ "$1" = -d ]; then shift; destination=$1; fi
  shift
done
[ "$extract" = yes ] && [ "$check" = yes ] || exit 1
/bin/mkdir -p "$destination/app"
if [ "$QDT_TEST_PACKAGE_FAILURE" = payload ]; then
  printf wrong-client > "$destination/app/tacticalrmm.exe"
else
  printf signed > "$destination/app/tacticalrmm.exe"
fi
`, 0o700)
	return dir, filepath.Join(dir, "releases")
}

func releaseArgs(source, output string) []string {
	return []string{"--source", source, "--output", output, "--snmp-module", "", "--release-version", "2.11.1-qdt11"}
}

func TestReleaseBuildIncludesIdenticalWindowsClients(t *testing.T) {
	dir, output := releaseTools(t)
	var log bytes.Buffer
	if code := run(releaseArgs(dir, output), &log); code != 0 {
		t.Fatalf("exit %d: %s", code, &log)
	}
	release := filepath.Join(output, "2.11.1-qdt11")
	var manifest struct {
		Version   string            `json:"version"`
		Artifacts []releaseArtifact `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(release, "manifest.json"))), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "2.11.1-qdt11" || len(manifest.Artifacts) != 10 {
		t.Fatalf("incomplete release: %+v", manifest)
	}
	updates := 0
	for _, artifact := range manifest.Artifacts {
		body := readFile(t, filepath.Join(release, artifact.File))
		hash := sha256.Sum256([]byte(body))
		if artifact.SHA256 != hex.EncodeToString(hash[:]) {
			t.Fatalf("wrong hash for %s", artifact.File)
		}
		if artifact.PayloadFile != "" {
			updates++
			payload := readFile(t, filepath.Join(release, artifact.PayloadFile))
			payloadHash := sha256.Sum256([]byte(payload))
			if artifact.PayloadSHA256 != hex.EncodeToString(payloadHash[:]) || payload == body {
				t.Fatal("update/installer pair not bound")
			}
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if !strings.Contains(readFile(t, filepath.Join(release, "manifest.json")), `"qdt-rmm-agent-freebsd-`+arch+`"`) {
			t.Fatalf("freebsd/%s agent missing from release manifest", arch)
		}
	}
	if updates != 2 {
		t.Fatal("both Windows architectures need update packages")
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	if strings.Count(calls, "-X main.version=2.11.1-qdt11") != 8 {
		t.Fatal("release version not embedded in every client")
	}
	inno := readFile(t, filepath.Join(dir, "inno-calls"))
	for _, arch := range []string{"amd64", "386"} {
		for _, want := range []string{"/DAgentArch=" + arch, "qdt-rmm-agent-2.11.1-qdt11-windows-" + arch + ".exe", "/DOutputBaseFilename=tacticalagent-v2.11.1-qdt11-windows-" + arch} {
			if !strings.Contains(inno, want) {
				t.Fatalf("missing Inno contract: %s", want)
			}
		}
	}
	if strings.Count(inno, "/DVersionInfoVersion=2.11.1.11") != 2 {
		t.Fatal("numeric resource version differs")
	}
	if strings.Contains(inno, "/DSNMPProbeSource=") {
		t.Fatal("probe define passed without a probe build")
	}
	entries, _ := os.ReadDir(output)
	if len(entries) != 1 {
		t.Fatal("temporary release data left in output")
	}
	log.Reset()
	if run(releaseArgs(dir, output), &log) == 0 || !strings.Contains(log.String(), "immutable") {
		t.Fatal("existing release could be overwritten")
	}
}

func TestReleaseFailureNeverPublishesPartialDirectory(t *testing.T) {
	for _, failure := range []string{"compile", "extract", "payload", "mutate"} {
		t.Run(failure, func(t *testing.T) {
			dir, output := releaseTools(t)
			t.Setenv("QDT_TEST_PACKAGE_FAILURE", failure)
			var log bytes.Buffer
			if run(releaseArgs(dir, output), &log) == 0 {
				t.Fatalf("failure %s ignored", failure)
			}
			entries, err := os.ReadDir(output)
			if err != nil || len(entries) != 0 {
				t.Fatalf("partial release exposed: %v %v", entries, err)
			}
		})
	}
}

func TestReleaseRejectsUnsignedAndMissingToolsBeforeBuild(t *testing.T) {
	for _, mode := range []string{"unsigned", "compiler", "extractor"} {
		t.Run(mode, func(t *testing.T) {
			dir, output := releaseTools(t)
			switch mode {
			case "unsigned":
				t.Setenv("QDT_CODESIGN_PFX", "")
				t.Setenv("QDT_CODESIGN_PASSWORD_FILE", "")
			case "compiler":
				os.Remove(filepath.Join(dir, "iscc"))
			case "extractor":
				os.Remove(filepath.Join(dir, "innoextract"))
			}
			var log bytes.Buffer
			if run(releaseArgs(dir, output), &log) == 0 {
				t.Fatal("invalid release configuration accepted")
			}
			if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
				t.Fatal("build started before validation")
			}
		})
	}
}

func TestReleaseVersionValidation(t *testing.T) {
	for _, bad := range []string{"", "../../release", "2.11.1 -X main.other=bad", "2.11.1\n", "2.11", "65536.1.1", "2.11.1-qdt65536", "02.11.1", "2.11.1-qdt01"} {
		if _, err := releaseNumericVersion(bad); err == nil {
			t.Fatalf("invalid version accepted: %q", bad)
		}
	}
	for input, want := range map[string]string{"2.11.1": "2.11.1.0", "2.11.1-qdt11": "2.11.1.11"} {
		got, err := releaseNumericVersion(input)
		if err != nil || got != want {
			t.Fatalf("%s: %s %v", input, got, err)
		}
	}
}

func TestReleaseBundlesSignedSNMPProbeIntoWindowsSetup(t *testing.T) {
	dir, output := releaseTools(t)
	module := filepath.Join(dir, "snmp-module")
	if err := os.MkdirAll(filepath.Join(module, "cmd", "snmp-probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(module, "go.mod"), "module test.invalid/snmp\n", 0o600)
	args := releaseArgs(dir, output)
	args[5] = module
	var log bytes.Buffer
	if code := run(args, &log); code != 0 {
		t.Fatalf("exit %d: %s", code, &log)
	}
	inno := readFile(t, filepath.Join(dir, "inno-calls"))
	for _, arch := range []string{"amd64", "386"} {
		if !strings.Contains(inno, "/DSNMPProbeSource=") || !strings.Contains(inno, string(filepath.Separator)+"qdt-snmp-probe-windows-"+arch+".exe\n") {
			t.Fatalf("Windows %s setup does not bundle the probe:\n%s", arch, inno)
		}
	}
	// Inno must receive the signed probe, not the unsigned build output.
	if probes := readFile(t, filepath.Join(dir, "inno-probes")); probes != "signed\nsigned\n" {
		t.Fatalf("Inno saw probe contents %q", probes)
	}
	if !strings.Contains(readFile(t, filepath.Join(output, "2.11.1-qdt11", "manifest.json")), `"qdt-snmp-probe-windows-386.exe"`) {
		t.Fatal("probe missing from release manifest")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if !strings.Contains(readFile(t, filepath.Join(output, "2.11.1-qdt11", "manifest.json")), `"qdt-snmp-probe-freebsd-`+arch+`"`) {
			t.Fatalf("freebsd/%s probe missing from release manifest", arch)
		}
	}
}
