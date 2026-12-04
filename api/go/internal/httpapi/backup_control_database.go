package httpapi

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Databases are set up on the device itself. A password passes through here once, over
// the verified TLS connection of the device, and is neither stored nor logged.

var (
	backupDatabaseSource = regexp.MustCompile(`^database://(postgresql|mariadb|mysql|mssql)/[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	backupDatabaseNew    = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_-]{0,59}$`)
	backupDatabaseCode   = regexp.MustCompile(`^[a-z_]{1,40}$`)
	backupDatabaseMarker = regexp.MustCompile(`^(?:/qdt-database-restore/|C:\\qdt-database-restore\\)([0-9a-f-]{36})$`)
)

func (s *Server) registerBackupControlDatabase(app *fiber.App, base string) {
	restore, manage := require("can_restore_backups"), require("can_manage_sites")
	device := base + "agents/:agent_id/databases/"
	app.Get(device, s.authenticate, restore, s.auditBackupControl("database-discover"), s.backupDatabaseDiscover)
	app.Put(device, s.authenticate, manage, restore, s.auditBackupControl("database-save"), s.backupDatabaseSetup("save"))
	app.Post(device+"test/", s.authenticate, manage, restore, s.auditBackupControl("database-test"), s.backupDatabaseSetup("test"))
	app.Post(device+"remove/", s.authenticate, manage, restore, s.auditBackupControl("database-remove"), s.backupDatabaseRemove)
	app.Post(base+"runs/:run_id/databases/", s.authenticate, restore, s.auditBackupControl("database-contents"), s.backupDatabaseContents)
	app.Post(base+"runs/:run_id/database-restore/", s.authenticate, restore, s.auditBackupControl("database-restore"), s.backupDatabaseRestore)
}

// backupDatabaseAgent admits devices of this site whose agent can do it safely.
func (s *Server) backupDatabaseAgent(c fiber.Ctx, agent string) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	if !backupControlAgentID.MatchString(agent) {
		return fiber.ErrNotFound
	}
	var n int64
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, agent).Count(&n).Error; err != nil {
		return fiber.ErrServiceUnavailable
	}
	if n != 1 {
		return fiber.ErrNotFound
	}
	return s.backupDatabaseCaps(c, agent)
}

func (s *Server) backupDatabaseCaps(c fiber.Ctx, agent string) error {
	caps, err := s.backupControlAgentCaps(c, agent)
	if err == nil && caps["database_sources"] != true {
		err = backupControlProblem(409, "agent_outdated", "Der Agent unterstützt die Datenbanksicherung noch nicht. Bitte zuerst aktualisieren.")
	}
	return err
}

// backupDatabaseCall returns the answer of the device. Its texts are fixed ones of the
// agent, its data is shown and never acted on.
func (s *Server) backupDatabaseCall(c fiber.Ctx, agent, repo string, run int64, payload map[string]string) (json.RawMessage, error) {
	reply, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_database", "repo_id": repo, "id": run, "payload": payload}, time.Minute)
	if err != nil {
		return nil, backupControlProblem(503, "agent_offline", "Das Gerät hat nicht geantwortet. Stand neu laden, bevor die Aktion wiederholt wird.")
	}
	result, ok := reply.(map[string]any)
	if !ok {
		return nil, fiber.ErrBadGateway
	}
	if text, failed := result["error"].(string); failed {
		code, _ := result["code"].(string)
		if !backupDatabaseCode.MatchString(code) || !backupDatabaseLine(text, 1000) {
			return nil, fiber.ErrBadGateway
		}
		status := 409
		if code == "invalid" {
			status = 400
		}
		return nil, backupControlProblem(status, code, text)
	}
	text, _ := result["data"].(string)
	if len(text) > 1<<20 || !strings.HasPrefix(text, "{") || !json.Valid([]byte(text)) {
		return nil, fiber.ErrBadGateway
	}
	return json.RawMessage(text), nil
}

func backupDatabaseLine(text string, limit int) bool {
	return text != "" && len(text) <= limit && utf8.ValidString(text) && strings.IndexFunc(text, unicode.IsControl) < 0
}

func (s *Server) backupDatabaseDiscover(c fiber.Ctx) error {
	agent := c.Params("agent_id")
	if err := s.backupDatabaseAgent(c, agent); err != nil {
		return err
	}
	out, err := s.backupDatabaseCall(c, agent, "", 0, map[string]string{"operation": "discover"})
	if err != nil {
		return err
	}
	return c.JSON(out)
}

