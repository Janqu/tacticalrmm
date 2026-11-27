package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentIncludesSupportUI(t *testing.T) {
	dir := fakeTools(t)
	source := filepath.Join(dir, "source")
	module := filepath.Join(source, "cmd", "qdt-support")
	if err := os.MkdirAll(module, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(module, "go.mod"), "module support", 0600)
	output := filepath.Join(dir, "output")
	if err := os.Mkdir(output, 0755); err != nil {
		t.Fatal(err)
	}
	signingFiles(t, dir)
	signing, err := loadSigningConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := buildAgent(source, output, "windows", "amd64", buildConfig{signing: signing}); err != nil {
		t.Fatal(err)
	}
	calls := readFile(t, filepath.Join(dir, "calls"))
	for _, expected := range []string{"-tags\nwails", "-tags\nsupportui"} {
		if !strings.Contains(calls, expected) {
			t.Fatalf("UI missing: %s", calls)
		}
	}
	if strings.Count(calls, "sign\n") != 2 {
		t.Fatalf("UI and agent must both be signed: %s", calls)
	}
	entries, err := os.ReadDir(filepath.Join(source, "agent", "supportpayload"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("build staging leaked: %v %v", entries, err)
	}
	t.Setenv("QDT_TEST_FAIL", "build")
	if err := buildAgent(source, output, "windows", "amd64", buildConfig{}); err == nil {
		t.Fatal("UI build failure accepted")
	}
	if got := readFile(t, filepath.Join(output, artifactName("windows", "amd64"))); got != "signed" {
		t.Fatal("failed rebuild replaced existing artifact")
	}
}
