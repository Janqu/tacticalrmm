package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// The agent decrypts the manifest itself; the backend passes a short-lived grant for
// reading it and one page of names back. Paths are neither logged nor audited.

type backupControlProgress struct {
	Phase          string     `json:"phase"`
	BytesProcessed int64      `json:"bytes_processed"`
	BytesEstimated int64      `json:"bytes_estimated"`
	Files          int64      `json:"files"`
	Current        string     `json:"current"`
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
}

// What an agent may report; the controller adds the rest.
type backupControlProgressInput struct {
	Phase          string `json:"phase"`
	BytesProcessed int64  `json:"bytes_processed"`
	Files          int64  `json:"files"`
	Current        string `json:"current"`
}

type backupControlStorageRow struct {
	ProfileID          string     `json:"profile_id"`
	AgentID            string     `json:"agent_id"`
	Points             int64      `json:"points"`
	Oldest             *time.Time `json:"oldest"`
	Newest             *time.Time `json:"newest"`
	NewestVerified     *time.Time `json:"newest_verified"`
	BytesSource        int64      `json:"bytes_source"`
	BytesUploadedTotal int64      `json:"bytes_uploaded_total"`
}

type backupControlPoints struct {
	Points []struct {
		RunID       int64      `json:"run_id"`
		ProfileID   string     `json:"profile_id"`
		ProfileName string     `json:"profile_name"`
		FinishedAt  *time.Time `json:"finished_at"`
		Status      string     `json:"status"`
		Verified    bool       `json:"verified"`
		BytesSource int64      `json:"bytes_source"`
		Files       int64      `json:"files"`
		Locations   []string   `json:"locations"`
		SystemImage bool       `json:"system_image"`
	} `json:"points"`
	HasMore bool `json:"has_more"`
}

type backupControlEntry struct {
	Name    string     `json:"name"`
	Path    string     `json:"path"`
	Dir     bool       `json:"dir"`
	Size    int64      `json:"size"`
	ModTime *time.Time `json:"mod_time"`
}

