package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Scripts around a backup live here only. The controller neither stores nor sees them,
// and nothing it answers can become one: the agent takes them from our claim answer.

type backupControlHook struct {
	ScriptID int64 `json:"script_id"`
	// Empty uses the arguments stored with the script.
	Args    []string `json:"args"`
	WorkDir string   `json:"workdir"`
	Timeout int      `json:"timeout"`
	// Before: a failing script aborts the backup. After: not used.
	FailBackup bool `json:"fail_backup"`
	// After: also runs when the backup failed.
	Always bool `json:"always"`
}

type backupControlHookSettings struct {
	Pre  *backupControlHook `json:"pre"`
	Post *backupControlHook `json:"post"`
}

func decodeStrict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("one JSON value required")
	}
	return nil
}

func (h backupControlHookSettings) valid() bool {
	for _, hook := range []*backupControlHook{h.Pre, h.Post} {
		if hook == nil {
			continue
		}
		if hook.ScriptID < 1 || hook.Timeout < 1 || hook.Timeout > 180 || len(hook.WorkDir) > 1000 || strings.ContainsAny(hook.WorkDir, "\r\n\x00") {
			return false
		}
		if hook.WorkDir != "" && !strings.HasPrefix(hook.WorkDir, "/") && !backupPlanDrive.MatchString(hook.WorkDir) {
			return false
		}
		if len(hook.Args) > 50 {
			return false
		}
		for _, arg := range hook.Args {
			if len(arg) > 4000 || strings.ContainsRune(arg, 0) {
				return false
			}
		}
	}
	return true
}

// audit names what was set up; arguments may hold secrets.
func (h backupControlHookSettings) audit() map[string]any {
	out := map[string]any{}
	for phase, hook := range map[string]*backupControlHook{"pre": h.Pre, "post": h.Post} {
		out[phase] = nil
		if hook != nil {
			args, _ := json.Marshal(hook.Args)
			out[phase] = map[string]any{"script_id": hook.ScriptID, "timeout": hook.Timeout, "workdir": hook.WorkDir, "fail_backup": hook.FailBackup, "always": hook.Always, "args_sha256": backupHash(string(args))}
		}
	}
	return out
}

// backupControlHooksFromRMM maps the scripts of a former plan of this server.
func backupControlHooksFromRMM(raw json.RawMessage) (backupControlHookSettings, error) {
	old, err := parseBackupHooks(raw)
	out := backupControlHookSettings{}
	if err != nil {
		return out, err
	}
	if old.Pre != nil {
		out.Pre = &backupControlHook{ScriptID: old.Pre.ScriptID, Timeout: old.Pre.Timeout, FailBackup: old.PreFailure == "abort"}
	}
	if old.Post != nil {
		out.Post = &backupControlHook{ScriptID: old.Post.ScriptID, Timeout: old.Post.Timeout, Always: old.PostWhen == "always"}
	}
	return out, nil
}

