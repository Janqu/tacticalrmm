package httpapi

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// backupControlSettings are defaults for new plans plus two limits that also apply to
// profiles which do not set their own: the upload limit and the backup window.
type backupControlSettings struct {
	Plan       backupPlanDefaults   `json:"plan"`
	Window     *backupControlWindow `json:"window"`
	UploadMbit int                  `json:"upload_mbit"`
}

type backupPlanDefaults struct {
	SourceWindows string                `json:"source_windows"`
	SourceLinux   string                `json:"source_linux"`
	Time          string                `json:"time"`
	Weekdays      []int                 `json:"weekdays"`
	Retention     backupPlanRetention   `json:"retention"`
	VerifyDays    int                   `json:"verify_days"` // 0 is off
	VSS           string                `json:"vss"`
	Parallel      int                   `json:"parallel"`
	Options       *backupControlOptions `json:"options"`
}

var backupSettingsBuiltin = map[string]string{
	"plan.source_windows": `"machine"`, "plan.source_linux": `"files"`, "plan.time": `"22:00"`, "plan.weekdays": `[1,2,3,4,5,6,7]`,
	"plan.retention": `{"mode":"versions","days":0,"versions":30}`, "plan.verify_days": `7`, "plan.vss": `"required"`, "plan.parallel": `0`, "plan.options": `{}`,
	"window": `null`, "upload_mbit": `0`,
}

func (p *backupControlSettings) valid() bool {
	d := p.Plan
	r, w := d.Retention, slices.Clone(d.Weekdays)
	slices.Sort(w)
	kind := func(v string) bool { return v == "machine" || v == "files" }
	return kind(d.SourceWindows) && kind(d.SourceLinux) && backupPlanTime.MatchString(d.Time) &&
		len(w) > 0 && len(w) <= 7 && w[0] >= 1 && w[len(w)-1] <= 7 && len(slices.Compact(w)) == len(d.Weekdays) &&
		(r.Mode == "none" || r.Mode == "days" && r.Days > 0 && r.Days <= 36500 || r.Mode == "versions" && r.Versions > 0 && r.Versions <= 100000) &&
		d.VerifyDays >= 0 && d.VerifyDays <= 365 && (d.VSS == "off" || d.VSS == "required") &&
		d.Parallel >= 0 && d.Parallel <= 16 && p.UploadMbit >= 0 && p.UploadMbit <= 100000 && p.Window.valid() && d.Options.valid()
}

// backupSettingsFields lists what is set in one layer by its path.
func backupSettingsFields(raw []byte) (map[string]json.RawMessage, error) {
	var top, plan map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	for name, value := range top {
		if name != "plan" {
			out[name] = value
		} else if err := json.Unmarshal(value, &plan); err != nil {
			return nil, err
		}
	}
	for name, value := range plan {
		out["plan."+name] = value
	}
	return out, nil
}

func backupSettingsBuild(fields map[string]json.RawMessage) ([]byte, error) {
	top, plan := map[string]any{}, map[string]json.RawMessage{}
	for path, value := range fields {
		if name, ok := strings.CutPrefix(path, "plan."); ok {
			plan[name] = value
		} else {
			top[path] = value
		}
	}
	top["plan"] = plan
	return json.Marshal(top)
}

type backupSettingsRow struct {
	ClientID *int64
	Raw      string
	Version  int64
}

type backupSettingsAnswer struct {
	ClientID *int64 `json:"client_id"`
	Version  int64  `json:"version"`
	// What applies: each value from the client, else from global, else built in.
	backupControlSettings
	// Paths not set here, with their origin: "global" or "builtin".
	Inherited map[string]string `json:"inherited"`
	// What new plans of this user may contain.
	CanRestore bool `json:"can_restore"`
}

// backupSettingsLoad resolves the settings of a client, or the global ones for nil.
func backupSettingsLoad(db *gorm.DB, client *int64) (backupSettingsAnswer, error) {
	out := backupSettingsAnswer{ClientID: client, Inherited: map[string]string{}}
	var rows []backupSettingsRow
	q := db.Table("qdt_backup_control_settings").Select("client_id,settings::text AS raw,version").Where("client_id IS NULL")
	if client != nil {
		q = q.Or("client_id=?", *client)
	}
	if err := q.Order("client_id NULLS FIRST").Find(&rows).Error; err != nil {
		return out, err
	}
	merged := map[string]json.RawMessage{}
	for path, value := range backupSettingsBuiltin {
		merged[path], out.Inherited[path] = json.RawMessage(value), "builtin"
	}
	for _, row := range rows {
		fields, err := backupSettingsFields([]byte(row.Raw))
		if err != nil {
			return out, err
		}
		own := (row.ClientID == nil) == (client == nil)
		if own {
			out.Version = row.Version
		}
		for path, value := range fields {
			merged[path], out.Inherited[path] = value, "global"
			if own {
				delete(out.Inherited, path)
			}
		}
	}
	raw, err := backupSettingsBuild(merged)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(raw, &out.backupControlSettings); err != nil {
		return out, err
	}
	// The limits have their own places.
	out.Plan.Options = out.Plan.Options.full()
	out.Plan.Options.UploadMbit = nil
	return out, nil
}

