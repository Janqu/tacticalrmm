package httpapi

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) backupControlRecoverySource(c fiber.Ctx, target, location string) (*backupControlClient, backupControlConnection, backupControlRun, error) {
	var run backupControlRun
	var row backupControlConnection
	site, err := s.backupControlSite(c)
	if err != nil {
		return nil, row, run, err
	}
	id, err := strconv.ParseInt(c.Params("run_id"), 10, 64)
	if err != nil || id < 1 || !backupControlAgentID.MatchString(target) {
		return nil, row, run, fiber.ErrNotFound
	}
	if location != "online" && location != "local" {
		return nil, row, run, fiber.ErrBadRequest
	}
	var ids []string
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=?", site).Pluck("agent_id", &ids).Error; err != nil {
		return nil, row, run, fiber.ErrServiceUnavailable
	}
	allowed := map[string]bool{}
	for _, id := range ids {
		allowed[id] = true
	}
	if !allowed[target] {
		return nil, row, run, fiber.ErrNotFound
	}
	if row, err = s.backupControlLoad(c, site); err != nil {
		return nil, row, run, err
	}
	if !row.Enabled {
		return nil, row, run, backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		return nil, row, run, err
	}
	client.actor = principal(c).User.Username
	fail := func(err error) (*backupControlClient, backupControlConnection, backupControlRun, error) {
		client.client.CloseIdleConnections()
		return nil, row, run, err
	}
	if err = client.identity(c.Context()); err != nil {
		return fail(err)
	}
	if err = client.call(c.Context(), "GET", "/v1/runs/"+strconv.FormatInt(id, 10), "", nil, &run); err != nil {
		return fail(err)
	}
	if run.ID != id || !backupControlRunAllowed(run, allowed) {
		return fail(fiber.ErrNotFound)
	}
	if err = backupControlRecoverySelection(run, target, location); err != nil {
		return fail(err)
	}
	return client, row, run, nil
}

func backupControlRecoverySelection(run backupControlRun, target, location string) error {
	if run.Task != nil || (run.Status != "uploaded" && run.Status != "local_complete" && !((run.Status == "failed" || run.Status == "canceled") && location == "local" && backupControlLocalProof(run))) {
		return fiber.NewError(409, "Keine abgeschlossene Sicherung oder bestätigte lokale Kopie verfügbar.")
	}
	mode := run.ProfileSnapshot.StorageMode
	if mode == "" {
		mode = "online"
	}
	if location == "online" {
		if run.Status != "uploaded" || (mode != "online" && mode != "local_then_online") {
			return fiber.NewError(409, "Keine abgeschlossene Online-Sicherung verfügbar.")
		}
	} else if location == "local" {
		if target != run.AgentID {
			return fiber.NewError(400, "Lokale Sicherungen können nur auf dem ursprünglichen Agenten gelesen werden.")
		}
		if (mode != "local" && mode != "local_then_online") || run.ProfileSnapshot.DestinationPath == "" {
			return fiber.NewError(409, "Keine lokale Sicherung verfügbar.")
		}
	} else {
		return fiber.ErrBadRequest
	}
	return nil
}

