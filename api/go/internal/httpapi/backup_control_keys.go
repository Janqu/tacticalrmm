package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Recovery packages hold the repository key of one plan, sealed with a password.
// Passwords pass through to the agent and are neither stored nor logged; the
// backend never opens a package.

const backupControlMaxPackage = 4096

type backupControlKeyVersion struct {
	Version int    `json:"version"`
	Format  int    `json:"format"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	// The data server does not report a date yet.
	StoredAt *time.Time `json:"stored_at"`
}

type backupControlKeyStatus struct {
	ProfileID   string `json:"profile_id"`
	AgentID     string `json:"agent_id"`
	RepoID      string `json:"repo_id"`
	StorageMode string `json:"storage_mode"`
	Agent       struct {
		State    string `json:"state"` // present, missing, unknown, offline, outdated or not_checked
		Versions bool   `json:"versions"`
	} `json:"agent"`
	Online struct {
		State    string                    `json:"state"` // stored, none, unavailable or local
		Versions []backupControlKeyVersion `json:"versions"`
	} `json:"online"`
}

func (s *Server) registerBackupControlKeys(app *fiber.App, base string) {
	restore, profile := require("can_restore_backups"), base+"profiles/:profile_id/"
	app.Get(profile+"key-status/", s.authenticate, restore, s.backupControlKeyStatus)
	app.Get(profile+"key-package/:version/", s.authenticate, restore, s.auditBackupControl("key-package"), s.backupControlKeyPackage)
	app.Post(profile+"key-password/", s.authenticate, restore, s.auditBackupControl("key-password"), s.backupControlKeyPassword)
	app.Post(profile+"key-test/", s.authenticate, restore, s.auditBackupControl("key-test"), s.backupControlKeyTest)
	app.Post(profile+"key-recover/", s.authenticate, restore, s.auditBackupControl("key-recover"), s.backupControlKeyRecover)
}

func (s *Server) backupControlKeyProfile(c fiber.Ctx) (*backupControlClient, backupControlProfile, error) {
	var profile backupControlProfile
	client, id, err := s.backupControlSiteProfile(c)
	if err != nil {
		return nil, profile, err
	}
	if err = client.call(c.Context(), "GET", "/v1/profiles/"+id, "", nil, &profile); err == nil && (profile.ID != id || !backupControlUUID.MatchString(profile.RepoID)) {
		err = fiber.ErrBadGateway
	}
	if err != nil {
		client.client.CloseIdleConnections()
		return nil, profile, err
	}
	return client, profile, nil
}

type backupControlKeyGrant struct {
	DataToken     string    `json:"data_token"`
	DataURL       string    `json:"data_url"`
	KeyPackageURL string    `json:"key_package_url"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// backupControlKeyToken returns access to one package version. Tests rely on a
// read-only grant, so an older controller that ignores access=read is refused.
func backupControlKeyToken(ctx context.Context, client *backupControlClient, profile backupControlProfile, version int, write bool) (backupControlKeyGrant, error) {
	var grant backupControlKeyGrant
	object, access := "recovery", "read"
	if version > 1 {
		object += "-" + strconv.Itoa(version)
	}
	if write {
		access = "write"
	}
	path := fmt.Sprintf("/v1/profiles/%s/key-token?access=%s&version=%d", profile.ID, access, version)
	if err := client.call(ctx, "POST", path, "", nil, &grant); err != nil {
		return grant, err
	}
	origin, err := backupControlOrigin(grant.DataURL)
	if err != nil || grant.KeyPackageURL != origin+"/v1/repos/"+profile.RepoID+"/keys/"+object || !grant.ExpiresAt.After(time.Now()) || !backupControlGrantAccess(grant.DataToken, write) {
		return grant, fiber.NewError(502, "Der Controller unterstützt keine versionierten Schlüsselpakete.")
	}
	return grant, nil
}

// The data server verifies the signature; here only the scope is checked.
func backupControlGrantAccess(token string, write bool) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 8192 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Permissions []string `json:"permissions"`
	}
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		return false
	}
	read, put := false, false
	for _, p := range claims.Permissions {
		switch p {
		case "key:read":
			read = true
		case "key:write":
			put = true
		default:
			return false
		}
	}
	return read && put == write
}

