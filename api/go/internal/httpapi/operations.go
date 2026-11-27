package httpapi

import (
	"fmt"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"sort"
	"strconv"
	"time"
)

func (s *Server) registerOperations(app *fiber.App) {
	s.registerRemediationOutbox(app)
	app.Get("/operations/", s.authenticate, s.readOperations)
	app.Get("/operations/:kind/:pk<regex(^[0-9]+$)>/", s.authenticate, s.readOperations)
	app.Post("/operations/restore/:pk<regex(^[0-9]+$)>/cancel/", s.authenticate, require("can_restore_backups"), s.auditBackupOperation, s.backupRestoreCancel)
}

type operation struct {
	ID                 string     `json:"id"`
	Kind               string     `json:"kind"`
	SourceID           int64      `json:"source_id"`
	AgentID            string     `json:"agent_id"`
	Hostname           string     `json:"hostname"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          *time.Time `json:"updated_at"`
	Deadline           time.Time  `json:"deadline"`
	Overdue            bool       `json:"overdue"`
	CanCancel          bool       `json:"can_cancel"`
	Message            string     `json:"message"`
	Files              int64      `json:"files"`
	Bytes              int64      `json:"bytes"`
	TaskID             int64      `json:"task_id,omitempty"`
	CheckID            int64      `json:"check_id,omitempty"`
	CheckStatus        string     `json:"check_status,omitempty"`
	CheckLastRun       *time.Time `json:"check_last_run,omitempty"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	TaskFinishedAt     *time.Time `json:"task_finished_at,omitempty"`
	TaskRetcode        *int64     `json:"task_retcode,omitempty"`
	VerifiedAt         *time.Time `json:"verified_at,omitempty"`
	VerificationStatus string     `json:"verification_status,omitempty"`
}

func operationAllowed(p *accounts.Principal, kind string) bool {
	if p == nil || p.User.IsInstallerUser || p.User.AgentID != nil {
		return false
	}
	if kind == "restore" {
		return p.Can("can_restore_backups")
	}
	if kind == "remediation" {
		return p.Can("can_list_autotasks") || p.Can("can_manage_autotasks")
	}
	if !p.Can("can_list_pendingactions") && !p.Can("can_manage_pendingactions") {
		return false
	}
	switch kind {
	case "update":
		return p.Can("can_update_agents")
	case "software":
		return p.Can("can_list_software") || p.Can("can_manage_software")
	}
	return false
}

func finishOperation(o *operation, now time.Time) {
	o.ID = fmt.Sprintf("%s-%d", o.Kind, o.SourceID)
	active := o.Status == "pending" || o.Status == "queued" || o.Status == "running" || o.Status == "cancel_requested" || o.Status == "uncertain"
	active = active || (o.Kind == "remediation" && (o.Status == "unverified" || o.Status == "verifying"))
	o.Overdue = active && !now.Before(o.Deadline)
	if o.Overdue {
		message := "Beobachtungsfrist überschritten; Ausführung nicht bestätigt. Vor erneutem Auftrag Gerätezustand prüfen."
		if o.Kind == "remediation" {
			o.Message += " " + message
		} else {
			o.Message = message
		}
	}
}