func (s *Server) backupControlRecovery(c fiber.Ctx) error {
	var input struct {
		Kind           string   `json:"kind"`
		AgentID        string   `json:"agent_id"`
		SourceLocation string   `json:"source_location"`
		RestorePath    string   `json:"restore_path"`
		Paths          []string `json:"paths"`
		// Sent only for the original location, so older controllers keep working.
		Target   string `json:"target,omitempty"`
		Conflict string `json:"conflict,omitempty"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if input.Kind != "verify" && input.Kind != "restore" {
		return fiber.ErrBadRequest
	}
	if input.Target == "" || input.Target == "new_folder" {
		input.Target, input.Conflict = "", "" // a new folder has no conflicts
	} else if input.Target != "original" || input.Kind != "restore" {
		return fiber.ErrBadRequest
	}
	original := input.Target == "original"
	if input.Kind == "restore" && !original && !backupControlRestorePath(input.RestorePath) {
		return fiber.NewError(400, "Absoluter Wiederherstellungsordner erforderlich.")
	}
	if input.Kind == "restore" && !original && backupNetworkPath(input.RestorePath) {
		return backupNetworkPathError()
	}
	if input.Kind == "verify" && (input.RestorePath != "" || len(input.Paths) > 0) {
		return fiber.NewError(400, "Prüfungen benötigen keine Dateiauswahl oder Zielpfade.")
	}
	key := c.Get("Idempotency-Key")
	if len(key) < 1 || len(key) > 128 || strings.ContainsAny(key, "\r\n\x00") {
		return fiber.NewError(400, "Idempotency-Key erforderlich (max. 128 Zeichen).")
	}
	client, row, source, err := s.backupControlRecoverySource(c, input.AgentID, input.SourceLocation)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if original {
		if err = backupControlOriginal(source, input.AgentID, input.RestorePath, &input.Conflict); err != nil {
			return err
		}
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	status, err := s.NATS.Request(c.Context(), input.AgentID, map[string]any{"func": "backup_key_status"}, 5*time.Second)
	if err != nil {
		return fiber.NewError(503, "Ziel-Agent nicht erreichbar; vor der Wiederherstellung verbinden und aktualisieren.")
	}
	caps, ok := status.(map[string]any)
	if !ok || caps["control_recovery_jobs"] != true || (input.SourceLocation == "local" && backupControlLocalProof(source) && caps["control_local_copy_recovery"] != true) {
		return fiber.NewError(409, "Ziel-Agent benötigt ein Update für sichere Prüf-/Wiederherstellungsaufträge.")
	}
	if original && caps["control_restore_original"] != true {
		return fiber.NewError(409, "Ziel-Agent benötigt ein Update für die Wiederherstellung am ursprünglichen Ort.")
	}
	ordered := backupControlRun{AgentID: input.AgentID, RepoID: source.RepoID, ProfileSnapshot: source.ProfileSnapshot,
		Task: &backupControlRecoveryTask{Kind: input.Kind, SourceRunID: source.ID, SourceAgentID: source.AgentID, SourceLocation: input.SourceLocation, RestorePath: input.RestorePath, Paths: input.Paths, Target: input.Target, Conflict: input.Conflict}}
	if input.SourceLocation == "local" {
		ordered.Task.SourceManifestSHA256 = source.LocalManifestSHA256
	}
	result, err := s.backupControlQueueRecovery(c, client, row, key, input, ordered)
	if err != nil {
		var refused *fiber.Error
		if original && errors.As(err, &refused) && refused.Code == 400 {
			return fiber.NewError(409, "Dieser Controller unterstützt die Wiederherstellung am ursprünglichen Ort noch nicht.")
		}
		return err
	}
	return c.Status(202).JSON(result)
}

// backupControlQueueRecovery notes the order before the controller hears of it, and
// accepts only an answer that says the same.
func (s *Server) backupControlQueueRecovery(c fiber.Ctx, client *backupControlClient, row backupControlConnection, key string, input any, ordered backupControlRun) (result backupControlRun, err error) {
	db := s.attachmentDB(c)
	order, err := backupControlOrderTask(db, row, ordered, principal(c).User.Username)
	if err != nil {
		return result, fiber.NewError(503, "Der Auftrag konnte nicht vermerkt werden.")
	}
	if err = client.call(c.Context(), "POST", "/v1/runs/"+strconv.FormatInt(ordered.Task.SourceRunID, 10)+"/recovery", key, input, &result); err != nil {
		if backupControlRefused(err) {
			_ = backupControlDropTask(db, order)
		}
		return result, err
	}
	if result.ID < 1 || result.ProfileSnapshot.AgentID != ordered.AgentID || result.Task == nil || backupControlTaskDigest(result) != backupControlTaskDigest(ordered) {
		_ = backupControlDropTask(db, order)
		return result, fiber.ErrBadGateway
	}
	if err = backupControlBindTask(db, row, order, result.ID); err != nil {
		return result, fiber.NewError(503, "Der Auftrag konnte nicht vermerkt werden.")
	}
	if result.Status == "queued" && s.NATS != nil {
		if origin, e := backupControlOrigin(s.backupAPIURL(c)); e == nil {
			_ = s.NATS.Publish(c.Context(), ordered.AgentID, map[string]any{"func": "backup_control", "endpoint": origin + "/qdt_backup/control/agent/"}, 5*time.Second)
		}
	}
	return result, nil
}

func (s *Server) backupControlRecoveryKey(c fiber.Ctx) error {
	var input struct {
		AgentID        string `json:"agent_id"`
		SourceLocation string `json:"source_location"`
		Password       string `json:"password"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if len(input.Password) < 12 || len(input.Password) > 1024 {
		return fiber.ErrBadRequest
	}
	client, _, source, err := s.backupControlRecoverySource(c, input.AgentID, input.SourceLocation)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	status, err := s.NATS.Request(c.Context(), input.AgentID, map[string]any{"func": "backup_key_status"}, 5*time.Second)
	if err != nil {
		return fiber.NewError(503, "Agent nicht erreichbar.")
	}
	caps, ok := status.(map[string]any)
	capability := "scoped_repository_key_package"
	if input.SourceLocation == "local" {
		capability = "local_repository_key_package"
	}
	if !ok || caps["secure_transport"] != true || checkResultInt(caps["protocol"]) != 2 || caps[capability] != true {
		return fiber.NewError(409, "Aktueller Agent mit sicherer Schlüsselverwaltung erforderlich.")
	}
	payload := map[string]string{"operation": "recover", "password": input.Password}
	if input.SourceLocation == "local" {
		payload["key_package_path"] = source.ProfileSnapshot.DestinationPath
	} else {
		var grant struct {
			DataToken     string    `json:"data_token"`
			DataURL       string    `json:"data_url"`
			KeyPackageURL string    `json:"key_package_url"`
			ExpiresAt     time.Time `json:"expires_at"`
		}
		if err = client.call(c.Context(), "POST", "/v1/runs/"+strconv.FormatInt(source.ID, 10)+"/recovery-key-token", "", nil, &grant); err != nil {
			return err
		}
		origin, err := backupControlOrigin(grant.DataURL)
		if err != nil || !backupControlUUID.MatchString(source.RepoID) || grant.KeyPackageURL != origin+"/v1/repos/"+source.RepoID+"/keys/recovery" || grant.DataToken == "" || !grant.ExpiresAt.After(time.Now()) {
			return fiber.ErrBadGateway
		}
		payload["key_package_url"], payload["key_package_token"] = grant.KeyPackageURL, grant.DataToken
	}
	reply, err := s.NATS.Request(c.Context(), input.AgentID, map[string]any{"func": "backup_key", "repo_id": source.RepoID, "payload": payload}, 30*time.Second)
	if err != nil {
		return fiber.NewError(503, "Schlüsselwiederherstellung nicht erreichbar.")
	}
	result, ok := reply.(map[string]any)
	if !ok || result["error"] != nil {
		return fiber.NewError(502, "Schlüsselwiederherstellung fehlgeschlagen; Agent-Protokoll prüfen.")
	}
	return c.JSON(fiber.Map{"ok": true, "operation": "recover"})
}

func backupControlRestorePath(path string) bool {
	// Such a path orders a database restore, which has its own checks.
	if path == "" || backupDatabaseMarker.MatchString(path) || len(path) > 4096 || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	absolute := strings.HasPrefix(path, "/") || (len(path) >= 3 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) && path[1] == ':' && (path[2] == '\\' || path[2] == '/'))
	if strings.HasPrefix(path, `\\`) {
		parts := strings.Split(strings.TrimPrefix(path, `\\`), `\`)
		absolute = len(parts) >= 2 && parts[0] != "" && parts[0] != "?" && parts[0] != "." && parts[1] != ""
	}
	if !absolute {
		return false
	}
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

// backupNetworkPath names a share (\\host\share, //host/share, \\?\UNC\, \??\UNC\).
// The device restores as SYSTEM, so such a target would hand its credentials and the
// restored data to whoever runs the share. Local backup destinations may still be shares.
func backupNetworkPath(path string) bool {
	separator := func(b byte) bool { return b == '\\' || b == '/' }
	return len(path) >= 2 && separator(path[0]) && (separator(path[1]) || path[1] == '?')
}

func backupNetworkPathError() error {
	return fiber.NewError(400, "Wiederherstellung auf Netzwerkfreigaben ist nicht erlaubt; lokalen Ordner wählen.")
}

func backupControlLocalProof(run backupControlRun) bool {
	mode := run.ProfileSnapshot.StorageMode
	return run.Task == nil && (mode == "local" || mode == "local_then_online") && run.ProfileSnapshot.DestinationPath != "" && backupBlobPattern.MatchString(run.LocalManifestSHA256)
}
