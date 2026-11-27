package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repository(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func fakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$@" >> "$QDT_TEST_DIR/args"
if [ "$1" = context ]; then
    printf '%s\n' "$QDT_TEST_HOST"
    exit 0
fi
printf '%s:%s' "${DOCKER_HOST-unset}" "${DOCKER_CONTEXT-unset}" > "$QDT_TEST_DIR/env"
/bin/cat > "$QDT_TEST_DIR/sql"
echo private-db-output
echo private-db-error >&2
exit "${QDT_TEST_EXIT:-0}"
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("QDT_TEST_DIR", dir)
	t.Setenv("DOCKER_HOST", "unix:///tmp/local-test.sock")
	t.Setenv("DOCKER_CONTEXT", "")
	return dir
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPreviewOffline(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("DOCKER_HOST", "ssh://invalid.example")
	var out bytes.Buffer
	if code := run([]string{"--root", "/missing-repository"}, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, name := range migrations {
		if !strings.Contains(out.String(), name) {
			t.Errorf("missing candidate %s", name)
		}
	}
	if !strings.Contains(out.String(), "Preview only") {
		t.Fatal("missing preview notice")
	}
}

func TestComposeInitializesUpgradeMigrations(t *testing.T) {
	compose := read(t, filepath.Join(repository(t), "compose.yaml"))
	for _, name := range migrations {
		mount := "- ./api/go/migrations/" + name + ":/docker-entrypoint-initdb.d/" + name + ":ro"
		if !strings.Contains(compose, mount+"\n") {
			t.Errorf("fresh Compose database is missing the initialization mount for %s", name)
		}
	}
}

func TestApplyAtomicBundleAndRedactedOutput(t *testing.T) {
	for _, exit := range []string{"0", "1"} {
		t.Run(exit, func(t *testing.T) {
			dir := fakeDocker(t)
			t.Setenv("QDT_TEST_EXIT", exit)
			root := repository(t)
			var out bytes.Buffer
			code := run([]string{"--root", root, "--apply"}, &out)
			if (code == 0) != (exit == "0") {
				t.Fatalf("exit %d", code)
			}
			if strings.Contains(out.String(), "private-db-") {
				t.Fatal("subprocess output leaked")
			}
			if read(t, filepath.Join(dir, "env")) != "unset:unset" {
				t.Fatal("Docker endpoint overrides retained")
			}
			args := read(t, filepath.Join(dir, "args"))
			for _, want := range []string{"--host\nunix:///tmp/local-test.sock\ncompose\n", "--project-name\nqdt-rmm\n", "exec\n-T\ndb\nsh\n-c\n", "--single-transaction", "ON_ERROR_STOP=1", "--host=/var/run/postgresql", `test "$POSTGRES_DB" = qdt_rmm`} {
				if !strings.Contains(args, want) {
					t.Errorf("missing command guard %s", want)
				}
			}
			sql, err := buildUpgradeSQL(root)
			if err != nil {
				t.Fatal(err)
			}
			if read(t, filepath.Join(dir, "sql")) != sql {
				t.Fatal("incorrect SQL input")
			}
			if strings.Contains(sql, "COMMIT;") || strings.Contains(sql, "BEGIN;") {
				t.Fatal("migration ends outer transaction")
			}
			if !strings.Contains(sql, "pg_advisory_xact_lock(1363432533, 11)") {
				t.Fatal("missing advisory lock")
			}
			if !strings.Contains(sql, "ADD COLUMN IF NOT EXISTS remote_control jsonb") {
				t.Fatal("missing remote-control migration")
			}
		})
	}
}

func TestRejectRemoteDockerBeforeExec(t *testing.T) {
	for _, host := range []string{"ssh://remote.example", "tcp://127.0.0.1:2375", "unix:///tmp/test\ninvalid"} {
		t.Run(host, func(t *testing.T) {
			dir := fakeDocker(t)
			t.Setenv("DOCKER_HOST", host)
			var out bytes.Buffer
			if run([]string{"--root", repository(t), "--apply"}, &out) != 1 {
				t.Fatal("remote endpoint accepted")
			}
			if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
				t.Fatal("executed Docker")
			}
		})
	}
}

func TestDockerContextTakesPrecedence(t *testing.T) {
	for _, host := range []string{"ssh://remote.example", "unix:///tmp/context.sock"} {
		t.Run(host, func(t *testing.T) {
			dir := fakeDocker(t)
			t.Setenv("DOCKER_CONTEXT", "selected-context")
			t.Setenv("QDT_TEST_HOST", host)
			var out bytes.Buffer
			code := run([]string{"--root", repository(t), "--apply"}, &out)
			args := read(t, filepath.Join(dir, "args"))
			if !strings.HasPrefix(args, "context\ninspect\nselected-context\n") {
				t.Fatal("context not inspected")
			}
			if strings.HasPrefix(host, "ssh:") {
				if code != 1 || strings.Contains(args, "compose") {
					t.Fatal("remote context executed")
				}
			} else if code != 0 || !strings.Contains(args, "--host\n"+host+"\ncompose\n") {
				t.Fatal("resolved endpoint not pinned")
			}
		})
	}
}

func TestMissingMigrationsFailBeforeDocker(t *testing.T) {
	dir := fakeDocker(t)
	var out bytes.Buffer
	if run([]string{"--root", t.TempDir(), "--apply"}, &out) != 1 {
		t.Fatal("missing files accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "args")); !os.IsNotExist(err) {
		t.Fatal("executed Docker")
	}
}
