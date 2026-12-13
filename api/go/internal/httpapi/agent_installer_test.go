package httpapi

import (
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestInstallerToken(t *testing.T) {
	secret := strings.Repeat("x", 32)
	now := time.Now()
	scope := installerScope{User: 42, Site: 7, MonitoringType: "server", Expires: now.Add(time.Hour).Unix()}
	token, err := signInstaller(scope, secret)
	if err != nil {
		t.Fatal(err)
	}
	got, err := verifyInstaller(token, secret, now)
	if err != nil || *got != scope {
		t.Fatalf("round trip: %v %v", got, err)
	}
	for _, tc := range []struct {
		token, secret string
		now           time.Time
	}{{token, "", now}, {token, strings.Repeat("y", 32), now}, {token, secret, now.Add(time.Hour)}, {token + "x", secret, now}, {"qdti2." + token, secret, now}} {
		if _, err := verifyInstaller(tc.token, tc.secret, tc.now); err == nil {
			t.Fatal("accepted invalid credential")
		}
	}
	if _, err := signInstaller(scope, ""); err == nil {
		t.Fatal("accepted empty key")
	}
}
func TestInstallerScope(t *testing.T) {
	for _, scope := range []installerScope{{Site: 2, MonitoringType: "server"}, {Site: 1, MonitoringType: "workstation"}} {
		s := &Server{}
		app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		app.Post("/", func(c fiber.Ctx) error { c.Locals("installerScope", &scope); return c.Next() }, s.enrollAgent)
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"agent_id":"agent_identifier_123456789","hostname":"test","site":1,"monitoring_type":"server","plat":"linux","goarch":"amd64"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("got %d", res.StatusCode)
		}
	}
}
func TestInstallerURL(t *testing.T) {
	for _, raw := range []string{"", "file:///tmp/agent", "https://a/x?token=1", "https://a/$(id)", "https://a/x;id", "https://a/x(id)", "https://a/%PATH%", "https://u:p@a/file", "https://a/x\ncommand"} {
		if _, err := installerURL(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	if _, err := installerURL("http://localhost:8088/downloads"); err != nil {
		t.Fatal(err)
	}
}

func TestInstallerArgsAreAgentOnlyByDefault(t *testing.T) {
	got := installerArgs("https://rmm.example.test", "token")
	for _, want := range []string{"-m install", "-nomesh", "-api https://rmm.example.test", "-auth token"} {
		if !strings.Contains(got, want) {
			t.Fatalf("installer args %q missing %q", got, want)
		}
	}
	for _, hidden := range []string{"-client-id", "-site-id", "-agent-type", "-power", "-rdp", "-ping"} {
		if strings.Contains(got, hidden) {
			t.Fatalf("installer args %q should not expose %q", got, hidden)
		}
	}
	if got := installerUIArgs("https://rmm.example.test"); got != " -m installui -nomesh" {
		t.Fatalf("installer ui args %q", got)
	}
}

func TestInstallerInfoReturnsTokenScope(t *testing.T) {
	scope := &installerScope{Site: 7, MonitoringType: "workstation", Power: true, RDP: true}
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Get("/", func(c fiber.Ctx) error { c.Locals("installerScope", scope); return c.Next() }, s.installerInfo)
	res, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	got := string(body)
	for _, want := range []string{`"site":7`, `"monitoring_type":"workstation"`, `"power":true`, `"rdp":true`, `"ping":false`} {
		if !strings.Contains(got, want) {
			t.Fatalf("installer info %s missing %s", got, want)
		}
	}
}

func TestLinuxInstallerDependencies(t *testing.T) {
	for _, tc := range []struct {
		name, uid, manager          string
		installed, fail, incomplete bool
	}{
		{name: "debian root", uid: "0", manager: "apt-get"},
		{name: "debian sudo", uid: "1000", manager: "apt-get"},
		{name: "alpine", uid: "0", manager: "apk"},
		{name: "already installed", uid: "0", manager: "apt-get", installed: true},
		{name: "package failure", uid: "0", manager: "apt-get", fail: true},
		{name: "incomplete installation", uid: "0", manager: "apt-get", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("id", "echo "+tc.uid)
			write("env", "shift\nexec \"$@\"")
			write("sudo", "echo sudo >> \"$CALLS\"\nexec \"$@\"")
			body := "echo \"$0 $*\" >> \"$CALLS\"\n"
			if tc.fail {
				body += "exit 42\n"
			}
			if !tc.fail && !tc.incomplete {
				body += `for program in Xvfb xauth xterm import xdotool xclip dbus-run-session xfce4-session xfwm4 xfce4-panel xfdesktop thunar; do
    printf '#!/bin/sh\nexit 0\n' > "$PATH/$program"
    /bin/chmod 700 "$PATH/$program"
done
`
			}
			write(tc.manager, body)
			if tc.installed {
				for _, name := range strings.Fields("Xvfb xauth xterm import xdotool xclip dbus-run-session xfce4-session xfwm4 xfce4-panel xfdesktop thunar") {
					write(name, "exit 0")
				}
			}
			cmd := exec.Command("/bin/sh", "-c", "set -eu\n"+linuxRemoteDependencies+"\necho installed")
			cmd.Env = []string{"PATH=" + dir, "CALLS=" + filepath.Join(dir, "calls")}
			out, err := cmd.CombinedOutput()
			if tc.fail || tc.incomplete {
				if tc.incomplete && !strings.Contains(string(out), "installation incomplete") {
					t.Fatalf("missing diagnosis: %s", out)
				}
				if err == nil || strings.Contains(string(out), "installed") {
					t.Fatalf("package failure ignored: %s %v", out, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("script: %s %v", out, err)
			}
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if tc.installed {
				if len(calls) != 0 {
					t.Fatalf("reinstalled dependencies: %s", calls)
				}
				return
			}
			for _, want := range []string{"xfce4-session", "xvfb", "xclip", "thunar"} {
				if !strings.Contains(string(calls), want) {
					t.Fatalf("missing %s: %s", want, calls)
				}
			}
			if tc.uid != "0" && !strings.Contains(string(calls), "sudo") {
				t.Fatal("missing elevation")
			}
		})
	}
}

// Hinter dem Reverse Proxy ist c.IP() für alle gleich; das Limit gilt je Client.
func TestSetupResolveRateLimitPerClient(t *testing.T) {
	trustTestPeer(t)
	app := fiber.New()
	(&Server{}).registerAgentInstaller(app)
	call := func(ip string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v3/setup/resolve/", strings.NewReader(`{"id":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", ip)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: status %d, want %d", ip, res.StatusCode, want)
		}
	}
	for range 30 {
		call("192.0.2.1", 400)
	}
	call("192.0.2.1", 429)
	call("192.0.2.2", 400)
}
