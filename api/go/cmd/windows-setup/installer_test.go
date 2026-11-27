package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestInstallerOutput(t *testing.T) {
	for _, tc := range []struct{ output, want string }{
		{"Existing installation found", "alte lokale Agent-Installation"},
		{"Installer token has expired", "Installationsfreigabe ist abgelaufen"},
		{"Old installer detected", "Agent ist veraltet"},
		{"dial tcp: lookup api.example: no such host", "DNS prüfen"},
		{"x509: certificate signed by unknown authority", "TLS-Zertifikat"},
		{"connect: connection refused", "Verbindung zur API"},
		{"Client.Timeout exceeded while awaiting headers", "Zeitlimit überschritten"},
		{"open agent.exe: Access is denied", "Windows verweigert"},
		{"file is being used by another process", "anderen Prozess"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			out := &installerOutput{}
			// Split phrases across arbitrary stdout/stderr write boundaries.
			for _, b := range []byte(tc.output) {
				out.Write([]byte{b})
			}
			if !strings.Contains(out.reason, tc.want) {
				t.Fatalf("reason = %q", out.reason)
			}
			out.Write([]byte(strings.Repeat("x", 10000)))
			if len(out.tail) > 2048 || !strings.Contains(out.reason, tc.want) {
				t.Fatal("unbounded output or lost diagnosis")
			}
		})
	}
}

func TestInstallerProgressDoesNotRepeatOrExposeOutput(t *testing.T) {
	var progress strings.Builder
	out := &installerOutput{progress: &progress}
	for _, chunk := range []string{
		"credential=secret-value Adding agent to dash",
		"board\n",
		"private response body\n",
		"Installing service...\n",
		"more private output\n",
		"Starting service...\n",
		"yet more private output\n",
	} {
		out.Write([]byte(chunk))
	}
	want := "Registrierung im RMM …\nWindows-Dienst einrichten …\nWindows-Dienst starten …\n"
	if progress.String() != want || out.stage != "Windows-Dienst starten" {
		t.Fatalf("progress = %q, stage = %q", progress.String(), out.stage)
	}
}

func TestInstallerUsesLatestMessageInOutputOrder(t *testing.T) {
	out := &installerOutput{}
	out.Write([]byte("Starting service...\nInstalling service...\n"))
	if out.stage != "Windows-Dienst einrichten" {
		t.Fatal(out.stage)
	}
	for _, chunk := range []string{"timeout\n", "x509: invalid certificate\n", "private output\n"} {
		out.Write([]byte(chunk))
	}
	if !strings.Contains(out.reason, "TLS-Zertifikat") {
		t.Fatal(out.reason)
	}
}

func TestInstallerProcess(t *testing.T) {
	for _, mode := range []string{"success", "failure", "unknown", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			if mode == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
				defer cancel()
			}
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInstallerProcessHelper$")
			command.Env = append(os.Environ(), "QDT_TEST_INSTALLER="+mode)
			err := runInstallerCommand(ctx, command)
			if mode == "success" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "secret-value") {
				t.Fatalf("missing or unsafe error: %v", err)
			}
			if mode == "failure" && (!strings.Contains(err.Error(), "Registrierung im RMM") || !strings.Contains(err.Error(), "DNS prüfen")) {
				t.Fatal(err)
			}
			if mode == "timeout" && !strings.Contains(err.Error(), "Setup-Zeitlimit") {
				t.Fatal(err)
			}
			if mode == "unknown" && !strings.Contains(err.Error(), "Exit-Code 7") {
				t.Fatal(err)
			}
		})
	}
}

func TestInstallerProcessHelper(t *testing.T) {
	mode := os.Getenv("QDT_TEST_INSTALLER")
	if mode == "" {
		return
	}
	if mode == "timeout" {
		time.Sleep(time.Minute)
	}
	if mode == "hold-output" {
		time.Sleep(8 * time.Second)
		os.Exit(0)
	}
	if mode == "spawn-output-holder" {
		child := exec.Command(os.Args[0], "-test.run=^TestInstallerProcessHelper$")
		child.Env = append(os.Environ(), "QDT_TEST_INSTALLER=hold-output")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(os.Getenv("QDT_TEST_CHILD_PID"), []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
			child.Process.Kill()
			os.Exit(2)
		}
		os.Exit(0)
	}
	if mode == "unknown" {
		fmt.Fprintln(os.Stderr, "unrecognized error with credential=secret-value")
		os.Exit(7)
	}
	fmt.Println("Adding agent to dashboard")
	fmt.Fprintln(os.Stderr, "credential=secret-value dial tcp: no such host")
	if mode == "failure" {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestInstallerStartFailure(t *testing.T) {
	command := exec.Command("/nonexistent/secret-value.exe")
	err := runInstallerCommand(context.Background(), command)
	if err == nil || !strings.Contains(err.Error(), "konnte nicht gestartet werden") || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("missing or unsafe startup error: %v", err)
	}
}

func TestInstallerStopsWaitingForInheritedOutput(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(string(data))
		if err == nil {
			if child, err := os.FindProcess(pid); err == nil {
				child.Kill()
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInstallerProcessHelper$")
	command.Env = append(os.Environ(), "QDT_TEST_INSTALLER=spawn-output-holder", "QDT_TEST_CHILD_PID="+pidFile)
	err := runInstallerCommand(ctx, command)
	if err == nil || !strings.Contains(err.Error(), "Unterprozess hält die Ausgabe offen") || ctx.Err() != nil {
		t.Fatalf("output wait was not bounded independently of setup deadline: %v", err)
	}
}
