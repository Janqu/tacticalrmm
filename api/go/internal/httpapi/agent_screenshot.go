package httpapi

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
)

// Capture the primary display in the logged-in user's session. Keep the JPEG
// below the agent's 1 MiB output limit and the broker's message limit.
const agentScreenshotScript = `Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
$bounds = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
if ($bounds.Width -lt 1 -or $bounds.Height -lt 1) { throw 'No active display' }
$source = [System.Drawing.Bitmap]::new($bounds.Width, $bounds.Height)
try {
    $graphics = [System.Drawing.Graphics]::FromImage($source)
    try { $graphics.CopyFromScreen($bounds.Left, $bounds.Top, 0, 0, $bounds.Size) }
    finally { $graphics.Dispose() }
    $width = [Math]::Min($bounds.Width, 1280)
    while ($true) {
        $height = [Math]::Max(1, [int]($bounds.Height * $width / $bounds.Width))
        $scaled = [System.Drawing.Bitmap]::new($source, [System.Drawing.Size]::new($width, $height))
        try {
            $stream = [System.IO.MemoryStream]::new()
            try {
                $scaled.Save($stream, [System.Drawing.Imaging.ImageFormat]::Jpeg)
                if ($stream.Length -le 500000) {
                    [Console]::Out.Write([Convert]::ToBase64String($stream.ToArray()))
                    break
                }
            } finally { $stream.Dispose() }
        } finally { $scaled.Dispose() }
        if ($width -le 640) { throw 'Screenshot exceeds size limit' }
        $width = [Math]::Max(640, [int]($width / 2))
    }
} finally { $source.Dispose() }`

func (s *Server) registerAgentScreenshot(app *fiber.App) {
	app.Post("/agents/:agent_id/screenshot/", s.authenticate, require("can_run_scripts"), s.takeAgentScreenshot)
}

func (s *Server) takeAgentScreenshot(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	var agent struct{ Hostname, Plat string }
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("hostname,plat").Where("id = ?", pk).Take(&agent).Error; err != nil {
		return err
	}
	if !strings.EqualFold(agent.Plat, "windows") {
		return fiber.NewError(400, "Screenshots require a Windows agent.")
	}
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging is unavailable.")
	}
	username := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: username, Agent: &agent.Hostname, AgentID: &id,
		Action: "take_screenshot", ObjectType: "agent", Message: username + " requested a screenshot from " + agent.Hostname + ".",
		DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
		return err
	}
	payload := map[string]any{"func": "runscriptfull", "timeout": 20, "script_args": []string{},
		"payload":     map[string]any{"code": agentScreenshotScript, "shell": "powershell"},
		"run_as_user": true, "env_vars": []string{}, "nushell_enable_config": false, "deno_default_permissions": ""}
	reply, err := s.NATS.Request(c.Context(), id, payload, 25*time.Second)
	if err != nil {
		if errors.Is(err, agentbus.ErrTimeout) || errors.Is(err, agentbus.ErrUnavailable) {
			return fiber.NewError(503, "Agent unavailable or screenshot timed out.")
		}
		return err
	}
	encoded, err := agentScreenshotReply(reply)
	if err != nil {
		return fiber.NewError(502, err.Error())
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"image": encoded, "mime_type": "image/jpeg"})
}

func agentScreenshotReply(reply any) (string, error) {
	result, ok := reply.(map[string]any)
	if !ok || result["retcode"] != int64(0) && result["retcode"] != 0 && result["retcode"] != uint64(0) && result["retcode"] != float64(0) {
		return "", errors.New("Agent could not capture the logged-in desktop")
	}
	encoded, ok := result["stdout"].(string)
	if !ok || len(encoded) == 0 || len(encoded) > base64.StdEncoding.EncodedLen(500000) {
		return "", errors.New("Invalid screenshot size")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) == 0 || len(data) > 500000 {
		return "", errors.New("Invalid screenshot data")
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 1280 || config.Height > 10000 {
		return "", errors.New("Invalid screenshot image")
	}
	return encoded, nil
}
