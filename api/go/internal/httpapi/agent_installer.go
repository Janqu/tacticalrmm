package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

type installerScope struct {
	User           int64  `json:"u"`
	Site           int64  `json:"s"`
	MonitoringType string `json:"m"`
	Expires        int64  `json:"e"`
	Power          bool   `json:"p,omitempty"`
	RDP            bool   `json:"r,omitempty"`
	Ping           bool   `json:"i,omitempty"`
}

func signInstaller(scope installerScope, secret string) (string, error) {
	if len(secret) < 32 {
		return "", fiber.NewError(503, "Installer signing key is not configured.")
	}
	data, err := json.Marshal(scope)
	if err != nil {
		return "", err
	}
	body := "qdti1." + base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func verifyInstaller(token, secret string, now time.Time) (*installerScope, error) {
	fail := &accounts.AuthError{Detail: "Invalid or expired installer token."}
	parts := strings.Split(token, ".")
	if len(secret) < 32 || len(parts) != 3 || parts[0] != "qdti1" || len(token) > 1024 {
		return nil, fail
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fail
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return nil, fail
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fail
	}
	var scope installerScope
	if json.Unmarshal(data, &scope) != nil || scope.User <= 0 || scope.Site <= 0 || scope.Expires <= now.Unix() || (scope.MonitoringType != "server" && scope.MonitoringType != "workstation") {
		return nil, fail
	}
	return &scope, nil
}

func (s *Server) authenticateEnrollment(c fiber.Ctx) error {
	parts := strings.Fields(c.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Token") || !strings.HasPrefix(parts[1], "qdti1.") {
		return s.authenticate(c)
	}
	scope, err := verifyInstaller(parts[1], s.Login.SecretKey, time.Now())
	if err != nil {
		return err
	}
	p := &accounts.Principal{}
	db := s.DB.WithContext(c.Context())
	if err := db.First(&p.User, scope.User).Error; err != nil {
		return &accounts.AuthError{Detail: "Installer user is unavailable."}
	}
	if !p.User.IsActive || p.User.IsInstallerUser || p.User.AgentID != nil {
		return &accounts.AuthError{Detail: "Installer user is unavailable."}
	}
	if p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		if err := db.First(p.Role, *p.User.RoleID).Error; err != nil {
			return err
		}
	}
	c.Locals("principal", p)
	c.Locals("installerScope", scope)
	return c.Next()
}

func (s *Server) registerAgentInstaller(app *fiber.App) {
	app.Post("/agents/installer/", s.authenticate, require("can_install_agents"), s.agentInstaller)
}

func (s *Server) installerInfo(c fiber.Ctx) error {
	if scope, ok := c.Locals("installerScope").(*installerScope); ok {
		return c.JSON(fiber.Map{
			"site":            scope.Site,
			"monitoring_type": scope.MonitoringType,
			"power":           scope.Power,
			"rdp":             scope.RDP,
			"ping":            scope.Ping,
		})
	}
	return c.JSON("ok")
}

func installerURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fiber.NewError(503, "Agent API and artifact URLs must be configured.")
	}
	// URLs also appear in Windows command lines; exclude cmd expansion/metacharacters.
	if strings.Trim(raw, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:/._~-[]") != "" {
		return "", fiber.NewError(503, "Invalid agent URL configuration.")
	}
	return strings.TrimRight(raw, "/"), nil
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func installerArgs(api, token string) string {
	return fmt.Sprintf(" -m install -nomesh -api %s -auth %s", api, token)
}

func installerUIArgs(api string) string {
	return fmt.Sprintf(" -m installui -api %s", api)
}