// backupControlHookPayload expands the scripts for exactly one device.
func (s *Server) backupControlHookPayload(tx *gorm.DB, agent int64, h backupControlHookSettings) (map[string]any, error) {
	refs := backupHooks{PreFailure: "continue", PostWhen: "success"}
	if h.Pre != nil {
		refs.Pre = &backupHookRef{h.Pre.ScriptID, h.Pre.Timeout}
		if h.Pre.FailBackup {
			refs.PreFailure = "abort"
		}
	}
	if h.Post != nil {
		refs.Post = &backupHookRef{h.Post.ScriptID, h.Post.Timeout}
		if h.Post.Always {
			refs.PostWhen = "always"
		}
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	out, err := s.backupHookPayload(tx, agent, raw)
	if err != nil {
		return nil, err
	}
	for phase, hook := range map[string]*backupControlHook{"pre": h.Pre, "post": h.Post} {
		if hook == nil {
			continue
		}
		script := out[phase].(map[string]any)
		if hook.WorkDir != "" {
			script["work_dir"] = hook.WorkDir
		}
		if len(hook.Args) > 0 {
			if script["args"], err = expandScriptArgs(hook.Args, script["shell"].(string), newScriptValueResolver(tx, "agent", agent)); err != nil {
				return nil, errors.New("Skriptargumente konnten nicht aufgelöst werden.")
			}
		}
		// cmd.exe parses the arguments of a batch file again.
		if args, _ := script["args"].([]string); script["shell"] == "cmd" && slices.ContainsFunc(args, func(arg string) bool { return strings.ContainsAny(arg, "&|<>^%!\"\r\n") }) {
			return nil, errors.New(`Argumente für Batch-Skripte dürfen & | < > ^ % ! " und Zeilenumbrüche nicht enthalten.`)
		}
	}
	return out, nil
}

type backupControlHookRow struct {
	SiteID                                   int64
	ProfileID, AgentID, BaseURL, Tenant, Raw string
	Version                                  int64
}

func backupControlHookRows(db *gorm.DB, site int64, agent string) ([]backupControlHookRow, error) {
	var rows []backupControlHookRow
	err := db.Table("qdt_backup_control_hook").Select("site_id,profile_id,agent_id,base_url,tenant,version,settings::text AS raw").Where("site_id=? AND agent_id=?", site, agent).Find(&rows).Error
	return rows, err
}

// backupControlClaimHooks answers the scripts for a claimed backup. Scripts that cannot
// be prepared are answered as such: the agent then fails the run instead of skipping them.
func (s *Server) backupControlClaimHooks(db *gorm.DB, rows []backupControlHookRow, agent int64, run backupControlRun) map[string]any {
	if run.Task != nil || run.Status != "running" {
		return nil
	}
	for _, row := range rows {
		if row.ProfileID != run.ProfileID {
			continue
		}
		var h backupControlHookSettings
		out, err := map[string]any(nil), json.Unmarshal([]byte(row.Raw), &h)
		if err == nil {
			out, err = s.backupControlHookPayload(db, agent, h)
		}
		if err != nil {
			if s.Logger != nil {
				s.Logger.Error("backup scripts cannot be prepared", "site_id", row.SiteID, "profile_id", row.ProfileID)
			}
			out = map[string]any{"pre_failure": "unavailable"}
		}
		out["run_id"] = run.ID
		return out
	}
	return nil
}

func (s *Server) registerBackupControlHooks(app *fiber.App, base string) {
	app.Get(base+"profiles/:profile_id/hooks/", s.authenticate, backupControlReadPermission, s.backupControlHooksGet)
	app.Put(base+"profiles/:profile_id/hooks/", s.authenticate, require("can_manage_sites"), require("can_run_scripts"), s.auditBackupControl("hooks"), s.backupControlHooksPut)
}

// backupControlHookProfile admits only profiles of this site's devices.
func (s *Server) backupControlHookProfile(c fiber.Ctx, more ...func(*backupControlClient, backupControlProfile) error) (site int64, profile backupControlProfile, agent int64, err error) {
	client, id, err := s.backupControlSiteProfile(c)
	if err != nil {
		return
	}
	defer client.client.CloseIdleConnections()
	if site, err = s.backupControlSite(c); err != nil {
		return
	}
	if err = client.call(c.Context(), "GET", "/v1/profiles/"+id, "", nil, &profile); err != nil {
		return
	}
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Select("id").Where("site_id=? AND agent_id=?", site, profile.AgentID).Take(&agent).Error; err != nil {
		err = fiber.ErrNotFound
	}
	for _, f := range more {
		if err == nil {
			err = f(client, profile)
		}
	}
	return
}

func (s *Server) backupControlHooksAnswer(c fiber.Ctx, site int64, profile backupControlProfile) error {
	rows, err := backupControlHookRows(s.attachmentDB(c), site, profile.AgentID)
	if err != nil {
		return fiber.NewError(503, "Skripte nicht verfügbar.")
	}
	out := struct {
		ProfileID string `json:"profile_id"`
		backupControlHookSettings
		// 0: none stored.
		Version int64 `json:"version"`
		CanEdit bool  `json:"can_edit"`
	}{ProfileID: profile.ID, CanEdit: principal(c).Can("can_run_scripts") && principal(c).Can("can_manage_sites")}
	for _, row := range rows {
		if row.ProfileID == profile.ID {
			if err = json.Unmarshal([]byte(row.Raw), &out.backupControlHookSettings); err != nil {
				return err
			}
			out.Version = row.Version
		}
	}
	// Arguments may hold secrets.
	for _, hook := range []*backupControlHook{out.Pre, out.Post} {
		if hook != nil && !principal(c).Can("can_run_scripts") {
			hook.Args = []string{}
		}
	}
	return c.JSON(out)
}

func (s *Server) backupControlHooksGet(c fiber.Ctx) error {
	site, profile, _, err := s.backupControlHookProfile(c)
	if err != nil {
		return err
	}
	return s.backupControlHooksAnswer(c, site, profile)
}

func (s *Server) backupControlHooksPut(c fiber.Ctx) error {
	var input struct {
		backupControlHookSettings
		// Takes over the scripts of a former plan of this server for the same device.
		RMMProfileID int64 `json:"rmm_profile_id"`
		// Refuses to overwrite a change made meanwhile; missing from older interfaces.
		Version *int64 `json:"version"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	db := s.attachmentDB(c)
	var row backupControlConnection
	site, profile, agent, err := s.backupControlHookProfile(c, func(client *backupControlClient, profile backupControlProfile) error {
		var rows []backupControlProfile
		id, err := s.backupControlSite(c)
		if err != nil {
			return err
		}
		if row, err = s.backupControlLoad(c, id); err != nil {
			return err
		}
		if err = client.call(c.Context(), "GET", "/v1/profiles", "", nil, &rows); err != nil {
			return err
		}
		// From now on this device runs only what is known here.
		rows = slices.DeleteFunc(rows, func(p backupControlProfile) bool {
			return p.AgentID != profile.AgentID || !backupControlUUID.MatchString(p.ID)
		})
		if backupControlKnow(db, row, append(rows, profile)...) != nil {
			return fiber.NewError(503, "Die Einstellungen konnten nicht vermerkt werden.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if input.RMMProfileID != 0 {
		if input.Pre != nil || input.Post != nil {
			return fiber.ErrBadRequest
		}
		var old struct{ Hooks json.RawMessage }
		if err = db.Table("qdt_backup_profile").Select("hooks").Where("id=? AND agent_id=?", input.RMMProfileID, agent).Take(&old).Error; err != nil {
			return fiber.ErrNotFound
		}
		if input.backupControlHookSettings, err = backupControlHooksFromRMM(old.Hooks); err != nil {
			return fiber.NewError(400, err.Error())
		}
	}
	h := input.backupControlHookSettings
	// Each flag has a meaning for one of the two only.
	for _, hook := range []*backupControlHook{h.Pre, h.Post} {
		if hook != nil {
			hook.FailBackup, hook.Always = hook == h.Pre && hook.FailBackup, hook == h.Post && hook.Always
			hook.Args = append([]string{}, hook.Args...)
		}
	}
	if !h.valid() {
		return fiber.NewError(400, "Skript, Zeitlimit von 1 bis 180 Sekunden und ein absolutes Arbeitsverzeichnis angeben.")
	}
	c.Locals("backup_control_details", h.audit())
	if h.Pre == nil && h.Post == nil {
		gone := db.Exec("DELETE FROM qdt_backup_control_hook WHERE site_id=? AND profile_id=? AND (?::bigint IS NULL OR version=?)", site, profile.ID, input.Version, input.Version)
		if gone.Error != nil {
			return fiber.NewError(503, "Skripte konnten nicht gespeichert werden.")
		}
		if gone.RowsAffected == 0 && input.Version != nil && *input.Version != 0 {
			return backupControlProblem(409, "version_conflict", "Die Skripte wurden inzwischen geändert; bitte neu laden.")
		}
		return s.backupControlHooksAnswer(c, site, profile)
	}
	if _, err = s.backupControlHookPayload(db, agent, h); err != nil {
		return fiber.NewError(400, err.Error())
	}
	caps, err := s.backupControlAgentCaps(c, profile.AgentID)
	if err != nil {
		return err
	}
	if caps["control_hooks"] != true {
		return backupControlProblem(409, "agent_outdated", "Der Agent unterstützt Skripte für Controller-Sicherungen noch nicht. Bitte zuerst aktualisieren.")
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	saved := db.Exec(`INSERT INTO qdt_backup_control_hook(site_id,profile_id,agent_id,settings,updated_by,base_url,tenant) SELECT ?,?,?,?::jsonb,?,?,?
		WHERE COALESCE(?::bigint,0)=0 OR EXISTS(SELECT 1 FROM qdt_backup_control_hook WHERE site_id=? AND profile_id=?)
		ON CONFLICT(site_id,profile_id) DO UPDATE SET agent_id=excluded.agent_id,settings=excluded.settings,updated_by=excluded.updated_by,base_url=excluded.base_url,tenant=excluded.tenant,version=qdt_backup_control_hook.version+1,updated_at=now()
		WHERE ?::bigint IS NULL OR qdt_backup_control_hook.version=? OR qdt_backup_control_hook.agent_id<>excluded.agent_id`, site, profile.ID, profile.AgentID, string(raw), principal(c).User.Username, row.BaseURL, row.Tenant,
		input.Version, site, profile.ID, input.Version, input.Version)
	if saved.Error != nil {
		return fiber.NewError(503, "Skripte konnten nicht gespeichert werden.")
	}
	if saved.RowsAffected != 1 {
		return backupControlProblem(409, "version_conflict", "Die Skripte wurden inzwischen geändert; bitte neu laden.")
	}
	return s.backupControlHooksAnswer(c, site, profile)
}
