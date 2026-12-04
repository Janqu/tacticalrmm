package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// The controller queues work, but does not decide what devices do: recovery work is
// handed out only as ordered here, and backups only as their profile was last saved here.

func backupHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// backupControlTaskDigest covers all of a recovery run that the agent acts on.
func backupControlTaskDigest(run backupControlRun) string {
	raw, _ := json.Marshal([]any{run.AgentID, run.RepoID, run.Task.Kind, run.Task.SourceRunID, run.Task.SourceAgentID, run.Task.SourceLocation, run.Task.SourceManifestSHA256,
		run.Task.RestorePath, append([]string{}, run.Task.Paths...), run.Task.Target, run.Task.Conflict,
		append([]string{}, run.ProfileSnapshot.Paths...), run.ProfileSnapshot.DestinationPath, backupControlMode(run.ProfileSnapshot.StorageMode)})
	return backupHash(string(raw))
}

func backupControlMode(mode string) string {
	if mode == "" {
		return "online"
	}
	return mode
}

// Answers after which the controller certainly did nothing.
func backupControlRefused(err error) bool {
	return slices.Contains([]int{400, 404, 409, 429}, backupPlanStatus(err))
}

// backupControlOrderTask is committed before the controller is asked, so a crash in
// between leaves an order without run ID, which the claim of the device then takes.
func backupControlOrderTask(db *gorm.DB, row backupControlConnection, run backupControlRun, user string) (int64, error) {
	if err := db.Exec("DELETE FROM qdt_backup_control_task WHERE created_at<now()-interval '180 days' OR run_id IS NULL AND created_at<now()-interval '7 days'").Error; err != nil {
		return 0, err
	}
	var id int64
	err := db.Raw("INSERT INTO qdt_backup_control_task(base_url,tenant,agent_id,digest,created_by) VALUES(?,?,?,?,?) RETURNING id", row.BaseURL, row.Tenant, run.AgentID, backupControlTaskDigest(run), user).Scan(&id).Error
	return id, err
}

func backupControlDropTask(db *gorm.DB, id int64) error {
	return db.Exec("DELETE FROM qdt_backup_control_task WHERE id=?", id).Error
}

// backupControlBindTask gives an order its run. A repeated request names the run of an
// earlier one, whose claim must stay the only one.
func backupControlBindTask(db *gorm.DB, row backupControlConnection, id, run int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var known int64
		if err := tx.Table("qdt_backup_control_task").Where("base_url=? AND tenant=? AND run_id=? AND id<>?", row.BaseURL, row.Tenant, run, id).Count(&known).Error; err != nil {
			return err
		}
		if known > 0 {
			return backupControlDropTask(tx, id)
		}
		return tx.Exec("UPDATE qdt_backup_control_task SET run_id=? WHERE id=? AND (run_id IS NULL OR run_id=?)", run, id, run).Error
	})
}

type backupControlOrderSettings struct {
	AgentID         string   `json:"agent_id"`
	Paths           []string `json:"paths"`
	Excludes        []string `json:"excludes"`
	Includes        []string `json:"includes"`
	DestinationPath string   `json:"destination_path"`
	StorageMode     string   `json:"storage_mode"`
}

func backupControlSettingsOf(p backupControlProfile) backupControlOrderSettings {
	out := backupControlOrderSettings{AgentID: p.AgentID, Paths: append([]string{}, p.Paths...), Excludes: append([]string{}, p.Excludes...), Includes: []string{}, DestinationPath: p.DestinationPath, StorageMode: backupControlMode(p.StorageMode)}
	if p.Options != nil {
		out.Includes = append(out.Includes, p.Options.Includes...)
	}
	return out
}

func (a backupControlOrderSettings) same(b backupControlOrderSettings) bool {
	return a.AgentID == b.AgentID && slices.Equal(a.Paths, b.Paths) && slices.Equal(a.Excludes, b.Excludes) && slices.Equal(a.Includes, b.Includes) && a.DestinationPath == b.DestinationPath && a.StorageMode == b.StorageMode
}

type backupControlOrder struct {
	Settings, Pending *backupControlOrderSettings
	DataURL           string
}

