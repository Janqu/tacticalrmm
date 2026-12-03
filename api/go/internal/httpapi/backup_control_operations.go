package httpapi

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type backupControlProfile struct {
	StorageMode       string                `json:"storage_mode,omitempty"`
	VSSMode           string                `json:"vss_mode,omitempty"`
	UploadConcurrency int                   `json:"upload_concurrency,omitempty"`
	ChunkBytes        int                   `json:"chunk_bytes,omitempty"`
	DataURL           string                `json:"data_url,omitempty"`
	ID                string                `json:"id"`
	Name              string                `json:"name"`
	AgentID           string                `json:"agent_id"`
	RepoID            string                `json:"repo_id"`
	DestinationPath   string                `json:"destination_path,omitempty"`
	Excludes          []string              `json:"excludes,omitempty"`
	Paths             []string              `json:"paths"`
	Options           *backupControlOptions `json:"options,omitempty"`
	// Only in runs with an upload limit: false means that the device ignores it.
	UploadLimitEnforced *bool     `json:"upload_limit_enforced,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
}
type backupControlRecoveryTask struct {
	SourceManifestSHA256 string   `json:"source_manifest_sha256,omitempty"`
	Kind                 string   `json:"kind"`
	SourceRunID          int64    `json:"source_run_id"`
	SourceAgentID        string   `json:"source_agent_id"`
	SourceLocation       string   `json:"source_location"`
	RestorePath          string   `json:"restore_path"`
	Paths                []string `json:"paths"`
	Target               string   `json:"target,omitempty"`
	Conflict             string   `json:"conflict,omitempty"`
}
type backupControlRecoveryResult struct {
	Destination string `json:"destination"`
	Files       int64  `json:"files"`
	Bytes       int64  `json:"bytes"`
}
type backupControlRun struct {
	LocalManifestSHA256 string                       `json:"local_manifest_sha256,omitempty"`
	Task                *backupControlRecoveryTask   `json:"task,omitempty"`
	RecoveryResult      *backupControlRecoveryResult `json:"recovery_result,omitempty"`
	ID                  int64                        `json:"id"`
	ProfileID           string                       `json:"profile_id"`
	AgentID             string                       `json:"agent_id"`
	RepoID              string                       `json:"repo_id"`
	Status              string                       `json:"status"`
	CreatedAt           time.Time                    `json:"created_at"`
	FinishedAt          *time.Time                   `json:"finished_at,omitempty"`
	LeaseExpiresAt      *time.Time                   `json:"lease_expires_at,omitempty"`
	CancelRequested     bool                         `json:"cancel_requested"`
	BytesUploaded       int64                        `json:"bytes_uploaded"`
	UpdatedAt           *time.Time                   `json:"updated_at,omitempty"`
	PrunedAt            *time.Time                   `json:"pruned_at,omitempty"`
	Trigger             string                       `json:"trigger,omitempty"`
	StartedBy           string                       `json:"started_by,omitempty"`
	WaitingReason       string                       `json:"waiting_reason,omitempty"`
	Progress            *backupControlProgress       `json:"progress,omitempty"`
	ProfileSnapshot     backupControlProfile         `json:"profile_snapshot"`
}
type backupControlCalendar struct {
	Kind     string `json:"kind"`
	Time     string `json:"time"`
	Timezone string `json:"timezone"`
	Weekdays []int  `json:"weekdays,omitempty"`
	MonthDay *int   `json:"month_day,omitempty"`
}
type backupControlScheduleInput struct {
	IntervalSeconds int64                  `json:"interval_seconds"`
	Enabled         bool                   `json:"enabled"`
	NextRunAt       time.Time              `json:"next_run_at"`
	Calendar        *backupControlCalendar `json:"calendar,omitempty"`
}
type backupControlSchedule struct {
	ProfileID       string                 `json:"profile_id,omitempty"`
	IntervalSeconds int64                  `json:"interval_seconds"`
	Enabled         bool                   `json:"enabled"`
	NextRunAt       time.Time              `json:"next_run_at"`
	Calendar        *backupControlCalendar `json:"calendar,omitempty"`
}

var backupControlUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (s *Server) backupControlOperation(c fiber.Ctx) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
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
	client.actor = principal(c).User.Username
	if err = client.identity(c.Context()); err != nil {
		return err
	}
	var ids []string
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=?", site).Pluck("agent_id", &ids).Error; err != nil {
		return fiber.NewError(503, "Geräteprüfung nicht verfügbar.")
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	method := c.Method()
	profileID := c.Params("profile_id")
	runID := c.Params("run_id")
	path := "/v1/"
	var existing backupControlProfile
	if profileID != "" {
		if !backupControlUUID.MatchString(profileID) {
			return fiber.ErrNotFound
		}
		path += "profiles/" + profileID
		if err = client.call(c.Context(), "GET", path, "", nil, &existing); err != nil {
			return err
		}
		if !allowed[existing.AgentID] {
			return fiber.ErrNotFound
		}
		if method != fiber.MethodGet && method != fiber.MethodHead {
			if err = s.backupControlScriptGuard(c, s.attachmentDB(c), site, profileID); err != nil {
				return err
			}
		}
		if strings.HasSuffix(c.Path(), "/schedule/") {
			path += "/schedule"
		} else if strings.HasSuffix(c.Path(), "/local-plan/") {
			return backupControlLocalPlan(c, client, existing, profileID)
		} else if strings.HasSuffix(c.Path(), "/runs/") {
			path += "/runs"
		}
	} else if runID != "" {
		id, e := strconv.ParseInt(runID, 10, 64)
		if e != nil || id < 1 {
			return fiber.ErrNotFound
		}
		path += "runs/" + strconv.FormatInt(id, 10)
		var run backupControlRun
		if err = client.call(c.Context(), "GET", path, "", nil, &run); err != nil {
			return err
		}
		if !backupControlRunAllowed(run, allowed) {
			return fiber.ErrNotFound
		}
		path += "/cancel"
	} else if strings.HasSuffix(c.Path(), "/profiles/") {
		path += "profiles"
	} else if strings.HasSuffix(c.Path(), "/runs/") {
		path += "runs"
	} else {
		path += "nodes"
	}
	if strings.HasSuffix(path, "/schedule") {
		var input *backupControlScheduleInput
		if method == "PUT" {
			input = new(backupControlScheduleInput)
			if err = backupControlDecode(c, input); err != nil {
				return err
			}
			if input.Calendar == nil && (input.IntervalSeconds < 300 || input.IntervalSeconds > 2592000 || input.NextRunAt.IsZero()) {
				return fiber.ErrBadRequest
			}
		}
		var body any // a typed nil pointer would be sent as "null"
		if input != nil {
			body = input
		}
		var result backupControlSchedule
		if err = client.call(c.Context(), method, path, "", body, &result); err != nil {
			return err
		}
		if input != nil && input.Calendar != nil && result.Calendar == nil {
			return fiber.NewError(502, "Dieser Controller unterstützt noch keine Kalender-Zeitpläne.")
		}
		return c.JSON(result)
	}
	if (method == "POST" && path == "/v1/profiles") || (method == "PUT" && profileID != "") {
		var input struct {
			StorageMode       string   `json:"storage_mode,omitempty"`
			VSSMode           string   `json:"vss_mode,omitempty"`
			UploadConcurrency int      `json:"upload_concurrency,omitempty"`
			ChunkBytes        int      `json:"chunk_bytes,omitempty"`
			DataURL           string   `json:"data_url,omitempty"`
			Name              string   `json:"name"`
			AgentID           string   `json:"agent_id"`
			DestinationPath   string   `json:"destination_path"`
			Paths             []string `json:"paths"`
			// nil keeps the stored list, an empty list clears it.
			Excludes *[]string `json:"excludes,omitempty"`
			// The same holds for options; older controllers do not know the field.
			Options *backupControlOptions `json:"options,omitempty"`
		}
		if err = backupControlDecode(c, &input); err != nil {
			return err
		}
		// Up to 16 travels as option; this field stays within what every version accepts.
		if input.UploadConcurrency > 16 {
			return backupControlProblem(400, "profile_limits", backupControlTexts["profile_limits"])
		}
		input.UploadConcurrency = min(input.UploadConcurrency, 8)
		if !input.Options.valid() {
			return backupControlProblem(400, "profile_limits", backupControlTexts["profile_limits"])
		}
		if input.Options != nil || method == "POST" {
			defaults, err := backupSiteSettings(s.attachmentDB(c), site)
			if err != nil {
				return fiber.NewError(503, "Einstellungen nicht verfügbar.")
			}
			input.Options = input.Options.resolve(defaults)
		}
		if !allowed[input.AgentID] {
			return fiber.ErrNotFound
		}
		db := s.attachmentDB(c)
		if profileID != "" && input.AgentID != existing.AgentID {
			if err = backupControlHooksMayNotMove(db, site, profileID); err != nil {
				return err
			}
		}
		if err = s.backupControlDataURL(c, client, row, input.DataURL, existing.DataURL); err != nil {
			return err
		}
		want := backupControlProfile{AgentID: input.AgentID, Paths: input.Paths, StorageMode: input.StorageMode, DestinationPath: input.DestinationPath, Options: input.Options}
		if input.Excludes != nil {
			want.Excludes = *input.Excludes
		}
		if profileID != "" && (input.Excludes == nil || input.Options == nil) {
			// The controller keeps what is missing; what counts is what was saved here.
			old := backupControlSettingsOf(existing)
			if order, err := backupControlOrderOf(db, row, profileID); err != nil {
				return fiber.NewError(503, "Die Einstellungen konnten nicht geprüft werden.")
			} else if order != nil && order.Settings != nil {
				old = *order.Settings
			}
			if input.Excludes == nil {
				want.Excludes = old.Excludes
			}
			if input.Options == nil {
				want.Options = &backupControlOptions{Includes: old.Includes}
			}
		}
		var result backupControlProfile
		if err = backupControlWrite(c.Context(), db, row, client, profileID, input, backupControlSettingsOf(want), &result); err != nil {
			return err
		}
		if method == "POST" && input.DataURL != "" && principal(c).Can("can_edit_core_settings") {
			if origin, e := backupControlOrigin(input.DataURL); e == nil && db.Exec("UPDATE qdt_backup_control_profile SET data_url=? WHERE base_url=? AND tenant=? AND profile_id=?", origin, row.BaseURL, row.Tenant, result.ID).Error != nil {
				return fiber.NewError(503, "Die Einstellungen konnten nicht vermerkt werden.")
			}
		}
		if !allowed[result.AgentID] {
			return fiber.ErrBadGateway
		}
		result.fillOptions()
		return c.JSON(result)
	}
	if method == "POST" {
		key := ""
		if profileID != "" {
			key = c.Get("Idempotency-Key")
			if len(key) < 1 || len(key) > 128 || strings.ContainsAny(key, "\r\n\x00") {
				return fiber.NewError(400, "Idempotency-Key erforderlich (max. 128 Zeichen).")
			}
		}
		var result backupControlRun
		if err = client.call(c.Context(), method, path, key, nil, &result); err != nil {
			return err
		}
		if !backupControlRunAllowed(result, allowed) {
			return fiber.ErrBadGateway
		}
		// A canceled order that never started must not be handed out later.
		if runID != "" && result.Status == "canceled" && s.attachmentDB(c).Exec("DELETE FROM qdt_backup_control_task WHERE base_url=? AND tenant=? AND run_id=?", row.BaseURL, row.Tenant, runID).Error != nil {
			return fiber.NewError(503, "Der Auftrag wurde abgebrochen, der Vermerk im RMM konnte aber nicht entfernt werden.")
		}
		if profileID != "" && result.Status == "queued" && s.NATS != nil {
			if origin, e := backupControlOrigin(s.backupAPIURL(c)); e == nil {
				// Polling remains the durable dispatch path if the wake-up is lost.
				_ = s.NATS.Publish(c.Context(), result.AgentID, map[string]any{"func": "backup_control", "endpoint": origin + "/qdt_backup/control/agent/"}, 5*time.Second)
			}
		}
		return c.JSON(result)
	}
	switch path {
	case "/v1/profiles":
		rows := []backupControlProfile{}
		if err = client.call(c.Context(), method, path, "", nil, &rows); err != nil {
			return err
		}
		result := []backupControlProfile{}
		for _, p := range rows {
			if allowed[p.AgentID] {
				p.fillOptions()
				result = append(result, p)
			}
		}
		return c.JSON(result)
	case "/v1/runs":
		rows := []backupControlRun{}
		if err = client.call(c.Context(), method, path, "", nil, &rows); err != nil {
			return err
		}
		result := []backupControlRun{}
		for _, r := range rows {
			if backupControlRunAllowed(r, allowed) {
				result = append(result, r)
			}
		}
		return c.JSON(result)
	default:
		rows := []struct {
			ID       string    `json:"id"`
			Status   string    `json:"status"`
			LastSeen time.Time `json:"last_seen"`
			Stale    bool      `json:"stale"`
		}{}
		if err = client.call(c.Context(), method, path, "", nil, &rows); err != nil {
			return err
		}
		return c.JSON(rows)
	}
}

func backupControlRunAllowed(run backupControlRun, allowed map[string]bool) bool {
	return allowed[run.AgentID] && allowed[run.ProfileSnapshot.AgentID] && (run.Task == nil || allowed[run.Task.SourceAgentID])
}
