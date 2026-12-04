package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// backupControlPlanApply brings one device to the plan's settings. It may be repeated
// at any time; expected per-device problems are answers, not errors.
func (s *Server) backupControlPlanApply(c fiber.Ctx) error {
	db := s.attachmentDB(c)
	plan, err := s.backupPlanOne(c, db, false)
	if err != nil {
		return err
	}
	m := plan.member(c.Params("agent_id"))
	if m == nil {
		return fiber.ErrNotFound
	}
	if err = backupPlanDatabaseRight(c, plan.Settings); err != nil {
		return err
	}
	var agentSite int64
	if err = db.Table("agents_agent").Select("site_id").Where("agent_id=?", m.AgentID).Scan(&agentSite).Error; err != nil {
		return fiber.NewError(503, "Geräteprüfung nicht verfügbar.")
	}
	row, err := s.backupControlLoad(c, m.SiteID)
	if err != nil && !errors.Is(err, fiber.ErrNotFound) {
		return err
	}
	connected := err == nil && row.Enabled
	// Committed before the controller is asked to create anything.
	mark := db.Exec("UPDATE qdt_backup_control_plan_member SET attempted_at=now() WHERE plan_id=? AND agent_id=? AND attempted_at IS NULL", plan.ID, m.AgentID)
	if mark.Error != nil {
		return mark.Error
	}
	job := backupPlanJob{s: s, c: c, plan: plan, m: m, first: mark.RowsAffected == 1}
	err = db.Transaction(func(tx *gorm.DB) error {
		// One request per device: the row stays locked until the profile is recorded.
		err := tx.Table("qdt_backup_control_plan_member").Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
			Select("profile_id,key_ready,applied_version").Where("plan_id=? AND agent_id=? AND site_id=?", plan.ID, m.AgentID, m.SiteID).Take(m).Error
		var locked *pgconn.PgError
		if errors.As(err, &locked) && locked.Code == "55P03" {
			return fiber.NewError(409, "Der Plan wird auf diesem Gerät gerade angewendet.")
		}
		if err != nil {
			return err
		}
		var current struct {
			Name, Raw string
			Version   int64
		}
		if err = tx.Table("qdt_backup_control_plan").Select("name,version,settings::text AS raw").Where("id=?", plan.ID).Take(&current).Error; err != nil {
			return err
		}
		job.plan.Name, job.plan.Version, job.plan.Settings = current.Name, current.Version, backupControlPlanSettings{}
		if err = json.Unmarshal([]byte(current.Raw), &job.plan.Settings); err != nil {
			return err
		}
		if err = backupPlanDatabaseRight(c, job.plan.Settings); err != nil {
			return err // changed in between
		}
		switch {
		case agentSite != m.SiteID:
			err = backupPlanProblem{"moved", "Das Gerät ist nicht mehr an diesem Standort. Aus dem Plan nehmen und neu hinzufügen."}
		case !connected:
			err = backupPlanProblem{"not_connected", "Der Standort hat keine aktive Controller-Verbindung."}
		default:
			err = job.run(row)
		}
		m.LastState, m.LastError = "done", ""
		var problem backupPlanProblem
		var httpError *fiber.Error
		switch {
		case err == nil:
			m.AppliedVersion = job.plan.Version
		case errors.As(err, &problem):
			m.LastState, m.LastError = problem.state, problem.message
		case errors.As(err, &httpError):
			// Messages of the controller client carry no upstream diagnostics.
			m.LastState, m.LastError = "error", httpError.Message
		default:
			return err
		}
		return tx.Exec("UPDATE qdt_backup_control_plan_member SET profile_id=?,key_ready=?,applied_version=?,last_state=?,last_error=?,attempted_at=CASE WHEN ? THEN NULL ELSE attempted_at END WHERE plan_id=? AND agent_id=?",
			m.ProfileID, m.KeyReady, m.AppliedVersion, m.LastState, m.LastError, job.first && !job.uncertain, plan.ID, m.AgentID).Error
	})
	if err != nil {
		return err
	}
	c.Locals("backup_control_result", m.LastState)
	return c.JSON(m)
}

type backupPlanJob struct {
	s    *Server
	c    fiber.Ctx
	plan backupControlPlan
	m    *backupControlPlanMember
	// first: no earlier request can have created an unrecorded profile.
	first bool
	// uncertain: a create request was sent and not certainly refused.
	uncertain bool
	client    *backupControlClient
	ctx       context.Context
}

func (j *backupPlanJob) call(method, path string, input, output any) error {
	return j.client.call(j.ctx, method, path, "", input, output)
}

