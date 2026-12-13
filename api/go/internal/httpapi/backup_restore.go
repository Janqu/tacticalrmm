package httpapi

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerBackupRestoreRoutes(app *fiber.App) {
	app.Post("/qdt_backup/runs/:pk/verify/", s.authenticate, require("can_restore_backups"), s.auditBackupOperation, s.backupVerify)
	app.Post("/qdt_backup/runs/:pk/inspect/", s.authenticate, require("can_restore_backups"), s.auditBackupOperation, s.backupInspect)
	app.Get("/qdt_backup/runs/:pk/restores/", s.authenticate, requireRead("can_list_sites", "can_manage_sites"), s.backupRestores)
	app.Post("/qdt_backup/restores/:pk/cancel/", s.authenticate, require("can_restore_backups"), s.auditBackupOperation, s.backupRestoreCancel)
	app.Post("/qdt_backup/agent/restores/:pk/", s.authenticateAgentCallback, s.backupRestoreUpdate)
	app.Post("/qdt_backup/profiles/:pk/key/", s.authenticate, require("can_restore_backups"), s.auditBackupOperation, s.backupKey)
}

func (s *Server) backupVerify(c fiber.Ctx) error { return s.backupStartRestore(c, true) }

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
	c.Locals("backup_audit_target", target)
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
	payload, err := backupAccessPayload(s.DB.WithContext(c.Context()), s.backupAPIURL(c), id, targetID, run.RepoID, source)
	return target, payload, err
}

func backupAccessPayload(db *gorm.DB, apiURL string, runID, targetID int64, repoID uuid.UUID, source string) (map[string]any, error) {
	var access struct{ ID uuid.UUID }
	err := db.Raw(`INSERT INTO qdt_backup_access(id,run_id,agent_id,source,expires_at) VALUES(?,?,?,?,now()+interval '24 hours') ON CONFLICT(run_id,agent_id,source) DO UPDATE SET expires_at=EXCLUDED.expires_at RETURNING id`, uuid.New(), runID, targetID, source).Scan(&access).Error
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(apiURL, "/") + "/qdt_backup/agent/access/" + access.ID.String()
	return map[string]any{"func": "backup_restore_v2", "id": runID, "target_id": targetID, "repo_id": repoID.String(), "blob_url": base + "/blobs/", "manifest_url": base + "/manifest/"}, nil
}

