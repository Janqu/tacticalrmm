package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (s *Server) registerBackupArchiveRoutes(app *fiber.App) {
	app.Get("/qdt_backup/recovery-agents/", s.authenticate, require("can_restore_backups"), s.backupRecoveryAgents)
	app.Post("/qdt_backup/profiles/:pk/archive/", s.authenticate, require("can_manage_sites"), s.backupArchive)
	app.Get("/qdt_backup/destinations/", s.authenticate, require("can_manage_sites"), s.backupDestinations)
	app.Post("/qdt_backup/destinations/", s.authenticate, require("can_manage_sites"), s.backupSaveDestination)
	app.Delete("/qdt_backup/destinations/:pk/", s.authenticate, require("can_manage_sites"), s.backupDeleteDestination)
	app.Get("/qdt_backup/agent/access/:access/manifest/", s.authenticateAgentCallback, s.backupAccessObject)
	app.Get("/qdt_backup/agent/access/:access/blobs/:blob/", s.authenticateAgentCallback, s.backupAccessObject)
}

func (s *Server) backupRecoveryAgents(c fiber.Ctx) error {
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	query := s.DB.WithContext(c.Context()).Table("agents_agent a").Select("a.agent_id,a.hostname,a.plat,a.version,cs.name AS site,cl.name AS client").Joins("JOIN clients_site cs ON cs.id=a.site_id").Joins("JOIN clients_client cl ON cl.id=cs.client_id").Where("a.site_id IN (?)", sites)
	if id := c.Query("profile"); id != "" {
		var profile backupProfile
		if err := s.backupProfileQuery(c).Where("p.id=?", id).Take(&profile).Error; err != nil {
			return lookupError(err, "BackupProfile")
		}
		query = query.Where("cs.client_id=(SELECT client_id FROM clients_site WHERE id=?)", profile.SiteID)
	}
	var rows []map[string]any
	if err := query.Order("cl.name,a.hostname").Limit(5000).Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(rows)
}

type backupDestination struct {
	LanAddress string `json:"lan_address"`
	ID         int64  `json:"id"`
	AgentID    int64  `json:"-"`
	Agent      string `json:"agent"`
	Hostname   string `json:"hostname"`
	Client     string `json:"client"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Enabled    bool   `json:"enabled"`
	Profiles   int64  `json:"profiles"`
}

func (s *Server) backupDestinationQuery(c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	return s.DB.WithContext(c.Context()).Table("qdt_backup_destination d").Select("d.*,a.agent_id AS agent,a.hostname,cl.name AS client,(SELECT count(*) FROM qdt_backup_profile p WHERE p.replica_agent_id=d.agent_id AND p.replica_path=d.path) AS profiles").Joins("JOIN agents_agent a ON a.id=d.agent_id").Joins("JOIN clients_site cs ON cs.id=a.site_id").Joins("JOIN clients_client cl ON cl.id=cs.client_id").Where("a.site_id IN (?)", sites)
}

func (s *Server) backupDestinations(c fiber.Ctx) error {
	query := s.backupDestinationQuery(c)
	if source := c.Query("source"); source != "" {
		sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
		query = query.Where("d.enabled AND a.agent_id<>? AND cs.client_id IN (SELECT ss.client_id FROM agents_agent src JOIN clients_site ss ON ss.id=src.site_id WHERE src.agent_id=? AND src.site_id IN (?))", source, source, sites)
	}
	var rows []backupDestination
	if err := query.Order("cl.name,a.hostname,d.name").Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(rows)
}

func validBackupDestinationPath(value string) bool {
	normalized := strings.ReplaceAll(value, "\\", "/")
	absolute := strings.HasPrefix(normalized, "/") || (len(normalized) > 3 && normalized[1] == ':' && normalized[2] == '/' && ((normalized[0] >= 'A' && normalized[0] <= 'Z') || (normalized[0] >= 'a' && normalized[0] <= 'z')))
	if !absolute || len(value) > 1000 || strings.ContainsAny(value, "\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return false
		}
	}
	return path.Clean(normalized) != "/"
}

func (s *Server) backupSaveDestination(c fiber.Ctx) error {
	var body struct {
		LanAddress string `json:"lan_address"`
		Agent      string `json:"agent"`
		Name       string `json:"name"`
		Path       string `json:"path"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return err
	}
	if body.LanAddress != "" && !validBackupLANAddress(body.LanAddress) {
		return fiber.NewError(400, "LAN-Adresse benötigt eine private IP mit Port, z. B. 192.168.1.20:9447.")
	}
	body.Name = strings.TrimSpace(body.Name)
	body.Path = strings.TrimSpace(body.Path)
	if body.Name == "" || len(body.Name) > 120 || !validBackupDestinationPath(body.Path) {
		return fiber.NewError(400, "Name und ein absoluter Speicherordner sind erforderlich; kein Wurzelverzeichnis verwenden.")
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var agent struct {
		ID      int64
		AgentID string
	}
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("id,agent_id").Where("agent_id=? AND site_id IN (?)", body.Agent, sites).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	reply, err := s.NATS.Request(c.Context(), agent.AgentID, map[string]any{"func": "backup_destination_check", "payload": map[string]string{"path": body.Path}}, 15*time.Second)
	if err != nil {
		return fiber.NewError(503, "Ziel-Agent nicht erreichbar oder noch nicht aktualisiert.")
	}
	result, ok := reply.(map[string]any)
	if !ok || result["ok"] != true {
		return fiber.NewError(400, "Speicherordner nicht beschreibbar. Pfad, Mount und Agent-Version prüfen.")
	}
	var id int64
	if err := s.DB.WithContext(c.Context()).Raw(`INSERT INTO qdt_backup_destination(agent_id,name,path,lan_address) VALUES(?,?,?,?) ON CONFLICT(agent_id,path) DO UPDATE SET name=EXCLUDED.name,lan_address=EXCLUDED.lan_address,enabled=true RETURNING id`, agent.ID, body.Name, body.Path, body.LanAddress).Scan(&id).Error; err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id, "verified": true})
}

