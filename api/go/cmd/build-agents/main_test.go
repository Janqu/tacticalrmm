package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func fakeTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"QDT_CODESIGN_PFX", "QDT_CODESIGN_PASSWORD_FILE", "QDT_CODESIGN_CA_FILE", "QDT_CODESIGN_CRL_FILE", "QDT_CODESIGN_TSA_CRL_FILE", "QDT_CODESIGN_TIMESTAMP_URL",
		"QDT_CODESIGN_PKCS11_MODULE", "QDT_CODESIGN_PKCS11_CERT", "QDT_CODESIGN_PKCS11_KEY",
		"QDT_CODESIGN_PKCS11_PROVIDER", "QDT_CODESIGN_PKCS11_ENGINE", "QDT_TEST_FAIL", "CC", "QDT_AGENT_UPDATE_PUBKEYS"} {
		t.Setenv(key, "")
	}
	t.Setenv("QDT_AGENT_UPDATE_ALLOW_UNSIGNED", "1")
	script := `#!/bin/sh
printf '%s\n' "$@" >> "$QDT_TEST_DIR/calls"
action=$1
shift
printf '%s/%s/%s\n' "$GOOS" "$GOARCH" "$CGO_ENABLED" >> "$QDT_TEST_DIR/env"
if [ "$action" = "$QDT_TEST_FAIL" ]; then
    echo never-in-output >&2
    exit 1
fi
while [ "$#" -gt 0 ]; do
    case "$1" in
        -o|-out) destination=$2; shift ;;
    esac
    shift
done
case "$action" in
    build) printf unsigned > "$destination" ;;
    sign) printf signed > "$destination" ;;
esac
`
	writeFile(t, filepath.Join(dir, "go"), script, 0o700)
	writeFile(t, filepath.Join(dir, "osslsigncode"), script, 0o700)
	writeFile(t, filepath.Join(dir, "x86_64-w64-mingw32-gcc"), "#!/bin/sh\nexit 0\n", 0o700)
	writeFile(t, filepath.Join(dir, "i686-w64-mingw32-gcc"), "#!/bin/sh\nexit 0\n", 0o700)
	t.Setenv("QDT_TEST_DIR", dir)
	t.Setenv("PATH", dir)
	return dir
}

func signingFiles(t *testing.T, dir string) {
	t.Helper()
	for key, name := range map[string]string{"QDT_CODESIGN_PFX": "certificate.pfx", "QDT_CODESIGN_PASSWORD_FILE": "password", "QDT_CODESIGN_CA_FILE": "ca.pem"} {
		path := filepath.Join(dir, name)
		writeFile(t, path, "never-in-argv", 0o600)
		t.Setenv(key, path)
	}
	t.Setenv("QDT_CODESIGN_TIMESTAMP_URL", "https://timestamp.example.test")
}

