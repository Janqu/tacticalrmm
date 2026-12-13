package deploy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runServerBackup runs server-backup.sh against a throwaway tree with stubbed
// PostgreSQL/Redis/systemd tools; only tar, sha256sum and the encryption tool
// are real.
func runServerBackup(t *testing.T, root, config string, toolDirs ...string) (string, error) {
	t.Helper()
	source, err := os.ReadFile("server-backup.sh")
	if err != nil {
		t.Fatal(err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is required")
	}
	bin, fs := filepath.Join(root, "bin"), filepath.Join(root, "fs")
	for _, dir := range []string{bin, filepath.Join(fs, "etc/qdt-rmm")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(fs, "etc/qdt-rmm/api.env"), "API_SECRET_KEY=plaintext-marker\n", 0600)
	for name, body := range map[string]string{
		"runuser":    "shift 3\nexec \"$@\"",
		"flock":      "exit 0",
		"pg_dump":    "printf 'DUMP plaintext-marker %s\\n' \"$*\"",
		"pg_restore": "exit 0",
		"pg_dumpall": "echo roles",
		"psql":       "echo '1|2|3'",
		"redis-cli":  "echo '{\"headers\":{\"task\":\"t\"}}'",
		"jq":         "cat",
		"crontab":    "echo '# crontab'",
		"systemctl":  "echo units",
		"nginx":      "exit 1",
		"logger":     "printf '%s\\n' \"$*\" >>\"$LOGGER_LOG\"",
	} {
		write(filepath.Join(bin, name), "#!/bin/sh\n"+body+"\n", 0700)
	}
	configPath := filepath.Join(root, "server-backup.env")
	write(configPath, config, 0600)
	script := strings.NewReplacer(
		"[[ $EUID == 0 ]]", "true",
		"/run/lock/", root+"/",
		"/etc/qdt-rmm/server-backup.env", configPath,
		"/rmmbackups/native", filepath.Join(root, "backups"),
		"needed_kb=10485760", "needed_kb=0",
		"find /etc -maxdepth 1 -name '*rmm*.env' -type f", "true",
		"--directory=/ ", "--directory="+fs+" ",
		"-e /$path", "-e "+fs+"/$path",
	).Replace(string(source))
	path := filepath.Join(root, "server-backup.sh")
	write(path, script, 0700)
	cmd := exec.Command(bash, path)
	cmd.Env = []string{"PATH=" + strings.Join(append([]string{bin}, append(toolDirs, "/usr/bin", "/bin", "/usr/sbin", "/sbin")...), ":"), "HOME=" + root, "LOGGER_LOG=" + filepath.Join(root, "logger.log")}
	if home := os.Getenv("GNUPGHOME"); home != "" {
		cmd.Env = append(cmd.Env, "GNUPGHOME="+home)
	}
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// encryptedBackup asserts the backup directory holds exactly one encrypted
// archive and no plaintext stage, and returns its decrypted, extracted files.
func encryptedBackup(t *testing.T, root, suffix string, decrypt func(path string) []byte) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "backups"))
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), suffix) {
		t.Fatalf("want exactly one %s archive, got %v %v", suffix, entries, err)
	}
	archive := filepath.Join(root, "backups", entries[0].Name())
	encrypted, err := os.ReadFile(archive)
	if err != nil || bytes.Contains(encrypted, []byte("plaintext-marker")) {
		t.Fatal("backup archive is not encrypted", err)
	}
	restored := filepath.Join(root, "restored")
	if err := os.Mkdir(restored, 0700); err != nil {
		t.Fatal(err)
	}
	untar := exec.Command("tar", "-x", "-C", restored)
	untar.Stdin = bytes.NewReader(decrypt(archive))
	if output, err := untar.CombinedOutput(); err != nil {
		t.Fatalf("extract: %v %s", err, output)
	}
	check := exec.Command("sha256sum", "--check", "SHA256SUMS")
	check.Dir = restored
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatalf("checksums: %v %s", err, output)
	}
	dump, err := os.ReadFile(filepath.Join(restored, "tacticalrmm.dump"))
	if err != nil || !bytes.Contains(dump, []byte("plaintext-marker")) {
		t.Fatal("database dump missing from decrypted backup", err)
	}
	listing, err := exec.Command("tar", "-tzf", filepath.Join(restored, "runtime.tar.gz")).Output()
	if err != nil || !strings.Contains(string(listing), "etc/qdt-rmm/api.env") {
		t.Fatalf("runtime archive incomplete: %v %s", err, listing)
	}
	return archive
}

