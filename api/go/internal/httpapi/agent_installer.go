package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type installerScope struct {
	SetupGrant     string `json:"g,omitempty"`
	User           int64  `json:"u"`
	Site           int64  `json:"s"`
	MonitoringType string `json:"m"`
	Expires        int64  `json:"e"`
	Power          bool   `json:"p,omitempty"`
	RDP            bool   `json:"r,omitempty"`
	Ping           bool   `json:"i,omitempty"`
	// Nonce names the qdt_installer_token row (revocation, use limit). Tokens
	// issued before revocable tokens carry none and stay valid until they expire.
	Nonce string `json:"n,omitempty"`
}

const maxInstallerHours = 30 * 24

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
	if scope.Nonce != "" {
		if _, err := uuid.Parse(scope.Nonce); err != nil {
			return nil, fail
		}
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
	if scope.SetupGrant != "" {
		var count int64
		if err := db.Table("qdt_agent_setup").Where("id_hash=? AND user_id=? AND consumed_at IS NULL AND used_devices<max_devices AND expires_at>NOW()", scope.SetupGrant, scope.User).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return &accounts.AuthError{Detail: "Setup permission expired or device limit reached."}
		}
	}
	if scope.Nonce != "" {
		var count int64
		if err := db.Table("qdt_installer_token").Where("id=? AND user_id=? AND "+installerTokenUsable, scope.Nonce, scope.User).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return &accounts.AuthError{Detail: "Installer token revoked, expired or used up."}
		}
	}
	c.Locals("principal", p)
	c.Locals("installerScope", scope)
	return c.Next()
}

func (s *Server) registerAgentInstaller(app *fiber.App) {
	app.Post("/api/v3/setup/resolve/", limiter.New(limiter.Config{Max: 30, Expiration: time.Minute, KeyGenerator: loginIP}), s.resolveAgentSetup, s.authenticateEnrollment, requireEnrollment, s.agentSetupInfo)
	app.Post("/agents/installer/", s.authenticate, require("can_install_agents"), s.agentInstaller)
	app.Get("/agents/installer/artifacts/", s.authenticate, require("can_install_agents"), s.agentInstallerArtifacts)
	app.Get("/agents/installer/tokens/", s.authenticate, require("can_install_agents"), s.installerTokens)
	app.Delete("/agents/installer/tokens/:token_id/", s.authenticate, require("can_install_agents"), s.revokeInstallerToken)
}

const (
	maxInstallerUses     = 10000
	installerTokenUsable = "revoked_at IS NULL AND expires_at>NOW() AND (max_uses IS NULL OR use_count<max_uses)"
)

// consumeInstallerToken counts one enrollment inside the enrollment transaction;
// the row lock of the UPDATE serialises concurrent enrollments against max_uses.
func consumeInstallerToken(tx *gorm.DB, nonce string, user int64) error {
	result := tx.Exec("UPDATE qdt_installer_token SET use_count=use_count+1, last_used_at=NOW() WHERE id=? AND user_id=? AND "+installerTokenUsable, nonce, user)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fiber.NewError(403, "Installer token revoked, expired or used up.")
	}
	return nil
}

