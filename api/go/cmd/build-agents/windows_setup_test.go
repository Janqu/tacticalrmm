package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupModuleFixture(t *testing.T, dir string) string {
	t.Helper()
	module := filepath.Join(dir, "api")
	if err := os.MkdirAll(filepath.Join(module, "cmd/windows-setup"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"go.mod", "cmd/windows-setup/main_windows.go", "cmd/windows-setup/setup.go"} {
		writeFile(t, filepath.Join(module, file), "fixture", 0600)
	}
	return module
}

func TestBuildWindowsSetup(t *testing.T) {
	for _, failure := range []string{"build", "sign", "verify", ""} {
		t.Run("failure="+failure, func(t *testing.T) {
			dir := fakeTools(t)
			signingFiles(t, dir)
			signing, err := loadSigningConfig()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("QDT_TEST_FAIL", failure)
			module := setupModuleFixture(t, dir)
			output := filepath.Join(dir, "artifacts")
			if err := os.MkdirAll(filepath.Join(output, "setup-previous"), 0755); err != nil {
				t.Fatal(err)
			}
			previous := filepath.Join(output, "setup-previous/QDT-Setup.exe")
			writeFile(t, previous, "previous-good-setup", 0600)
			manifest, err := buildWindowsSetup(module, output, "https://api.example.test/", signing)
			if (err != nil) != (failure != "") {
				t.Fatalf("build result: %v", err)
			}
			if readFile(t, previous) != "previous-good-setup" {
				t.Fatal("changed previous setup")
			}
			entries, err := os.ReadDir(output)
			if err != nil {
				t.Fatal(err)
			}
			if failure != "" {
				if len(entries) != 1 {
					t.Fatal("published failed or unsigned setup")
				}
				return
			}
			var config map[string]string
			if err := json.Unmarshal([]byte(readFile(t, manifest)), &config); err != nil {
				t.Fatal(err)
			}
			hash, err := releaseFileHash(config["WINDOWS_SETUP_FILE"])
			if err != nil || hash != config["WINDOWS_SETUP_SHA256"] || config["api"] != "https://api.example.test" {
				t.Fatalf("incorrect deployment config: %v, %v", config, err)
			}
			if readFile(t, config["WINDOWS_SETUP_FILE"]) != "signed" {
				t.Fatal("published unsigned setup")
			}
			for _, path := range []string{config["WINDOWS_SETUP_FILE"], manifest, filepath.Dir(manifest)} {
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm()&0044 != 0044 {
					t.Fatalf("published setup is unreadable by the API service: %s, %v", path, err)
				}
			}
			calls := readFile(t, filepath.Join(dir, "calls"))
			for _, want := range []string{"-mod=readonly", "-X main.setupAPI=https://api.example.test", "./cmd/windows-setup", "verify"} {
				if !strings.Contains(calls, want) {
					t.Fatalf("missing build/signature check %q", want)
				}
			}
			if strings.Contains(calls, "never-in-argv") {
				t.Fatal("signing secret leaked")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(manifest), "unsigned.exe")); !os.IsNotExist(err) {
				t.Fatal("unsigned executable published")
			}
			if _, err := buildWindowsSetup(module, output, "https://api.example.test", signing); err == nil {
				t.Fatal("overwrote immutable setup")
			}
		})
	}
}

func TestWindowsSetupCommandValidation(t *testing.T) {
	dir := fakeTools(t)
	module := setupModuleFixture(t, dir)
	output := filepath.Join(dir, "artifacts")
	if _, err := buildWindowsSetup(module, output, "https://api.example.test", nil); err == nil {
		t.Fatal("unsigned setup accepted")
	}
	signingFiles(t, dir)
	signing, err := loadSigningConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, api := range []string{"http://api.example.test", "https://user:password@api.example.test", "https://api.example.test/path", "https://api.example.test?key=x", "https://api.example.test#fragment", "https://api.example.test -X main.other=x"} {
		if _, err := buildWindowsSetup(module, output, api, signing); err == nil {
			t.Fatalf("accepted unsafe API: %q", api)
		}
	}
	var out bytes.Buffer
	if result := run([]string{"--windows-setup-module", module, "--source", "/missing-agent-source", "--output", output}, &out); result != 0 {
		t.Fatalf("standalone setup build: %d %s", result, out.String())
	}
	if strings.Contains(out.String(), "never-in-") {
		t.Fatal("signing output or secret leaked")
	}
}
