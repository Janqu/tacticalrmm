package httpapi

import (
	"strconv"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func (s *Server) registerBackupRestoreRoutes(app *fiber.App) {
	app.Post("/qdt_backup/runs/:pk/inspect/", s.authenticate, require("can_manage_sites"), s.backupInspect)
	app.Get("/qdt_backup/runs/:pk/restores/", s.authenticate, requireRead("can_list_sites", "can_manage_sites"), s.backupRestores)
	app.Post("/qdt_backup/restores/:pk/cancel/", s.authenticate, require("can_manage_sites"), s.backupRestoreCancel)
	app.Post("/qdt_backup/agent/restores/:pk/", s.authenticateAgentCallback, s.backupRestoreUpdate)
	app.Post("/qdt_backup/profiles/:pk/key/", s.authenticate, require("can_manage_sites"), s.backupKey)
}

type backupRestoreRequest struct {
	Target      string   `json:"target_agent"`
	View        string   `json:"view"`
	Source      string   `json:"source"`
	Paths       []string `json:"paths"`
	Destination string   `json:"destination"`
	Operation   string   `json:"operation"`
	Path        string   `json:"path"`
	Query       string   `json:"query"`
	Folder      string   `json:"folder"`
	Offset      int64    `json:"offset"`
}

func (s *Server) backupRestorePayload(c fiber.Ctx, request backupRestoreRequest) (string, map[string]any, error) {
	id, err := identifier(c)
	if err != nil {
		return "", nil, err
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var run struct {
		ID     int64
		Agent  string
		RepoID uuid.UUID
		SiteID int64
	}
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_run r").Select("r.id,COALESCE(a.agent_id,'') AS agent,p.repo_id,p.site_id").Joins("JOIN qdt_backup_profile p ON p.id=r.profile_id").Joins("LEFT JOIN agents_agent a ON a.id=r.agent_id").Where("r.id=? AND r.status='success' AND p.site_id IN (?)", id, sites).Take(&run).Error
	if err != nil {
		return "", nil, lookupError(err, "BackupRun")
	}
	target := request.Target
	if target == "" {
		target = run.Agent
	}
	if target == "" {
		return "", nil, fiber.NewError(409, "Quell-Agent wurde gelöscht. Recovery-Agent auswählen und gesicherten Schlüssel importieren.")
	}
	targetID, err := s.backupTarget(c, run.SiteID, target)
	if err != nil {
		return "", nil, err
	}
	source := request.Source
	if source == "" {
		source = "primary"
	}
	if source != "primary" && source != "replica" {
		return "", nil, fiber.NewError(400, "Invalid restore source.")
	}
	if source == "replica" {
		var count int64
		if err := s.DB.WithContext(c.Context()).Table("qdt_backup_replica").Where("run_id=? AND status='success'", id).Count(&count).Error; err != nil {
			return "", nil, err
		}
		if count == 0 {
			return "", nil, fiber.NewError(409, "Keine vollständige Zweitkopie vorhanden.")
		}
	}
	var access struct{ ID uuid.UUID }
	err = s.DB.WithContext(c.Context()).Raw(`INSERT INTO qdt_backup_access(id,run_id,agent_id,source,expires_at) VALUES(?,?,?,?,now()+interval '24 hours') ON CONFLICT(run_id,agent_id,source) DO UPDATE SET expires_at=EXCLUDED.expires_at RETURNING id`, uuid.New(), id, targetID, source).Scan(&access).Error
	if err != nil {
		return "", nil, err
	}
	base := strings.TrimRight(s.backupAPIURL(c), "/") + "/qdt_backup/agent/access/" + access.ID.String()
	return target, map[string]any{"func": "backup_restore_v2", "id": id, "target_id": targetID, "repo_id": run.RepoID.String(), "blob_url": base + "/blobs/", "manifest_url": base + "/manifest/"}, nil
}

func (s *Server) backupInspect(c fiber.Ctx) error {
	var request backupRestoreRequest
	if err := c.Bind().Body(&request); err != nil {
		return err
	}
	if len(request.Target) > 200 || (request.View != "" && request.View != "tree") || request.Offset < 0 || len(request.Query) > 1000 || len(request.Path) > 32768 || len(request.Folder) > 32768 || (request.Operation != "list" && request.Operation != "content") {
		return fiber.NewError(400, "Invalid browser request.")
	}
	agent, payload, err := s.backupRestorePayload(c, request)
	if err != nil {
		return err
	}
	payload["func"] = "backup_inspect"
	payload["payload"] = map[string]string{"operation": request.Operation, "view": request.View, "path": request.Path, "query": request.Query, "folder": request.Folder, "offset": strconv.FormatInt(request.Offset, 10)}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	reply, err := s.NATS.Request(c.Context(), agent, payload, 65*time.Second)
	if err != nil {
		return fiber.NewError(503, "Recovery-Agent antwortet nicht. Für Dateisuche und Vorschau muss der ausgewählte Agent mit dem Backup-Schlüssel erreichbar sein.")
	}
	result, ok := reply.(map[string]any)
	if !ok {
		return fiber.NewError(502, "Invalid backup browser response.")
	}
	if message, ok := result["error"].(string); ok {
		return fiber.NewError(400, message)
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(result)
}

func (s *Server) backupRestores(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var rows []map[string]any
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_restore r").Select("r.*").Joins("JOIN qdt_backup_run br ON br.id=r.run_id").Joins("JOIN qdt_backup_profile p ON p.id=br.profile_id").Where("r.run_id=? AND p.site_id IN (?)", id, sites).Order("r.id DESC").Limit(20).Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) backupRestoreUpdate(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	var body struct {
		Status      string `json:"status"`
		Destination string `json:"destination"`
		Files       int64  `json:"files"`
		Bytes       int64  `json:"bytes_restored"`
		Error       string `json:"error"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return err
	}
	if body.Files < 0 || body.Bytes < 0 || len(body.Error) > 20000 || len(body.Destination) > 32768 || (body.Status != "running" && body.Status != "success" && body.Status != "failed" && body.Status != "canceled") {
		return fiber.NewError(400, "Invalid restore status.")
	}
	result := s.DB.WithContext(c.Context()).Table("qdt_backup_restore").Where("id=? AND agent_id=? AND status IN ('queued','running')", id, *user.AgentID).Updates(map[string]any{"status": body.Status, "destination": body.Destination, "files": body.Files, "bytes_restored": body.Bytes, "error": body.Error, "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fiber.NewError(409, "Restore is no longer active.")
	}
	return c.JSON("ok")
}

func (s *Server) backupRestoreCancel(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var row struct{ Agent string }
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_restore r").Select("a.agent_id AS agent").Joins("JOIN agents_agent a ON a.id=r.agent_id").Where("r.id=? AND r.status IN ('queued','running') AND a.site_id IN (?)", id, sites).Take(&row).Error
	if err != nil {
		return lookupError(err, "BackupRestore")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	if err := s.NATS.Publish(c.Context(), row.Agent, map[string]any{"func": "backup_restore_cancel", "restore_id": id}, 10*time.Second); err != nil {
		return fiber.NewError(503, "Agent nicht erreichbar.")
	}
	if err := s.DB.WithContext(c.Context()).Table("qdt_backup_restore").Where("id=? AND status IN ('queued','running')", id).Updates(map[string]any{"status": "canceled", "updated_at": time.Now().UTC()}).Error; err != nil {
		return err
	}
	return c.JSON("ok")
}

func (s *Server) backupKey(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var profile backupProfile
	if err := s.backupProfileQuery(c).Where("p.id=?", id).Take(&profile).Error; err != nil {
		return lookupError(err, "BackupProfile")
	}
	var body struct {
		Operation string `json:"operation"`
		Password  string `json:"password"`
		Package   string `json:"package"`
		Target    string `json:"target_agent"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	if body.Operation == "download" {
		var row struct{ RecoveryPackage string }
		if err := s.DB.WithContext(c.Context()).Table("qdt_backup_profile").Select("recovery_package").Where("id=?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.RecoveryPackage == "" {
			return fiber.NewError(404, "Noch keine verschlüsselte Schlüsseldatei hinterlegt.")
		}
		return c.JSON(fiber.Map{"package": row.RecoveryPackage})
	}
	target := body.Target
	if target == "" && profile.AgentID != 0 {
		target = profile.Agent
	}
	if _, err := s.backupTarget(c, profile.SiteID, target); err != nil {
		return err
	}
	if body.Operation == "copy" {
		source := ""
		if profile.AgentID != 0 {
			source = profile.Agent
		}
		if err := s.backupCopyKey(c, profile.RepoID, source, target); err != nil {
			return err
		}
		return c.JSON(fiber.Map{"ok": true})
	}
	if (body.Operation != "export" && body.Operation != "import") || len(body.Password) < 12 || len(body.Password) > 1024 || len(body.Package) > 4096 {
		return fiber.NewError(400, "Schlüssel-Passwort benötigt mindestens 12 Zeichen.")
	}
	if body.Operation == "import" && body.Package == "" {
		var row struct{ RecoveryPackage string }
		if err := s.DB.WithContext(c.Context()).Table("qdt_backup_profile").Select("recovery_package").Where("id=?", id).Take(&row).Error; err != nil {
			return err
		}
		body.Package = row.RecoveryPackage
	}
	result, err := s.backupKeyRequest(c, target, profile.RepoID, body.Operation, body.Password, body.Package)
	if err != nil {
		return err
	}
	if body.Operation == "export" {
		sealed, ok := result["package"].(string)
		if !ok || len(sealed) > 4096 {
			return fiber.NewError(502, "Invalid key package.")
		}
		if err := s.DB.WithContext(c.Context()).Table("qdt_backup_profile").Where("id=?", id).Update("recovery_package", sealed).Error; err != nil {
			return err
		}
	}
	return c.JSON(result)
}
