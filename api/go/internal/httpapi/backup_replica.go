package httpapi

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (s *Server) registerBackupReplicaRoutes(app *fiber.App) {
	app.Get("/qdt_backup/agent/transport-probe/", s.authenticateAgentCallback, func(c fiber.Ctx) error { return c.JSON(fiber.Map{"ok": true}) })
	app.Get("/qdt_backup/replica-agents/", s.authenticate, require("can_manage_sites"), s.backupReplicaAgents)
	app.Post("/qdt_backup/agent/lan-replicas/next/", s.authenticateAgentCallback, s.backupLANNext)
	app.Post("/qdt_backup/destinations/:pk/test/", s.authenticate, require("can_manage_sites"), s.backupConnectionTest)
	app.Post("/qdt_backup/agent/replicas/next/", s.authenticateAgentCallback, s.backupReplicaNext)
	app.Get("/qdt_backup/agent/replicas/:pk/objects/", s.authenticateAgentCallback, s.backupReplicaObjects)
	app.Get("/qdt_backup/agent/replicas/:pk/blobs/:blob/", s.authenticateAgentCallback, s.backupReplicaObject)
	app.Get("/qdt_backup/agent/replicas/:pk/manifest/", s.authenticateAgentCallback, s.backupReplicaObject)
	app.Post("/qdt_backup/agent/replicas/:pk/status/", s.authenticateAgentCallback, s.backupReplicaStatus)
	app.Get("/qdt_backup/agent/replica-restore/:pk/blobs/:blob/", s.authenticateAgentCallback, s.backupReplicaRestoreObject)
	app.Get("/qdt_backup/agent/replica-restore/:pk/manifest/", s.authenticateAgentCallback, s.backupReplicaRestoreObject)
}

// Selecting a destination needs access to both devices; tenant boundaries remain intact.
func (s *Server) backupReplicaAgents(c fiber.Ctx) error {
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var rows []struct {
		AgentID  string `json:"agent_id"`
		Hostname string `json:"hostname"`
	}
	err := s.DB.WithContext(c.Context()).Table("agents_agent a").Select("a.agent_id,a.hostname").
		Joins("JOIN clients_site ts ON ts.id=a.site_id").
		Where("a.site_id IN (?) AND a.agent_id <> ? AND ts.client_id IN (SELECT ss.client_id FROM agents_agent src JOIN clients_site ss ON ss.id=src.site_id WHERE src.agent_id=? AND src.site_id IN (?))", sites, c.Query("source"), c.Query("source"), sites).
		Order("a.hostname,a.agent_id").Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) backupReplicaProfile(tx *gorm.DB, c fiber.Ctx, values map[string]any) error {
	mode, _ := values["replica_mode"].(string)
	if mode == "" {
		mode = "server"
		values["replica_mode"] = mode
	}
	if mode != "server" && mode != "lan" {
		return validationError{"replica_mode": {"Übertragungsweg muss server oder lan sein."}}
	}
	if raw, ok := values["replica_agent"].(string); ok {
		delete(values, "replica_agent")
		values["replica_agent_id"] = nil
		if raw != "" {
			sites := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
			var target struct{ ID int64 }
			err := tx.Table("agents_agent").Select("id").Where("agent_id=? AND site_id IN (?)", raw, sites).Take(&target).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return validationError{"replica_agent": {"Ungültiger Ziel-Agent."}}
			}
			if err != nil {
				return err
			}
			values["replica_agent_id"] = &target.ID
		}
	}
	target, _ := values["replica_agent_id"].(*int64)
	if target == nil {
		values["replica_path"] = ""
		values["destination_id"] = nil
		return nil
	}
	path, _ := values["replica_path"].(string)
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return validationError{"replica_path": {"Zielordner ist erforderlich."}}
	}
	var count int64
	err := tx.Raw(`SELECT count(*) FROM agents_agent src JOIN clients_site ss ON ss.id=src.site_id
 JOIN agents_agent dst ON dst.id=? JOIN clients_site ds ON ds.id=dst.site_id
 WHERE src.id=? AND src.id<>dst.id AND ss.client_id=ds.client_id`, *target, values["agent_id"]).Scan(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return validationError{"replica_agent": {"Zweitkopie benötigt einen anderen Agenten desselben Kunden."}}
	}
	var registered struct {
		ID         int64
		LanAddress string
	}
	if err := tx.Table("qdt_backup_destination").Select("id,lan_address").Where("agent_id=? AND path=? AND enabled=true", *target, path).Take(&registered).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return validationError{"replica_path": {"Nur zentral freigegebene Backup-Speicher dürfen als Zweitkopie-Ziel verwendet werden."}}
		}
		return err
	}
	if mode == "lan" && !validBackupLANAddress(registered.LanAddress) {
		return validationError{"replica_mode": {"Für diesen Speicher zuerst eine private LAN-Adresse hinterlegen."}}
	}
	values["destination_id"] = registered.ID

	return nil
}

