package deploy

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeScheduleOwnership(t *testing.T) {
	output, err := exec.Command("sh", "native-schedules.sh", "--render").CombinedOutput()
	if err != nil {
		t.Fatalf("render: %v: %s", err, output)
	}
	units := map[string]string{}
	for _, block := range strings.Split(string(output), "\n# ")[1:] {
		name, body, ok := strings.Cut(block, "\n")
		if !ok || units[name] != "" {
			t.Fatalf("missing or duplicate unit: %s", name)
		}
		units[name] = body
		if strings.HasSuffix(name, ".timer") {
			if !strings.Contains(body, "Persistent=false") || strings.Contains(body, "OnBootSec=") {
				t.Fatalf("timer can replay work on startup: %s", name)
			}
		} else if !strings.Contains(body, "--value celery.service); test \"$$state\" = inactive'") || !strings.Contains(body, "--value celerybeat.service); test \"$$state\" = inactive'") || !strings.Contains(body, "ExecStart=/opt/rmm-go-trial/") {
			t.Fatalf("missing native execution or legacy ownership guard: %s", name)
		}
	}
	if len(units) != 21 {
		t.Fatalf("expected two services and nineteen timers, got %d", len(units))
	}
	for name := range units {
		for _, excluded := range []string{"mesh", "matrix", "policy", "backup"} {
			if strings.Contains(name, excluded) {
				t.Fatalf("unexpected producer: %s", name)
			}
		}
	}
	if !strings.Contains(units["qdt-rmm-native-inventory-due-digest.timer"], "OnCalendar=*-*-* 06:30:00 UTC") {
		t.Fatal("daily inventory digest schedule missing")
	}
	if units["qdt-rmm-native-refresh-client-site-checks.timer"] == "" || units["qdt-rmm-native-resolve-alerts.timer"] == "" || units["qdt-rmm-native-remove-orphaned-tasks.timer"] == "" {
		t.Fatal("current Go job timers missing")
	}
	if !strings.Contains(units["qdt-rmm-native-agent-rollout.timer"], "OnCalendar=*-*-* *:*:00 UTC") {
		t.Fatal("rollout observation timer missing")
	}
	if units["qdt-rmm-native-cache-db-fields.timer"] != "" {
		t.Fatal("retired pickle cache schedule leaked into native units")
	}
	if !strings.Contains(units["qdt-rmm-native-remove-orphaned-tasks.timer"], "OnCalendar=*-*-* 00/2:50:00 UTC") {
		t.Fatal("orphaned-task cadence changed")
	}
	if !strings.Contains(units["qdt-rmm-native-auto-approve-win-updates.timer"], "OnCalendar=*-*-* 00,08,16:02:00 UTC") ||
		!strings.Contains(units["qdt-rmm-native-agent-availability.timer"], "OnUnitActiveSec=150s") ||
		!strings.Contains(units["qdt-rmm-native-resolve-alerts.timer"], "OnUnitActiveSec=80s") {
		t.Fatal("production cadence changed")
	}
}

// Policy sync keeps its own timer (excluded above); NOTIFICATION-WORKERS.md installs these files.
func TestPolicySyncUnitsShipped(t *testing.T) {
	service, err := os.ReadFile("systemd/qdt-rmm-policy-sync.service")
	if err != nil || !strings.Contains(string(service), "ExecStart=/opt/rmm-go-trial/scheduled-jobs --job sync-policy-cache") {
		t.Fatal("policy-sync service missing or wrong job", err)
	}
	timer, err := os.ReadFile("systemd/qdt-rmm-policy-sync.timer")
	if err != nil || !strings.Contains(string(timer), "Unit=qdt-rmm-policy-sync.service") {
		t.Fatal("policy-sync timer missing", err)
	}
}