// backupSiteSettings are the effective settings for devices of a site.
func backupSiteSettings(db *gorm.DB, site int64) (backupControlSettings, error) {
	var client int64
	if err := db.Table("clients_site").Select("client_id").Where("id=?", site).Take(&client).Error; err != nil {
		return backupControlSettings{}, err
	}
	answer, err := backupSettingsLoad(db, &client)
	return answer.backupControlSettings, err
}

// backupUnrestricted: the role sees every client, also future ones.
func backupUnrestricted(p *accounts.Principal, db *gorm.DB) (bool, error) {
	if p.User.IsSuperuser || p.Role != nil && p.Role.IsSuperuser {
		return true, nil
	}
	if p.Role == nil {
		return false, nil
	}
	var limits int64
	err := db.Raw("SELECT (SELECT count(*) FROM accounts_role_can_view_clients WHERE role_id=?)+(SELECT count(*) FROM accounts_role_can_view_sites WHERE role_id=?)", p.Role.ID, p.Role.ID).Scan(&limits).Error
	return limits == 0, err
}

// backupWholeClient: the role sees all sites of the client, also future ones.
func backupWholeClient(p *accounts.Principal, db *gorm.DB, client int64) (bool, error) {
	var n int64
	if err := db.Table("clients_client").Where("id=?", client).Count(&n).Error; err != nil || n != 1 {
		return false, err
	}
	all, err := backupUnrestricted(p, db)
	if err != nil || all || p.Role == nil {
		return all, err
	}
	err = db.Table("accounts_role_can_view_clients").Where("role_id=? AND client_id=?", p.Role.ID, client).Count(&n).Error
	return n > 0, err
}

func (s *Server) backupSettingsScope(c fiber.Ctx) (*int64, error) {
	attachmentHeaders(c)
	raw := c.Query("client")
	if raw == "" {
		return nil, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return nil, fiber.ErrNotFound
	}
	ok, err := backupWholeClient(principal(c), s.attachmentDB(c), id)
	if err == nil && !ok && c.Method() == fiber.MethodGet {
		// Reading is enough with one visible site: its plans follow these settings.
		var n int64
		err = clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Where("x.client_id=?", id).Count(&n).Error
		ok = n > 0
	}
	if err != nil {
		return nil, fiber.NewError(503, "Einstellungen nicht verfügbar.")
	}
	if !ok {
		return nil, fiber.ErrNotFound
	}
	return &id, nil
}

func (s *Server) backupSettingsGet(c fiber.Ctx) error {
	client, err := s.backupSettingsScope(c)
	if err != nil {
		return err
	}
	answer, err := backupSettingsLoad(s.attachmentDB(c), client)
	if err != nil {
		return fiber.NewError(503, "Einstellungen nicht verfügbar.")
	}
	answer.CanRestore = principal(c).Can("can_restore_backups")
	return c.JSON(answer)
}

func (s *Server) backupSettingsPut(c fiber.Ctx) error {
	client, err := s.backupSettingsScope(c)
	if err != nil {
		return err
	}
	permission := "can_edit_core_settings"
	if client != nil {
		permission = "can_manage_sites"
	}
	if !principal(c).Can(permission) {
		return fiber.ErrForbidden
	}
	var input struct {
		Plan       *json.RawMessage `json:"plan"`
		Window     *json.RawMessage `json:"window"`
		UploadMbit *json.RawMessage `json:"upload_mbit"`
		Version    int64            `json:"version"`
	}
	if err = backupControlDecode(c, &input); err != nil {
		return err
	}
	bad := fiber.NewError(400, "Ungültige Einstellungen.")
	// Only what is present counts as set here; window may be null, meaning none.
	var top map[string]json.RawMessage
	if json.Unmarshal(c.Body(), &top) != nil || input.Version < 0 {
		return bad
	}
	delete(top, "version")
	stored, err := json.Marshal(top)
	if err != nil {
		return bad
	}
	fields, err := backupSettingsFields(stored)
	if err != nil || decodeStrict(stored, new(backupControlSettings)) != nil {
		return bad
	}
	for path, value := range fields {
		if string(value) == "null" && path != "window" {
			return bad
		}
	}
	var answer backupSettingsAnswer
	err = s.attachmentDB(c).Transaction(func(tx *gorm.DB) error {
		var changed *gorm.DB
		user := principal(c).User.Username
		if input.Version == 0 {
			changed = tx.Exec("INSERT INTO qdt_backup_control_settings(client_id,settings,updated_by) VALUES(?,?::jsonb,?) ON CONFLICT DO NOTHING", client, string(stored), user)
		} else {
			changed = tx.Exec("UPDATE qdt_backup_control_settings SET settings=?::jsonb,version=version+1,updated_by=?,updated_at=now() WHERE client_id IS NOT DISTINCT FROM ? AND version=?", string(stored), user, client, input.Version)
		}
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return backupControlProblem(409, "version_conflict", "Einstellungen wurden geändert; bitte neu laden.")
		}
		var loadErr error
		if answer, loadErr = backupSettingsLoad(tx, client); loadErr != nil {
			return loadErr
		}
		if !answer.backupControlSettings.valid() {
			return bad
		}
		return nil
	})
	if err != nil {
		return err
	}
	answer.CanRestore = principal(c).Can("can_restore_backups")
	return c.JSON(answer)
}