func TestSigningConfiguration(t *testing.T) {
	dir := fakeTools(t)
	if config, err := loadSigningConfig(); err != nil || config != nil {
		t.Fatal("unsigned default failed")
	}
	t.Setenv("QDT_CODESIGN_PFX", "/missing")
	if _, err := loadSigningConfig(); err == nil {
		t.Fatal("partial configuration accepted")
	}
	signingFiles(t, dir)
	if _, err := loadSigningConfig(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"QDT_CODESIGN_PFX", "QDT_CODESIGN_PASSWORD_FILE"} {
		path := os.Getenv(key)
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadSigningConfig(); err == nil {
			t.Fatal("readable private file accepted")
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, timestamp := range []string{"", "file:///tmp/timestamp", "https://user:secret@example.test", "https://", "https://example.test/\n"} {
		t.Setenv("QDT_CODESIGN_TIMESTAMP_URL", timestamp)
		if _, err := loadSigningConfig(); err == nil {
			t.Fatalf("invalid timestamp accepted: %q", timestamp)
		}
	}
	t.Setenv("QDT_CODESIGN_TIMESTAMP_URL", "https://timestamp.example.test")
	t.Setenv("QDT_CODESIGN_CA_FILE", dir)
	if _, err := loadSigningConfig(); err == nil {
		t.Fatal("non-file CA accepted")
	}
	t.Setenv("QDT_CODESIGN_CA_FILE", filepath.Join(dir, "ca.pem"))
	for _, key := range []string{"QDT_CODESIGN_CRL_FILE", "QDT_CODESIGN_TSA_CRL_FILE"} {
		t.Setenv(key, dir)
		if _, err := loadSigningConfig(); err == nil {
			t.Fatalf("non-file %s accepted", key)
		}
		t.Setenv(key, "")
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := loadSigningConfig(); err == nil {
		t.Fatal("missing signing tool accepted")
	}
}

func TestVerifyWindowsSignatureUsesLocalRevocationLists(t *testing.T) {
	dir := fakeTools(t)
	config := &signingConfig{tool: filepath.Join(dir, "osslsigncode"),
		ca: "ca.pem", crl: "signer.crl", tsaCRL: "timestamp.crl"}
	if err := verifyWindowsSignature("signed.exe", config); err != nil {
		t.Fatal(err)
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	for _, arg := range []string{"-CAfile\nca.pem\n", "-CRLfile\nsigner.crl\n", "-TSA-CRLfile\ntimestamp.crl\n"} {
		if !strings.Contains(calls, arg) {
			t.Fatalf("missing verification argument %q", arg)
		}
	}
}

func TestBuildSigningAndPublication(t *testing.T) {
	for _, failure := range []string{"build", "sign", "verify", ""} {
		t.Run("failure="+failure, func(t *testing.T) {
			dir := fakeTools(t)
			signingFiles(t, dir)
			config, err := loadSigningConfig()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("QDT_TEST_FAIL", failure)
			output := filepath.Join(dir, "artifacts")
			if err := os.Mkdir(output, 0o755); err != nil {
				t.Fatal(err)
			}
			published := filepath.Join(output, "qdt-rmm-agent-windows-amd64.exe")
			writeFile(t, published, "previous-good-exe", 0o755)
			err = buildAgent(dir, output, "windows", "amd64", buildConfig{signing: config})
			want := "signed"
			if failure != "" {
				want = "previous-good-exe"
			}
			if (err != nil) != (failure != "") {
				t.Fatalf("unexpected build result: %v", err)
			}
			if readFile(t, published) != want {
				t.Fatal("incorrect published artifact")
			}
			calls := readFile(t, filepath.Join(dir, "calls"))
			if strings.Contains(calls, "never-in-argv") || strings.Contains(calls, "\n-pass\n") {
				t.Fatal("password exposed")
			}
			if failure != "build" && !strings.Contains(calls, "-readpass\n"+config.password+"\n") {
				t.Fatal("password file not passed")
			}
			if failure == "" && !strings.Contains(calls, "-CAfile\n"+config.ca+"\n") {
				t.Fatal("verification trust chain missing")
			}
			if !strings.HasPrefix(readFile(t, filepath.Join(dir, "env")), "windows/amd64/0\n") {
				t.Fatal("cross-build environment missing")
			}
			leftovers, err := filepath.Glob(filepath.Join(dir, ".build-*"))
			if err != nil || len(leftovers) != 0 {
				t.Fatal("staging files left behind")
			}
		})
	}
}

func TestCLIAllTargetsAndUnsignedBuilds(t *testing.T) {
	dir := fakeTools(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	output := filepath.Join(dir, "artifacts")
	var out bytes.Buffer
	if code := run([]string{"--source", dir, "--output", output, "--snmp-module", ""}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, &out)
	}
	entries, err := os.ReadDir(output)
	if err != nil || len(entries) != 8 {
		t.Fatal("expected eight artifacts")
	}
	for _, name := range []string{"linux-amd64", "linux-arm64", "windows-amd64.exe", "windows-386.exe", "darwin-amd64", "darwin-arm64", "freebsd-amd64", "freebsd-arm64"} {
		if readFile(t, filepath.Join(output, "qdt-rmm-agent-"+name)) != "unsigned" {
			t.Fatal("unexpected artifact")
		}
	}
	if strings.Count(out.String(), "unsigned local build") != 8 {
		t.Fatal("missing unsigned build notices")
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	if strings.Contains(calls, "\nsign\n") || strings.Count(calls, "-mod=readonly") != 8 {
		t.Fatal("unexpected build commands")
	}
}

func TestCLIWindowsUIBuildTag(t *testing.T) {
	dir := fakeTools(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	output := filepath.Join(dir, "artifacts")
	var out bytes.Buffer
	if code := run([]string{"--source", dir, "--output", output, "--snmp-module", "", "--windows-ui"}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, &out)
	}
	if strings.Count(out.String(), "Fyne installer UI") != 2 {
		t.Fatalf("missing UI build status: %s", &out)
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	if strings.Count(calls, "-tags\nfyne") != 2 {
		t.Fatalf("windows fyne tags missing from calls:\n%s", calls)
	}
	env := readFile(t, filepath.Join(dir, "env"))
	if !strings.Contains(env, "windows/amd64/1\n") || !strings.Contains(env, "windows/386/1\n") {
		t.Fatalf("windows cgo env missing:\n%s", env)
	}
	if strings.Contains(env, "linux/amd64/1\n") || strings.Contains(env, "darwin/amd64/1\n") {
		t.Fatalf("non-windows cgo enabled:\n%s", env)
	}
}

func TestCLIWindowsUIRequiresCompiler(t *testing.T) {
	dir := fakeTools(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	if err := os.Remove(filepath.Join(dir, "x86_64-w64-mingw32-gcc")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"--source", dir, "--output", filepath.Join(dir, "artifacts"), "--snmp-module", "", "--windows-ui"}, &out); code != 1 {
		t.Fatalf("exit %d: %s", code, &out)
	}
	if !strings.Contains(out.String(), "Windows UI build requires") {
		t.Fatalf("missing toolchain error: %s", &out)
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("build started despite missing Windows UI compiler")
	}
}

func TestCLIFailsClosed(t *testing.T) {
	dir := fakeTools(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	var out bytes.Buffer
	t.Setenv("QDT_CODESIGN_PFX", "/missing")
	if run([]string{"--source", dir, "--output", filepath.Join(dir, "artifacts"), "--snmp-module", ""}, &out) != 1 {
		t.Fatal("partial signing configuration accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("build started despite invalid configuration")
	}
	t.Setenv("QDT_CODESIGN_PFX", "")
	t.Setenv("QDT_TEST_FAIL", "build")
	out.Reset()
	if run([]string{"--source", dir, "--output", filepath.Join(dir, "artifacts"), "--snmp-module", ""}, &out) != 1 {
		t.Fatal("compiler failure ignored")
	}
	if strings.Contains(out.String(), "never-in-output") {
		t.Fatal("tool output leaked")
	}
	if strings.Count(readFile(t, filepath.Join(dir, "calls")), "-mod=readonly") != 1 {
		t.Fatal("continued after failure")
	}
}

func TestCLISNMPProbeBuilds(t *testing.T) {
	dir := fakeTools(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	module := filepath.Join(dir, "snmp-module")
	if err := os.MkdirAll(filepath.Join(module, "cmd", "snmp-probe"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(module, "go.mod"), "module test.invalid/snmp\n", 0o600)
	output := filepath.Join(dir, "artifacts")
	var out bytes.Buffer
	if code := run([]string{"--source", dir, "--output", output, "--snmp-module", module}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, &out)
	}
	entries, err := os.ReadDir(output)
	if err != nil || len(entries) != 16 {
		t.Fatalf("expected sixteen artifacts, got %d", len(entries))
	}
	for _, name := range []string{"linux-amd64", "linux-arm64", "windows-amd64.exe", "windows-386.exe", "darwin-amd64", "darwin-arm64", "freebsd-amd64", "freebsd-arm64"} {
		if readFile(t, filepath.Join(output, "qdt-rmm-agent-"+name)) != "unsigned" {
			t.Fatal("unexpected agent artifact")
		}
		if readFile(t, filepath.Join(output, "qdt-snmp-probe-"+name)) != "unsigned" {
			t.Fatal("unexpected snmp probe artifact")
		}
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	if strings.Count(calls, "./cmd/snmp-probe") != 8 || strings.Count(calls, "-mod=readonly") != 16 {
		t.Fatal("unexpected snmp probe build commands")
	}
}

// tokenSigningFiles configures a hardware-token signing setup: PIN file plus
// the PKCS#11 module and provider as real files, like a SafeNet eToken driven
// through OpenSC and libp11.
func tokenSigningFiles(t *testing.T, dir string) {
	t.Helper()
	for key, name := range map[string]string{
		"QDT_CODESIGN_PASSWORD_FILE":   "pin",
		"QDT_CODESIGN_PKCS11_MODULE":   "opensc-pkcs11.so",
		"QDT_CODESIGN_PKCS11_PROVIDER": "pkcs11prov.dylib",
	} {
		path := filepath.Join(dir, name)
		writeFile(t, path, "never-in-argv", 0o600)
		t.Setenv(key, path)
	}
	t.Setenv("QDT_CODESIGN_PKCS11_CERT", "pkcs11:token=QDT;id=%00%01;type=cert")
	t.Setenv("QDT_CODESIGN_TIMESTAMP_URL", "https://timestamp.example.test")
}

func TestTokenSigningConfiguration(t *testing.T) {
	dir := fakeTools(t)
	tokenSigningFiles(t, dir)
	config, err := loadSigningConfig()
	if err != nil {
		t.Fatal(err)
	}
	// The key URI is derived from the certificate on the same token.
	if config.keyURI != "pkcs11:token=QDT;id=%00%01;type=private" {
		t.Fatalf("key URI %q", config.keyURI)
	}
	args := strings.Join(config.keyArgs(), " ")
	for _, want := range []string{"-pkcs11module " + config.module, "-pkcs11cert " + config.certURI, "-key " + config.keyURI, "-provider " + config.provider} {
		if !strings.Contains(args, want) {
			t.Fatalf("key arguments %q miss %q", args, want)
		}
	}
	if strings.Contains(args, "-pkcs12") {
		t.Fatal("token mode must not pass a PFX")
	}

	// A token cannot be combined with a PFX.
	t.Setenv("QDT_CODESIGN_PFX", filepath.Join(dir, "certificate.pfx"))
	if _, err := loadSigningConfig(); err == nil {
		t.Fatal("PFX and token accepted together")
	}
	t.Setenv("QDT_CODESIGN_PFX", "")

	// Neither provider nor engine: osslsigncode could not reach the token.
	t.Setenv("QDT_CODESIGN_PKCS11_PROVIDER", "")
	if _, err := loadSigningConfig(); err == nil {
		t.Fatal("token without provider or engine accepted")
	}
	t.Setenv("QDT_CODESIGN_PKCS11_ENGINE", "pkcs11")
	if config, err := loadSigningConfig(); err != nil {
		t.Fatal(err)
	} else if args := strings.Join(config.keyArgs(), " "); !strings.Contains(args, "-engine pkcs11 -login") {
		t.Fatalf("engine login missing: %q", args)
	}
	t.Setenv("QDT_CODESIGN_PKCS11_ENGINE", "")
	t.Setenv("QDT_CODESIGN_PKCS11_PROVIDER", filepath.Join(dir, "pkcs11prov.dylib"))

	// Incomplete or malformed token configuration must fail closed.
	for key, value := range map[string]string{
		"QDT_CODESIGN_PKCS11_CERT":   "",
		"QDT_CODESIGN_PASSWORD_FILE": "",
		"QDT_CODESIGN_PKCS11_MODULE": "",
	} {
		previous := os.Getenv(key)
		t.Setenv(key, value)
		if _, err := loadSigningConfig(); err == nil {
			t.Fatalf("missing %s accepted", key)
		}
		t.Setenv(key, previous)
	}
	for _, uri := range []string{"/etc/cert.pem", "file:cert", "pkcs11:id=%00%01;type=cert\n"} {
		t.Setenv("QDT_CODESIGN_PKCS11_CERT", uri)
		if _, err := loadSigningConfig(); err == nil {
			t.Fatalf("invalid certificate URI accepted: %q", uri)
		}
	}
	t.Setenv("QDT_CODESIGN_PKCS11_CERT", "pkcs11:token=QDT;id=%00%01;type=cert")
	t.Setenv("QDT_CODESIGN_PKCS11_MODULE", dir)
	if _, err := loadSigningConfig(); err == nil {
		t.Fatal("non-file PKCS#11 module accepted")
	}
}

func TestTokenSigningBuild(t *testing.T) {
	dir := fakeTools(t)
	tokenSigningFiles(t, dir)
	config, err := loadSigningConfig()
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "artifacts")
	if err := os.Mkdir(output, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := buildAgent(dir, output, "windows", "amd64", buildConfig{signing: config}); err != nil {
		t.Fatal(err)
	}
	published := filepath.Join(output, "qdt-rmm-agent-windows-amd64.exe")
	if readFile(t, published) != "signed" {
		t.Fatal("artifact was not signed")
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	if strings.Contains(calls, "never-in-argv") {
		t.Fatal("token PIN exposed in argv")
	}
	for _, want := range []string{"-pkcs11module\n", "-pkcs11cert\n", "-key\n", "-provider\n", "-readpass\n" + config.password + "\n"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("signing call misses %q", want)
		}
	}
	if strings.Contains(calls, "-pkcs12\n") {
		t.Fatal("token build passed a PFX")
	}
}

func TestCLIEmbedsUpdatePublicKeys(t *testing.T) {
	dir := fakeTools(t)
	writeFile(t, filepath.Join(dir, "go.mod"), "module test.invalid/agent\n", 0o600)
	output := filepath.Join(dir, "artifacts")
	var out bytes.Buffer
	t.Setenv("QDT_AGENT_UPDATE_ALLOW_UNSIGNED", "")
	if code := run([]string{"--source", dir, "--output", output, "--snmp-module", ""}, &out); code != 1 || !strings.Contains(out.String(), "QDT_AGENT_UPDATE_ALLOW_UNSIGNED=1") {
		t.Fatalf("build without update key and without opt-in: exit %d: %s", code, &out)
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); err == nil {
		t.Fatal("agent built although the update key is missing")
	}
	t.Setenv("QDT_AGENT_UPDATE_PUBKEYS", "not-a-key")
	if code := run([]string{"--source", dir, "--output", output, "--snmp-module", ""}, &out); code == 0 {
		t.Fatal("malformed update key accepted")
	}
	keys := strings.Repeat("A", 43) + "=," + strings.Repeat("B", 43) + "="
	t.Setenv("QDT_AGENT_UPDATE_PUBKEYS", keys)
	if code := run([]string{"--source", dir, "--output", output, "--snmp-module", ""}, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, &out)
	}
	if strings.Count(readFile(t, filepath.Join(dir, "calls")), "-X github.com/Janqu/qdt-rmm-agent/agent.updatePublicKeys="+keys) != 8 {
		t.Fatal("update public keys not embedded in every agent build")
	}
}