type backupReplica struct {
	RunID   int64     `json:"run_id"`
	AgentID int64     `json:"-"`
	RepoID  uuid.UUID `json:"repo_id"`
	Path    string    `json:"path"`
	Lease   uuid.UUID `json:"lease"`
}

func (s *Server) backupReplicaNext(c fiber.Ctx) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	var job backupReplica
	// One atomic claim survives process restarts; expired/failed copies retry without losing files.
	err := s.DB.WithContext(c.Context()).Raw(`UPDATE qdt_backup_replica SET status='running', lease=?,retry_at=now()+interval '15 minutes',error=''
 WHERE run_id=(SELECT run_id FROM qdt_backup_replica WHERE agent_id=? AND transfer_mode='server' AND status<>'success' AND retry_at<=now()
 ORDER BY retry_at,run_id FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING run_id,agent_id,repo_id,path,lease`, uuid.New(), *user.AgentID).Scan(&job).Error
	if err != nil {
		return err
	}
	if job.RunID == 0 {
		return c.SendStatus(204)
	}
	return c.JSON(job)
}

func (s *Server) backupReplicaClaim(c fiber.Ctx) (backupReplica, error) {
	var job backupReplica
	id, err := identifier(c)
	if err != nil {
		return job, err
	}
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return job, agentNotFound()
	}
	lease, err := uuid.Parse(c.Get("X-Backup-Lease"))
	if err != nil {
		return job, fiber.NewError(403, "Invalid copy lease.")
	}
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_replica").Where("run_id=? AND ((transfer_mode='server' AND agent_id=?) OR (transfer_mode='lan' AND EXISTS (SELECT 1 FROM qdt_backup_run r WHERE r.id=qdt_backup_replica.run_id AND r.agent_id=?))) AND lease=? AND status='running' AND retry_at>now()", id, *user.AgentID, *user.AgentID, lease).Take(&job).Error
	return job, lookupError(err, "BackupReplica")
}

func (s *Server) backupReplicaObjects(c fiber.Ctx) error {
	job, err := s.backupReplicaClaim(c)
	if err != nil {
		return err
	}
	after := c.Query("after")
	if after != "" && !backupBlobPattern.MatchString(after) {
		return fiber.NewError(400, "Invalid cursor.")
	}
	var rows []struct {
		ID     string `json:"id"`
		Size   int    `json:"size"`
		SHA256 string `json:"sha256"`
	}
	// ponytail: the encrypted manifest hides reachability; mirror repository objects, no unsafe garbage collection.
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_blob").Select("blob_id AS id,size,encode(sha256(content),'hex') AS sha256").Where("repo_id=? AND blob_id>? AND size > 0 AND octet_length(content)=size", job.RepoID, after).Order("blob_id").Limit(128).Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) backupReplicaObject(c fiber.Ctx) error {
	job, err := s.backupReplicaClaim(c)
	if err != nil {
		return err
	}
	var row struct{ Content []byte }
	query := s.DB.WithContext(c.Context()).Table("qdt_backup_manifest").Where("run_id=? AND size > 0 AND octet_length(content)=size", job.RunID)
	if c.Params("blob") != "" {
		id, err := backupBlobID(c)
		if err != nil {
			return err
		}
		query = s.DB.WithContext(c.Context()).Table("qdt_backup_blob").Where("repo_id=? AND blob_id=? AND size > 0 AND octet_length(content)=size", job.RepoID, id)
	}
	if err := query.Select("content").Take(&row).Error; err != nil {
		return lookupError(err, "BackupObject")
	}
	return backupSendObject(c, row.Content)
}