type installerTokenRow struct {
	ID             string     `json:"id"`
	Site           int64      `json:"site"`
	SiteName       string     `json:"site_name"`
	Client         int64      `json:"client"`
	ClientName     string     `json:"client_name"`
	MonitoringType string     `json:"monitoring_type"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	RevokedAt      *time.Time `json:"revoked_at"`
	RevokedBy      *string    `json:"revoked_by"`
	UseCount       int        `json:"use_count"`
	MaxUses        *int       `json:"max_uses"`
	LastUsedAt     *time.Time `json:"last_used_at"`
	Active         bool       `json:"active"`
}

// installerTokenScope reuses the agent scope: alias a carries site_id, s the site.
func installerTokenScope(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return agentScope(db.Table("qdt_installer_token a").Joins("JOIN clients_site s ON s.id=a.site_id").Joins("JOIN clients_client cl ON cl.id=s.client_id"), c)
}

// installerTokens lists revocable installer tokens in the caller's scope; the
// token itself is never stored, so it cannot be returned.
func (s *Server) installerTokens(c fiber.Ctx) error {
	if p := principal(c); p.User.IsInstallerUser || p.User.AgentID != nil {
		return errForbidden()
	}
	rows := []installerTokenRow{}
	// ponytail: newest 500, no paging; add paging when sites keep more live tokens.
	if err := installerTokenScope(s.DB.WithContext(c.Context()), c).Select(`a.id, a.site_id AS site, s.name AS site_name, s.client_id AS client, cl.name AS client_name,
 a.monitoring_type, a.created_by, a.created_at, a.expires_at, a.revoked_at, a.revoked_by, a.use_count, a.max_uses, a.last_used_at,
 (a.revoked_at IS NULL AND a.expires_at>NOW() AND (a.max_uses IS NULL OR a.use_count<a.max_uses)) AS active`).Order("a.created_at DESC").Limit(500).Scan(&rows).Error; err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(rows)
}

func (s *Server) revokeInstallerToken(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil {
		return errForbidden()
	}
	id := c.Params("token_id")
	if _, err := uuid.Parse(id); err != nil {
		return fiber.NewError(404, "Not found.")
	}
	return s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var row installerTokenRow
		if err := installerTokenScope(tx, c).Select("a.id, a.site_id AS site, s.name AS site_name, s.client_id AS client, cl.name AS client_name, a.revoked_at").Where("a.id=?", id).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Not found.")
			}
			return err
		}
		result := tx.Exec("UPDATE qdt_installer_token SET revoked_at=NOW(), revoked_by=? WHERE id=? AND revoked_at IS NULL", p.User.Username, id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			if err := audit.Write(tx, audit.Entry{Username: p.User.Username, Action: "installer_token_revoke", ObjectType: "site",
				Message:   p.User.Username + " revoked an installer token for " + row.ClientName + " / " + row.SiteName + ".",
				DebugInfo: map[string]any{"token_id": id, "site": row.Site, "client": row.Client, "ip": loginIP(c)}}); err != nil {
				return err
			}
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func (s *Server) agentInstallerArtifacts(c fiber.Ctx) error {
	hashes, err := loadAgentUpdateManifest(c.Context(), s.AgentArtifactBaseURL, s.LatestAgentVersion)
	if err != nil {
		return fiber.NewError(503, "Published agent manifest could not be verified.")
	}
	artifacts := []fiber.Map{}
	for _, platform := range []string{"windows", "linux", "darwin", "freebsd"} {
		for _, arch := range []string{"amd64", "386", "arm64"} {
			name, err := publishedAgentArtifact(hashes, s.LatestAgentVersion, platform, arch, true)
			if err == nil {
				artifacts = append(artifacts, fiber.Map{"platform": platform, "arch": arch, "file": name})
			}
		}
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"version": s.LatestAgentVersion, "artifacts": artifacts, "easy_setup": s.WindowsSetupFile != "" && len(s.WindowsSetupSHA256) == 64, "easy_setup_max_devices": maxSetupDevices, "max_installer_hours": maxInstallerHours})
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

func installerUIArgs(string) string {
	return " -m installui -nomesh"
}

func (s *Server) agentInstaller(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil {
		return fiber.NewError(403, forbiddenMessage)
	}
	var in struct {
		Method     string `json:"installMethod"`
		Site       int64  `json:"site"`
		Client     int64  `json:"client"`
		Expires    int    `json:"expires"`
		Type       string `json:"agenttype"`
		Platform   string `json:"plat"`
		Arch       string `json:"goarch"`
		Power      int    `json:"power"`
		RDP        int    `json:"rdp"`
		Ping       int    `json:"ping"`
		MaxDevices *int   `json:"max_devices"`
		MaxUses    *int   `json:"max_uses"`
	}
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "Invalid installer options.")
	}
	if in.Site <= 0 || in.Client <= 0 || in.Expires < 1 || in.Expires > maxInstallerHours || (in.Type != "server" && in.Type != "workstation") {
		return fiber.NewError(400, "Select a site, type and validity of 1 to 720 hours (30 days).")
	}
	if in.Arch != "amd64" && in.Arch != "arm64" && in.Arch != "386" && in.Arch != "arm" {
		return fiber.NewError(400, "Unsupported architecture.")
	}
	if in.Platform != "windows" && in.Platform != "linux" && in.Platform != "darwin" && in.Platform != "freebsd" {
		return fiber.NewError(400, "Unsupported platform.")
	}
	if !((in.Platform == "windows" && (in.Arch == "amd64" || in.Arch == "386")) || ((in.Platform == "linux" || in.Platform == "darwin" || in.Platform == "freebsd") && (in.Arch == "amd64" || in.Arch == "arm64"))) {
		return fiber.NewError(501, "No QDT agent artifact is available for this platform and architecture.")
	}
	if in.Method == "exe" && (in.Platform != "windows" || in.Arch != "amd64") {
		return fiber.NewError(400, "Easy Setup requires Windows amd64.")
	}
	if in.Method != "manual" && in.Method != "exe" && !(in.Method == "mac" && in.Platform == "darwin") && !(in.Method == "powershell" && in.Platform == "windows") && !(in.Method == "bash" && in.Platform == "linux") && !(in.Method == "freebsd" && in.Platform == "freebsd") {
		return fiber.NewError(400, "Unsupported installation method for this platform.")
	}
	if in.MaxDevices != nil && in.Method != "exe" {
		return fiber.NewError(400, "A device limit is only supported for Easy Setup.")
	}
	if in.MaxUses != nil && (in.Method == "exe" || *in.MaxUses < 1 || *in.MaxUses > maxInstallerUses) {
		return fiber.NewError(400, "Select a usage limit of 1 to 10000; Easy Setup uses its device limit instead.")
	}
	maxDevices, err := setupDeviceLimit(in.MaxDevices)
	if err != nil {
		return err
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
	scope := installerScope{User: p.User.ID, Site: in.Site, MonitoringType: in.Type, Expires: time.Now().Add(time.Duration(in.Expires) * time.Hour).Unix(), Power: in.Power == 1, RDP: in.RDP == 1, Ping: in.Ping == 1}
	if in.Method != "exe" {
		// Easy Setup only uses this token to create its own grant (qdt_agent_setup).
		scope.Nonce = uuid.NewString()
	}
	token, err := signInstaller(scope, s.Login.SecretKey)
	if err != nil {
		return err
	}
	hashes, err := loadAgentUpdateManifest(c.Context(), base, s.LatestAgentVersion)
	if err != nil {
		return fiber.NewError(503, "Published agent manifest could not be verified.")
	}
	name, err := publishedAgentArtifact(hashes, s.LatestAgentVersion, in.Platform, in.Arch, true)
	if err != nil {
		return fiber.NewError(503, "No verified installer is published for this platform and architecture.")
	}
	artifact := base + "/" + name
	if err := checkAgentArtifact(c.Context(), artifact); err != nil {
		return fiber.NewError(503, "Published installer download is unavailable. No installer was generated.")
	}
	if in.Method == "exe" {
		return s.downloadAgentSetup(c, token, maxDevices)
	}
	if err := db.Exec(`INSERT INTO qdt_installer_token(id,user_id,site_id,client_id,monitoring_type,created_by,expires_at,max_uses) VALUES(?,?,?,?,?,?,?,?)`,
		scope.Nonce, p.User.ID, in.Site, site.ClientID, in.Type, p.User.Username, time.Unix(scope.Expires, 0), in.MaxUses).Error; err != nil {
		return err
	}
	args := installerArgs(api, token)
	c.Set("Cache-Control", "no-store")
	if in.Method == "manual" {
		return c.JSON(fiber.Map{"cmd": name + installerUIArgs(api), "token": token, "url": artifact, "version": s.LatestAgentVersion, "sha256": hashes[name]})
	}
	script := "#!/bin/sh\nset -eu\nwork=$(mktemp -d)\ntrap 'rm -rf \"$work\"' EXIT HUP INT TERM\ncurl --fail --location --proto '=https,http' " + shellQuote(artifact) + " -o \"$work/agent\"\nchmod 700 \"$work/agent\"\nif [ \"$(id -u)\" -eq 0 ]; then\n \"$work/agent\"" + args + "\nelse\n sudo \"$work/agent\"" + args + "\nfi\n"
	if in.Method == "bash" {
		script = strings.Replace(script, "work=$(mktemp -d)", linuxRemoteDependencies+"\nwork=$(mktemp -d)", 1)
	}
	if in.Method == "mac" {
		script = strings.Replace(script, "chmod 700", "actual=$(shasum -a 256 \"$work/agent\" | cut -d ' ' -f 1)\n[ \"$actual\" = '"+hashes[name]+"' ] || { echo 'Agent checksum mismatch' >&2; exit 1; }\nchmod 700", 1)
		return c.JSON(fiber.Map{"cmd": script, "url": artifact})
	}
	if in.Method == "powershell" {
		script = "$ErrorActionPreference = 'Stop'\n$agent = Join-Path ([System.IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString() + '.exe')\ntry {\n Invoke-WebRequest -UseBasicParsing -Uri '" + artifact + "' -OutFile $agent\n & $agent" + args + "\n if ($LASTEXITCODE -ne 0) { throw 'Agent installation failed' }\n} finally { Remove-Item -LiteralPath $agent -ErrorAction SilentlyContinue }\n"
	}
	if in.Method == "powershell" {
		script = strings.Replace(script, " & $agent", " if ((Get-FileHash -LiteralPath $agent -Algorithm SHA256).Hash -ne '"+hashes[name]+"') { throw 'Agent checksum mismatch' }\n if ((Get-AuthenticodeSignature -LiteralPath $agent).Status -ne 'Valid') { throw 'Agent signature invalid' }\n & $agent", 1)
	} else if in.Method == "freebsd" {
		// FreeBSD/OPNsense: sha256(1) is in base; sha256sum is not guaranteed.
		script = strings.Replace(script, "chmod 700", "actual=$(sha256 -q \"$work/agent\")\n[ \"$actual\" = '"+hashes[name]+"' ] || { echo 'Agent checksum mismatch' >&2; exit 1; }\nchmod 700", 1)
	} else {
		script = strings.Replace(script, "chmod 700", "actual=$(sha256sum \"$work/agent\" | cut -d ' ' -f 1)\n[ \"$actual\" = '"+hashes[name]+"' ] || { echo 'Agent checksum mismatch' >&2; exit 1; }\nchmod 700", 1)
	}
	c.Set("Content-Type", "text/plain; charset=utf-8")
	return c.SendString(script)
}
