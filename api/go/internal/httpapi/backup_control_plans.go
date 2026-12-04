package httpapi

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type backupControlPlanSettings struct {
	SourceKind        string              `json:"source_kind"` // machine, databases or files
	Paths             []string            `json:"paths"`
	Excludes          []string            `json:"excludes"`
	VSSMode           string              `json:"vss_mode"`
	StorageMode       string              `json:"storage_mode"`
	Enabled           bool                `json:"enabled"`
	Schedule          backupPlanSchedule  `json:"schedule"`
	Retention         backupPlanRetention `json:"retention"`
	Verify            backupPlanVerify    `json:"verify"`
	UploadConcurrency int                 `json:"upload_concurrency"`
	// Missing limits follow the settings of each device's client.
	Options *backupControlOptions `json:"options,omitempty"`
}
type backupPlanSchedule struct {
	IntervalSeconds int64                  `json:"interval_seconds,omitempty"`
	Calendar        *backupControlCalendar `json:"calendar,omitempty"`
}
type backupPlanRetention struct {
	Mode     string `json:"mode"`
	Days     int    `json:"days"`
	Versions int    `json:"versions"`
}
type backupPlanVerify struct {
	Enabled         bool  `json:"enabled"`
	IntervalSeconds int64 `json:"interval_seconds"`
}

type backupControlPlan struct {
	ID        string                    `json:"id"`
	Name      string                    `json:"name"`
	Version   int64                     `json:"version"`
	Raw       string                    `json:"-"`
	CreatedBy int64                     `json:"-"`
	Settings  backupControlPlanSettings `json:"settings" gorm:"-"`
	Members   []backupControlPlanMember `json:"members" gorm:"-"`
	// Limited: the plan also covers devices this user may not see.
	Limited   bool `json:"limited" gorm:"-"`
	CanManage bool `json:"can_manage" gorm:"-"`
}
type backupControlPlanMember struct {
	PlanID         string  `json:"-"`
	SiteID         int64   `json:"site_id"`
	AgentID        string  `json:"agent_id"`
	ProfileID      *string `json:"profile_id"`
	KeyReady       bool    `json:"key_ready"`
	AppliedVersion int64   `json:"applied_version"`
	LastState      string  `json:"last_state"`
	LastError      string  `json:"last_error"`
	Hostname       string  `json:"hostname"`
	Plat           string  `json:"plat"`
	Client         string  `json:"client"`
	Site           string  `json:"site"`
}

func (s *Server) registerBackupControlPlans(app *fiber.App) {
	base := "/qdt_backup/control/plans/"
	write := require("can_manage_sites")
	app.Get(base, s.authenticate, backupControlReadPermission, s.backupControlPlanList)
	app.Post(base, s.authenticate, write, s.auditBackupControl("plan-create"), s.backupControlPlanCreate)
	app.Get(base+":plan_id/", s.authenticate, backupControlReadPermission, s.backupControlPlanGet)
	app.Put(base+":plan_id/", s.authenticate, write, s.auditBackupControl("plan-update"), s.backupControlPlanUpdate)
	app.Delete(base+":plan_id/", s.authenticate, write, s.auditBackupControl("plan-delete"), s.backupControlPlanDelete)
	app.Put(base+":plan_id/members/:agent_id/", s.authenticate, write, s.auditBackupControl("plan-member-add"), s.backupControlPlanMemberAdd)
	app.Delete(base+":plan_id/members/:agent_id/", s.authenticate, write, s.auditBackupControl("plan-member-remove"), s.backupControlPlanMemberRemove)
	app.Post(base+":plan_id/members/:agent_id/apply/", s.authenticate, write, s.auditBackupControl("plan-apply"), s.backupControlPlanApply)
}

func backupPlanSites(c fiber.Ctx, db *gorm.DB) *gorm.DB {
	return clientSiteScope(db.Session(&gorm.Session{NewDB: true}).Table("clients_site x"), c, false, false).Select("x.id")
}