func (s *Server) backupDatabaseSetup(operation string) fiber.Handler {
	return func(c fiber.Ctx) error {
		var input struct {
			Source   string          `json:"source"`
			Config   json.RawMessage `json:"config"`
			Password string          `json:"password"`
		}
		if err := backupControlDecode(c, &input); err != nil {
			return err
		}
		// The device checks the settings; here nothing may hide in a second value.
		var config map[string]any
		if !backupDatabaseSource.MatchString(input.Source) || json.Unmarshal(input.Config, &config) != nil || config == nil || len(input.Password) > 256 {
			return backupControlProblem(400, "invalid", "Die Angaben sind ungültig.")
		}
		if _, hidden := config["password"]; hidden {
			return backupControlProblem(400, "invalid", "Die Angaben sind ungültig.")
		}
		agent := c.Params("agent_id")
		if err := s.backupDatabaseAgent(c, agent); err != nil {
			return err
		}
		if operation == "save" {
			if err := s.backupControlDeviceScriptGuard(c, s.attachmentDB(c), agent); err != nil {
				return err
			}
		}
		out, err := s.backupDatabaseCall(c, agent, "", 0, map[string]string{"operation": operation, "source": input.Source, "config": string(input.Config), "password": input.Password})
		if err != nil {
			return err
		}
		return c.JSON(out)
	}
}