func (j *backupPlanJob) run(row backupControlConnection) error {
	s, m, set := j.s, j.m, j.plan.Settings
	paths, err := set.pathsFor(m.Plat)
	if err != nil {
		return err
	}
	if j.client, err = s.backupControlClientFor(row); err != nil {
		return err
	}
	defer j.client.client.CloseIdleConnections()
	j.client.actor = principal(j.c).User.Username
	ctx, cancel := context.WithTimeout(j.c.Context(), time.Minute)
	defer cancel()
	j.ctx = ctx
	if err = j.client.identity(ctx); err != nil {
		return err
	}
	profile, err := j.find()
	if err != nil {
		return err
	}
	if profile != nil {
		if err = s.backupControlScriptGuard(j.c, s.attachmentDB(j.c), m.SiteID, profile.ID); err != nil {
			return backupPlanAgentProblem(err, "error")
		}
	}
	if set.SourceKind == "machine" && (profile == nil || !slices.Equal(profile.Paths, paths)) {
		if s.NATS == nil {
			return fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
		}
		status, err := s.NATS.Request(ctx, m.AgentID, map[string]any{"func": "backup_key_status"}, 5*time.Second)
		if err != nil {
			return backupPlanProblem{"offline", "Agent nicht erreichbar."}
		}
		if caps, ok := status.(map[string]any); !ok || caps[backupPlanSystemImages[m.Plat].capability] != true {
			return backupPlanProblem{"agent_outdated", "Komplette Maschine: Der Agent benötigt ein Update."}
		}
		if err = s.backupControlAgentImage(j.c, m.AgentID, paths[0], "{}"); err != nil {
			return backupPlanAgentProblem(err, "error")
		}
	}
	var problems []string
	if set.SourceKind == "databases" {
		var old []string
		if profile != nil {
			old = profile.Paths
		}
		if paths, problems, err = s.backupPlanDatabases(j.c, m.AgentID, old); err != nil {
			var coded *backupControlError
			if errors.As(err, &coded) && coded.Code == "agent_outdated" {
				return backupPlanProblem{coded.Code, err.Error()}
			}
			return backupPlanAgentProblem(err, "error")
		}
		if len(paths) == 0 {
			if len(problems) == 0 {
				return backupPlanProblem{"unsupported", "Auf dem Gerät wurde keine Datenbank-Instanz gefunden."}
			}
			return backupPlanProblem{"error", backupPlanProblems(problems)}
		}
	}
	if profile, err = j.save(row, profile, paths); err != nil {
		return err
	}
	m.ProfileID = &profile.ID
	base := "/v1/profiles/" + profile.ID
	if !m.KeyReady {
		// A finished backup proves that the device already holds the key.
		var proof backupControlRecoveryStatus
		if err = j.call("GET", base+"/recovery-status", nil, &proof); err != nil && backupPlanStatus(err) != 404 {
			return err
		}
		m.KeyReady = err == nil && proof.ProfileID == profile.ID && proof.LastBackup != nil
	}
	if !m.KeyReady {
		if err = j.schedule(base, false); err != nil {
			return err
		}
		if err = s.backupControlConnectAgent(j.c, m.AgentID); err != nil {
			return backupPlanAgentProblem(err, "agent_outdated")
		}
		return backupPlanProblem{"key_required", "Der Schlüssel des Geräts fehlt noch; der Zeitplan ist nicht aktiv."}
	}
	var retention backupControlRetention
	if err = j.call("PUT", base+"/retention", set.Retention, &retention); err != nil {
		return err
	}
	var verify backupControlVerifyPolicy
	if err = j.call("PUT", base+"/verify-policy", set.Verify, &verify); err != nil {
		return err
	}
	if retention.ProfileID != profile.ID || verify.ProfileID != profile.ID {
		return fiber.ErrBadGateway
	}
	if err = j.schedule(base, set.Enabled); err != nil || len(problems) == 0 {
		return err
	}
	return backupPlanProblem{"incomplete", "Der Plan ist aktiv, aber nicht für alle Instanzen. " + backupPlanProblems(problems)}
}

func backupPlanProblems(problems []string) string {
	if len(problems) > 10 {
		problems = append(problems[:10:10], "weitere Instanzen")
	}
	return strings.Join(problems, " ")
}

// find returns this member's profile, or nil when it certainly does not exist.
func (j *backupPlanJob) find() (*backupControlProfile, error) {
	m := j.m
	if m.ProfileID != nil {
		var p backupControlProfile
		err := j.call("GET", "/v1/profiles/"+url.PathEscape(*m.ProfileID), nil, &p)
		if err == nil && (p.ID != *m.ProfileID || p.AgentID != m.AgentID) {
			err = fiber.ErrBadGateway
		}
		if err == nil {
			return &p, nil
		}
		if backupPlanStatus(err) != 404 {
			return nil, err
		}
		// Another controller now: profile and key start over.
		m.ProfileID, m.KeyReady = nil, false
	}
	var rows []backupControlProfile
	if err := j.call("GET", "/v1/profiles", nil, &rows); err != nil {
		return nil, err
	}
	for i, p := range rows {
		if p.AgentID != m.AgentID || !strings.HasSuffix(p.Name, backupPlanMarker(j.plan.ID)) || !backupControlUUID.MatchString(p.ID) {
			continue
		}
		if (p.StorageMode != "online" && p.StorageMode != "") || p.DestinationPath != "" {
			return nil, fiber.NewError(409, "Das vorhandene Profil dieses Plans hat ein anderes Ziel.")
		}
		return &rows[i], nil
	}
	// The controller lists at most 100 profiles, newest first.
	if len(rows) >= 100 && !j.first {
		return nil, fiber.NewError(409, "Ein früherer Versuch wurde nicht bestätigt und die Profilliste des Controllers ist unvollständig. Profil im Backup Controller prüfen.")
	}
	return nil, nil
}