func (s *Server) backupDeleteDestination(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var dest backupDestination
	if err := s.backupDestinationQuery(c).Where("d.id=?", id).Take(&dest).Error; err != nil {
		return lookupError(err, "BackupDestination")
	}
	if dest.Profiles > 0 {
		return fiber.NewError(409, "Dieser Speicher wird noch von Backup-Profilen verwendet. Zuerst deren Zweitkopie-Ziel ändern.")
	}
	if err := s.DB.WithContext(c.Context()).Exec("DELETE FROM qdt_backup_destination WHERE id=?", id).Error; err != nil {
		return err
	}
	return c.JSON("ok")
}

func (s *Server) backupArchive(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	returnErr := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var p backupProfile
		if err := s.backupProfileQueryDB(tx, c).Where("p.id=?", id).Take(&p).Error; err != nil {
			return lookupError(err, "BackupProfile")
		}
		if active, err := backupProfileHasActiveRun(tx, id); err != nil {
			return err
		} else if active {
			return fiber.NewError(409, "Laufendes Backup zuerst abschließen oder abbrechen.")
		}
		return tx.Table("qdt_backup_profile").Where("id=?", id).Updates(map[string]any{"archived_at": time.Now().UTC(), "enabled": false, "updated_at": time.Now().UTC()}).Error
	})
	if returnErr != nil {
		return returnErr
	}
	return c.JSON("ok")
}

// Every read is bound to an authenticated recovery device, one snapshot and a lease.
func (s *Server) backupAccessObject(c fiber.Ctx) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	id, err := uuid.Parse(c.Params("access"))
	if err != nil {
		return fiber.NewError(404, "Not found.")
	}
	var access struct {
		RunID  int64
		RepoID uuid.UUID
		Source string
	}
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_access x").Select("x.run_id,x.source,p.repo_id").Joins("JOIN qdt_backup_run r ON r.id=x.run_id").Joins("JOIN qdt_backup_profile p ON p.id=r.profile_id").Joins("JOIN clients_site owner ON owner.id=p.site_id").Joins("JOIN agents_agent recovery ON recovery.id=x.agent_id").Joins("JOIN clients_site target ON target.id=recovery.site_id").Where("x.id=? AND x.agent_id=? AND x.expires_at>now() AND r.status='success' AND owner.client_id=target.client_id", id, *user.AgentID).Take(&access).Error
	if err != nil {
		return lookupError(err, "BackupAccess")
	}
	if access.Source == "replica" {
		return s.backupReadReplica(c, access.RunID)
	}
	if c.Params("blob") != "" {
		blob, err := backupBlobID(c)
		if err != nil {
			return err
		}
		return s.backupReadBlob(c, access.RepoID, blob)
	}
	return s.backupReadManifest(c, access.RunID, access.RepoID)
}