func (s *Server) backupReplicaStatus(c fiber.Ctx) error {
	job, err := s.backupReplicaClaim(c)
	if err != nil {
		return err
	}
	var body struct {
		Status string `json:"status"`
		Bytes  int64  `json:"bytes_copied"`
		Error  string `json:"error"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return err
	}
	if body.Bytes < 0 || len(body.Error) > 20000 || (body.Status != "running" && body.Status != "success" && body.Status != "failed") {
		return fiber.NewError(400, "Invalid copy status.")
	}
	values := map[string]any{"status": body.Status, "bytes_copied": body.Bytes, "error": body.Error, "retry_at": time.Now().UTC().Add(15 * time.Minute)}
	if body.Status == "success" {
		values["finished_at"] = time.Now().UTC()
	}
	result := s.DB.WithContext(c.Context()).Table("qdt_backup_replica").Where("run_id=? AND lease=? AND status='running'", job.RunID, job.Lease).Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fiber.NewError(409, "Copy lease expired.")
	}
	return c.JSON("ok")
}

func (s *Server) backupReplicaRestoreObject(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	var count int64
	if err := s.DB.WithContext(c.Context()).Table("qdt_backup_run").Where("id=? AND agent_id=?", id, *user.AgentID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return fiber.NewError(404, "Not found.")
	}
	return s.backupReadReplica(c, id)
}

func (s *Server) backupReadReplica(c fiber.Ctx, id int64) error {
	var copy struct {
		Path   string
		RepoID uuid.UUID
		Agent  string
	}
	err := s.DB.WithContext(c.Context()).Table("qdt_backup_replica cp").Select("cp.path,cp.repo_id,a.agent_id AS agent").
		Joins("JOIN qdt_backup_run r ON r.id=cp.run_id").Joins("JOIN agents_agent a ON a.id=cp.agent_id").
		Where("cp.run_id=? AND cp.status='success'", id).Take(&copy).Error
	if err != nil {
		return lookupError(err, "BackupReplica")
	}
	object := "manifests/" + strconv.FormatInt(id, 10)
	if c.Params("blob") != "" {
		blob, err := backupBlobID(c)
		if err != nil {
			return err
		}
		object = "blobs/" + blob
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	var content []byte
	for {
		reply, err := s.NATS.Request(c.Context(), copy.Agent, map[string]any{"func": "backup_replica_read", "payload": map[string]string{"path": copy.Path, "repo": copy.RepoID.String(), "object": object, "offset": strconv.Itoa(len(content))}}, 10*time.Second)
		if err != nil {
			return fiber.NewError(503, "Ziel-Agent nicht erreichbar.")
		}
		result, ok := reply.(map[string]any)
		if !ok {
			return fiber.NewError(502, "Invalid replica reply.")
		}
		encoded, ok := result["data"].(string)
		if !ok {
			return fiber.NewError(502, "Zweitkopie nicht lesbar.")
		}
		part, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(part) > 512<<10 || len(content)+len(part) > backupMaxObjectBytes {
			return fiber.NewError(502, "Invalid replica object.")
		}
		content = append(content, part...)
		if eof, _ := result["eof"].(bool); eof {
			break
		}
		if len(part) == 0 {
			return fiber.NewError(502, "Incomplete replica object.")
		}
	}
	return backupSendObject(c, content)
}
