package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type backupProfile struct {
	VSSMode           string          `json:"vss_mode"`
	Hooks             json.RawMessage `json:"hooks"`
	ReplicaMode       string          `json:"replica_mode"`
	RetentionMode     string          `json:"retention_mode"`
	RetentionVersions int             `json:"retention_versions"`
	NextRunAt         *time.Time      `json:"next_run_at"`
	LastScheduledAt   *time.Time      `json:"-"`

	SiteID         int64      `json:"site"`
	SourceAgent    string     `json:"source_agent"`
	SourceHostname string     `json:"source_hostname"`
	ArchivedAt     *time.Time `json:"archived_at"`
	RecoveryReady  bool       `json:"recovery_ready"`

	ReplicaAgentID  *int64          `json:"-"`
	ReplicaAgent    string          `json:"replica_agent"`
	ReplicaHostname string          `json:"replica_hostname"`
	ReplicaPath     string          `json:"replica_path"`
	ID              int64           `json:"id"`
	AgentID         int64           `json:"-"`
	Agent           string          `json:"agent"`
	AgentHostname   string          `json:"agent_hostname"`
	StorageID       *int64          `json:"storage"`
	StorageName     string          `json:"storage_name"`
	Name            string          `json:"name"`
	Enabled         bool            `json:"enabled"`
	RepoID          uuid.UUID       `json:"repo_id"`
	Paths           json.RawMessage `json:"paths"`
	Excludes        json.RawMessage `json:"excludes"`
	Schedule        string          `json:"schedule"`
	RetentionDays   int             `json:"retention_days"`
	ChunkBytes      int             `json:"chunk_bytes"`
	Version         int             `json:"version"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type backupRun struct {
	VSSResult     json.RawMessage `json:"vss_result"`
	HookResults   json.RawMessage `json:"hook_results"`
	ArchivedAt    *time.Time      `json:"archived_at"`
	RecoveryReady bool            `json:"recovery_ready"`

	ReplicaStatus  string     `json:"replica_status"`
	ReplicaError   string     `json:"replica_error"`
	ReplicaBytes   int64      `json:"replica_bytes"`
	BytesTotal     int64      `json:"bytes_total"`
	BytesReused    int64      `json:"bytes_reused"`
	ChunksUploaded int64      `json:"chunks_uploaded"`
	ChunksReused   int64      `json:"chunks_reused"`
	FilesUnchanged int64      `json:"files_unchanged"`
	ID             int64      `json:"id"`
	ProfileID      int64      `json:"profile"`
	ProfileName    string     `json:"profile_name"`
	Agent          string     `json:"agent_id"`
	AgentHostname  string     `json:"agent_hostname"`
	Status         string     `json:"status"`
	Trigger        string     `json:"trigger"`
	SnapshotID     string     `json:"snapshot_id"`
	BytesUploaded  int64      `json:"bytes_uploaded"`
	Files          int        `json:"files"`
	ExitCode       *int       `json:"exit_code"`
	Error          string     `json:"error"`
	LogTail        string     `json:"log_tail"`
	StartedAt      *time.Time `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

type backupStorageStats struct {
	Profiles      int64  `json:"profiles"`
	Enabled       int64  `json:"enabled"`
	Runs          int64  `json:"runs"`
	Successful    int64  `json:"successful"`
	Failed        int64  `json:"failed"`
	Blobs         int64  `json:"blobs"`
	BlobBytes     int64  `json:"blob_bytes"`
	Manifests     int64  `json:"manifests"`
	ManifestBytes int64  `json:"manifest_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
	LatestRunAt   string `json:"latest_run_at"`
}

const (
	backupActiveMaxAge   = 72 * time.Hour
	backupMinChunk       = 256 * 1024
	backupMaxChunk       = 10 * 1024 * 1024
	backupMaxObjectBytes = 10 * 1024 * 1024
)

func (s *Server) registerBackupRoutes(app *fiber.App) {
	s.registerBackupReplicaRoutes(app)
	s.registerBackupRestoreRoutes(app)
	s.registerBackupArchiveRoutes(app)
	app.Post("/qdt_backup/agent/repos/:repo/blobs/check/", s.authenticateAgentCallback, s.backupAgentCheckBlobs)
	app.Get("/qdt_backup/agent/repos/:repo/manifest/", s.authenticateAgentCallback, s.backupAgentPreviousManifest)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_backup/s3/", s.authenticate, requireRead("can_view_core_settings", "can_edit_core_settings"), s.backupS3Settings)
	app.Put("/qdt_backup/s3/", s.authenticate, require("can_edit_core_settings"), s.backupS3SettingsUpdate)
	app.Post("/qdt_backup/s3/test/", s.authenticate, require("can_edit_core_settings"), s.backupS3SettingsTest)
	app.Get("/qdt_backup/s3/protection/", s.authenticate, require("can_edit_core_settings"), s.backupStorageProtection)
	app.Get("/qdt_backup/storages/:pk/protection/", s.authenticate, require("can_edit_core_settings"), s.backupStorageProtection)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_backup/storage/", s.authenticate, requireRead("can_view_core_settings", "can_edit_core_settings"), s.backupStorageStats)
	app.Post("/qdt_backup/retention/prune/", s.authenticate, require("can_edit_core_settings"), s.backupRetentionPrune)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_backup/storages/", s.authenticate, requireRead("can_view_core_settings", "can_edit_core_settings"), s.backupStorages)
	app.Post("/qdt_backup/storages/", s.authenticate, require("can_edit_core_settings"), s.backupWriteStorage)
	app.Post("/qdt_backup/storages/test/", s.authenticate, require("can_edit_core_settings"), s.backupStorageTest)
	app.Add([]string{fiber.MethodPut, fiber.MethodPatch}, "/qdt_backup/storages/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_edit_core_settings"), s.backupWriteStorage)
	app.Delete("/qdt_backup/storages/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_edit_core_settings"), s.backupDeleteStorage)
	app.Post("/qdt_backup/agents/:agent_id/sources/", s.authenticate, require("can_manage_sites"), s.backupAgentSources)
	app.Post("/qdt_backup/agents/:agent_id/browse/", s.authenticate, require("can_manage_sites"), s.backupAgentBrowse)
	app.Post("/qdt_backup/profiles/", s.authenticate, require("can_manage_sites"), s.backupWriteProfile)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_backup/profiles/", s.authenticate, requireRead("can_list_sites", "can_manage_sites"), s.backupProfiles)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_backup/overview/", s.authenticate, requireRead("can_list_sites", "can_manage_sites"), s.backupOverview)
	app.Add([]string{fiber.MethodPut, fiber.MethodPatch}, "/qdt_backup/profiles/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_sites"), s.backupWriteProfile)
	app.Delete("/qdt_backup/profiles/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_sites"), s.backupDeleteProfile)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_backup/runs/", s.authenticate, requireRead("can_list_sites", "can_manage_sites"), s.backupRuns)
	app.Post("/qdt_backup/profiles/:pk<regex(^[0-9]+$)>/start/", s.authenticate, require("can_manage_sites"), s.backupStart)
	app.Post("/qdt_backup/runs/:pk<regex(^[0-9]+$)>/cancel/", s.authenticate, require("can_manage_sites"), s.backupCancelRun)
	app.Delete("/qdt_backup/runs/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_sites"), s.backupDeleteRun)
	app.Post("/qdt_backup/runs/:pk<regex(^[0-9]+$)>/restore/", s.authenticate, require("can_restore_backups"), s.auditBackupOperation, s.backupRestore)
	app.Post("/qdt_backup/agent/", s.authenticateAgentCallback, s.backupAgentUpdate)
	app.Get("/qdt_backup/agent/blobs/:repo/:blob/", s.authenticateAgentCallback, s.backupAgentBlobDownload)
	app.Head("/qdt_backup/agent/blobs/:repo/:blob/", s.authenticateAgentCallback, s.backupAgentBlobExists)
	app.Put("/qdt_backup/agent/blobs/:repo/:blob/", s.authenticateAgentCallback, s.backupAgentBlob)
	app.Get("/qdt_backup/agent/runs/:pk<regex(^[0-9]+$)>/manifest/", s.authenticateAgentCallback, s.backupAgentManifestDownload)
	app.Put("/qdt_backup/agent/runs/:pk<regex(^[0-9]+$)>/manifest/", s.authenticateAgentCallback, s.backupAgentManifest)
}

func (s *Server) backupAgentSources(c fiber.Ctx) error {
	entries, err := s.backupAgentList(c, map[string]any{"func": "backup_sources"})
	if err != nil {
		return err
	}
	return c.JSON(entries)
}

func (s *Server) backupAgentBrowse(c fiber.Ctx) error {
	var body struct {
		Path string `json:"path"`
	}
	if err := c.Bind().Body(&body); err != nil {
		return err
	}
	path := strings.TrimSpace(body.Path)
	if path == "" || len(path) > 1000 || strings.ContainsRune(path, 0) {
		return validationError{"path": {"Ein gültiger Pfad ist erforderlich."}}
	}
	entries, err := s.backupAgentList(c, map[string]any{"func": "backup_browse", "payload": map[string]string{"path": path}})
	if err != nil {
		return err
	}
	return c.JSON(entries)
}

func (s *Server) backupAgentList(c fiber.Ctx, payload map[string]any) ([]any, error) {
	id, _, err := s.commandAgent(c)
	if err != nil {
		return nil, err
	}
	if s.NATS == nil {
		return nil, fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), id, payload, 10*time.Second)
	if errors.Is(err, agentbus.ErrUnavailable) || errors.Is(err, agentbus.ErrTimeout) {
		return nil, fiber.NewError(400, "Der Agent antwortet nicht auf Backup-Anfragen. Bitte Agent aktualisieren oder Verbindung prüfen.")
	}
	if err != nil {
		return nil, fiber.NewError(502, "Invalid response from the agent.")
	}
	entries, ok := reply.([]any)
	if !ok {
		return nil, fiber.NewError(502, "Invalid response from the agent.")
	}
	return entries, nil
}

func (s *Server) backupProfileQuery(c fiber.Ctx) *gorm.DB {
	return s.backupProfileQueryDB(s.DB.WithContext(c.Context()), c)
}

func (s *Server) backupProfileQueryDB(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	return db.Table("qdt_backup_profile p").
		Select("p.*, (SELECT max(created_at) FROM qdt_backup_run sr WHERE sr.profile_id=p.id AND sr.trigger='scheduled') AS last_scheduled_at, (p.recovery_package <> '') AS recovery_ready, COALESCE(a.agent_id,p.source_agent) AS agent, COALESCE(a.hostname,p.source_hostname) AS agent_hostname, s.name AS storage_name, ra.agent_id AS replica_agent, ra.hostname AS replica_hostname").
		Joins("LEFT JOIN agents_agent a ON a.id = p.agent_id").
		Joins("LEFT JOIN qdt_backup_storage s ON s.id = p.storage_id").
		Joins("LEFT JOIN agents_agent ra ON ra.id = p.replica_agent_id").
		Where("p.site_id IN (?)", sites)
}

func (s *Server) backupProfiles(c fiber.Ctx) error {
	var rows []backupProfile
	query := s.backupProfileQuery(c).Order("a.hostname, p.name, p.id")
	if agent := strings.TrimSpace(c.Query("agent")); agent != "" {
		query = query.Where("p.source_agent = ?", agent)
	}
	if err := query.Find(&rows).Error; err != nil {
		return err
	}
	for index := range rows {
		p := &rows[index]
		if p.Enabled && p.ArchivedAt == nil {
			p.NextRunAt, _ = backupNextRun(p.Schedule, time.Now().UTC(), p.LastScheduledAt)
		}
	}
	return c.JSON(rows)
}

func (s *Server) backupStorageStats(c fiber.Ctx) error {
	var stats backupStorageStats
	if err := s.DB.WithContext(c.Context()).Raw(`SELECT
		(SELECT count(*) FROM qdt_backup_profile) AS profiles,
		(SELECT count(*) FROM qdt_backup_profile WHERE enabled) AS enabled,
		(SELECT count(*) FROM qdt_backup_run) AS runs,
		(SELECT count(*) FROM qdt_backup_run WHERE status='success') AS successful,
		(SELECT count(*) FROM qdt_backup_run WHERE status='failed') AS failed,
		(SELECT count(*) FROM qdt_backup_blob) AS blobs,
		COALESCE((SELECT sum(size) FROM qdt_backup_blob),0) AS blob_bytes,
		(SELECT count(*) FROM qdt_backup_manifest) AS manifests,
		COALESCE((SELECT sum(size) FROM qdt_backup_manifest),0) AS manifest_bytes,
		COALESCE((SELECT max(created_at)::text FROM qdt_backup_run),'') AS latest_run_at`).Scan(&stats).Error; err != nil {
		return err
	}
	stats.TotalBytes = stats.BlobBytes + stats.ManifestBytes
	return c.JSON(stats)
}

func backupStringList(raw json.RawMessage, field string, required bool, max int) (json.RawMessage, []string) {
	if jsonType(raw) == "NoneType" {
		return nil, []string{"This field may not be null."}
	}
	var values []string
	if json.Unmarshal(raw, &values) != nil {
		return nil, []string{"Expected a list of strings."}
	}
	if required && len(values) == 0 {
		return nil, []string{"Mindestens ein Pfad ist erforderlich."}
	}
	if len(values) > max {
		return nil, []string{"Zu viele Einträge."}
	}
	for _, value := range values {
		if value == "" || value != strings.TrimSpace(value) || utf8.RuneCountInString(value) > 1000 || strings.ContainsRune(value, 0) {
			return nil, []string{field + " benötigen 1-1000 Zeichen ohne äußere Leerzeichen."}
		}
	}
	encoded, _ := json.Marshal(values)
	return json.RawMessage(encoded), nil
}

func backupProfileValues(input map[string]json.RawMessage, full bool) (map[string]any, validationError) {
	values, problems := map[string]any{}, validationError{}
	if raw, ok := input["vss_mode"]; ok {
		var mode string
		if json.Unmarshal(raw, &mode) != nil || (mode != "off" && mode != "required") {
			problems["vss_mode"] = []string{"VSS-Modus muss off oder required sein."}
		} else {
			values["vss_mode"] = mode
		}
	}
	if raw, ok := input["hooks"]; ok {
		hooks, err := parseBackupHooks(raw)
		if err != nil {
			problems["hooks"] = []string{err.Error()}
		} else {
			encoded, _ := json.Marshal(hooks)
			values["hooks"] = json.RawMessage(encoded)
		}
	}
	if raw, ok := input["name"]; ok {
		name, errs := charField(raw, 120, false, false)
		if len(errs) > 0 {
			problems["name"] = errs
		} else {
			values["name"] = *name
		}
	} else if full {
		problems["name"] = []string{"This field is required."}
	}
	if raw, ok := input["agent"]; ok {
		agent, errs := charField(raw, 200, false, false)
		if len(errs) > 0 {
			problems["agent"] = errs
		} else {
			values["agent"] = *agent
		}
	} else if full {
		problems["agent"] = []string{"This field is required."}
	}
	if raw, ok := input["enabled"]; ok {
		enabled, errs := booleanField(raw)
		if len(errs) > 0 {
			problems["enabled"] = errs
		} else {
			values["enabled"] = enabled
		}
	}
	if raw, ok := input["paths"]; ok {
		paths, errs := backupStringList(raw, "Pfade", true, 50)
		if len(errs) == 0 {
			if _, err := backupNativePaths(paths); err != nil {
				errs = []string{err.Error()}
			}
		}
		if len(errs) == 0 {
			if _, err := backupProxmoxPaths(paths); err != nil {
				errs = []string{"Ungültige Proxmox-Quelle; erwartet proxmox://qemu/100 oder proxmox://lxc/100."}
			}
		}
		if len(errs) > 0 {
			problems["paths"] = errs
		} else {
			values["paths"] = paths
		}
	} else if full {
		problems["paths"] = []string{"This field is required."}
	}
	if raw, ok := input["excludes"]; ok {
		excludes, errs := backupStringList(raw, "Ausschlüsse", false, 200)
		if len(errs) > 0 {
			problems["excludes"] = errs
		} else {
			values["excludes"] = excludes
		}
	}
	if raw, ok := input["schedule"]; ok {
		schedule, errs := charField(raw, 512, false, true)
		if len(errs) > 0 {
			problems["schedule"] = errs
		} else if errs := backupScheduleErrors(*schedule); len(errs) > 0 {
			problems["schedule"] = errs
		} else {
			values["schedule"] = *schedule
		}
	}
	for _, field := range []string{"retention_days", "retention_versions", "chunk_bytes", "expected_version"} {
		raw, ok := input[field]
		if !ok {
			continue
		}
		value, errs := positiveIntegerField(raw)
		if len(errs) > 0 {
			problems[field] = errs
			continue
		}
		switch field {
		case "retention_versions":
			if value < 1 || value > 10000 {
				problems[field] = []string{"Zwischen 1 und 10000 Sicherungsständen wählen."}
			} else {
				values[field] = int(value)
			}
		case "retention_days":
			if value < 1 || value > 3650 {
				problems[field] = []string{"Retention muss zwischen 1 und 3650 Tagen liegen."}
			} else {
				values[field] = int(value)
			}
		case "chunk_bytes":
			if value < backupMinChunk || value > backupMaxChunk {
				problems[field] = []string{"Blockgröße muss zwischen 256 KiB und 10 MiB liegen."}
			} else {
				values[field] = int(value)
			}
		default:
			if value < 1 {
				problems[field] = []string{"Ensure this value is greater than or equal to 1."}
			} else {
				values[field] = int(value)
			}
		}
	}
	if raw, ok := input["retention_mode"]; ok {
		var mode string
		if json.Unmarshal(raw, &mode) != nil || (mode != "days" && mode != "versions") {
			problems["retention_mode"] = []string{"Nach Tagen oder Sicherungsständen aufbewahren."}
		} else {
			values["retention_mode"] = mode
		}
	}
	if raw, ok := input["storage"]; ok {
		if jsonType(raw) == "NoneType" {
			values["storage_id"] = nil
		} else {
			value, errs := positiveIntegerField(raw)
			if len(errs) > 0 {
				problems["storage"] = errs
			} else {
				values["storage_id"] = int64(value)
			}
		}
	}
	for _, field := range []string{"replica_agent", "replica_path", "replica_mode"} {
		if raw, ok := input[field]; ok {
			value, errs := charField(raw, 1000, false, true)
			if len(errs) > 0 {
				problems[field] = errs
			} else {
				values[field] = *value
			}
		}
	}
	return values, problems
}

func (s *Server) backupWriteProfile(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	id := int64(0)
	if c.Method() != fiber.MethodPost {
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	values, problems := backupProfileValues(input, c.Method() != fiber.MethodPatch)
	if len(problems) > 0 {
		return problems
	}
	var output backupProfile
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		merged := map[string]any{"name": "Default", "enabled": true, "repo_id": uuid.New(), "paths": json.RawMessage("[]"), "excludes": json.RawMessage("[]"), "schedule": "", "retention_days": 30, "chunk_bytes": 1024 * 1024}
		wasEnabled, recoveryReady := false, false
		if id != 0 {
			var current backupProfile
			err := s.backupProfileQueryDB(tx, c).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).Where("p.id = ?", id).Take(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "No BackupProfile matches the given query.")
			}
			if err != nil {
				return err
			}
			if expected, ok := values["expected_version"].(int); ok && expected != current.Version {
				return fiber.NewError(409, "Der Datensatz wurde zwischenzeitlich geändert. Bitte neu laden.")
			}
			if current.ArchivedAt != nil {
				return fiber.NewError(409, "Archivierte Profile bleiben schreibgeschützt. Wiederherstellung ist weiterhin möglich.")
			}
			wasEnabled, recoveryReady = current.Enabled, current.RecoveryReady
			merged["retention_mode"], merged["retention_versions"] = current.RetentionMode, current.RetentionVersions
			merged["repo_id"] = current.RepoID
			merged["hooks"] = current.Hooks
			merged["vss_mode"] = current.VSSMode
			if backupHasHooks(current.Hooks) && !principal(c).Can("can_run_scripts") {
				return fiber.NewError(403, "Profile mit Skripten benötigen die Berechtigung zum Ausführen von Skripten.")
			}
			merged["replica_mode"] = current.ReplicaMode
			merged["agent_id"], merged["replica_agent_id"], merged["replica_path"] = current.AgentID, current.ReplicaAgentID, current.ReplicaPath
			merged["name"], merged["enabled"], merged["paths"], merged["excludes"], merged["schedule"] = current.Name, current.Enabled, current.Paths, current.Excludes, current.Schedule
			merged["retention_days"], merged["chunk_bytes"], merged["storage_id"] = current.RetentionDays, current.ChunkBytes, current.StorageID
		}
		agentID, hasAgent := values["agent"].(string)
		delete(values, "agent")
		delete(values, "expected_version")
		for key, value := range values {
			merged[key] = value
		}
		if hasAgent || id == 0 {
			var agent struct {
				ID int64
			}
			sites := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
			if err := tx.Table("agents_agent").Select("id").Where("agent_id = ? AND site_id IN (?)", agentID, sites).Take(&agent).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return validationError{"agent": {`Invalid pk "` + agentID + `" - object does not exist.`}}
				}
				return err
			}
			if existing, ok := merged["agent_id"].(int64); id != 0 && ok && existing != agent.ID {
				return validationError{"agent": {"Der Quell-Agent eines bestehenden Profils kann nicht geändert werden."}}
			}
			merged["agent_id"] = agent.ID
		}
		if raw, ok := merged["hooks"].(json.RawMessage); ok && backupHasHooks(raw) {
			if !principal(c).Can("can_run_scripts") {
				return fiber.NewError(403, "Skripte dürfen nur mit Ausführungsberechtigung konfiguriert werden.")
			}
			if _, err := s.backupHookPayload(tx, merged["agent_id"].(int64), raw); err != nil {
				return validationError{"hooks": {err.Error()}}
			}
		}
		if err := backupVSSProfile(tx, merged); err != nil {
			return err
		}
		if err := s.backupReplicaProfile(tx, c, merged); err != nil {
			return err
		}
		if storageID, ok := merged["storage_id"].(int64); ok {
			var count int64
			if err := tx.Table("qdt_backup_storage").Where("id = ?", storageID).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return validationError{"storage": {"Invalid storage target."}}
			}
		}
		// Without a secured key a lost device makes its backups unreadable.
		// Profiles already running without one keep running.
		if id == 0 {
			merged["enabled"] = false
		} else if merged["enabled"] == true && !wasEnabled && !recoveryReady {
			return fiber.NewError(409, "Zuerst den Wiederherstellungsschlüssel sichern, dann aktivieren.")
		}
		if id == 0 {
			if err := tx.Table("qdt_backup_profile").Create(merged).Error; err != nil {
				return backupConstraint(err)
			}
		} else {
			merged["version"] = gorm.Expr("version + 1")
			merged["updated_at"] = time.Now().UTC()
			if err := tx.Table("qdt_backup_profile").Where("id = ?", id).Updates(merged).Error; err != nil {
				return backupConstraint(err)
			}
		}
		query := s.backupProfileQueryDB(tx, c)
		if id == 0 {
			query = query.Order("p.id DESC")
		} else {
			query = query.Where("p.id = ?", id)
		}
		return query.Take(&output).Error
	})
	if err != nil {
		return err
	}
	status := 200
	if c.Method() == fiber.MethodPost {
		status = 201
	}
	return c.Status(status).JSON(output)
}

func backupConstraint(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "qdt_backup_profile_agent_name" {
		return validationError{"non_field_errors": {"Dieses Gerät hat bereits ein Backup-Profil mit diesem Namen."}}
	}
	return err
}

func backupProfileHasActiveRun(tx *gorm.DB, profileID int64) (bool, error) {
	var count int64
	err := tx.Table("qdt_backup_run").Where("profile_id = ? AND status IN ?", profileID, backupRunActiveStatuses()).Count(&count).Error
	return count > 0, err
}

func backupExpireStaleRuns(tx *gorm.DB, profileID int64, now time.Time) (int64, error) {
	cutoff := backupStaleRunCutoff(now)
	result := tx.Table("qdt_backup_run").
		Where("profile_id = ? AND status IN ? AND created_at < ?", profileID, backupRunActiveStatuses(), cutoff).
		Updates(map[string]any{
			"status":      "failed",
			"error":       "Backup wurde wegen Zeitüberschreitung als fehlgeschlagen markiert.",
			"exit_code":   1,
			"finished_at": now.UTC(),
		})
	return result.RowsAffected, result.Error
}

func backupStaleRunCutoff(now time.Time) time.Time {
	return now.UTC().Add(-backupActiveMaxAge)
}

func backupRunActiveStatuses() []string {
	return []string{"queued", "running"}
}

func backupRunIsActiveStatus(status string) bool {
	for _, active := range backupRunActiveStatuses() {
		if status == active {
			return true
		}
	}
	return false
}

func (s *Server) backupDeleteProfile(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var current backupProfile
		err := s.backupProfileQueryDB(tx, c).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).Where("p.id = ?", id).Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "No BackupProfile matches the given query.")
		}
		if err != nil {
			return err
		}
		if _, err := backupExpireStaleRuns(tx, current.ID, time.Now().UTC()); err != nil {
			return err
		}
		if active, err := backupProfileHasActiveRun(tx, current.ID); err != nil {
			return err
		} else if active {
			return fiber.NewError(409, "Dieses Backup-Profil kann während eines laufenden Backups nicht gelöscht werden.")
		}
		var pending int64
		if err := tx.Raw(`SELECT count(*) FROM qdt_backup_run r WHERE r.profile_id=? AND
   (EXISTS (SELECT 1 FROM qdt_backup_replica cp WHERE cp.run_id=r.id AND cp.status<>'success')
   OR EXISTS (SELECT 1 FROM qdt_backup_restore rs WHERE rs.run_id=r.id AND rs.status IN ('queued','running')))`, current.ID).Scan(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return fiber.NewError(409, "Zweitkopie oder Wiederherstellung ist noch nicht abgeschlossen.")
		}
		if err := s.backupDeleteS3Objects(c.Context(), tx, current); err != nil {
			return err
		}
		if err := tx.Table("qdt_backup_blob").Where("repo_id = ?", current.RepoID).Delete(map[string]any{}).Error; err != nil {
			return err
		}
		return tx.Table("qdt_backup_profile").Where("id = ?", current.ID).Delete(map[string]any{}).Error
	})
	if err != nil {
		return err
	}
	return c.JSON("ok")
}

func (s *Server) backupDeleteS3Objects(ctx context.Context, tx *gorm.DB, profile backupProfile) error {
	var blobs []struct {
		BlobID string
	}
	if err := tx.Table("qdt_backup_blob").Select("blob_id").Where("repo_id = ?", profile.RepoID).Find(&blobs).Error; err != nil {
		return err
	}
	for _, blob := range blobs {
		if err := s.backupS3Delete(ctx, s.backupS3Key("repos", profile.RepoID.String(), "blobs", blob.BlobID)); err != nil {
			return err
		}
	}
	var manifests []struct {
		RunID int64
	}
	if err := tx.Table("qdt_backup_manifest").Select("run_id").Where("repo_id = ?", profile.RepoID).Find(&manifests).Error; err != nil {
		return err
	}
	for _, manifest := range manifests {
		key := s.backupS3Key("repos", profile.RepoID.String(), "runs", strconv.FormatInt(manifest.RunID, 10), "manifest")
		if err := s.backupS3Delete(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func backupRunUpdateValues(input map[string]json.RawMessage) (map[string]any, validationError) {
	values, problems := map[string]any{}, validationError{}
	if raw, ok := input["vss_result"]; ok {
		result, err := backupVSSResults(raw)
		if err != nil {
			problems["vss_result"] = []string{err.Error()}
		} else {
			values["vss_result"] = result
		}
	}
	if raw, ok := input["hook_results"]; ok {
		results, err := backupHookResults(raw)
		if err != nil {
			problems["hook_results"] = []string{err.Error()}
		} else {
			values["hook_results"] = results
		}
	}
	if raw, ok := input["id"]; ok {
		id, errs := positiveIntegerField(raw)
		if len(errs) > 0 || id == 0 {
			problems["id"] = []string{"A valid run id is required."}
		} else {
			values["id"] = id
		}
	} else {
		problems["id"] = []string{"This field is required."}
	}
	if raw, ok := input["status"]; ok {
		status, errs := choiceField(raw, "running", "success", "failed", "canceled")
		if len(errs) > 0 {
			problems["status"] = errs
		} else {
			values["status"] = status
		}
	}
	for field, limit := range map[string]int{"snapshot_id": 80, "error": 20000, "log_tail": 20000} {
		raw, ok := input[field]
		if !ok {
			continue
		}
		value, errs := charField(raw, limit, false, true)
		if len(errs) > 0 {
			problems[field] = errs
		} else {
			values[field] = *value
		}
	}
	for _, field := range []string{"bytes_uploaded", "bytes_total", "bytes_reused", "chunks_uploaded", "chunks_reused", "files_unchanged"} {
		if raw, ok := input[field]; ok {
			value, errs := nonNegativeInt64(raw)
			if len(errs) > 0 {
				problems[field] = errs
			} else {
				values[field] = value
			}
		}
	}

	for _, field := range []string{"files", "exit_code"} {
		raw, ok := input[field]
		if !ok {
			continue
		}
		value, errs := positiveIntegerField(raw)
		if len(errs) > 0 {
			problems[field] = errs
		} else {
			values[field] = value
		}
	}
	return values, problems
}

func nonNegativeInt64(raw json.RawMessage) (int64, []string) {
	if jsonType(raw) == "NoneType" {
		return 0, []string{"This field may not be null."}
	}
	value := string(raw)
	if jsonType(raw) == "str" {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, []string{"A valid integer is required."}
		}
	}
	value = strings.TrimSpace(value)
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, []string{"A valid integer is required."}
	}
	if number < 0 {
		return 0, []string{"Ensure this value is greater than or equal to 0."}
	}
	return number, nil
}

var backupBlobPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (s *Server) backupAgentRepo(c fiber.Ctx, rawRepo string) (uuid.UUID, *accounts.AgentTokenPrincipal, error) {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return uuid.Nil, nil, agentNotFound()
	}
	repoID, err := uuid.Parse(rawRepo)
	if err != nil {
		return uuid.Nil, nil, fiber.NewError(404, "Not found.")
	}
	var count int64
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_profile").Where("repo_id = ? AND agent_id = ?", repoID, *user.AgentID).Count(&count).Error
	if err != nil {
		return uuid.Nil, nil, err
	}
	if count == 0 {
		return uuid.Nil, nil, fiber.NewError(404, "Not found.")
	}
	return repoID, user, nil
}

func backupBody(c fiber.Ctx) ([]byte, error) {
	body := c.Body()
	if len(body) == 0 || len(body) > backupMaxObjectBytes {
		return nil, fiber.NewError(413, "Encrypted backup object must be 1 byte to 10 MiB.")
	}
	return body, nil
}

func backupBlobID(c fiber.Ctx) (string, error) {
	blobID := c.Params("blob")
	if !backupBlobPattern.MatchString(blobID) {
		return "", fiber.NewError(404, "Not found.")
	}
	return blobID, nil
}

func (s *Server) backupAgentBlobExists(c fiber.Ctx) error {
	repoID, _, err := s.backupAgentRepo(c, c.Params("repo"))
	if err != nil {
		return err
	}
	blobID, err := backupBlobID(c)
	if err != nil {
		return err
	}
	var count int64
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_blob").Where("repo_id = ? AND blob_id = ? AND size > 0 AND octet_length(content) = size", repoID, blobID).Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		exists, err := s.backupS3Exists(c.Context(), s.backupS3Key("repos", repoID.String(), "blobs", blobID))
		if err != nil {
			return fiber.NewError(502, err.Error())
		}
		if !exists {
			return fiber.NewError(404, "Not found.")
		}
	}
	return c.SendStatus(204)
}

func (s *Server) backupAgentBlobDownload(c fiber.Ctx) error {
	repoID, _, err := s.backupAgentRepo(c, c.Params("repo"))
	if err != nil {
		return err
	}
	blobID, err := backupBlobID(c)
	if err != nil {
		return err
	}
	return s.backupReadBlob(c, repoID, blobID)
}

func (s *Server) backupAgentBlob(c fiber.Ctx) error {
	repoID, _, err := s.backupAgentRepo(c, c.Params("repo"))
	if err != nil {
		return err
	}
	blobID, err := backupBlobID(c)
	if err != nil {
		return err
	}
	body, err := backupBody(c)
	if err != nil {
		return err
	}
	// A stored blob is never replaced, so a device cannot rewrite its finished backups.
	// Retries of a blob that is already there succeed without a write.
	var stored int64
	if err := s.DB.WithContext(c.Context()).Table("qdt_backup_blob").Where("repo_id = ? AND blob_id = ? AND size > 0 AND octet_length(content) = size", repoID, blobID).Count(&stored).Error; err != nil {
		return err
	}
	if stored > 0 {
		return c.Status(201).JSON("ok")
	}
	key := s.backupS3Key("repos", repoID.String(), "blobs", blobID)
	created, err := s.backupS3PutNew(c.Context(), key, body)
	if err != nil {
		return fiber.NewError(502, err.Error())
	}
	if !created {
		// S3 keeps its first copy; index that one, not this upload.
		if body, err = s.backupS3Get(c.Context(), key); err != nil {
			return fiber.NewError(502, err.Error())
		}
		if len(body) == 0 || len(body) > backupMaxObjectBytes {
			return fiber.NewError(502, "Invalid backup object size.")
		}
	}
	err = s.DB.WithContext(c.Context()).Exec(
		`INSERT INTO qdt_backup_blob(repo_id, blob_id, size, content)
		 VALUES (?, ?, ?, ?) ON CONFLICT (repo_id, blob_id) DO UPDATE SET content=EXCLUDED.content,size=EXCLUDED.size WHERE octet_length(qdt_backup_blob.content)<>qdt_backup_blob.size`,
		repoID, blobID, len(body), body,
	).Error
	if err != nil {
		return err
	}
	return c.Status(201).JSON("ok")
}

func (s *Server) backupAgentManifest(c fiber.Ctx) error {
	runID, err := identifier(c)
	if err != nil {
		return err
	}
	body, err := backupBody(c)
	if err != nil {
		return err
	}
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	var run struct {
		ID       int64
		RepoID   uuid.UUID
		Status   string
		Manifest []byte
		Stored   bool
	}
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
		Select("r.id, p.repo_id, r.status, m.content AS manifest, m.run_id IS NOT NULL AS stored").
		Joins("JOIN qdt_backup_profile p ON p.id = r.profile_id").
		Joins("LEFT JOIN qdt_backup_manifest m ON m.run_id = r.id").
		Where("r.id = ? AND r.agent_id = ?", runID, *user.AgentID).
		Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return lookupError(err, "BackupRun")
	}
	if err != nil {
		return err
	}
	// The manifest is written once, while its run is active. A lost response may be retried.
	if run.Stored && bytes.Equal(run.Manifest, body) {
		return c.Status(201).JSON("ok")
	}
	if run.Stored || (run.Status != "queued" && run.Status != "running") {
		return backupManifestFinal()
	}
	key := s.backupS3Key("repos", run.RepoID.String(), "runs", strconv.FormatInt(run.ID, 10), "manifest")
	created, err := s.backupS3PutNew(c.Context(), key, body)
	if err != nil {
		return fiber.NewError(502, err.Error())
	}
	if !created {
		existing, err := s.backupS3Get(c.Context(), key)
		if err != nil {
			return fiber.NewError(502, err.Error())
		}
		if !bytes.Equal(existing, body) {
			return backupManifestFinal()
		}
	}
	result := s.DB.WithContext(c.Context()).Exec(
		`INSERT INTO qdt_backup_manifest(run_id, repo_id, size, content)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT (run_id) DO NOTHING`,
		run.ID, run.RepoID, len(body), body,
	)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return backupManifestFinal()
	}
	return c.Status(201).JSON("ok")
}

func backupManifestFinal() error {
	return fiber.NewError(409, "Backup-Manifest ist bereits gespeichert oder der Lauf ist beendet.")
}

func (s *Server) backupAgentManifestDownload(c fiber.Ctx) error {
	runID, err := identifier(c)
	if err != nil {
		return err
	}
	return s.backupDownloadManifest(c, runID)
}

func (s *Server) backupDownloadManifest(c fiber.Ctx, runID int64) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	var row struct {
		Content []byte
	}
	err := s.DB.WithContext(c.Context()).Table("qdt_backup_manifest m").
		Select("m.content").
		Joins("JOIN qdt_backup_run r ON r.id = m.run_id").
		Where("m.run_id = ? AND r.agent_id = ? AND m.size > 0 AND octet_length(m.content)=m.size", runID, *user.AgentID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var run struct {
			RepoID uuid.UUID
		}
		repoErr := s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
			Select("p.repo_id").
			Joins("JOIN qdt_backup_profile p ON p.id = r.profile_id").
			Where("r.id = ? AND r.agent_id = ?", runID, *user.AgentID).
			Take(&run).Error
		if errors.Is(repoErr, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "Not found.")
		}
		if repoErr != nil {
			return repoErr
		}
		body, s3Err := s.backupS3Get(c.Context(), s.backupS3Key("repos", run.RepoID.String(), "runs", strconv.FormatInt(runID, 10), "manifest"))
		if errors.Is(s3Err, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "Not found.")
		}
		if s3Err != nil {
			return fiber.NewError(502, s3Err.Error())
		}
		return backupSendObject(c, body)
	}
	if err != nil {
		return err
	}
	return backupSendObject(c, row.Content)
}

func backupSendObject(c fiber.Ctx, body []byte) error {
	if len(body) == 0 || len(body) > backupMaxObjectBytes {
		return fiber.NewError(502, "Invalid backup object size.")
	}
	c.Set("Cache-Control", "no-store")
	c.Set("Content-Type", "application/octet-stream")
	return c.Send(body)
}

func (s *Server) backupAgentUpdate(c fiber.Ctx) error {
	user := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if user.AgentID == nil {
		return agentNotFound()
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	values, problems := backupRunUpdateValues(input)
	if len(problems) > 0 {
		return problems
	}
	runID := values["id"].(int64)
	delete(values, "id")
	if status, ok := values["status"].(string); ok {
		now := time.Now().UTC()
		if status == "running" {
			values["started_at"] = now
		}
		if status == "success" || status == "failed" || status == "canceled" {
			values["finished_at"] = now
		}
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// A finished run is final: its status and figures no longer change.
		result := tx.Table("qdt_backup_run").Where("id = ? AND agent_id = ? AND status IN ('queued','running')", runID, *user.AgentID).Updates(values)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var current string
			err := tx.Table("qdt_backup_run").Select("status").Where("id = ? AND agent_id = ?", runID, *user.AgentID).Take(&current).Error
			if err != nil {
				return lookupError(err, "BackupRun")
			}
			if values["status"] == current {
				return nil // a retried final report changes nothing
			}
			return fiber.NewError(409, "Backup-Lauf ist bereits beendet.")
		}
		if values["status"] == "success" {
			var manifests int64
			if err := tx.Table("qdt_backup_manifest").Where("run_id = ? AND size > 0 AND octet_length(content)=size", runID).Count(&manifests).Error; err != nil {
				return err
			}
			if manifests == 0 {
				return fiber.NewError(409, "Backup-Manifest fehlt oder ist unvollständig.")
			}
			return tx.Exec(`INSERT INTO qdt_backup_replica(run_id,agent_id,repo_id,path,transfer_mode,lan_address)
    SELECT r.id,p.replica_agent_id,p.repo_id,p.replica_path,p.replica_mode,COALESCE(d.lan_address,'') FROM qdt_backup_run r
    JOIN qdt_backup_profile p ON p.id=r.profile_id
    LEFT JOIN qdt_backup_destination d ON d.id=p.destination_id
    WHERE r.id=? AND p.replica_agent_id IS NOT NULL
    ON CONFLICT(run_id) DO NOTHING`, runID).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON("ok")
}

func backupList(raw json.RawMessage) []string {
	var values []string
	_ = json.Unmarshal(raw, &values)
	return values
}

func backupJobPayload(base string, profile backupProfile, runID int64) map[string]any {
	base = strings.TrimRight(base, "/")
	return map[string]any{
		"func":                  "backup",
		"vss_mode":              profile.VSSMode,
		"lan_cache":             profile.ReplicaMode == "lan",
		"id":                    runID,
		"profile_id":            profile.ID,
		"repo_id":               profile.RepoID.String(),
		"paths":                 backupList(profile.Paths),
		"excludes":              backupList(profile.Excludes),
		"chunk_bytes":           profile.ChunkBytes,
		"endpoint":              base + "/qdt_backup/agent/",
		"blob_url":              base + "/qdt_backup/agent/blobs/" + profile.RepoID.String() + "/",
		"manifest_url":          base + "/qdt_backup/agent/runs/" + strconv.FormatInt(runID, 10) + "/manifest/",
		"previous_manifest_url": base + "/qdt_backup/agent/repos/" + profile.RepoID.String() + "/manifest/",
		"check_url":             base + "/qdt_backup/agent/repos/" + profile.RepoID.String() + "/blobs/check/",
	}
}

func (s *Server) backupRuns(c fiber.Ctx) error {
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var rows []backupRun
	query := s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
		Select("r.*, p.name AS profile_name, p.archived_at, (p.recovery_package <> '') AS recovery_ready, COALESCE(a.agent_id,p.source_agent) AS agent, COALESCE(a.hostname,p.source_hostname) AS agent_hostname, cp.status AS replica_status, cp.error AS replica_error, cp.bytes_copied AS replica_bytes").
		Joins("LEFT JOIN qdt_backup_replica cp ON cp.run_id = r.id").
		Joins("JOIN qdt_backup_profile p ON p.id = r.profile_id").
		Joins("LEFT JOIN agents_agent a ON a.id = r.agent_id").
		Where("p.site_id IN (?)", sites).
		Order("r.created_at DESC, r.id DESC")
	if agent := strings.TrimSpace(c.Query("agent")); agent != "" {
		query = query.Where("p.source_agent = ?", agent)
	}
	if profile := c.Query("profile"); profile != "" {
		query = query.Where("p.id=?", profile)
	}
	if c.Query("archived") == "true" {
		query = query.Where("p.archived_at IS NOT NULL")
	}
	if day := c.Query("day"); day != "" {
		from, err := time.Parse("2006-01-02", day)
		if err != nil {
			return validationError{"day": {"Datum muss YYYY-MM-DD entsprechen (UTC)."}}
		}
		query = query.Where("r.created_at>=? AND r.created_at<?", from, from.AddDate(0, 0, 1))
	}
	query = query.Limit(backupRunLimit(c))
	err := query.Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

// Use the configured external URL behind a TLS-terminating reverse proxy.
func (s *Server) backupAPIURL(c fiber.Ctx) string {
	if base := strings.TrimRight(strings.TrimSpace(s.AgentAPIURL), "/"); base != "" {
		return base
	}
	return c.BaseURL()
}

func backupRunLimit(c fiber.Ctx) int {
	raw, ok := lastQuery(c, "limit")
	if !ok {
		return 100
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 100
	}
	return min(n, 500)
}

func (s *Server) backupStart(c fiber.Ctx) error {
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	user := principal(c).User
	var profile backupProfile
	var runID int64
	var hooks map[string]any
	if err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := s.backupProfileQueryDB(tx, c).Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).Where("p.id = ? AND p.enabled = true", id).Take(&profile).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "No BackupProfile matches the given query.")
			}
			return err
		}
		if _, err := backupExpireStaleRuns(tx, profile.ID, time.Now().UTC()); err != nil {
			return err
		}
		if active, err := backupProfileHasActiveRun(tx, profile.ID); err != nil {
			return err
		} else if active {
			return fiber.NewError(409, "Für dieses Profil läuft bereits ein Backup.")
		}
		if err := s.backupRequireProxmox(c.Context(), profile.Agent, profile.Paths); err != nil {
			return err
		}
		if err := s.backupRequireNative(c.Context(), profile.Agent, profile.Paths); err != nil {
			return err
		}
		if err := s.backupRequireVSS(c.Context(), profile.Agent, profile.VSSMode); err != nil {
			return err
		}
		if backupHasHooks(profile.Hooks) {
			if !principal(c).Can("can_run_scripts") {
				return fiber.NewError(403, "Dieses Profil führt Skripte aus; die Ausführungsberechtigung ist erforderlich.")
			}
			if err := s.backupRequireHooks(c.Context(), profile.Agent); err != nil {
				return err
			}
			var err error
			hooks, err = s.backupHookPayload(tx, profile.AgentID, profile.Hooks)
			if err != nil {
				return validationError{"hooks": {err.Error()}}
			}
		}
		return tx.Raw(
			"INSERT INTO qdt_backup_run(profile_id, agent_id, started_by_id) VALUES (?, ?, ?) RETURNING id",
			profile.ID, profile.AgentID, user.ID,
		).Scan(&runID).Error
	}); err != nil {
		return err
	}
	payload := backupJobPayload(s.backupAPIURL(c), profile, runID)
	if hooks != nil {
		payload["hooks"] = hooks
	}
	err = s.NATS.Publish(c.Context(), profile.Agent, payload, 10*time.Second)
	if err != nil {
		status, message := "failed", "NATS ist nicht erreichbar."
		var publish *agentbus.PublishError
		if errors.As(err, &publish) && publish.Ambiguous {
			status, message = "queued", "Backup-Start wurde gesendet, aber die Broker-Bestätigung ist unklar."
		}
		_ = s.DB.WithContext(c.Context()).Table("qdt_backup_run").Where("id = ?", runID).Updates(map[string]any{"status": status, "error": message, "exit_code": 1}).Error
	}
	var output backupRun
	if err := s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
		Select("r.*, p.name AS profile_name, p.archived_at, (p.recovery_package <> '') AS recovery_ready, COALESCE(a.agent_id,p.source_agent) AS agent, COALESCE(a.hostname,p.source_hostname) AS agent_hostname, cp.status AS replica_status, cp.error AS replica_error, cp.bytes_copied AS replica_bytes").
		Joins("LEFT JOIN qdt_backup_replica cp ON cp.run_id = r.id").
		Joins("JOIN qdt_backup_profile p ON p.id = r.profile_id").
		Joins("LEFT JOIN agents_agent a ON a.id = r.agent_id").
		Where("r.id = ?", runID).Take(&output).Error; err != nil {
		return err
	}
	statusCode := 202
	if output.Status == "failed" {
		statusCode = 503
	}
	return c.Status(statusCode).JSON(output)
}

func (s *Server) backupRestore(c fiber.Ctx) error {
	return s.backupStartRestore(c, false)
}

func (s *Server) backupStartRestore(c fiber.Ctx, verify bool) error {
	if !operationAllowed(principal(c), "restore") {
		return errForbidden()
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent messaging unavailable.")
	}
	var request backupRestoreRequest
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&request); err != nil {
			return err
		}
	}
	if request.Source == "" {
		request.Source = c.Query("source")
	}
	if request.Source == "" {
		request.Source = "primary"
	}
	if verify && (len(request.Paths) > 0 || request.Destination != "") {
		return fiber.NewError(400, "Die Integritätsprüfung prüft die vollständige Sicherung ohne Zielordner.")
	}
	if len(request.Target) > 200 || len(request.Paths) > 1000 || len(request.Destination) > 1000 || strings.ContainsRune(request.Destination, 0) {
		return fiber.NewError(400, "Invalid restore selection.")
	}
	if backupNetworkPath(request.Destination) {
		return backupNetworkPathError()
	}
	for _, path := range request.Paths {
		if path == "" || len(path) > 32768 || strings.ContainsRune(path, 0) {
			return fiber.NewError(400, "Invalid restore path.")
		}
	}
	agent, payload, err := s.backupRestorePayload(c, request)
	if err != nil {
		return err
	}
	// Older agents ignore selection/destination fields. Never send them a selective restore.
	reply, capErr := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_capabilities"}, 5*time.Second)
	capabilities, ok := reply.(map[string]any)
	if verify && (capErr != nil || !ok || capabilities["backup_verify"] != true) {
		return fiber.NewError(409, "Integritätsprüfung benötigt einen erreichbaren Agenten mit backup_verify-Unterstützung.")
	}
	if capErr != nil || !ok || capabilities["restore_v2"] != true {
		return fiber.NewError(409, "Für diesen Restore muss der Quell-Agent auf 2.11.1-qdt3 oder neuer aktualisiert und erreichbar sein.")
	}
	var restoreID int64
	operation := "restore"
	if verify {
		operation = "verify"
		payload["func"] = "backup_verify"
	}
	reused := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		restoreID, reused, err = claimRestoreOperation(tx, int64(checkResultInt(payload["id"])), int64(checkResultInt(payload["target_id"])), operation, request)
		if err != nil || reused {
			return err
		}
		return coreAudit(tx, c, "StartBackupRestore", "add", "backuprestore", operation, &restoreID, nil, map[string]any{"agent_id": agent, "run_id": payload["id"], "operation": operation, "status": "queued"}, nil)
	})
	if err != nil {
		return err
	}
	if reused {
		return c.Status(202).JSON(map[string]any{"id": restoreID, "operation_id": "restore-" + strconv.FormatInt(restoreID, 10), "status": "existing", "reused": true})
	}

	payload["restore_id"], payload["restore_path"], payload["paths"] = restoreID, request.Destination, request.Paths
	payload["endpoint"] = strings.TrimRight(s.backupAPIURL(c), "/") + "/qdt_backup/agent/restores/" + strconv.FormatInt(restoreID, 10) + "/"
	if err := s.NATS.Publish(c.Context(), agent, payload, 10*time.Second); err != nil {
		status := "queued"
		var publishErr *agentbus.PublishError
		if errors.As(err, &publishErr) && !publishErr.Ambiguous {
			status = "failed"
		}
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 5*time.Second)
		defer cancel()
		if updateErr := s.DB.WithContext(finishCtx).Table("qdt_backup_restore").Where("id=? AND status='queued'", restoreID).Updates(map[string]any{"status": status, "error": "Zustellung nicht bestätigt; keine automatische Wiederholung.", "updated_at": time.Now().UTC()}).Error; updateErr != nil {
			return updateErr
		}
		return c.Status(503).JSON(map[string]any{"id": restoreID, "operation_id": "restore-" + strconv.FormatInt(restoreID, 10), "status": status, "detail": "Zustellung nicht bestätigt. Auftragsstatus vor erneutem Versuch prüfen."})
	}
	return c.Status(202).JSON(map[string]any{"id": restoreID, "operation_id": "restore-" + strconv.FormatInt(restoreID, 10), "status": "queued"})
}

func (s *Server) backupCancelRun(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var run struct {
		ID     int64
		Agent  string
		Status string
	}
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
		Select("r.id, r.status, a.agent_id AS agent").
		Joins("LEFT JOIN agents_agent a ON a.id = r.agent_id").
		Joins("JOIN qdt_backup_profile p ON p.id=r.profile_id").Where("r.id = ? AND p.site_id IN (?)", id, sites).
		Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return lookupError(err, "BackupRun")
	}
	if err != nil {
		return err
	}
	if !backupRunIsActiveStatus(run.Status) {
		return fiber.NewError(409, "Dieser Backup-Lauf ist nicht mehr aktiv.")
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if err := s.NATS.Publish(c.Context(), run.Agent, map[string]any{"func": "backup_cancel", "id": run.ID}, 5*time.Second); err != nil {
		return fiber.NewError(502, "Der Abbruch konnte nicht bestätigt werden. Bitte den Laufstatus prüfen.")
	}
	// Only the agent can confirm that file I/O and cleanup scripts have ended.
	// Keep the run active so deletion and another start remain blocked.
	if err := backupMarkCancelRequested(s.DB.WithContext(c.Context()), run.ID); err != nil {
		return err
	}
	return c.JSON("ok")
}

func backupMarkCancelRequested(tx *gorm.DB, id int64) error {
	return tx.Table("qdt_backup_run").Where("id = ? AND status IN ?", id, backupRunActiveStatuses()).
		Update("error", "Abbruch angefordert; Agent und Nach-Skript werden noch abgewartet.").Error
}

func (s *Server) backupDeleteRun(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	var run struct {
		ID     int64
		Status string
	}
	err = s.DB.WithContext(c.Context()).Table("qdt_backup_run r").
		Select("r.id, r.status").
		Joins("LEFT JOIN agents_agent a ON a.id = r.agent_id").
		Joins("JOIN qdt_backup_profile p ON p.id=r.profile_id").Where("r.id = ? AND p.site_id IN (?)", id, sites).
		Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return lookupError(err, "BackupRun")
	}
	if err != nil {
		return err
	}
	if backupRunIsActiveStatus(run.Status) {
		return fiber.NewError(409, "Aktive Backup-Läufe bitte zuerst abbrechen.")
	}
	var pending int64
	if err := s.DB.WithContext(c.Context()).Raw(`SELECT count(*) FROM qdt_backup_run r WHERE r.id=? AND
  (EXISTS (SELECT 1 FROM qdt_backup_replica cp WHERE cp.run_id=r.id AND cp.status<>'success')
  OR EXISTS (SELECT 1 FROM qdt_backup_restore rs WHERE rs.run_id=r.id AND rs.status IN ('queued','running')))`, run.ID).Scan(&pending).Error; err != nil {
		return err
	}
	if pending > 0 {
		return fiber.NewError(409, "Zweitkopie oder Wiederherstellung ist noch nicht abgeschlossen.")
	}
	if err := s.DB.WithContext(c.Context()).Table("qdt_backup_run").Where("id = ?", run.ID).Delete(map[string]any{}).Error; err != nil {
		return err
	}
	return c.JSON("ok")
}