func (s *Server) registerBackupControlBrowse(app *fiber.App, base string) {
	app.Get(base+"runs/:run_id/log/", s.authenticate, backupControlReadPermission, s.backupControlRunLog)
	app.Get(base+"storage/", s.authenticate, backupControlReadPermission, s.backupControlStorageSummary)
	app.Get(base+"agents/:agent_id/points/", s.authenticate, backupControlReadPermission, s.backupControlPoints)
	app.Post(base+"runs/:run_id/browse/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("browse"), s.backupControlBrowse)
	app.Post(base+"runs/:run_id/search/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("browse-search"), s.backupControlBrowse)
}

// backupControlSiteAgents returns the devices of a visible, enabled site.
func (s *Server) backupControlSiteAgents(c fiber.Ctx) (*backupControlClient, map[string]bool, error) {
	site, row, client, err := s.backupControlRescueClient(c)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	if !row.Enabled {
		err = backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	} else if s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=?", site).Pluck("agent_id", &ids).Error != nil {
		err = fiber.NewError(503, "Geräteprüfung nicht verfügbar.")
	}
	if err != nil {
		client.client.CloseIdleConnections()
		return nil, nil, err
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	return client, allowed, nil
}

func backupControlOutdated(err error, what string) error {
	var status *fiber.Error
	if errors.As(err, &status) && status.Code == 404 {
		return backupControlProblem(409, "controller_outdated", "Dieser Controller unterstützt "+what+" noch nicht.")
	}
	return err
}

func (s *Server) backupControlStorageSummary(c fiber.Ctx) error {
	client, allowed, err := s.backupControlSiteAgents(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	rows, out := []backupControlStorageRow{}, []backupControlStorageRow{}
	if err = client.call(c.Context(), "GET", "/v1/storage", "", nil, &rows); err != nil {
		return backupControlOutdated(err, "die Speicherübersicht")
	}
	for _, row := range rows {
		if allowed[row.AgentID] {
			out = append(out, row)
		}
	}
	return c.JSON(out)
}

func (s *Server) backupControlPoints(c fiber.Ctx) error {
	agent := c.Params("agent_id")
	if !backupControlAgentID.MatchString(agent) {
		return fiber.ErrNotFound
	}
	client, allowed, err := s.backupControlSiteAgents(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if !allowed[agent] {
		return fiber.ErrNotFound
	}
	var out backupControlPoints
	if err = client.call(c.Context(), "GET", "/v1/agents/"+agent+"/points", "", nil, &out); err != nil {
		return backupControlOutdated(err, "Wiederherstellungspunkte je Gerät")
	}
	if out.Points == nil {
		return fiber.ErrBadGateway
	}
	return c.JSON(out)
}

// Codes let the page react, for example offer to recover a missing key.
var backupControlBrowseErrors = map[string]struct {
	status int
	text   string
}{
	"agent_offline":       {503, "Das Gerät ist nicht erreichbar."},
	"agent_outdated":      {409, "Der Agent auf diesem Gerät ist zu alt zum Durchsuchen und muss aktualisiert werden."},
	"insecure":            {409, "Das Gerät ist nicht über eine geprüfte TLS-Verbindung angebunden."},
	"key_missing":         {409, "Auf diesem Gerät fehlt der Schlüssel der Sicherung. Zuerst den Schlüssel wiederherstellen."},
	"unreadable":          {409, "Die Sicherung ist auf diesem Gerät nicht lesbar; Agent-Protokoll prüfen."},
	"loading":             {503, "Das Inhaltsverzeichnis wird noch gelesen. Bitte gleich erneut versuchen."},
	"busy":                {503, "Das Gerät liest gerade das Inhaltsverzeichnis einer anderen Sicherung. Bitte gleich erneut versuchen."},
	"not_found":           {404, "Dieser Ordner ist in der Sicherung nicht enthalten."},
	"too_large":           {409, "Die Sicherung enthält zu viele Dateien zum Durchsuchen auf diesem Gerät."},
	"invalid":             {400, "Ungültige Anfrage."},
	"removed":             {409, "Diese Online-Sicherung wurde durch die Aufbewahrung entfernt."},
	"unavailable":         {409, "Die Sicherung ist zurzeit nicht lesbar, zum Beispiel während einer Wartung des Repositorys."},
	"controller_outdated": {409, "Dieser Controller unterstützt das Durchsuchen noch nicht."},
}

func backupControlBrowseError(c fiber.Ctx, code string) error {
	known, ok := backupControlBrowseErrors[code]
	if !ok {
		return fiber.ErrBadGateway
	}
	return c.Status(known.status).JSON(fiber.Map{"detail": known.text, "code": code})
}

func (s *Server) backupControlBrowse(c fiber.Ctx) error {
	payload := map[string]string{"operation": "list"}
	var target string
	if strings.HasSuffix(c.Path(), "/search/") {
		var input struct {
			AgentID        string `json:"agent_id"`
			Query          string `json:"query"`
			SourceLocation string `json:"source_location"`
		}
		if err := backupControlDecode(c, &input); err != nil {
			return err
		}
		if !utf8.ValidString(input.Query) || strings.TrimSpace(input.Query) == "" || utf8.RuneCountInString(input.Query) > 256 {
			return fiber.NewError(400, "Suchbegriff mit 1 bis 256 Zeichen erforderlich.")
		}
		target = input.AgentID
		payload = map[string]string{"operation": "search", "query": input.Query, "source_location": input.SourceLocation}
	} else {
		var input struct {
			AgentID        string `json:"agent_id"`
			Path           string `json:"path"`
			SourceLocation string `json:"source_location"`
			Cursor         string `json:"cursor"`
		}
		if err := backupControlDecode(c, &input); err != nil {
			return err
		}
		if len(input.Path) > 32<<10 || !utf8.ValidString(input.Path) || len(input.Cursor) > 20 || strings.Trim(input.Cursor, "0123456789") != "" {
			return fiber.ErrBadRequest
		}
		target = input.AgentID
		payload["path"], payload["cursor"], payload["source_location"] = input.Path, input.Cursor, input.SourceLocation
	}
	location := payload["source_location"]
	client, _, source, err := s.backupControlRecoverySource(c, target, location)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if answered, err := s.backupControlBrowsePayload(c, client, source, target, location, "control_browse", payload); answered || err != nil {
		return err
	}
	// Longer than the agent waits for its own index.
	reply, err := s.NATS.Request(c.Context(), target, map[string]any{"func": "backup_control_browse", "repo_id": source.RepoID, "id": source.ID, "payload": payload}, 50*time.Second)
	if err != nil {
		return backupControlBrowseError(c, "agent_offline")
	}
	result, ok := reply.(map[string]any)
	if !ok {
		return fiber.ErrBadGateway
	}
	if result["error"] != nil {
		code, _ := result["code"].(string)
		return backupControlBrowseError(c, code)
	}
	var out struct {
		Entries    []backupControlEntry `json:"entries"`
		NextCursor string               `json:"next_cursor"`
		Truncated  bool                 `json:"truncated"`
	}
	raw, err := json.Marshal(map[string]any{"entries": result["entries"], "next_cursor": result["next_cursor"], "truncated": result["truncated"]})
	if err != nil || json.Unmarshal(raw, &out) != nil || out.Entries == nil || len(out.Entries) > 500 {
		return fiber.ErrBadGateway
	}
	if payload["operation"] == "search" {
		return c.JSON(fiber.Map{"entries": out.Entries, "truncated": out.Truncated})
	}
	return c.JSON(fiber.Map{"entries": out.Entries, "next_cursor": out.NextCursor})
}

// backupControlBrowsePayload adds what a device needs to read a run. answered: the
// problem has been sent as an answer.
func (s *Server) backupControlBrowsePayload(c fiber.Ctx, client *backupControlClient, source backupControlRun, target, location, capability string, payload map[string]string) (answered bool, err error) {
	if location == "online" && source.PrunedAt != nil {
		return true, backupControlBrowseError(c, "removed")
	}
	if s.NATS == nil {
		return false, fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	status, err := s.NATS.Request(c.Context(), target, map[string]any{"func": "backup_key_status"}, 5*time.Second)
	if err != nil {
		return true, backupControlBrowseError(c, "agent_offline")
	}
	caps, ok := status.(map[string]any)
	if !ok || caps[capability] != true {
		return true, backupControlBrowseError(c, "agent_outdated")
	}
	if caps["secure_transport"] != true {
		return true, backupControlBrowseError(c, "insecure")
	}
	var grant struct {
		RepoID    string    `json:"repo_id"`
		DataToken string    `json:"data_token"`
		DataURL   string    `json:"data_url"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	err = client.call(c.Context(), "POST", "/v1/runs/"+strconv.FormatInt(source.ID, 10)+"/browse-grant", "", map[string]string{"agent_id": target, "source_location": location}, &grant)
	if err != nil {
		var refused *fiber.Error
		if errors.As(err, &refused) && refused.Code == 404 {
			return true, backupControlBrowseError(c, "controller_outdated") // the run itself was just read
		}
		if errors.As(err, &refused) && refused.Code == 409 {
			return true, backupControlBrowseError(c, "unavailable")
		}
		return false, err
	}
	if grant.RepoID != source.RepoID || !backupControlUUID.MatchString(source.RepoID) {
		return false, fiber.ErrBadGateway
	}
	if location == "online" {
		if _, err = backupControlOrigin(grant.DataURL); err != nil || !grant.ExpiresAt.After(time.Now()) || !backupControlReadOnly(grant.DataToken, source) {
			return false, fiber.ErrBadGateway
		}
		payload["data_token"], payload["data_url"], payload["expires_at"] = grant.DataToken, grant.DataURL, grant.ExpiresAt.UTC().Format(time.RFC3339)
	} else {
		payload["destination_path"], payload["manifest_sha256"] = source.ProfileSnapshot.DestinationPath, source.LocalManifestSHA256
	}
	return false, nil
}

// The data server verifies the signature; here only the scope is checked.
func backupControlReadOnly(token string, run backupControlRun) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 8192 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Repo        string   `json:"repo"`
		Run         string   `json:"run"`
		Permissions []string `json:"permissions"`
	}
	return err == nil && json.Unmarshal(raw, &claims) == nil && claims.Repo == run.RepoID && claims.Run == strconv.FormatInt(run.ID, 10) && len(claims.Permissions) == 1 && claims.Permissions[0] == "read"
}

// backupControlOriginal checks a restore to the recorded places.
func backupControlOriginal(source backupControlRun, target, restorePath string, conflict *string) error {
	if restorePath != "" {
		return fiber.NewError(400, "Am ursprünglichen Ort ist kein Wiederherstellungsordner möglich.")
	}
	switch *conflict {
	case "":
		*conflict = "skip"
	case "skip", "overwrite", "rename":
	default:
		return fiber.ErrBadRequest
	}
	if target != source.AgentID {
		return fiber.NewError(400, "Am ursprünglichen Ort kann nur das Gerät wiederherstellen, von dem die Sicherung stammt.")
	}
	for _, path := range source.ProfileSnapshot.Paths {
		if !backupPlanNative.MatchString(path) {
			return nil
		}
	}
	return fiber.NewError(409, "Images und andere native Quellen können nicht am ursprünglichen Ort wiederhergestellt werden.")
}
