package mesh

import "testing"

func TestRecoveryCommands(t *testing.T) {
	for _, tc := range []struct {
		platform, command string
		shell             int
	}{
		{"windows", "Restart-Service -Name tacticalrmm -Force", 2},
		{"linux", "systemctl restart tacticalagent.service", 3},
		{"darwin", "launchctl kickstart -k system/tacticalagent", 3},
	} {
		command, shell, err := restartCommand(tc.platform)
		if err != nil || command != tc.command || shell != tc.shell {
			t.Fatalf("%s: %s %d %v", tc.platform, command, shell, err)
		}
	}
	if _, _, err := restartCommand("windows;evil"); err == nil {
		t.Fatal("invalid platform accepted")
	}
}