func TestNativeScheduleInstallRollback(t *testing.T) {
	source, err := os.ReadFile("native-schedules.sh")
	if err != nil {
		t.Fatal(err)
	}
	link, err := exec.LookPath("ln")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"success", "success-no-legacy", "existing", "dangling", "verify-failure", "link-failure", "reload-failure"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			units, bin := filepath.Join(root, "units"), filepath.Join(root, "bin")
			for _, dir := range []string{units, bin} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, body string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(bin, "scheduled-jobs"), "#!/bin/sh\nexit 99\n")
			if mode != "success-no-legacy" {
				write(filepath.Join(bin, "legacy-reports"), "#!/bin/sh\nexit 99\n")
			}
			write(filepath.Join(root, "jobs.env"), "")
			write(filepath.Join(bin, "id"), "#!/bin/sh\necho 0\n")
			write(filepath.Join(bin, "systemd-analyze"), "#!/bin/sh\n[ \"$MODE\" != verify-failure ]\n")
			write(filepath.Join(bin, "systemctl"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$COMMAND_LOG\"\n[ \"$MODE\" != reload-failure ]\n")
			write(filepath.Join(bin, "ln"), fmt.Sprintf("#!/bin/sh\nif [ \"$MODE\" = link-failure ]; then case \"$1\" in *native-legacy-reports.timer|*native-resolve-alerts.timer) exit 1;; esac; fi\nexec %s \"$@\"\n", link))
			script := strings.NewReplacer("/etc/systemd/system", units, "/opt/rmm-go-trial", bin, "/etc/qdt-rmm/jobs.env", filepath.Join(root, "jobs.env")).Replace(string(source))
			path := filepath.Join(root, "install.sh")
			write(path, script)
			conflict := filepath.Join(units, "qdt-rmm-native-sync-windows-tasks.timer")
			if mode == "existing" {
				write(conflict, "existing unit\n")
			}
			if mode == "dangling" {
				if err := os.Symlink("missing-unit", conflict); err != nil {
					t.Fatal(err)
				}
			}
			log := filepath.Join(root, "commands")
			cmd := exec.Command("sh", path, "--install")
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "MODE="+mode, "COMMAND_LOG="+log)
			output, err := cmd.CombinedOutput()
			success := mode == "success" || mode == "success-no-legacy"
			if (err == nil) != success {
				t.Fatalf("install: %v %s", err, output)
			}
			entries, err := os.ReadDir(units)
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			switch mode {
			case "success":
				want = 21
			case "success-no-legacy":
				want = 19
			case "existing", "dangling":
				want = 1
			}
			if len(entries) != want {
				t.Fatalf("partial installation or staging left: %v", entries)
			}
			if mode == "existing" {
				body, err := os.ReadFile(conflict)
				if err != nil || string(body) != "existing unit\n" {
					t.Fatal("existing unit modified", err)
				}
			}
			if mode == "dangling" {
				target, err := os.Readlink(conflict)
				if err != nil || target != "missing-unit" {
					t.Fatal("symlink modified", err)
				}
			}
			for _, entry := range entries {
				if success {
					info, err := entry.Info()
					if err != nil || info.Mode().Perm() != 0644 {
						t.Fatal("incorrect unit permissions", err)
					}
				}
			}
			commands, _ := os.ReadFile(log)
			for _, line := range strings.Split(strings.TrimSpace(string(commands)), "\n") {
				if line != "" && line != "daemon-reload" {
					t.Fatal("installer activated a service", line)
				}
			}
			if mode == "success-no-legacy" {
				if strings.Contains(string(output), "including legacy-reports") || !strings.Contains(string(output), "legacy-reports binary absent") {
					t.Fatal("optional legacy handling incorrect")
				}
				for _, entry := range entries {
					if strings.Contains(entry.Name(), "legacy") {
						t.Fatal("legacy units installed without binary")
					}
				}
			}
		})
	}
}

func TestNativeScheduleGuardFailsClosed(t *testing.T) {
	output, err := exec.Command("sh", "native-schedules.sh", "--render").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	controller := filepath.Join(t.TempDir(), "systemctl")
	if err := os.WriteFile(controller, []byte("#!/bin/sh\ncase \"$*\" in *celerybeat.service) printf '%s\\n' \"$BEAT\";; *) printf '%s\\n' \"$WORKER\";; esac\n[ \"$FAIL_QUERY\" = no ]\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		worker, beat, query string
		allow               bool
	}{
		{"inactive", "inactive", "no", true},
		{"active", "inactive", "no", false},
		{"inactive", "active", "no", false},
		{"deactivating", "inactive", "no", false},
		{"inactive", "activating", "no", false},
		{"failed", "inactive", "no", false},
		{"", "inactive", "no", false},
		{"inactive", "inactive", "yes", false},
	} {
		allowed, guards := true, 0
		for _, line := range strings.Split(string(output), "\n") {
			body, ok := strings.CutPrefix(line, "ExecStartPre=/bin/sh -ec '")
			if !ok {
				continue
			}
			guards++
			body = strings.TrimSuffix(body, "'")
			body = strings.NewReplacer("$$", "$", "/usr/bin/systemctl", controller).Replace(body)
			cmd := exec.Command("sh", "-ec", body)
			cmd.Env = append(os.Environ(), "WORKER="+tc.worker, "BEAT="+tc.beat, "FAIL_QUERY="+tc.query)
			if err := cmd.Run(); err != nil {
				allowed = false
			}
		}
		if guards != 4 || allowed != tc.allow {
			t.Fatalf("guard %+v: allowed=%v count=%d", tc, allowed, guards)
		}
	}
}