// backupControlOrderOf answers nil for a profile the RMM never wrote.
func backupControlOrderOf(db *gorm.DB, row backupControlConnection, profile string) (*backupControlOrder, error) {
	var raw struct {
		Settings, Pending *string
		DataURL           string
	}
	err := db.Table("qdt_backup_control_profile").Select("settings::text AS settings,pending::text AS pending,data_url").Where("base_url=? AND tenant=? AND profile_id=?", row.BaseURL, row.Tenant, profile).Take(&raw).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &backupControlOrder{DataURL: raw.DataURL}
	for _, part := range []struct {
		raw *string
		to  **backupControlOrderSettings
	}{{raw.Settings, &out.Settings}, {raw.Pending, &out.Pending}} {
		if part.raw != nil {
			if err = json.Unmarshal([]byte(*part.raw), part.to); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// backupControlExpect notes a change before it is sent.
func backupControlExpect(db *gorm.DB, row backupControlConnection, profile string, set backupControlOrderSettings) error {
	raw, err := json.Marshal(set)
	if err != nil {
		return err
	}
	return db.Exec(`INSERT INTO qdt_backup_control_profile(base_url,tenant,profile_id,pending) VALUES(?,?,?,?::jsonb)
		ON CONFLICT(base_url,tenant,profile_id) DO UPDATE SET pending=excluded.pending,updated_at=now()`, row.BaseURL, row.Tenant, profile, string(raw)).Error
}

// backupControlSettle ends what backupControlExpect began, unless the outcome is unknown.
func backupControlSettle(db *gorm.DB, row backupControlConnection, profile string, err error) error {
	query := "UPDATE qdt_backup_control_profile SET settings=COALESCE(pending,settings),pending=NULL,updated_at=now() WHERE base_url=? AND tenant=? AND profile_id=?"
	if err != nil {
		if !backupControlRefused(err) {
			return nil
		}
		query = "UPDATE qdt_backup_control_profile SET pending=NULL,updated_at=now() WHERE base_url=? AND tenant=? AND profile_id=?"
	}
	return db.Exec(query, row.BaseURL, row.Tenant, profile).Error
}

// backupControlWrite sends a profile change, remembering what was asked for.
func backupControlWrite(ctx context.Context, db *gorm.DB, row backupControlConnection, client *backupControlClient, profile string, body any, set backupControlOrderSettings, out *backupControlProfile) error {
	unavailable := fiber.NewError(503, "Die Einstellungen konnten nicht vermerkt werden.")
	method, path := "POST", "/v1/profiles"
	if profile != "" {
		method, path = "PUT", "/v1/profiles/"+profile
		if backupControlExpect(db, row, profile, set) != nil {
			return unavailable
		}
	}
	err := client.call(ctx, method, path, "", body, out)
	if profile == "" {
		// Without an answer the profile stays unknown, and has no scripts.
		if err != nil || !backupControlUUID.MatchString(out.ID) {
			return err
		}
		if known, e := backupControlOrderOf(db, row, out.ID); e != nil || known != nil {
			return fiber.ErrBadGateway // not a new profile
		}
		if profile = out.ID; backupControlExpect(db, row, profile, set) != nil {
			return unavailable
		}
	}
	if settled := backupControlSettle(db, row, profile, err); err == nil && settled != nil {
		return unavailable
	}
	return err
}

// backupControlKnow takes over profiles as they are, where nothing is known yet.
func backupControlKnow(db *gorm.DB, row backupControlConnection, profiles ...backupControlProfile) error {
	for _, p := range profiles {
		raw, err := json.Marshal(backupControlSettingsOf(p))
		if err != nil {
			return err
		}
		if err = db.Exec(`INSERT INTO qdt_backup_control_profile(base_url,tenant,profile_id,settings) VALUES(?,?,?,?::jsonb)
			ON CONFLICT(base_url,tenant,profile_id) DO UPDATE SET settings=COALESCE(qdt_backup_control_profile.settings,excluded.settings)`, row.BaseURL, row.Tenant, p.ID, string(raw)).Error; err != nil {
			return err
		}
	}
	return nil
}

// backupControlScriptGuard: scripts run with the rights of the device's service. Who may
// not run scripts may neither start them nor change when and around what they run.
func (s *Server) backupControlScriptGuard(c fiber.Ctx, db *gorm.DB, site int64, profiles ...string) error {
	if principal(c).Can("can_run_scripts") || len(profiles) == 0 {
		return nil
	}
	var n int64
	if err := db.Table("qdt_backup_control_hook").Where("site_id=? AND profile_id IN ?", site, profiles).Count(&n).Error; err != nil {
		return fiber.NewError(503, "Skripte nicht verfügbar.")
	}
	if n > 0 {
		return backupControlProblem(403, "scripts_permission", "Für dieses Profil sind Skripte eingerichtet. Änderungen und Starts benötigen zusätzlich das Recht zum Ausführen von Skripten.")
	}
	return nil
}

// backupControlDeviceScriptGuard is for settings of a device that decide what runs with
// scripts there back up, whichever profile that is.
func (s *Server) backupControlDeviceScriptGuard(c fiber.Ctx, db *gorm.DB, agent string) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	var profiles []string
	if err = db.Table("qdt_backup_control_hook").Where("site_id=? AND agent_id=?", site, agent).Pluck("profile_id", &profiles).Error; err != nil {
		return fiber.NewError(503, "Skripte nicht verfügbar.")
	}
	return s.backupControlScriptGuard(c, db, site, profiles...)
}

// backupControlHooksMayNotMove: scripts were chosen for one device.
func backupControlHooksMayNotMove(db *gorm.DB, site int64, profile string) error {
	var n int64
	if err := db.Table("qdt_backup_control_hook").Where("site_id=? AND profile_id=?", site, profile).Count(&n).Error; err != nil {
		return fiber.NewError(503, "Skripte nicht verfügbar.")
	}
	if n > 0 {
		return backupControlProblem(409, "scripts_bound", "Für dieses Profil sind Skripte eingerichtet. Vor dem Wechsel des Geräts die Skripte entfernen.")
	}
	return nil
}

const (
	backupControlUnordered = "Vom RMM abgelehnt: Dieser Auftrag wurde nicht im RMM erteilt oder stammt aus der Zeit vor dessen Aktualisierung. Bitte im RMM neu starten."
	backupControlChanged   = "Vom RMM abgelehnt: Quellen, Filter, Ziel oder Gerät weichen von den im RMM gespeicherten Einstellungen ab. Profil im RMM prüfen und neu speichern."
	backupControlTooOld    = "Vom RMM abgelehnt: Der Agent kann Datenbanken nicht wiederherstellen. Bitte zuerst aktualisieren."
	backupControlUnknown   = "Vom RMM abgelehnt: Für dieses Gerät sind Skripte eingerichtet, das Profil ist im RMM aber nicht bekannt. Profil im RMM prüfen und neu speichern."
	backupControlForeign   = "Vom RMM abgelehnt: Die Skripte dieses Profils gehören zu einer anderen Controller-Verbindung oder einem anderen Gerät. Skripte neu speichern."
	backupControlRepeated  = "Vom RMM abgelehnt: Die Skripte dieses Laufs wurden bereits ausgegeben."
	backupControlTooSoon   = "Vom RMM abgelehnt: Die Skripte dieses Profils wurden vor weniger als einer Minute ausgegeben."
)

// backupControlVet decides on a run the controller hands out. A text refuses it.
func backupControlVet(db *gorm.DB, row backupControlConnection, run backupControlRun, hooks []backupControlHookRow, lease string) (string, error) {
	order, err := backupControlOrderOf(db, row, run.ProfileID)
	if err != nil {
		return "", err
	}
	if run.Task != nil {
		// The target of a profile cannot change, so it holds for its older backups, too.
		if order != nil && order.Settings != nil && (order.Settings.DestinationPath != run.ProfileSnapshot.DestinationPath || order.Settings.StorageMode != backupControlMode(run.ProfileSnapshot.StorageMode)) {
			return backupControlChanged, nil
		}
		return backupControlVetTask(db, row, run, backupHash(lease))
	}
	got := backupControlSettingsOf(run.ProfileSnapshot)
	expected := order != nil && (order.Settings != nil && order.Settings.same(got) || order.Pending != nil && order.Pending.same(got))
	if !expected && order != nil && order.Settings != nil {
		return backupControlChanged, nil
	}
	if !expected && len(hooks) > 0 {
		return backupControlUnknown, nil
	}
	for _, hook := range hooks {
		if hook.ProfileID == run.ProfileID {
			if hook.BaseURL != row.BaseURL || hook.Tenant != row.Tenant {
				return backupControlForeign, nil
			}
			return backupControlVetHooks(db, row, run, backupHash(lease))
		}
	}
	return "", nil
}

func backupControlVetTask(db *gorm.DB, row backupControlConnection, run backupControlRun, lease string) (reason string, err error) {
	digest := backupControlTaskDigest(run)
	err = db.Transaction(func(tx *gorm.DB) error {
		var known []struct{ AgentID, Digest, LeaseHash string }
		if err := tx.Raw("SELECT agent_id,digest,lease_hash FROM qdt_backup_control_task WHERE base_url=? AND tenant=? AND run_id=? FOR UPDATE", row.BaseURL, row.Tenant, run.ID).Scan(&known).Error; err != nil {
			return err
		}
		if len(known) == 0 {
			bound := tx.Exec(`UPDATE qdt_backup_control_task SET run_id=?,lease_hash=? WHERE id=(SELECT id FROM qdt_backup_control_task WHERE base_url=? AND tenant=? AND agent_id=? AND digest=? AND run_id IS NULL
				AND created_at>now()-interval '7 days' ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)`, run.ID, lease, row.BaseURL, row.Tenant, run.AgentID, digest)
			if bound.Error != nil {
				return bound.Error
			}
			// The controller orders checks itself, which write nothing on the device.
			t := run.Task
			if bound.RowsAffected == 0 && !(t.Kind == "verify" && t.SourceAgentID == run.AgentID && t.RestorePath == "" && len(t.Paths) == 0 && t.Target == "" && t.Conflict == "") {
				reason = backupControlUnordered
			}
			return nil
		}
		if known[0].AgentID != run.AgentID || known[0].Digest != digest || (known[0].LeaseHash != "" && known[0].LeaseHash != lease) {
			reason = backupControlUnordered
			return nil
		}
		return tx.Exec("UPDATE qdt_backup_control_task SET lease_hash=? WHERE base_url=? AND tenant=? AND run_id=?", lease, row.BaseURL, row.Tenant, run.ID).Error
	})
	return reason, err
}

// backupControlVetHooks lets scripts out once per run and limits how often a controller
// can make them run by inventing runs. The same lease asks again after a lost answer.
func backupControlVetHooks(db *gorm.DB, row backupControlConnection, run backupControlRun, lease string) (reason string, err error) {
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", "qdt_backup_hook:"+row.BaseURL+":"+row.Tenant+":"+run.ProfileID).Error; err != nil {
			return err
		}
		var known []string
		if err := tx.Raw("SELECT lease_hash FROM qdt_backup_control_hook_run WHERE base_url=? AND tenant=? AND run_id=?", row.BaseURL, row.Tenant, run.ID).Scan(&known).Error; err != nil {
			return err
		}
		if len(known) > 0 {
			if known[0] != lease {
				reason = backupControlRepeated
			}
			return nil
		}
		var recent int64
		if err := tx.Table("qdt_backup_control_hook_run").Where("base_url=? AND tenant=? AND profile_id=? AND delivered_at>now()-interval '1 minute'", row.BaseURL, row.Tenant, run.ProfileID).Count(&recent).Error; err != nil {
			return err
		}
		if recent > 0 {
			reason = backupControlTooSoon
			return nil
		}
		return tx.Exec("INSERT INTO qdt_backup_control_hook_run(base_url,tenant,run_id,profile_id,lease_hash) VALUES(?,?,?,?,?)", row.BaseURL, row.Tenant, run.ID, run.ProfileID, lease).Error
	})
	return reason, err
}