func (s *Server) backupDatabaseRemove(c fiber.Ctx) error {
	var input struct {
		Source string `json:"source"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if !backupDatabaseSource.MatchString(input.Source) {
		return fiber.ErrBadRequest
	}
	agent := c.Params("agent_id")
	if err := s.backupDatabaseAgent(c, agent); err != nil {
		return err
	}
	if err := s.backupControlDeviceScriptGuard(c, s.attachmentDB(c), agent); err != nil {
		return err
	}
	out, err := s.backupDatabaseCall(c, agent, "", 0, map[string]string{"operation": "remove", "source": input.Source})
	if err != nil {
		return err
	}
	return c.JSON(out)
}

func (s *Server) backupDatabaseContents(c fiber.Ctx) error {
	var input struct {
		AgentID        string `json:"agent_id"`
		SourceLocation string `json:"source_location"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	client, _, source, err := s.backupControlRecoverySource(c, input.AgentID, input.SourceLocation)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	payload := map[string]string{"operation": "contents", "source_location": input.SourceLocation}
	if answered, err := s.backupControlBrowsePayload(c, client, source, input.AgentID, input.SourceLocation, "database_sources", payload); answered || err != nil {
		return err
	}
	out, err := s.backupDatabaseCall(c, input.AgentID, source.RepoID, source.ID, payload)
	if err != nil {
		return err
	}
	return c.JSON(out)
}

// backupDatabaseInstruction is what the agent executes. It names things on the device
// and holds neither SQL nor secrets.
type backupDatabaseInstruction struct {
	ID         string     `json:"id"`
	RunID      int64      `json:"run_id"`
	Source     string     `json:"source"`
	Database   string     `json:"database"`
	Target     string     `json:"target"`
	TargetName string     `json:"target_name"`
	Overwrite  bool       `json:"overwrite"`
	Confirm    string     `json:"confirm,omitempty"`
	At         *time.Time `json:"at,omitempty"`
	SafetyRun  int64      `json:"safety_run,omitempty"`
}

func (i *backupDatabaseInstruction) validate() error {
	bad := func(text string) error { return backupControlProblem(400, "invalid", text) }
	from, to := backupDatabaseSource.FindStringSubmatch(i.Source), backupDatabaseSource.FindStringSubmatch(i.Target)
	if from == nil || to == nil || from[1] != to[1] {
		return bad("Quelle und Ziel müssen dasselbe Datenbanksystem sein.")
	}
	if !backupDatabaseLine(i.Database, 512) || !backupDatabaseLine(i.TargetName, 512) {
		return bad("Ungültiger Datenbankname.")
	}
	if i.Overwrite && i.Confirm != i.TargetName {
		return backupControlProblem(400, "confirm", "Zum Überschreiben den Namen der Datenbank genau eingeben.")
	}
	if !i.Overwrite {
		i.Confirm = ""
		// Its own name is free after a loss; any other one is chosen by hand.
		if i.TargetName != i.Database && !backupDatabaseNew.MatchString(i.TargetName) {
			return bad("Der neue Name darf nur Buchstaben, Ziffern, _ und - enthalten und höchstens 60 Zeichen lang sein.")
		}
	}
	if i.SafetyRun < 0 || i.At != nil && (from[1] != "mssql" || i.SafetyRun != 0) {
		return bad("Einen Zeitpunkt gibt es nur für SQL Server mit Protokollsicherungen.")
	}
	if i.At != nil {
		at := i.At.UTC()
		i.At = &at
	}
	return nil
}

func (s *Server) backupDatabaseRestore(c fiber.Ctx) error {
	var input struct {
		AgentID        string     `json:"agent_id"`
		SourceLocation string     `json:"source_location"`
		Source         string     `json:"source"`
		Database       string     `json:"database"`
		Target         string     `json:"target"`
		TargetName     string     `json:"target_name"`
		Overwrite      bool       `json:"overwrite"`
		Confirm        string     `json:"confirm"`
		At             *time.Time `json:"at"`
		SafetyRun      int64      `json:"safety_run"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	key := c.Get("Idempotency-Key")
	if len(key) < 1 || len(key) > 128 || strings.ContainsAny(key, "\r\n\x00") {
		return fiber.NewError(400, "Idempotency-Key erforderlich (max. 128 Zeichen).")
	}
	task := backupDatabaseInstruction{Source: input.Source, Database: input.Database, Target: input.Target, TargetName: input.TargetName, Overwrite: input.Overwrite, Confirm: input.Confirm, At: input.At, SafetyRun: input.SafetyRun}
	if err := task.validate(); err != nil {
		return err
	}
	client, row, source, err := s.backupControlRecoverySource(c, input.AgentID, input.SourceLocation)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	mode := "copy"
	if task.Overwrite {
		mode = "overwrite"
	}
	engine := backupDatabaseSource.FindStringSubmatch(task.Target)[1]
	details := map[string]any{"source_run_id": source.ID, "source_agent_id": source.AgentID, "source": task.Source, "database": task.Database, "engine": engine,
		"agent_id": input.AgentID, "target": task.Target, "target_name": task.TargetName, "mode": mode, "at": task.At, "safety_run": task.SafetyRun}
	c.Locals("backup_control_details", details)
	c.Locals("audit_agent_id", input.AgentID)
	if err = s.backupDatabaseCaps(c, input.AgentID); err != nil {
		return err
	}
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	db := s.attachmentDB(c)
	var device struct{ Plat string }
	if err = db.Table("agents_agent").Select("plat").Where("site_id=? AND agent_id=?", site, input.AgentID).Take(&device).Error; err != nil {
		return fiber.ErrNotFound
	}
	// The same request finds its own instruction again.
	task.ID = uuid.NewSHA1(uuid.MustParse("6f5c1a52-8d0e-4c55-9a53-6f0f8e4c7b11"), []byte(strconv.FormatInt(site, 10)+"\x00"+strconv.FormatInt(source.ID, 10)+"\x00"+input.AgentID+"\x00"+key)).String()
	raw, err := json.Marshal(task)
	if err != nil {
		return err
	}
	_ = db.Exec("DELETE FROM qdt_backup_database_restore WHERE created_at<now()-interval '90 days'").Error
	if err = db.Exec("INSERT INTO qdt_backup_database_restore(id,site_id,agent_id,source_run_id,instruction,created_by) VALUES(?,?,?,?,?::jsonb,?) ON CONFLICT(id) DO NOTHING", task.ID, site, input.AgentID, source.ID, string(raw), principal(c).User.Username).Error; err != nil {
		return fiber.NewError(503, "Wiederherstellung konnte nicht gespeichert werden.")
	}
	var stored struct{ Same bool }
	if err = db.Raw("SELECT instruction=?::jsonb AS same FROM qdt_backup_database_restore WHERE id=?", string(raw), task.ID).Scan(&stored).Error; err != nil {
		return fiber.NewError(503, "Wiederherstellung konnte nicht gespeichert werden.")
	}
	if !stored.Same {
		return backupControlProblem(409, "key_reused", backupControlTexts["key_reused"])
	}
	marker := "/qdt-database-restore/" + task.ID
	if device.Plat == "windows" {
		marker = `C:\qdt-database-restore\` + task.ID
	}
	ordered := backupControlRun{AgentID: input.AgentID, RepoID: source.RepoID, ProfileSnapshot: source.ProfileSnapshot,
		Task: &backupControlRecoveryTask{Kind: "restore", SourceRunID: source.ID, SourceAgentID: source.AgentID, SourceLocation: input.SourceLocation, RestorePath: marker}}
	if input.SourceLocation == "local" {
		ordered.Task.SourceManifestSHA256 = source.LocalManifestSHA256
	}
	body := map[string]any{"kind": "restore", "agent_id": input.AgentID, "source_location": input.SourceLocation, "restore_path": marker, "paths": []string{}}
	result, err := s.backupControlQueueRecovery(c, client, row, key, body, ordered)
	if err != nil {
		return err
	}
	if err = db.Exec("UPDATE qdt_backup_database_restore SET run_id=? WHERE id=? AND run_id IS NULL", result.ID, task.ID).Error; err != nil {
		return fiber.NewError(503, "Wiederherstellung konnte nicht gespeichert werden.")
	}
	details["run_id"] = result.ID
	return c.Status(202).JSON(result)
}

// backupDatabaseClaim answers the instruction for exactly one claimed run. A controller
// that repeats a marker gets nothing: the agent then refuses the run.
func backupDatabaseClaim(db *gorm.DB, site int64, agent string, run backupControlRun) (*backupDatabaseInstruction, error) {
	if run.Task == nil || run.Status != "running" {
		return nil, nil
	}
	m := backupDatabaseMarker.FindStringSubmatch(run.Task.RestorePath)
	if m == nil || !backupControlUUID.MatchString(m[1]) {
		return nil, nil
	}
	var row struct{ Raw string }
	err := db.Raw(`UPDATE qdt_backup_database_restore SET run_id=? WHERE id=? AND site_id=? AND agent_id=? AND source_run_id=?
		AND (run_id IS NULL OR run_id=?) AND finished_at IS NULL AND created_at>now()-interval '7 days' RETURNING instruction::text AS raw`, run.ID, m[1], site, agent, run.Task.SourceRunID, run.ID).Scan(&row).Error
	if err != nil || row.Raw == "" {
		return nil, err
	}
	var out backupDatabaseInstruction
	if err = json.Unmarshal([]byte(row.Raw), &out); err != nil {
		return nil, err
	}
	out.RunID = run.ID
	return &out, nil
}

func backupDatabaseFinished(db *gorm.DB, site int64, agent string, run int64) error {
	return db.Exec("UPDATE qdt_backup_database_restore SET finished_at=now() WHERE site_id=? AND agent_id=? AND run_id=? AND finished_at IS NULL", site, agent, run).Error
}

// backupPlanDatabases sets up what a device can do without a password. An instance that
// fails now stays in the profile: its runs must fail instead of leaving it out.
func (s *Server) backupPlanDatabases(c fiber.Ctx, agent string, old []string) (paths, problems []string, err error) {
	if err = s.backupDatabaseCaps(c, agent); err != nil {
		return nil, nil, err
	}
	c.Locals("backup_control_details", map[string]any{"database_auto_setup": "requested"})
	c.Locals("audit_agent_id", agent)
	raw, err := s.backupDatabaseCall(c, agent, "", 0, map[string]string{"operation": "auto"})
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Instances []struct {
			Source string `json:"source"`
			Label  string `json:"label"`
			OK     bool   `json:"ok"`
			Error  string `json:"error"`
		} `json:"instances"`
		Configured []string `json:"configured"`
	}
	if err = json.Unmarshal(raw, &out); err != nil || len(out.Instances) > 100 || len(out.Configured) > 100 {
		return nil, nil, fiber.ErrBadGateway
	}
	use := map[string]bool{}
	for _, i := range out.Instances {
		if !i.OK {
			if !backupDatabaseLine(i.Label, 200) || !backupDatabaseLine(i.Error, 1000) {
				return nil, nil, fiber.ErrBadGateway
			}
			problems = append(problems, i.Label+": "+i.Error)
		} else {
			use[i.Source] = true
		}
	}
	for _, source := range out.Configured {
		if slices.Contains(old, source) {
			use[source] = true
		}
	}
	for source := range use {
		if !backupDatabaseSource.MatchString(source) {
			return nil, nil, fiber.ErrBadGateway
		}
		paths = append(paths, source)
	}
	slices.Sort(paths)
	c.Locals("backup_control_details", map[string]any{"database_auto_setup": paths, "problems": len(problems)})
	return paths, problems, nil
}
