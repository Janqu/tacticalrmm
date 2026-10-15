package mesh

import (
	"context"
	"errors"
)

// RestartAgent uses fixed service-restart commands only. Go agent artifacts are
// standalone executables, so the legacy Inno Setup /VERYSILENT recovery path is
// inappropriate for bulk or queued tacagent recoveries.
func RestartAgent(ctx context.Context, site, username, key, node, platform string) error {
	command, shell, err := restartCommand(platform)
	if err != nil {
		return err
	}
	return RunCommands(ctx, site, username, key, node, command, shell)
}

func restartCommand(platform string) (string, int, error) {
	switch platform {
	case "windows":
		return "Restart-Service -Name tacticalrmm -Force", 2, nil
	case "linux":
		return "systemctl restart tacticalagent.service", 3, nil
	case "darwin":
		return "launchctl kickstart -k system/tacticalagent", 3, nil
	default:
		return "", 0, errors.New("unsupported recovery platform")
	}
}