func (s *Server) backupInspect(c fiber.Ctx) error {
	var request backupRestoreRequest
	if err := c.Bind().Body(&request); err != nil {
		return err
	}
	if len(request.Target) > 200 || (request.View != "" && request.View != "tree") || request.Offset < 0 || len(request.Query) > 1000 || len(request.Path) > 32768 || len(request.Folder) > 32768 || (request.Operation != "list" && request.Operation != "content") {
		return fiber.NewError(400, "Invalid browser request.")
	}
	// The agent reads backed-up files as SYSTEM: their contents are as sensitive as running a script.
	if request.Operation == "content" && !principal(c).Can("can_run_scripts") {
		return errForbidden()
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
	query := s.DB.WithContext(c.Context()).Table("qdt_backup_restore r").Select("r.*").Joins("JOIN qdt_backup_run br ON br.id=r.run_id").Joins("JOIN qdt_backup_profile p ON p.id=br.profile_id").Where("r.run_id=? AND p.site_id IN (?)", id, sites)
	if operation := c.Query("operation"); operation != "" {
		if operation != "verify" && operation != "restore" {
			return fiber.NewError(400, "Invalid operation.")
		}
		query = query.Where("r.operation=?", operation)
	}
	if source := c.Query("source"); source != "" {
		if source != "primary" && source != "replica" {
			return fiber.NewError(400, "Invalid source.")
		}
		query = query.Where("r.source=?", source)
	}
	err = query.Order("r.id DESC").Limit(20).Find(&rows).Error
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
		Start       bool   `json:"start"`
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
	cancelRequested := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var row struct {
			CancelRequestedAt    *time.Time
			Status, Destination  string
			Files, BytesRestored int64
		}
		if err := tx.Table("qdt_backup_restore").Clauses(clause.Locking{Strength: "UPDATE"}).Select("status,destination,files,bytes_restored,cancel_requested_at").Where("id=? AND agent_id=?", id, *user.AgentID).Take(&row).Error; err != nil {
			return lookupError(err, "BackupRestore")
		}
		cancelRequested = row.CancelRequestedAt != nil
		if body.Start && (body.Status != "running" || row.Status != "queued") {
			return fiber.NewError(409, "Restore start has already been claimed or is terminal.")
		}
		if row.Status != "queued" && row.Status != "running" {
			if row.Status == body.Status && row.Files == body.Files && row.BytesRestored == body.Bytes && row.Destination == body.Destination {
				return nil
			}
			return fiber.NewError(409, "Restore is already terminal.")
		}
		if body.Files < row.Files || body.Bytes < row.BytesRestored {
			return fiber.NewError(409, "Stale restore progress.")
		}
		return tx.Table("qdt_backup_restore").Where("id=? AND agent_id=?", id, *user.AgentID).Updates(map[string]any{"status": body.Status, "destination": body.Destination, "files": body.Files, "bytes_restored": body.Bytes, "error": body.Error, "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"cancel_requested": cancelRequested})
}

func (s *Server) backupRestoreCancel(c fiber.Ctx) error {
	if !operationAllowed(principal(c), "restore") {
		return errForbidden()
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var row struct {
		Agent             string
		Status            string
		CancelRequestedAt *time.Time
	}
	publish := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := s.scopedRestoreOperations(tx, c).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "r"}}).Select("a.agent_id AS agent,r.status,r.cancel_requested_at").Where("r.id=?", id).Take(&row).Error; err != nil {
			return lookupError(err, "BackupRestore")
		}
		if row.Status != "queued" && row.Status != "running" {
			return nil
		}
		if row.CancelRequestedAt != nil {
			return nil
		}
		if s.NATS == nil {
			return fiber.NewError(503, "Agent messaging unavailable.")
		}
		if err := tx.Table("qdt_backup_restore").Where("id=?", id).Update("cancel_requested_at", time.Now().UTC()).Error; err != nil {
			return err
		}
		publish = true
		return nil
	})
	if err != nil {
		return err
	}
	c.Locals("backup_audit_target", row.Agent)
	if publish {
		if err := s.NATS.Publish(c.Context(), row.Agent, map[string]any{"func": "backup_restore_cancel", "restore_id": id}, 10*time.Second); err != nil {
			return fiber.NewError(503, "Abbruchzustellung unklar. Auftrag bleibt aktiv, bis der Agent den Abschluss bestätigt.")
		}
	}
	status := row.Status
	if status == "queued" || status == "running" {
		status = "cancel_requested"
	}
	return c.Status(202).JSON(fiber.Map{"id": id, "operation_id": fmt.Sprintf("restore-%d", id), "status": status})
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
		Operation   string `json:"operation"`
		Password    string `json:"password"`
		NewPassword string `json:"new_password"`
		Package     string `json:"package"`
		Target      string `json:"target_agent"`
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
	if body.Operation == "change_password" {
		var row struct{ RecoveryPackage string }
		if err := s.DB.WithContext(c.Context()).Table("qdt_backup_profile").Select("recovery_package").Where("id=?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.RecoveryPackage == "" {
			return fiber.NewError(409, "Zuerst die Notfall-Schlüsseldatei einrichten.")
		}
		sealed, err := backupChangeKeyPassword(row.RecoveryPackage, body.Password, body.NewPassword, profile.RepoID)
		if err != nil {
			return fiber.NewError(400, err.Error())
		}
		update := s.DB.WithContext(c.Context()).Table("qdt_backup_profile").Where("id=? AND recovery_package=?", id, row.RecoveryPackage).Update("recovery_package", sealed)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return fiber.NewError(409, "Schlüsseldatei wurde zwischenzeitlich geändert. Bitte neu laden.")
		}
		return c.JSON(fiber.Map{"package": sealed})
	}
	if body.Operation == "setup" || body.Operation == "export" {
		if len(body.Password) < 12 || len(body.Password) > 1024 {
			return fiber.NewError(400, "Kennwort benötigt 12 bis 1024 Bytes.")
		}
		var sealed string
		err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			var current struct {
				RecoveryPackage string
				AgentID         *int64
			}
			if err := tx.Raw("SELECT recovery_package,agent_id FROM qdt_backup_profile WHERE id=? FOR UPDATE", id).Scan(&current).Error; err != nil {
				return err
			}
			if current.RecoveryPackage != "" {
				return fiber.NewError(409, "Schlüsseldatei bereits eingerichtet. Zum Ändern das bisherige Kennwort verwenden.")
			}
			operation := "export"
			agent := body.Target
			if body.Operation == "setup" {
				if current.AgentID == nil {
					return fiber.NewError(409, "Originalgerät fehlt. Gesicherte Schlüsseldatei importieren.")
				}
				agent = profile.Agent
				var runs int64
				if err := tx.Table("qdt_backup_run").Where("profile_id=?", id).Count(&runs).Error; err != nil {
					return err
				}
				if runs == 0 {
					operation = "prepare"
				}
			}
			if agent == "" {
				agent = profile.Agent
			}
			if _, err := s.backupTarget(c, profile.SiteID, agent); err != nil {
				return err
			}
			result, err := s.backupKeyRequest(c, agent, profile.RepoID, operation, body.Password, "")
			if err != nil {
				return err
			}
			var ok bool
			sealed, ok = result["package"].(string)
			if !ok || len(sealed) > 4096 {
				return fiber.NewError(502, "Invalid key package.")
			}
			// Authenticate the envelope before marking recovery as ready.
			if _, err := backupChangeKeyPassword(sealed, body.Password, body.Password, profile.RepoID); err != nil {
				return fiber.NewError(502, "Invalid key package.")
			}
			return tx.Table("qdt_backup_profile").Where("id=?", id).Update("recovery_package", sealed).Error
		})
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"package": sealed})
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
	if body.Operation != "import" || len(body.Password) < 12 || len(body.Password) > 1024 || len(body.Package) > 4096 {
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
	return c.JSON(result)
}