func TestServerBackupAgeRoundTrip(t *testing.T) {
	agePath, err := exec.LookPath("age")
	keygen, keygenErr := exec.LookPath("age-keygen")
	if err != nil || keygenErr != nil {
		t.Skip("age and age-keygen are required")
	}
	root := t.TempDir()
	key := filepath.Join(root, "backup-key.txt")
	if output, err := exec.Command(keygen, "-o", key).CombinedOutput(); err != nil {
		t.Fatalf("age-keygen: %v %s", err, output)
	}
	recipient, err := exec.Command(keygen, "-y", key).Output()
	if err != nil {
		t.Fatal(err)
	}
	offsite := filepath.Join(root, "offsite")
	hook := filepath.Join(root, "offsite.sh")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" >"+offsite+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := runServerBackup(t, root, "BACKUP_AGE_RECIPIENT="+strings.TrimSpace(string(recipient))+"\nBACKUP_OFFSITE_CMD="+hook+"\n", filepath.Dir(agePath))
	if err != nil {
		t.Fatalf("backup failed: %v %s", err, output)
	}
	archive := encryptedBackup(t, root, ".tar.age", func(path string) []byte {
		plain, err := exec.Command(agePath, "-d", "-i", key, path).Output()
		if err != nil {
			t.Fatal("decrypt:", err)
		}
		return plain
	})
	if hooked, err := os.ReadFile(offsite); err != nil || strings.TrimSpace(string(hooked)) != archive {
		t.Fatalf("offsite hook got %q, want %q", hooked, archive)
	}
	if _, err := os.Stat(filepath.Join(root, "logger.log")); !os.IsNotExist(err) {
		t.Fatal("unexpected warning for an encrypted backup")
	}
}

func TestServerBackupGPGFallbackKeepsBackupWhenOffsiteFails(t *testing.T) {
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg is required")
	}
	// gpg-agent sockets need a short path.
	home, err := os.MkdirTemp("/tmp", "qdt-gpg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GNUPGHOME", home)
	t.Cleanup(func() {
		_ = exec.Command("gpgconf", "--kill", "gpg-agent").Run()
		_ = os.RemoveAll(home)
	})
	if output, err := exec.Command(gpg, "--batch", "--passphrase", "", "--quick-generate-key", "QDT backup test <backup@example.invalid>", "future-default", "default", "never").CombinedOutput(); err != nil {
		t.Fatalf("gpg key: %v %s", err, output)
	}
	listing, err := exec.Command(gpg, "--batch", "--with-colons", "--list-keys").Output()
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := ""
	for _, line := range strings.Split(string(listing), "\n") {
		if fields := strings.Split(line, ":"); fields[0] == "fpr" && fingerprint == "" {
			fingerprint = fields[9]
		}
	}
	root := t.TempDir()
	// No age on PATH: the gpg recipient is used.
	output, err := runServerBackup(t, root, "BACKUP_GPG_RECIPIENT="+fingerprint+"\nBACKUP_OFFSITE_CMD=false\n", filepath.Dir(gpg))
	if err == nil || !strings.Contains(output, "Offsite copy failed") {
		t.Fatalf("offsite failure must fail the run: %v %s", err, output)
	}
	encryptedBackup(t, root, ".tar.gpg", func(path string) []byte {
		plain, err := exec.Command(gpg, "--batch", "--quiet", "--decrypt", path).Output()
		if err != nil {
			t.Fatal("decrypt:", err)
		}
		return plain
	})
}

func TestServerBackupRefusesPlaintextWhenEncryptionUnavailable(t *testing.T) {
	root := t.TempDir()
	output, err := runServerBackup(t, root, "BACKUP_AGE_RECIPIENT=age1notusable\n")
	if err == nil || !strings.Contains(output, "refusing a plaintext backup") {
		t.Fatalf("missing age must stop the backup: %v %s", err, output)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "backups")); len(entries) != 0 {
		t.Fatalf("files left behind: %v", entries)
	}
}