func (s *Server) backupTarget(c fiber.Ctx, siteID int64, agent string) (int64, error) {
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var row struct{ ID int64 }
	err := s.DB.WithContext(c.Context()).Table("agents_agent a").Select("a.id").Joins("JOIN clients_site cs ON cs.id=a.site_id").Where("a.agent_id=? AND a.site_id IN (?) AND cs.client_id=(SELECT client_id FROM clients_site WHERE id=?)", agent, sites, siteID).Take(&row).Error
	if err != nil {
		return 0, lookupError(err, "RecoveryAgent")
	}
	return row.ID, nil
}

func (s *Server) backupCopyKey(c fiber.Ctx, repo uuid.UUID, source, target string) error {
	if source == target {
		return nil
	}
	if source == "" {
		return fiber.NewError(409, "Quell-Agent wurde gelöscht. Gesicherte Schlüsseldatei auf dem Ziel-Agenten importieren.")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	password := base64.RawURLEncoding.EncodeToString(secret)
	packageData, err := s.backupKeyRequest(c, source, repo, "export", password, "")
	if err != nil {
		return err
	}
	sealed, ok := packageData["package"].(string)
	if !ok {
		return fiber.NewError(502, "Invalid key package.")
	}
	_, err = s.backupKeyRequest(c, target, repo, "import", password, sealed)
	return err
}

func (s *Server) backupKeyRequest(c fiber.Ctx, agent string, repo uuid.UUID, operation, password, packageData string) (map[string]any, error) {
	if s.NATS == nil {
		return nil, fiber.NewError(503, "Agent messaging unavailable.")
	}
	if agent == "" {
		return nil, fiber.NewError(409, "Für diesen Vorgang einen erreichbaren Recovery-Agenten auswählen.")
	}
	c.Locals("backup_audit_target", agent)
	reply, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_key", "repo_id": repo.String(), "payload": map[string]string{"operation": operation, "password": password, "package": packageData}}, 30*time.Second)
	if err != nil {
		return nil, fiber.NewError(503, "Agent nicht erreichbar. Bei Geräteverlust die gesicherte Schlüsseldatei importieren.")
	}
	result, ok := reply.(map[string]any)
	if !ok {
		return nil, fiber.NewError(502, "Invalid key response.")
	}
	if message, ok := result["error"].(string); ok {
		return nil, fiber.NewError(400, message)
	}
	return result, nil
}

func (s *Server) backupReadBlob(c fiber.Ctx, repo uuid.UUID, blob string) error {
	var row struct{ Content []byte }
	err := s.DB.WithContext(c.Context()).Table("qdt_backup_blob").Select("content").Where("repo_id=? AND blob_id=? AND size > 0 AND octet_length(content)=size", repo, blob).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row.Content, err = s.backupS3Get(c.Context(), s.backupS3Key("repos", repo.String(), "blobs", blob))
	}
	if err != nil {
		return lookupError(err, "BackupObject")
	}
	return backupSendObject(c, row.Content)
}

func (s *Server) backupReadManifest(c fiber.Ctx, runID int64, repo uuid.UUID) error {
	var row struct{ Content []byte }
	err := s.DB.WithContext(c.Context()).Table("qdt_backup_manifest").Select("content").Where("run_id=? AND repo_id=? AND size > 0 AND octet_length(content)=size", runID, repo).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row.Content, err = s.backupS3Get(c.Context(), s.backupS3Key("repos", repo.String(), "runs", strconv.FormatInt(runID, 10), "manifest"))
	}
	if err != nil {
		return lookupError(err, "BackupObject")
	}
	return backupSendObject(c, row.Content)
}