// backupControlFetchPackage returns nil for a version that does not exist.
func backupControlFetchPackage(ctx context.Context, client *backupControlClient, profile backupControlProfile, grant backupControlKeyGrant, version int) ([]byte, *backupControlKeyVersion, error) {
	unavailable := fiber.NewError(502, "Datenserver nicht erreichbar oder Schlüsselpaket ungültig.")
	url := strings.TrimRight(grant.DataURL, "/") + "/v1/repos/" + profile.RepoID + "/keys/recovery"
	if version > 1 {
		url += "-" + strconv.Itoa(version)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, nil, unavailable
	}
	req.Header.Set("Authorization", "Bearer "+grant.DataToken)
	res, err := client.client.Do(req)
	if err != nil {
		return nil, nil, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return nil, nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, backupControlMaxPackage+1))
	if err != nil || res.StatusCode != 200 || len(raw) > backupControlMaxPackage {
		return nil, nil, unavailable
	}
	sum := sha256.Sum256(raw)
	var p backupRecoveryPackage
	if res.Header.Get("X-Content-SHA256") != hex.EncodeToString(sum[:]) || json.Unmarshal(raw, &p) != nil || (p.Version != 1 && p.Version != 2) || p.RepoID != profile.RepoID || len(p.Salt) != 32 || len(p.Sealed) != 72 {
		return nil, nil, unavailable
	}
	info := &backupControlKeyVersion{Version: version, Format: p.Version, Bytes: len(raw), SHA256: hex.EncodeToString(sum[:])}
	if t, err := http.ParseTime(res.Header.Get("Last-Modified")); err == nil {
		info.StoredAt = &t
	}
	return raw, info, nil
}

func backupControlStorage(profile backupControlProfile) string {
	if profile.StorageMode == "" {
		return "online"
	}
	return profile.StorageMode
}