// backupPlanLoad returns the plans this user may see, with only the members of visible
// sites. A plan for hidden devices only does not exist for the user; an empty plan
// belongs to its author and to users without site restrictions.
func backupPlanLoad(c fiber.Ctx, db *gorm.DB, id string, lock bool) ([]backupControlPlan, error) {
	q := db.Table("qdt_backup_control_plan p").Select("p.id,p.name,p.version,p.settings::text AS raw,p.created_by").Order("lower(p.name),p.id")
	count := db.Table("qdt_backup_control_plan_member").Select("plan_id,count(*) AS n").Group("plan_id")
	members := db.Table("qdt_backup_control_plan_member m").
		Select("m.plan_id,m.site_id,m.agent_id,m.profile_id,m.key_ready,m.applied_version,m.last_state,m.last_error,COALESCE(a.hostname,'') AS hostname,COALESCE(a.plat,'') AS plat,x.name AS site,cl.name AS client").
		Joins("JOIN clients_site x ON x.id=m.site_id JOIN clients_client cl ON cl.id=x.client_id LEFT JOIN agents_agent a ON a.agent_id=m.agent_id").
		// A device that moved to a hidden site is hidden, too.
		Where("m.site_id IN (?) AND (a.site_id IS NULL OR a.site_id IN (?))", backupPlanSites(c, db), backupPlanSites(c, db)).
		Order("cl.name,x.name,a.hostname,m.agent_id")
	if id != "" {
		q, count, members = q.Where("p.id=?", id), count.Where("plan_id=?", id), members.Where("m.plan_id=?", id)
	}
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var plans []backupControlPlan
	var totals []struct {
		PlanID string
		N      int
	}
	var visible []backupControlPlanMember
	var hiddenSites int64
	for _, find := range []func() error{
		func() error { return q.Find(&plans).Error },
		func() error { return count.Find(&totals).Error },
		func() error { return members.Find(&visible).Error },
		func() error {
			return db.Table("clients_site").Where("id NOT IN (?)", backupPlanSites(c, db)).Count(&hiddenSites).Error
		},
	} {
		if err := find(); err != nil {
			return nil, err
		}
	}
	total := map[string]int{}
	for _, t := range totals {
		total[t.PlanID] = t.N
	}
	own := map[string][]backupControlPlanMember{}
	for _, m := range visible {
		own[m.PlanID] = append(own[m.PlanID], m)
	}
	out := []backupControlPlan{}
	for _, p := range plans {
		p.Members = append([]backupControlPlanMember{}, own[p.ID]...)
		p.Limited = total[p.ID] > len(p.Members)
		p.CanManage = principal(c).Can("can_manage_sites")
		if len(p.Members) == 0 && hiddenSites > 0 && (p.Limited || p.CreatedBy != principal(c).User.ID) {
			continue
		}
		if err := json.Unmarshal([]byte(p.Raw), &p.Settings); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Server) backupPlanOne(c fiber.Ctx, db *gorm.DB, lock bool) (backupControlPlan, error) {
	attachmentHeaders(c)
	id := c.Params("plan_id")
	if !backupControlUUID.MatchString(id) {
		return backupControlPlan{}, fiber.ErrNotFound
	}
	plans, err := backupPlanLoad(c, db, id, lock)
	if err != nil {
		return backupControlPlan{}, fiber.NewError(503, "Schutzpläne nicht verfügbar.")
	}
	if len(plans) != 1 {
		return backupControlPlan{}, fiber.ErrNotFound
	}
	return plans[0], nil
}

func (p backupControlPlan) member(agent string) *backupControlPlanMember {
	for i := range p.Members {
		if p.Members[i].AgentID == agent {
			return &p.Members[i]
		}
	}
	return nil
}

func (s *Server) backupControlPlanList(c fiber.Ctx) error {
	attachmentHeaders(c)
	plans, err := backupPlanLoad(c, s.attachmentDB(c), "", false)
	if err != nil {
		return fiber.NewError(503, "Schutzpläne nicht verfügbar.")
	}
	return c.JSON(plans)
}

func (s *Server) backupControlPlanGet(c fiber.Ctx) error {
	plan, err := s.backupPlanOne(c, s.attachmentDB(c), false)
	if err != nil {
		return err
	}
	return c.JSON(plan)
}

type backupControlPlanInput struct {
	Name     string                    `json:"name"`
	Settings backupControlPlanSettings `json:"settings"`
	Version  int64                     `json:"version"`
}

func backupPlanInput(c fiber.Ctx) (input backupControlPlanInput, raw string, err error) {
	attachmentHeaders(c)
	if err = backupControlDecode(c, &input); err != nil {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !backupPlanText(input.Name, backupPlanNameBytes) {
		return input, "", fiber.NewError(400, "Name mit höchstens 100 Zeichen erforderlich.")
	}
	if err = input.Settings.normalize(); err != nil {
		return
	}
	if err = backupPlanDatabaseRight(c, input.Settings); err != nil {
		return
	}
	document, err := json.Marshal(input.Settings)
	return input, string(document), err
}

// backupPlanDatabaseRight: such a plan sets up access to databases on its devices, which
// needs the same rights as doing so for one device.
func backupPlanDatabaseRight(c fiber.Ctx, set backupControlPlanSettings) error {
	if set.SourceKind == "databases" && !principal(c).Can("can_restore_backups") {
		return backupControlProblem(403, "restore_permission", "Pläne für Datenbanken benötigen zusätzlich das Recht zum Wiederherstellen von Backups.")
	}
	return nil
}

func (s *Server) backupControlPlanCreate(c fiber.Ctx) error {
	input, raw, err := backupPlanInput(c)
	if err != nil {
		return err
	}
	id := uuid.NewString()
	c.Locals("backup_control_plan", id)
	if s.attachmentDB(c).Exec("INSERT INTO qdt_backup_control_plan(id,name,settings,created_by) VALUES(?,?,?::jsonb,?)", id, input.Name, raw, principal(c).User.ID).Error != nil {
		return fiber.NewError(503, "Schutzplan konnte nicht gespeichert werden.")
	}
	return c.Status(201).JSON(backupControlPlan{ID: id, Name: input.Name, Version: 1, Settings: input.Settings, Members: []backupControlPlanMember{}, CanManage: true})
}

func (s *Server) backupControlPlanUpdate(c fiber.Ctx) error {
	input, raw, err := backupPlanInput(c)
	if err != nil {
		return err
	}
	var plan backupControlPlan
	err = s.attachmentDB(c).Transaction(func(tx *gorm.DB) error {
		// The lock keeps members of other sites from being added in between.
		if plan, err = s.backupPlanOne(c, tx, true); err != nil {
			return err
		}
		if plan.Limited {
			return fiber.NewError(403, "Der Plan gilt auch für Geräte an Standorten ohne Ihre Freigabe. Einstellungen kann nur ändern, wer alle Standorte des Plans sieht.")
		}
		if plan.Version != input.Version {
			return backupControlProblem(409, "version_conflict", "Schutzplan wurde geändert; bitte neu laden.")
		}
		// Whoever applies the plan later need not be the one who wrote it.
		sites := map[int64][]string{}
		for _, m := range plan.Members {
			if m.ProfileID != nil {
				sites[m.SiteID] = append(sites[m.SiteID], *m.ProfileID)
			}
		}
		for site, profiles := range sites {
			if err = s.backupControlScriptGuard(c, tx, site, profiles...); err != nil {
				return err
			}
		}
		plan.Name, plan.Settings, plan.Version = input.Name, input.Settings, plan.Version+1
		if tx.Exec("UPDATE qdt_backup_control_plan SET name=?,settings=?::jsonb,version=?,updated_at=now() WHERE id=?", plan.Name, raw, plan.Version, plan.ID).Error != nil {
			return fiber.NewError(503, "Schutzplan konnte nicht gespeichert werden.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(plan)
}

// Only the assignment ends here. Profiles, schedules and backups stay in the controllers.
func (s *Server) backupControlPlanDelete(c fiber.Ctx) error {
	err := s.attachmentDB(c).Transaction(func(tx *gorm.DB) error {
		plan, err := s.backupPlanOne(c, tx, true)
		if err != nil {
			return err
		}
		if plan.Limited {
			return fiber.NewError(403, "Der Plan gilt auch für Geräte an Standorten ohne Ihre Freigabe und kann deshalb nicht gelöscht werden.")
		}
		return tx.Exec("DELETE FROM qdt_backup_control_plan WHERE id=?", plan.ID).Error
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (s *Server) backupControlPlanMemberAdd(c fiber.Ctx) error {
	agent := c.Params("agent_id")
	if !backupControlAgentID.MatchString(agent) {
		return fiber.ErrNotFound
	}
	err := s.attachmentDB(c).Transaction(func(tx *gorm.DB) error {
		plan, err := s.backupPlanOne(c, tx, true)
		if err != nil {
			return err
		}
		if err = tx.Exec(`INSERT INTO qdt_backup_control_plan_member(plan_id,site_id,agent_id)
			SELECT ?,a.site_id,a.agent_id FROM agents_agent a WHERE a.agent_id=? AND a.site_id IN (?)
			ON CONFLICT (plan_id,agent_id) DO NOTHING`, plan.ID, agent, backupPlanSites(c, tx)).Error; err != nil {
			return err
		}
		if plan, err = s.backupPlanOne(c, tx, false); err != nil {
			return err
		}
		if plan.member(agent) == nil {
			return fiber.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (s *Server) backupControlPlanMemberRemove(c fiber.Ctx) error {
	plan, err := s.backupPlanOne(c, s.attachmentDB(c), false)
	if err != nil {
		return err
	}
	m := plan.member(c.Params("agent_id"))
	if m == nil {
		return fiber.ErrNotFound
	}
	if err = s.attachmentDB(c).Exec("DELETE FROM qdt_backup_control_plan_member WHERE plan_id=? AND agent_id=? AND site_id=?", plan.ID, m.AgentID, m.SiteID).Error; err != nil {
		return err
	}
	return c.SendStatus(204)
}

const backupPlanNameBytes = 100 // the controller allows 120 including the marker

// The marker finds the profile of a lost answer even after the plan was edited.
func backupPlanMarker(id string) string { return " [Plan " + id[:8] + "]" }

// Whole-machine sources by platform. A further platform needs one line here
// once its agents report the capability.
var backupPlanSystemImages = map[string]struct{ source, capability string }{
	"windows": {"image://windows/system", "windows_system_image"},
	"linux":   {backupLinuxSystem, "linux_system_image"},
}

var (
	backupPlanDrive  = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	backupPlanNative = regexp.MustCompile(`(?i)^(image|zfs|proxmox|database):`)
	backupPlanTime   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

// pathsFor picks what one platform can read; other paths of a mixed plan do not apply there.
func (p backupControlPlanSettings) pathsFor(plat string) ([]string, error) {
	if p.SourceKind == "machine" {
		image, ok := backupPlanSystemImages[plat]
		if !ok {
			return nil, backupPlanProblem{"unsupported", "Komplette Maschine ist für dieses System noch nicht verfügbar."}
		}
		return []string{image.source}, nil
	}
	paths := []string{}
	if p.SourceKind == "databases" {
		return paths, nil // the device knows them
	}
	for _, path := range p.Paths {
		if strings.HasPrefix(path, "/") != (plat == "windows") {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil, backupPlanProblem{"unsupported", "Der Plan enthält keine Quelle für dieses System."}
	}
	return paths, nil
}

func backupPlanText(value string, limit int) bool {
	return value != "" && len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}

// normalize applies the controller's own limits, so that no device fails on them later.
func (p *backupControlPlanSettings) normalize() error {
	bad := func(text string) error { return fiber.NewError(400, text) }
	if p.Excludes == nil {
		p.Excludes = []string{}
	}
	if p.VSSMode != "off" && p.VSSMode != "required" {
		return bad("Ungültiger VSS-Modus.")
	}
	switch p.SourceKind {
	case "machine", "databases":
		// Neither carries file options.
		p.Paths, p.Excludes, p.VSSMode = []string{}, []string{}, "off"
	case "files":
		if len(p.Paths) < 1 || len(p.Paths) > 100 {
			return bad("1 bis 100 Quellen erforderlich.")
		}
		for _, path := range p.Paths {
			if !backupPlanText(path, 2048) || backupPlanNative.MatchString(path) || (!strings.HasPrefix(path, "/") && !strings.HasPrefix(path, `\\`) && !backupPlanDrive.MatchString(path)) {
				return bad(`Quellen müssen absolute Pfade wie C:\Daten oder /srv/daten sein.`)
			}
			if p.VSSMode == "required" && strings.HasPrefix(path, `\\`) {
				return bad(`Schattenkopien brauchen lokale Windows-Pfade wie C:\Daten.`)
			}
		}
	default:
		return bad("Unbekannte Art der Quelle.")
	}
	if p.StorageMode != "online" {
		return bad("Schutzpläne für mehrere Geräte sichern derzeit nur in die QDT Cloud.")
	}
	if len(p.Excludes) > 200 || slices.ContainsFunc(p.Excludes, func(e string) bool { return !backupPlanText(e, 4000) || utf8.RuneCountInString(e) > 1000 }) {
		return bad("Höchstens 200 Ausschlüsse mit je 1000 Zeichen.")
	}
	if p.UploadConcurrency < 0 || p.UploadConcurrency > 16 {
		return bad("0 bis 16 parallele Uploads.")
	}
	p.UploadConcurrency = min(p.UploadConcurrency, 8) // up to 16 travels in the options
	if !p.Options.valid() || p.SourceKind != "files" && p.Options != nil && len(p.Options.Includes) > 0 {
		return bad("Ungültige Sicherungsoptionen.")
	}
	r := &p.Retention
	switch {
	case r.Mode == "none":
		r.Days, r.Versions = 0, 0
	case r.Mode == "days" && r.Days > 0 && r.Days <= 36500:
		r.Versions = 0
	case r.Mode == "versions" && r.Versions > 0 && r.Versions <= 100000:
		r.Days = 0
	default:
		return bad("Ungültige Aufbewahrung.")
	}
	if p.Verify.IntervalSeconds < 86400 || p.Verify.IntervalSeconds > 31536000 {
		return bad("Prüfabstand von 1 bis 365 Tagen erforderlich.")
	}
	c := p.Schedule.Calendar
	if c == nil {
		if p.Schedule.IntervalSeconds < 300 || p.Schedule.IntervalSeconds > 2592000 {
			return bad("Intervall von 5 Minuten bis 30 Tagen erforderlich.")
		}
		return nil
	}
	p.Schedule.IntervalSeconds = 0
	if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "" || c.Timezone == "Local" || len(c.Timezone) > 64 || !backupPlanTime.MatchString(c.Time) {
		return bad("Gültige Uhrzeit und Zeitzone erforderlich.")
	}
	days, day := slices.Compact(slices.Sorted(slices.Values(c.Weekdays))), c.MonthDay
	c.Weekdays, c.MonthDay = nil, nil
	switch {
	case c.Kind == "daily":
	case c.Kind == "weekly" && len(days) > 0 && days[0] >= 1 && days[len(days)-1] <= 7:
		c.Weekdays = days
	case c.Kind == "monthly" && day != nil && *day >= 0 && *day <= 31:
		c.MonthDay = day
	default:
		return bad("Ungültiger Zeitplan.")
	}
	return nil
}

// backupPlanProblem is an expected per-device outcome, never a server error.
type backupPlanProblem struct{ state, message string }

func (p backupPlanProblem) Error() string { return p.message }

func backupPlanStatus(err error) int {
	var httpError *fiber.Error
	if errors.As(err, &httpError) {
		return httpError.Code
	}
	return 0
}

func backupPlanAgentProblem(err error, rejected string) error {
	switch backupPlanStatus(err) {
	case 503:
		return backupPlanProblem{"offline", err.Error()}
	case 409:
		return backupPlanProblem{rejected, err.Error()}
	}
	return err
}