func (j *backupPlanJob) save(row backupControlConnection, old *backupControlProfile, paths []string) (*backupControlProfile, error) {
	m, set := j.m, j.plan.Settings
	vss := "off"
	if m.Plat == "windows" {
		vss = set.VSSMode
	}
	// Always send excludes: the controller keeps the old list when the field is missing.
	settings, err := backupSiteSettings(j.s.attachmentDB(j.c), m.SiteID)
	if err != nil {
		return nil, err
	}
	options := set.Options.resolve(settings)
	body := fiber.Map{"name": j.plan.Name + backupPlanMarker(j.plan.ID), "agent_id": m.AgentID, "paths": paths, "excludes": set.Excludes, "storage_mode": "online", "destination_path": "", "vss_mode": vss, "upload_concurrency": set.UploadConcurrency}
	if options == nil && old != nil && old.Options != nil {
		options = &backupControlOptions{}
	}
	// Older controllers do not know the field.
	if options != nil {
		body["options"] = options
	}
	var known *backupControlOptions
	if old != nil {
		known = old.Options
	}
	if needs := options.needs(); len(needs) > 0 && !sameBackupOptions(known, options) {
		if j.s.NATS == nil {
			return nil, fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
		}
		status, err := j.s.NATS.Request(j.ctx, m.AgentID, map[string]any{"func": "backup_key_status"}, 5*time.Second)
		if err != nil {
			return nil, backupPlanProblem{"offline", "Agent nicht erreichbar."}
		}
		caps, _ := status.(map[string]any)
		for _, name := range needs {
			if caps[name] != true {
				return nil, backupPlanProblem{"agent_outdated", "Dateifilter oder Fehlerverhalten: Der Agent benötigt ein Update."}
			}
		}
	}
	db := j.s.attachmentDB(j.c)
	want := backupControlSettingsOf(backupControlProfile{AgentID: m.AgentID, Paths: paths, Excludes: set.Excludes, Options: options})
	var out backupControlProfile
	if old == nil {
		m.KeyReady, j.uncertain = false, true
		if err := backupControlWrite(j.ctx, db, row, j.client, "", body, want, &out); err != nil {
			j.uncertain = !backupControlRefused(err)
			return nil, err
		}
	} else {
		oldVSS := old.VSSMode
		if oldVSS == "" {
			oldVSS = "off"
		}
		// A running backup blocks changes; an unchanged profile needs none.
		if old.Name == body["name"] && slices.Equal(old.Paths, paths) && slices.Equal(old.Excludes, set.Excludes) && oldVSS == vss && old.UploadConcurrency == set.UploadConcurrency && sameBackupOptions(old.Options, options) {
			if backupControlExpect(db, row, old.ID, want) != nil || backupControlSettle(db, row, old.ID, nil) != nil {
				return nil, fiber.NewError(503, "Die Einstellungen konnten nicht vermerkt werden.")
			}
			return old, nil
		}
		body["data_url"], body["chunk_bytes"] = old.DataURL, old.ChunkBytes
		if err := backupControlWrite(j.ctx, db, row, j.client, old.ID, body, want, &out); err != nil {
			if backupPlanStatus(err) == 409 {
				return nil, backupPlanProblem{"busy", "Auf dem Gerät läuft eine Sicherung oder ein lokaler Zeitplan. Später erneut anwenden."}
			}
			return nil, err
		}
	}
	if out.AgentID != m.AgentID || !backupControlUUID.MatchString(out.ID) || (old != nil && out.ID != old.ID) {
		return nil, fiber.ErrBadGateway
	}
	return &out, nil
}

// An unchanged interval keeps its next run; the controller does that for calendars.
func (j *backupPlanJob) schedule(base string, enabled bool) error {
	want := j.plan.Settings.Schedule
	if want.Calendar == nil {
		var old backupControlSchedule
		err := j.call("GET", base+"/schedule", nil, &old)
		if err == nil && old.Calendar == nil && old.Enabled == enabled && old.IntervalSeconds == want.IntervalSeconds {
			return nil
		}
		if err != nil && backupPlanStatus(err) != 404 {
			return err
		}
	}
	input := backupControlScheduleInput{IntervalSeconds: want.IntervalSeconds, Enabled: enabled, NextRunAt: time.Now().UTC().Truncate(time.Hour).Add(time.Hour), Calendar: want.Calendar}
	var out backupControlSchedule
	if err := j.call("PUT", base+"/schedule", input, &out); err != nil {
		if backupPlanStatus(err) == 409 {
			return backupPlanProblem{"busy", "Auf dem Gerät ist ein lokaler Zeitplan aktiv. Diesen zuerst ausschalten."}
		}
		return err
	}
	if want.Calendar != nil && out.Calendar == nil {
		return fiber.NewError(502, "Dieser Controller unterstützt noch keine Kalender-Zeitpläne.")
	}
	if out.Enabled != enabled {
		return fiber.ErrBadGateway
	}
	return nil
}