func (s *Server) readOperations(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	kind := c.Params("kind", c.Query("kind"))
	if kind != "" && kind != "update" && kind != "software" && kind != "restore" && kind != "remediation" {
		return fiber.NewError(400, "Invalid operation kind.")
	}
	limit := 100
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			return fiber.NewError(400, "Limit must be between 1 and 200.")
		}
		limit = n
	}
	pk := int64(0)
	if c.Params("pk") != "" {
		var err error
		pk, err = identifier(c)
		if err != nil {
			return err
		}
		if pk <= 0 {
			return fiber.NewError(404, "Operation not found.")
		}
	}
	p := principal(c)
	anyAllowed := false
	for _, k := range []string{"update", "software", "restore", "remediation"} {
		if (kind == "" || kind == k) && operationAllowed(p, k) {
			anyAllowed = true
		}
	}
	if !anyAllowed {
		return errForbidden()
	}
	result := []operation{}
	db := s.DB.WithContext(c.Context())
	now := time.Now().UTC()
	if (kind == "" || kind == "remediation") && operationAllowed(p, "remediation") {
		rows, err := s.remediationOperations(c, pk, limit, now)
		if err != nil {
			return err
		}
		result = append(result, rows...)
	}
	for _, k := range []string{"update", "software"} {
		if (kind != "" && kind != k) || !operationAllowed(p, k) {
			continue
		}
		action := "agentupdate"
		if k == "software" {
			action = "chocoinstall"
		}
		var rows []struct {
			ID                                                        int64
			AgentID, Hostname, Status, Version, Name, DetectionStatus string
			EntryTime                                                 time.Time
			Installed, Verified                                       bool
		}
		q := agentScope(db.Table("logs_pendingaction p").Joins("JOIN agents_agent a ON a.id=p.agent_id JOIN clients_site s ON s.id=a.site_id"), c).
			Where("p.action_type=?", action)
		if pk > 0 {
			q = q.Where("p.id=?", pk)
		}
		if err := q.Select(`p.id,a.agent_id,a.hostname,p.status,p.entry_time,COALESCE(p.details->>'version','') AS version,COALESCE(p.details->>'name','') AS name,COALESCE(p.details->>'detection_status','') AS detection_status,(p.details->>'installed'='true') AS installed,(p.details->>'verified'='true') AS verified`).Order("p.entry_time DESC,p.id DESC").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			o := operation{Kind: k, SourceID: r.ID, AgentID: r.AgentID, Hostname: r.Hostname, Status: r.Status, CreatedAt: r.EntryTime, Deadline: r.EntryTime.Add(30 * time.Minute)}
			if k == "update" {
				o.Message = "Agent-Update auf " + r.Version + "; wartet auf Versions-/Check-in-Nachweis."
				if r.Status == "completed" {
					o.Status = "success"
					o.Message = "Zielversion durch Agent-Rückmeldung bestätigt."
				}
			} else {
				o.Message = r.Name + ": wartet auf Installationsnachweis."
				if r.Status == "completed" {
					switch {
					case r.Verified && r.Installed:
						o.Status = "success"
						o.Message = r.Name + ": lokale Paketregistrierung bestätigt."
					case r.DetectionStatus == "failed":
						o.Status = "failed"
						o.Message = r.Name + ": Installation nicht bestätigt."
					default:
						o.Status = "unverified"
						o.Message = r.Name + ": älterer Agent, Ergebnis ohne Inventurprüfung."
					}
				}
			}
			finishOperation(&o, now)
			result = append(result, o)
		}
	}
	if (kind == "" || kind == "restore") && operationAllowed(p, "restore") {
		var exists bool
		if err := db.Raw("SELECT to_regclass('qdt_backup_restore') IS NOT NULL").Scan(&exists).Error; err != nil {
			return err
		}
		if exists {
			var rows []struct {
				ID                                   int64
				AgentID, Hostname, Status, Operation string
				CreatedAt, UpdatedAt                 time.Time
				CancelRequestedAt                    *time.Time
				Files, BytesRestored                 int64
			}
			q := s.scopedRestoreOperations(db, c)
			if pk > 0 {
				q = q.Where("r.id=?", pk)
			}
			if err := q.Select("r.id,a.agent_id,a.hostname,r.status,r.operation,r.created_at,r.updated_at,r.cancel_requested_at,r.files,r.bytes_restored").Order("r.created_at DESC,r.id DESC").Limit(limit).Find(&rows).Error; err != nil {
				return err
			}
			for _, r := range rows {
				active := r.Status == "queued" || r.Status == "running"
				o := operation{Kind: "restore", SourceID: r.ID, AgentID: r.AgentID, Hostname: r.Hostname, Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: &r.UpdatedAt, Deadline: r.CreatedAt.Add(24 * time.Hour), Files: r.Files, Bytes: r.BytesRestored, CanCancel: active && r.CancelRequestedAt == nil, Message: "Wiederherstellung"}
				if r.Operation == "verify" {
					o.Message = "Sicherungsprüfung"
				}
				if active && r.CancelRequestedAt != nil {
					o.Status = "cancel_requested"
					o.Message = "Abbruch angefordert; Agent-Bestätigung steht aus."
				}
				finishOperation(&o, now)
				result = append(result, o)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].ID > result[j].ID
		}
		return result[i].CreatedAt.After(result[j].CreatedAt)
	})
	if pk > 0 {
		if len(result) == 0 {
			return fiber.NewError(404, "Operation not found.")
		}
		return c.JSON(result[0])
	}
	truncated := len(result) > limit
	if truncated {
		result = result[:limit]
	}
	return c.JSON(fiber.Map{"operations": result, "limit": limit, "possibly_more": truncated || len(result) == limit})
}

func (s *Server) scopedRestoreOperations(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	return agentScope(db.Table("qdt_backup_restore r").Joins("JOIN agents_agent a ON a.id=r.agent_id JOIN clients_site s ON s.id=a.site_id JOIN qdt_backup_run br ON br.id=r.run_id JOIN qdt_backup_profile bp ON bp.id=br.profile_id"), c).Where("bp.site_id IN (?)", sites)
}
