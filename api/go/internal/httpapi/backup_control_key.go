package httpapi

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) backupControlProfileKey(c fiber.Ctx) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	id := c.Params("profile_id")
	if !backupControlUUID.MatchString(id) {
		return fiber.ErrNotFound
	}
	var input struct {
		Operation string `json:"operation"`
		Password  string `json:"password"`
	}
	if err = backupControlDecode(c, &input); err != nil {
		return err
	}
	if (input.Operation != "setup" && input.Operation != "publish" && input.Operation != "recover") || len(input.Password) < 12 || len(input.Password) > 1024 {
		return fiber.NewError(400, "Operation und Kennwort mit 12 bis 1024 Zeichen erforderlich.")
	}
	row, err := s.backupControlLoad(c, site)
	if err != nil {
		return err
	}
	if !row.Enabled {
		return backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if err = client.identity(c.Context()); err != nil {
		return err
	}
	var profile backupControlProfile
	if err = client.call(c.Context(), "GET", "/v1/profiles/"+id, "", nil, &profile); err != nil {
		return err
	}
	var n int64
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, profile.AgentID).Count(&n).Error; err != nil {
		return fiber.ErrServiceUnavailable
	}
	if n != 1 {
		return fiber.ErrNotFound
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	status, err := s.NATS.Request(c.Context(), profile.AgentID, map[string]any{"func": "backup_key_status"}, 5*time.Second)
	if err != nil {
		return fiber.NewError(503, "Agent nicht erreichbar.")
	}
	payload, online, err := backupControlKeyPayload(profile, input.Operation, input.Password)
	if err != nil {
		return err
	}
	caps, ok := status.(map[string]any)
	if !ok || caps["secure_transport"] != true || checkResultInt(caps["protocol"]) != 2 || (online && caps["scoped_repository_key_package"] != true) || (payload["key_package_path"] != "" && caps["local_repository_key_package"] != true) {
		return fiber.NewError(409, "Aktueller Agent mit sicherer Backup-Control-Schlüsselverwaltung erforderlich.")
	}
	if online {
		var grant struct {
			DataToken     string    `json:"data_token"`
			DataURL       string    `json:"data_url"`
			KeyPackageURL string    `json:"key_package_url"`
			ExpiresAt     time.Time `json:"expires_at"`
		}
		if err = client.call(c.Context(), "POST", "/v1/profiles/"+id+"/key-token", "", nil, &grant); err != nil {
			return err
		}
		origin, err := backupControlOrigin(grant.DataURL)
		if err != nil || !backupControlUUID.MatchString(profile.RepoID) || grant.KeyPackageURL != origin+"/v1/repos/"+profile.RepoID+"/keys/recovery" || grant.DataToken == "" || !grant.ExpiresAt.After(time.Now()) {
			return fiber.ErrBadGateway
		}
		payload["key_package_url"], payload["key_package_token"] = grant.KeyPackageURL, grant.DataToken
	}
	result, err := s.NATS.Request(c.Context(), profile.AgentID, map[string]any{"func": "backup_key", "repo_id": profile.RepoID, "payload": payload}, 30*time.Second)
	if err != nil {
		return fiber.NewError(503, "Agent-Schlüsselverwaltung nicht erreichbar.")
	}
	reply, ok := result.(map[string]any)
	if !ok || reply["error"] != nil {
		return fiber.NewError(502, "Schlüsselverwaltung fehlgeschlagen; Agent-Protokoll prüfen.")
	}
	// A plan may switch the schedule on from now on. A lost write is repaired by repeating the setup.
	if err = s.attachmentDB(c).Exec("UPDATE qdt_backup_control_plan_member SET key_ready=true WHERE site_id=? AND agent_id=? AND profile_id=?", site, profile.AgentID, id).Error; err != nil && s.Logger != nil {
		s.Logger.Warn("backup plan key state not saved", "site_id", site, "profile_id", id)
	}
	return c.JSON(fiber.Map{"ok": true, "operation": input.Operation})
}

// Keep the key package destination identical to the immutable capture destination.
func backupControlKeyPayload(profile backupControlProfile, operation, password string) (map[string]string, bool, error) {
	payload := map[string]string{"operation": operation, "password": password}
	mode := profile.StorageMode
	if mode == "" {
		mode = "online"
	}
	if !backupControlUUID.MatchString(profile.RepoID) {
		return nil, false, fiber.ErrBadGateway
	}
	switch mode {
	case "online":
		if profile.DestinationPath != "" {
			return nil, false, fiber.NewError(409, "Altes lokales Profil benötigt ein neues Profil mit explizitem Speichermodus.")
		}
		return payload, true, nil
	case "local", "local_then_online":
		path := profile.DestinationPath
		absolute := strings.HasPrefix(path, "/") || (len(path) >= 3 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) && path[1] == ':' && (path[2] == '\\' || path[2] == '/'))
		if strings.HasPrefix(path, `\\`) {
			parts := strings.Split(strings.TrimPrefix(path, `\\`), `\`)
			absolute = len(parts) >= 2 && parts[0] != "" && parts[1] != ""
		}
		if !absolute || strings.ContainsAny(path, "\x00\r\n") {
			return nil, false, fiber.ErrBadGateway
		}
		payload["key_package_path"] = path
		return payload, mode == "local_then_online", nil
	default:
		return nil, false, fiber.ErrBadGateway
	}
}