func (s *Server) agentInstaller(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil {
		return fiber.NewError(403, forbiddenMessage)
	}
	var in struct {
		Method   string `json:"installMethod"`
		Site     int64  `json:"site"`
		Client   int64  `json:"client"`
		Expires  int    `json:"expires"`
		Type     string `json:"agenttype"`
		Platform string `json:"plat"`
		Arch     string `json:"goarch"`
		Power    int    `json:"power"`
		RDP      int    `json:"rdp"`
		Ping     int    `json:"ping"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "Invalid installer options.")
	}
	if in.Site <= 0 || in.Client <= 0 || in.Expires < 1 || in.Expires > 24 || (in.Type != "server" && in.Type != "workstation") {
		return fiber.NewError(400, "Select a site, type and validity of 1 to 24 hours.")
	}
	if in.Arch != "amd64" && in.Arch != "arm64" && in.Arch != "386" && in.Arch != "arm" {
		return fiber.NewError(400, "Unsupported architecture.")
	}
	if in.Platform != "windows" && in.Platform != "linux" && in.Platform != "darwin" && in.Platform != "freebsd" {
		return fiber.NewError(400, "Unsupported platform.")
	}
	if !((in.Platform == "windows" && (in.Arch == "amd64" || in.Arch == "386")) || ((in.Platform == "linux" || in.Platform == "darwin") && (in.Arch == "amd64" || in.Arch == "arm64"))) {
		return fiber.NewError(501, "No QDT agent artifact is available for this platform and architecture.")
	}
	if in.Method == "exe" {
		return fiber.NewError(501, "Wrapped EXE installers are not available; use the standard agent or a script.")
	}
	if in.Method != "manual" && !(in.Method == "mac" && in.Platform == "darwin") && !(in.Method == "powershell" && in.Platform == "windows") && !(in.Method == "bash" && in.Platform == "linux") && !(in.Method == "freebsd" && in.Platform == "freebsd") {
		return fiber.NewError(400, "Unsupported installation method for this platform.")
	}
	api, err := installerURL(s.AgentAPIURL)
	if err != nil {
		return err
	}
	base, err := installerURL(s.AgentArtifactBaseURL)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	if err := hasPermOnObject(db, c, true, in.Site); err != nil {
		return err
	}
	site, err := loadOrg(db, true, in.Site, false)
	if err != nil {
		return err
	}
	if site.ClientID != in.Client {
		return fiber.NewError(400, "Site does not belong to selected client.")
	}
	token, err := signInstaller(installerScope{User: p.User.ID, Site: in.Site, MonitoringType: in.Type, Expires: time.Now().Add(time.Duration(in.Expires) * time.Hour).Unix(), Power: in.Power == 1, RDP: in.RDP == 1, Ping: in.Ping == 1}, s.Login.SecretKey)
	if err != nil {
		return err
	}
	name := "qdt-rmm-agent-" + in.Platform + "-" + in.Arch
	if in.Platform == "windows" {
		name += ".exe"
	}
	artifact := base + "/" + name
	args := installerArgs(api, token)
	c.Set("Cache-Control", "no-store")
	if in.Method == "manual" {
		return c.JSON(fiber.Map{"cmd": name + installerUIArgs(api), "token": token, "url": artifact})
	}
	script := "#!/bin/sh\nset -eu\nwork=$(mktemp -d)\ntrap 'rm -rf \"$work\"' EXIT HUP INT TERM\ncurl --fail --location --proto '=https,http' " + shellQuote(artifact) + " -o \"$work/agent\"\nchmod 700 \"$work/agent\"\nif [ \"$(id -u)\" -eq 0 ]; then\n \"$work/agent\"" + args + "\nelse\n sudo \"$work/agent\"" + args + "\nfi\n"
	if in.Method == "mac" {
		return c.JSON(fiber.Map{"cmd": script, "url": artifact})
	}
	if in.Method == "powershell" {
		script = "$ErrorActionPreference = 'Stop'\n$agent = Join-Path ([System.IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString() + '.exe')\ntry {\n Invoke-WebRequest -UseBasicParsing -Uri '" + artifact + "' -OutFile $agent\n & $agent" + args + "\n if ($LASTEXITCODE -ne 0) { throw 'Agent installation failed' }\n} finally { Remove-Item -LiteralPath $agent -ErrorAction SilentlyContinue }\n"
	}
	c.Set("Content-Type", "text/plain; charset=utf-8")
	return c.SendString(script)
}