// backupControlRefuse ends a refused run, so that it neither blocks the device nor
// looks as if it were still waiting.
func (s *Server) backupControlRefuse(ctx context.Context, client *backupControlClient, run backupControlRun, agent, lease, reason string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := client.call(ctx, "POST", "/v1/operator/agents/"+url.PathEscape(agent)+"/runs/"+strconv.FormatInt(run.ID, 10)+"/finish", "", fiber.Map{"lease_token": lease, "status": "failed", "message": reason, "bytes_uploaded": run.BytesUploaded}, nil)
	if s.Logger != nil {
		s.Logger.Error("backup run refused", "run_id", run.ID, "profile_id", run.ProfileID, "agent_id", agent, "recovery", run.Task != nil, "reported", err == nil)
	}
	return backupControlProblem(409, "order_refused", reason)
}

// backupControlDataURL: the RMM and devices connect to it, so only administrators name a
// new one. The controller's default and an unchanged one are no news.
func (s *Server) backupControlDataURL(c fiber.Ctx, client *backupControlClient, row backupControlConnection, wanted, existing string) error {
	if wanted == "" {
		return nil
	}
	origin, err := backupControlOrigin(wanted)
	if err != nil {
		return err
	}
	if principal(c).Can("can_edit_core_settings") {
		return nil
	}
	if old, err := backupControlOrigin(existing); err == nil && old == origin {
		return nil
	}
	approved, err := backupControlDataOrigins(s.attachmentDB(c), row)
	if err != nil {
		return fiber.NewError(503, "Adresse des Datenservers nicht prüfbar.")
	}
	if slices.Contains(approved, origin) {
		return nil
	}
	var health struct {
		DataURL string `json:"data_url"`
	}
	if client.call(c.Context(), "GET", "/v1/health", "", nil, &health) == nil {
		if standard, err := backupControlOrigin(health.DataURL); err == nil && standard == origin {
			return nil
		}
	}
	return backupControlProblem(403, "data_url_permission", "Eine andere Adresse des Datenservers darf nur die Administration eintragen.")
}

// backupControlDataOrigins are the data servers named by administrators.
func backupControlDataOrigins(db *gorm.DB, row backupControlConnection) ([]string, error) {
	var out []string
	err := db.Table("qdt_backup_control_profile").Where("base_url=? AND tenant=? AND data_url<>''", row.BaseURL, row.Tenant).Distinct().Pluck("data_url", &out).Error
	return out, err
}