// backupControlAgentCaps admits only agents reached over verified TLS.
func (s *Server) backupControlAgentCaps(c fiber.Ctx, agent string) (map[string]any, error) {
	if s.NATS == nil {
		return nil, fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	status, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_key_status"}, 5*time.Second)
	if err != nil {
		return nil, backupControlProblem(503, "agent_offline", "Agent nicht erreichbar.")
	}
	caps, ok := status.(map[string]any)
	if !ok || caps["secure_transport"] != true || checkResultInt(caps["protocol"]) != 2 || caps["scoped_repository_key_package"] != true {
		return nil, backupControlProblem(409, "agent_outdated", "Aktueller Agent mit sicherer Schlüsselverwaltung erforderlich.")
	}
	return caps, nil
}

func (s *Server) backupControlAgentKey(c fiber.Ctx, agent, repo string, payload map[string]string) (string, error) {
	result, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_key", "repo_id": repo, "payload": payload}, 40*time.Second)
	if err != nil {
		return "", fiber.NewError(503, "Agent hat nicht geantwortet. Stand neu laden, bevor die Aktion wiederholt wird.")
	}
	reply, ok := result.(map[string]any)
	if !ok {
		return "", fiber.ErrBadGateway
	}
	text, failed := reply["error"].(string)
	if !failed && reply["ok"] != true {
		return "", fiber.ErrBadGateway
	}
	return text, nil
}

// Agent texts are matched, never passed on.
func backupControlKeyError(text string) error {
	for _, m := range [][2]string{
		{"wrong password", "Das Kennwort öffnet dieses Schlüsselpaket nicht."},
		{"key is missing", "Auf dem Gerät fehlt der Schlüssel. Zuerst wiederherstellen."},
		{"different key", "Das Paket gehört zu einem anderen Schlüssel als dem auf dem Gerät."},
		{"local key differs", "Das Paket gehört zu einem anderen Schlüssel als dem auf dem Gerät."},
		{"different existing key", "Auf dem Gerät liegt bereits ein anderer Schlüssel; er wird nicht ersetzt."},
		{"current password required", "Das Kennwort der Version 1 stimmt nicht."},
		{"retrieval failed: HTTP 404", "Diese Version des Schlüsselpakets gibt es nicht."},
		{"publication failed", "Der Datenserver hat das Schlüsselpaket nicht angenommen."},
		{"TLS certificate verification", "Das Gerät vertraut dem Zertifikat des Datenservers nicht."},
		{"key package transfer interrupted", "Das Gerät erreicht den Datenserver nicht."},
		{"first recovery package", "Die Version 1 des Schlüsselpakets ist nicht erreichbar."},
	} {
		if strings.Contains(text, m[0]) {
			return fiber.NewError(409, m[1])
		}
	}
	return fiber.NewError(502, "Schlüsselverwaltung fehlgeschlagen; Agent-Protokoll prüfen.")
}

// backupControlKeyStatus reads only. With ?agent=1 the agent proves that it holds
// the key: it seals it for a random password that is forgotten at once.
func (s *Server) backupControlKeyStatus(c fiber.Ctx) error {
	client, profile, err := s.backupControlKeyProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	out := backupControlKeyStatus{ProfileID: profile.ID, AgentID: profile.AgentID, RepoID: profile.RepoID, StorageMode: backupControlStorage(profile)}
	out.Agent.State, out.Online.State, out.Online.Versions = "not_checked", "local", []backupControlKeyVersion{}
	if out.StorageMode != "local" {
		out.Online.State = "unavailable"
		ctx, cancel := context.WithTimeout(c.Context(), 15*time.Second)
		defer cancel()
		if versions, err := backupControlKeyVersions(ctx, client, profile); err == nil {
			out.Online.Versions, out.Online.State = versions, "stored"
			if len(versions) == 0 {
				out.Online.State = "none"
			}
		}
	}
	if c.Query("agent") == "1" {
		caps, err := s.backupControlAgentCaps(c, profile.AgentID)
		if err != nil {
			out.Agent.State = "offline"
			if e, ok := err.(*fiber.Error); ok && e.Code == 409 {
				out.Agent.State = "outdated"
			}
			return c.JSON(out)
		}
		out.Agent.Versions = caps["repository_key_package_versions"] == true
		var raw [32]byte
		if _, err = rand.Read(raw[:]); err != nil {
			return err
		}
		out.Agent.State = "unknown"
		text, err := s.backupControlAgentKey(c, profile.AgentID, profile.RepoID, map[string]string{"operation": "export", "password": hex.EncodeToString(raw[:])})
		if err == nil && text == "" {
			out.Agent.State = "present"
		} else if err == nil && strings.Contains(text, "key is missing") {
			out.Agent.State = "missing"
		}
	}
	return c.JSON(out)
}

// ponytail: versions are stored without gaps from here, so the first missing one
// ends the list; probe up to 99 if other tools ever skip numbers.
func backupControlKeyVersions(ctx context.Context, client *backupControlClient, profile backupControlProfile) ([]backupControlKeyVersion, error) {
	grant, err := backupControlKeyToken(ctx, client, profile, 1, false)
	if err != nil {
		return nil, err
	}
	out := []backupControlKeyVersion{}
	for version := 1; version <= 99; version++ {
		_, info, err := backupControlFetchPackage(ctx, client, profile, grant, version)
		if err != nil {
			return nil, err
		}
		if info == nil {
			break
		}
		out = append(out, *info)
	}
	return out, nil
}

func (s *Server) backupControlKeyPackage(c fiber.Ctx) error {
	version, err := strconv.Atoi(c.Params("version"))
	if err != nil || version < 1 || version > 99 {
		return fiber.ErrNotFound
	}
	client, profile, err := s.backupControlKeyProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	raw, err := backupControlStoredPackage(c.Context(), client, profile, version)
	if err != nil {
		return err
	}
	c.Set("Content-Type", "application/json")
	c.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="qdt-schluessel-%s-v%d.json"`, profile.RepoID, version))
	return c.Send(raw)
}

func backupControlStoredPackage(ctx context.Context, client *backupControlClient, profile backupControlProfile, version int) ([]byte, error) {
	if backupControlStorage(profile) == "local" {
		return nil, fiber.NewError(409, "Dieser Plan speichert nur lokal; sein Schlüsselpaket liegt beim lokalen Ziel.")
	}
	grant, err := backupControlKeyToken(ctx, client, profile, version, false)
	if err != nil {
		return nil, err
	}
	raw, _, err := backupControlFetchPackage(ctx, client, profile, grant, version)
	if err == nil && raw == nil {
		err = fiber.NewError(404, "Diese Version des Schlüsselpakets gibt es nicht.")
	}
	return raw, err
}

func backupControlKeyPasswordValid(password string) bool {
	return len(password) >= 12 && len(password) <= 1024
}

// backupControlKeyPassword stores the same key under a new password as the next
// version. Earlier versions are immutable and stay readable with their password.
func (s *Server) backupControlKeyPassword(c fiber.Ctx) error {
	var input struct {
		Version         int    `json:"version"`
		CurrentPassword string `json:"current_password"`
		Forgotten       bool   `json:"forgotten"`
		Password        string `json:"password"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if !backupControlKeyPasswordValid(input.Password) || input.Version < 2 || input.Version > 99 || (input.CurrentPassword == "") != input.Forgotten || len(input.CurrentPassword) > 1024 {
		return fiber.NewError(400, "Version 2 bis 99, neues Kennwort mit 12 bis 1024 Zeichen und das Kennwort der Version 1 erforderlich.")
	}
	client, profile, err := s.backupControlKeyProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if backupControlStorage(profile) == "local" {
		return fiber.NewError(409, "Der Agent unterstützt für rein lokale Pläne keinen Kennwortwechsel.")
	}
	// A repeated request for the version just stored is confirmed by the agent.
	if _, err = backupControlStoredPackage(c.Context(), client, profile, input.Version-1); err != nil {
		return err
	}
	caps, err := s.backupControlAgentCaps(c, profile.AgentID)
	if err != nil {
		return err
	}
	if caps["repository_key_package_versions"] != true {
		return fiber.NewError(409, "Der Agent benötigt ein Update für den Kennwortwechsel.")
	}
	grant, err := backupControlKeyToken(c.Context(), client, profile, input.Version, true)
	if err != nil {
		return err
	}
	payload := map[string]string{"operation": "publish", "password": input.Password, "key_package_url": grant.KeyPackageURL, "key_package_token": grant.DataToken}
	if input.Forgotten {
		payload["password_forgotten"] = "true"
	} else {
		payload["current_password"] = input.CurrentPassword
	}
	text, err := s.backupControlAgentKey(c, profile.AgentID, profile.RepoID, payload)
	if err != nil {
		return err
	}
	if text != "" {
		return backupControlKeyError(text)
	}
	return c.JSON(fiber.Map{"ok": true, "version": input.Version})
}

// backupControlKeyTest lets the agent open the stored package and compare it with
// its own key. The read-only grant makes any write impossible.
func (s *Server) backupControlKeyTest(c fiber.Ctx) error {
	var input struct {
		Version  int    `json:"version"`
		Password string `json:"password"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if !backupControlKeyPasswordValid(input.Password) || input.Version < 1 || input.Version > 99 {
		return fiber.NewError(400, "Version und Kennwort mit 12 bis 1024 Zeichen erforderlich.")
	}
	client, profile, err := s.backupControlKeyProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if _, err = backupControlStoredPackage(c.Context(), client, profile, input.Version); err != nil {
		return err
	}
	caps, err := s.backupControlAgentCaps(c, profile.AgentID)
	if err != nil {
		return err
	}
	if input.Version > 1 && caps["repository_key_package_versions"] != true {
		return fiber.NewError(409, "Der Agent benötigt ein Update, um spätere Versionen zu prüfen.")
	}
	grant, err := backupControlKeyToken(c.Context(), client, profile, input.Version, false)
	if err != nil {
		return err
	}
	payload := map[string]string{"operation": "publish", "password": input.Password, "key_package_url": grant.KeyPackageURL, "key_package_token": grant.DataToken}
	if input.Version > 1 {
		// Skips only the comparison with version 1; this version is compared with the local key.
		payload["password_forgotten"] = "true"
	}
	text, err := s.backupControlAgentKey(c, profile.AgentID, profile.RepoID, payload)
	if err != nil {
		return err
	}
	if text != "" {
		return backupControlKeyError(text)
	}
	return c.JSON(fiber.Map{"ok": true, "version": input.Version})
}

// backupControlKeyRecover installs the stored key on a device of the same site,
// such as the replacement of a lost one.
func (s *Server) backupControlKeyRecover(c fiber.Ctx) error {
	var input struct {
		AgentID  string `json:"agent_id"`
		Version  int    `json:"version"`
		Password string `json:"password"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if !backupControlKeyPasswordValid(input.Password) || input.Version < 1 || input.Version > 99 || !backupControlAgentID.MatchString(input.AgentID) {
		return fiber.NewError(400, "Gerät, Version und Kennwort mit 12 bis 1024 Zeichen erforderlich.")
	}
	client, profile, err := s.backupControlKeyProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	var n int64
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, input.AgentID).Count(&n).Error; err != nil {
		return fiber.ErrServiceUnavailable
	}
	if n != 1 {
		return fiber.ErrNotFound
	}
	if _, err = backupControlStoredPackage(c.Context(), client, profile, input.Version); err != nil {
		return err
	}
	caps, err := s.backupControlAgentCaps(c, input.AgentID)
	if err != nil {
		return err
	}
	if input.Version > 1 && caps["repository_key_package_versions"] != true {
		return fiber.NewError(409, "Der Agent benötigt ein Update, um spätere Versionen zu lesen.")
	}
	grant, err := backupControlKeyToken(c.Context(), client, profile, input.Version, false)
	if err != nil {
		return err
	}
	text, err := s.backupControlAgentKey(c, input.AgentID, profile.RepoID, map[string]string{"operation": "recover", "password": input.Password, "key_package_url": grant.KeyPackageURL, "key_package_token": grant.DataToken})
	if err != nil {
		return err
	}
	if text != "" {
		return backupControlKeyError(text)
	}
	return c.JSON(fiber.Map{"ok": true, "agent_id": input.AgentID})
}
