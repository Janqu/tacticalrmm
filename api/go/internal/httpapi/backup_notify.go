package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Events a rule may ask for, with their names in messages.
var backupNotifyEvents = map[string]string{
	"backup_failed":          "Sicherung fehlgeschlagen",
	"backup_overdue":         "Sicherung überfällig",
	"verify_failed":          "Prüfung fehlgeschlagen",
	"verify_overdue":         "Prüfung überfällig",
	"no_success":             "Seit Tagen keine erfolgreiche Sicherung",
	"backup_success":         "Sicherung erfolgreich",
	"restore_failed":         "Wiederherstellung fehlgeschlagen",
	"restore_success":        "Wiederherstellung abgeschlossen",
	"key_missing":            "Schlüssel nicht hinterlegt",
	"local_plan_error":       "Fehler im lokalen Zeitplan",
	"local_plan_stale":       "Lokaler Zeitplan meldet sich nicht",
	"lease_expired":          "Gerät meldet sich während eines Laufs nicht mehr",
	"maintenance_long":       "Speicherwartung dauert ungewöhnlich lange",
	"no_plan":                "Kein Schutzplan",
	"storage_low":            "Speicherplatz des Sicherungsservers knapp",
	"rmm_disk_low":           "Speicherplatz des RMM-Servers knapp",
	"controller_unreachable": "Backup Controller nicht erreichbar",
	"data_unreachable":       "Datenserver nicht erreichbar",
	"token_failing":          "Zugang des Standorts zum Controller abgelehnt",
}

var backupNotifySeverities = []string{"info", "warning", "critical"}

type backupNotifySettings struct {
	Events         []string           `json:"events"`
	MinSeverity    string             `json:"min_severity"`
	Emails         []string           `json:"emails"`
	MatrixChannels []int64            `json:"matrix_channels"`
	Quiet          *backupNotifyQuiet `json:"quiet"`
	RepeatHours    int                `json:"repeat_hours"` // 0: no reminders
	Digest         string             `json:"digest"`       // none, daily or weekly, beside the messages
	// Optional; the report comes at 07:00, weekly on Monday (1).
	DigestTime    string `json:"digest_time"`
	DigestWeekday int    `json:"digest_weekday"`
}

// backupNotifyQuiet holds wall clock times; an end before the start is the next day.
type backupNotifyQuiet struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Timezone string `json:"timezone"`
}

type backupNotifyRule struct {
	ID           int64     `json:"id"`
	Enabled      bool      `json:"enabled"`
	Scope        string    `json:"scope"`
	ClientID     *int64    `json:"client_id"`
	SiteID       *int64    `json:"site_id"`
	Version      int64     `json:"version"`
	CreatedAt    time.Time `json:"created_at"`
	SiteClientID *int64    `json:"-"`
	CreatedBy    string    `json:"-"`
	Raw          string    `json:"-"`
	// Why the rule sends nothing at present.
	Blocked              string `json:"blocked,omitempty" gorm:"-"`
	backupNotifySettings `gorm:"-"`
}

const backupNotifyRuleColumns = "id,enabled,scope,client_id,site_id,version,created_at,site_client_id,created_by,settings::text AS raw"

func (s *Server) registerBackupNotify(app *fiber.App) {
	const rules = "/qdt_backup/control/notify/rules/"
	app.Get(rules, s.authenticate, backupNotifyPermission, s.backupNotifyList)
	app.Post(rules, s.authenticate, backupNotifyPermission, s.auditBackupControl("notify-create"), s.backupNotifySave)
	app.Put(rules+":rule_id/", s.authenticate, backupNotifyPermission, s.auditBackupControl("notify-update"), s.backupNotifySave)
	app.Delete(rules+":rule_id/", s.authenticate, backupNotifyPermission, s.auditBackupControl("notify-delete"), s.backupNotifyDelete)
	app.Post(rules+":rule_id/test/", s.authenticate, backupNotifyPermission, s.auditBackupControl("notify-test"), s.backupNotifyTest)
	app.Get("/qdt_backup/control/notify/history/", s.authenticate, backupNotifyPermission, s.backupNotifyHistory)
	app.Get("/qdt_backup/control/notify/channels/", s.authenticate, backupNotifyPermission, s.backupNotifyChannels)
}

func backupNotifyPermission(c fiber.Ctx) error {
	attachmentHeaders(c)
	if !principal(c).Can("can_edit_core_settings") && !principal(c).Can("can_manage_sites") {
		return fiber.ErrForbidden
	}
	return c.Next()
}

// backupNotifyAllowed: a rule reports everything in its scope, also what is added
// later, so its author must see all of that.
func backupNotifyAllowed(p *accounts.Principal, db *gorm.DB, scope string, client, site *int64) (bool, error) {
	switch {
	case scope == "global" && client == nil && site == nil:
		if !p.Can("can_edit_core_settings") {
			return false, nil
		}
		return backupUnrestricted(p, db)
	case scope == "client" && client != nil && site == nil:
		if !p.Can("can_manage_sites") {
			return false, nil
		}
		return backupWholeClient(p, db, *client)
	case scope == "site" && site != nil && client == nil:
		if !p.Can("can_manage_sites") {
			return false, nil
		}
		var n int64
		err := clientSiteScopeForPrincipal(db.Session(&gorm.Session{NewDB: true}).Table("clients_site x"), p, false, false).Where("x.id=?", *site).Count(&n).Error
		return n == 1, err
	}
	return false, nil
}

// backupNotifyAuthor loads who wrote a rule, with the rights of today; nil without any.
func backupNotifyAuthor(db *gorm.DB, username string) (*accounts.Principal, error) {
	p := &accounts.Principal{}
	err := db.Where("username=? AND is_active", username).Take(&p.User).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err == nil && p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		err = db.Take(p.Role, *p.User.RoleID).Error
	}
	return p, err
}

// backupNotifyBlocked: a rule ends with the rights of its author, and with a site that
// went to another customer.
func backupNotifyBlocked(db *gorm.DB, r backupNotifyRule) (string, error) {
	author, err := backupNotifyAuthor(db, r.CreatedBy)
	if err != nil {
		return "", err
	}
	ok := false
	if author != nil {
		if ok, err = backupNotifyAllowed(author, db, r.Scope, r.ClientID, r.SiteID); err != nil {
			return "", err
		}
	}
	if !ok {
		return "Wer die Regel zuletzt gespeichert hat, darf diesen Bereich nicht mehr verwalten. Zum Fortsetzen neu speichern.", nil
	}
	if r.SiteID != nil {
		var client []int64
		if err = db.Table("clients_site").Where("id=?", *r.SiteID).Pluck("client_id", &client).Error; err != nil {
			return "", err
		}
		if len(client) != 1 || r.SiteClientID == nil || *r.SiteClientID != client[0] {
			return "Der Standort gehört inzwischen zu einem anderen Kunden. Zum Fortsetzen neu speichern.", nil
		}
	}
	return "", nil
}

// backupNotifyAuthorized keeps the rules that may send.
func backupNotifyAuthorized(db *gorm.DB, rules []backupNotifyRule, blocked func(backupNotifyRule)) ([]backupNotifyRule, error) {
	out := []backupNotifyRule{}
	for _, r := range rules {
		var err error
		if r.Blocked, err = backupNotifyBlocked(db, r); err != nil {
			return nil, err
		}
		if r.Blocked == "" {
			out = append(out, r)
		} else if blocked != nil {
			blocked(r)
		}
	}
	return out, nil
}

func backupNotifyAddress(raw string) (string, bool) {
	address := strings.ToLower(raw)
	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Address != address || parsed.Name != "" || len(address) > 254 || strings.IndexFunc(address, func(r rune) bool {
		return r > unicode.MaxASCII || unicode.IsSpace(r) || strings.ContainsRune(`"(),:;<>[\]`, r)
	}) >= 0 {
		return "", false
	}
	local, domain, _ := strings.Cut(address, "@")
	if len(local) > 64 || !strings.Contains(domain, ".") || strings.Contains(domain, "..") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", false
	}
	return address, true
}

func (p *backupNotifySettings) normalize(db *gorm.DB) error {
	bad := func(text string) error { return fiber.NewError(400, text) }
	p.Events = append([]string{}, p.Events...)
	slices.Sort(p.Events)
	p.Events = slices.Compact(p.Events)
	for _, event := range p.Events {
		if backupNotifyEvents[event] == "" {
			return bad("Unbekanntes Ereignis.")
		}
	}
	if p.MinSeverity == "" {
		p.MinSeverity = "info"
	}
	if p.Digest == "" {
		p.Digest = "none"
	}
	if p.DigestTime == "" {
		p.DigestTime = "07:00"
	}
	if p.DigestWeekday == 0 {
		p.DigestWeekday = 1
	}
	if !slices.Contains(backupNotifySeverities, p.MinSeverity) {
		return bad("Unbekannter Schweregrad.")
	}
	if q := p.Quiet; q != nil && (!backupPlanTime.MatchString(q.From) || !backupPlanTime.MatchString(q.To) || q.From == q.To || !backupTimezone(q.Timezone)) {
		return bad("Ruhezeit mit unterschiedlichem Beginn und Ende und gültiger Zeitzone erforderlich.")
	}
	if p.RepeatHours < 0 || p.RepeatHours > 720 {
		return bad("Wiederholung: 0 bis 720 Stunden.")
	}
	if !slices.Contains([]string{"none", "daily", "weekly"}, p.Digest) || !backupPlanTime.MatchString(p.DigestTime) || p.DigestWeekday < 1 || p.DigestWeekday > 7 {
		return bad("Ungültiger Bericht.")
	}
	if len(p.Events) == 0 && p.Digest == "none" {
		return bad("Mindestens ein Ereignis oder ein Bericht erforderlich.")
	}
	emails := []string{}
	for _, raw := range p.Emails {
		address, ok := backupNotifyAddress(raw)
		if !ok {
			return bad("Ungültige E-Mail-Adresse.")
		}
		if !slices.Contains(emails, address) {
			emails = append(emails, address)
		}
	}
	p.Emails, p.MatrixChannels = emails, append([]int64{}, p.MatrixChannels...)
	slices.Sort(p.MatrixChannels)
	p.MatrixChannels = slices.Compact(p.MatrixChannels)
	if n := len(p.Emails) + len(p.MatrixChannels); n < 1 || n > 20 {
		return bad("1 bis 20 Empfänger erforderlich.")
	}
	if len(p.MatrixChannels) > 0 {
		var n int64
		if err := db.Table("alerts_matrixchannel").Where("id IN ?", p.MatrixChannels).Count(&n).Error; err != nil {
			return fiber.NewError(503, "Matrix-Kanäle nicht verfügbar.")
		}
		if int(n) != len(p.MatrixChannels) {
			return bad("Unbekannter Matrix-Kanal.")
		}
	}
	return nil
}

func (p backupNotifySettings) recipients() []string {
	out := append([]string{}, p.Emails...)
	for _, id := range p.MatrixChannels {
		out = append(out, "matrix:"+strconv.FormatInt(id, 10))
	}
	return out
}

func backupNotifyLoad(db *gorm.DB, where string, args ...any) ([]backupNotifyRule, error) {
	rows := []backupNotifyRule{}
	q := db.Table("qdt_backup_notify_rule").Select(backupNotifyRuleColumns).Order("id")
	if where != "" {
		q = q.Where(where, args...)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		if err := json.Unmarshal([]byte(rows[i].Raw), &rows[i].backupNotifySettings); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func (s *Server) backupNotifyList(c fiber.Ctx) error {
	db := s.attachmentDB(c)
	unavailable := fiber.NewError(503, "Benachrichtigungen nicht verfügbar.")
	rows, err := backupNotifyLoad(db, "")
	if err != nil {
		return unavailable
	}
	out := []backupNotifyRule{}
	for _, row := range rows {
		ok, err := backupNotifyAllowed(principal(c), db, row.Scope, row.ClientID, row.SiteID)
		if err == nil && ok {
			row.Blocked, err = backupNotifyBlocked(db, row)
		}
		if err != nil {
			return unavailable
		}
		if ok {
			out = append(out, row)
		}
	}
	return c.JSON(out)
}

// backupNotifyChannels offers names only; tokens and rooms stay with the administrators.
func (s *Server) backupNotifyChannels(c fiber.Ctx) error {
	if !principal(c).Can("can_view_core_settings") && !principal(c).Can("can_edit_core_settings") {
		return fiber.ErrForbidden
	}
	rows := []struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}{}
	if err := s.attachmentDB(c).Table("alerts_matrixchannel").Select("id,name,enabled").Order("name").Find(&rows).Error; err != nil {
		return fiber.NewError(503, "Matrix-Kanäle nicht verfügbar.")
	}
	return c.JSON(rows)
}

func (s *Server) backupNotifyOne(c fiber.Ctx, db *gorm.DB) (backupNotifyRule, error) {
	id, err := strconv.ParseInt(c.Params("rule_id"), 10, 64)
	if err != nil || id < 1 {
		return backupNotifyRule{}, fiber.ErrNotFound
	}
	rows, err := backupNotifyLoad(db, "id=?", id)
	if err != nil {
		return backupNotifyRule{}, fiber.NewError(503, "Benachrichtigungen nicht verfügbar.")
	}
	if len(rows) != 1 {
		return backupNotifyRule{}, fiber.ErrNotFound
	}
	ok, err := backupNotifyAllowed(principal(c), db, rows[0].Scope, rows[0].ClientID, rows[0].SiteID)
	if err != nil {
		return backupNotifyRule{}, fiber.NewError(503, "Benachrichtigungen nicht verfügbar.")
	}
	if !ok {
		return backupNotifyRule{}, fiber.ErrNotFound
	}
	return rows[0], nil
}

// backupNotifySave creates a rule, or replaces the one named in the path.
func (s *Server) backupNotifySave(c fiber.Ctx) error {
	var input struct {
		Enabled  bool   `json:"enabled"`
		Scope    string `json:"scope"`
		ClientID *int64 `json:"client_id"`
		SiteID   *int64 `json:"site_id"`
		Version  int64  `json:"version"`
		backupNotifySettings
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	db := s.attachmentDB(c)
	ok, err := backupNotifyAllowed(principal(c), db, input.Scope, input.ClientID, input.SiteID)
	if err != nil {
		return fiber.NewError(503, "Berechtigung nicht prüfbar.")
	}
	if !ok {
		return fiber.NewError(403, "Für diesen Geltungsbereich fehlt die Berechtigung.")
	}
	create := c.Method() == fiber.MethodPost
	var before backupNotifyRule
	if !create {
		if before, err = s.backupNotifyOne(c, db); err != nil {
			return err
		}
	}
	// Channels lead out of the customer: only administrators connect them with a scope.
	kept := before.MatrixChannels
	if before.target() != backupNotifyTarget(input.Scope, input.ClientID, input.SiteID) {
		kept = nil
	}
	if !principal(c).Can("can_edit_core_settings") && slices.ContainsFunc(input.MatrixChannels, func(id int64) bool { return !slices.Contains(kept, id) }) {
		return backupControlProblem(403, "channel_permission", "Matrix-Kanäle darf nur die Administration hinzufügen.")
	}
	if err = input.normalize(db); err != nil {
		return err
	}
	raw, err := json.Marshal(input.backupNotifySettings)
	if err != nil {
		return err
	}
	var id int64
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := backupNotifyLimits(tx, before.ID, input.Scope, input.ClientID, input.SiteID, input.recipients()); err != nil {
			return err
		}
		if create {
			if err := tx.Raw(`INSERT INTO qdt_backup_notify_rule(enabled,scope,client_id,site_id,settings,created_by,site_client_id) VALUES(?,?,?,?,?::jsonb,?,(SELECT client_id FROM clients_site WHERE id=?)) RETURNING id`, input.Enabled, input.Scope, input.ClientID, input.SiteID, string(raw), principal(c).User.Username, input.SiteID).Scan(&id).Error; err != nil {
				return fiber.NewError(503, "Benachrichtigung konnte nicht gespeichert werden.")
			}
			return nil
		}
		old, err := s.backupNotifyOne(c, tx)
		if err != nil {
			return err
		}
		id = old.ID
		changed := tx.Exec(`UPDATE qdt_backup_notify_rule SET enabled=?,scope=?,client_id=?,site_id=?,settings=?::jsonb,created_by=?,site_client_id=(SELECT client_id FROM clients_site WHERE id=?),version=version+1 WHERE id=? AND version=?`, input.Enabled, input.Scope, input.ClientID, input.SiteID, string(raw), principal(c).User.Username, input.SiteID, id, input.Version)
		if changed.Error != nil {
			return fiber.NewError(503, "Benachrichtigung konnte nicht gespeichert werden.")
		}
		if changed.RowsAffected != 1 {
			return backupControlProblem(409, "version_conflict", "Benachrichtigung wurde geändert; bitte neu laden.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	rows, err := backupNotifyLoad(db, "id=?", id)
	if err != nil || len(rows) != 1 {
		return fiber.NewError(503, "Benachrichtigung nicht verfügbar.")
	}
	if create {
		c.Status(201)
	}
	return c.JSON(rows[0])
}

const (
	backupNotifyRuleLimit      = 20 // per scope
	backupNotifyRuleTotal      = 500
	backupNotifyRecipientLimit = 50 // per scope
	backupNotifyTestLimit      = 10 // per user and hour
)

func backupNotifyTarget(scope string, client, site *int64) string {
	for _, id := range []*int64{client, site} {
		if id != nil {
			scope += ":" + strconv.FormatInt(*id, 10)
		}
	}
	return scope
}

func (r backupNotifyRule) target() string { return backupNotifyTarget(r.Scope, r.ClientID, r.SiteID) }

// backupNotifyLimits counts all rules, also those the user does not see.
func backupNotifyLimits(tx *gorm.DB, own int64, scope string, client, site *int64, recipients []string) error {
	unavailable := fiber.NewError(503, "Benachrichtigungen nicht verfügbar.")
	if tx.Exec("SELECT pg_advisory_xact_lock(hashtext('qdt_backup_notify_rules'))").Error != nil {
		return unavailable
	}
	rules, err := backupNotifyLoad(tx, "id<>?", own)
	if err != nil {
		return unavailable
	}
	n := 0
	all := map[string]bool{}
	for _, r := range rules {
		if r.target() == backupNotifyTarget(scope, client, site) {
			n++
			for _, recipient := range r.recipients() {
				all[recipient] = true
			}
		}
	}
	for _, recipient := range recipients {
		all[recipient] = true
	}
	if n >= backupNotifyRuleLimit || len(rules) >= backupNotifyRuleTotal {
		return backupControlProblem(409, "rule_limit", fmt.Sprintf("Höchstens %d Benachrichtigungen je Bereich und %d insgesamt.", backupNotifyRuleLimit, backupNotifyRuleTotal))
	}
	if len(all) > backupNotifyRecipientLimit {
		return backupControlProblem(409, "recipient_limit", fmt.Sprintf("Höchstens %d verschiedene Empfänger je Bereich.", backupNotifyRecipientLimit))
	}
	return nil
}

func (s *Server) backupNotifyDelete(c fiber.Ctx) error {
	db := s.attachmentDB(c)
	rule, err := s.backupNotifyOne(c, db)
	if err != nil {
		return err
	}
	version := c.Query("version")
	if version != "" && version != strconv.FormatInt(rule.Version, 10) {
		return backupControlProblem(409, "version_conflict", "Benachrichtigung wurde geändert; bitte neu laden.")
	}
	// Waiting messages notice the missing rule when their turn comes.
	if db.Exec("DELETE FROM qdt_backup_notify_rule WHERE id=?", rule.ID).Error != nil {
		return fiber.NewError(503, "Benachrichtigung konnte nicht gelöscht werden.")
	}
	return c.SendStatus(204)
}

// backupNotifyTest sends at once to one recipient of the rule, never to a free address.
func (s *Server) backupNotifyTest(c fiber.Ctx) error {
	var input struct {
		Recipient string `json:"recipient"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	db := s.attachmentDB(c)
	rule, err := s.backupNotifyOne(c, db)
	if err != nil {
		return err
	}
	if input.Recipient == "" {
		input.Recipient = rule.recipients()[0]
	}
	if !slices.Contains(rule.recipients(), input.Recipient) {
		return fiber.NewError(400, "Der Empfänger gehört nicht zu dieser Benachrichtigung.")
	}
	m := rule.message("test", input.Recipient, "[TEST] QDT Backup: Testnachricht",
		"Dies ist eine TESTNACHRICHT. Es liegt keine Störung vor.\n\nAusgelöst von: "+backupNotifyText(principal(c).User.Username)+"\n")
	m.TransactionID = uuid.NewString()
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('qdt_backup_notify_test'))").Error; err != nil {
			return err
		}
		var recent int64
		if err := tx.Table("qdt_backup_notify_outbox").Where("kind='test' AND rule_id=? AND created_at>now()-interval '30 seconds'", rule.ID).Count(&recent).Error; err != nil {
			return err
		}
		if recent > 0 {
			return backupControlProblem(429, "busy", "Bitte 30 Sekunden bis zum nächsten Test warten.")
		}
		if err := tx.Table("qdt_backup_notify_outbox").Where("kind='test' AND requested_by=? AND created_at>now()-interval '1 hour'", principal(c).User.Username).Count(&recent).Error; err != nil {
			return err
		}
		if recent >= backupNotifyTestLimit {
			return backupControlProblem(429, "busy", fmt.Sprintf("Höchstens %d Tests je Stunde.", backupNotifyTestLimit))
		}
		// Never taken up by the sender: a test is repeated by its author.
		return tx.Raw(`INSERT INTO qdt_backup_notify_outbox(rule_id,scope,client_id,site_id,kind,recipient,subject,body,state,attempts,transaction_id,last_error,requested_by) VALUES(?,?,?,?,'test',?,?,?,'failed',1,?::uuid,'Versand wurde nicht abgeschlossen.',?) RETURNING id`,
			m.RuleID, m.Scope, m.ClientID, m.SiteID, m.Recipient, m.Subject, m.Body, m.TransactionID, principal(c).User.Username).Scan(&m.ID).Error
	})
	if err != nil {
		var known *fiber.Error
		if errors.As(err, &known) {
			return err
		}
		return fiber.NewError(503, "Test konnte nicht gesendet werden.")
	}
	if sendErr := backupNotifySend(c.Context(), db, m); sendErr != nil {
		if err = db.Exec("UPDATE qdt_backup_notify_outbox SET last_error=? WHERE id=?", sendErr.Error(), m.ID).Error; err != nil {
			return err
		}
		return backupControlProblem(502, "send_failed", sendErr.Error())
	}
	if err = db.Exec("UPDATE qdt_backup_notify_outbox SET state='sent',sent_at=now(),last_error='' WHERE id=?", m.ID).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"detail": "Testnachricht gesendet an " + input.Recipient + ".", "recipient": input.Recipient})
}

type backupNotifyHistoryRow struct {
	ID        int64      `json:"id"`
	At        time.Time  `json:"at" gorm:"column:created_at"`
	SentAt    *time.Time `json:"sent_at"`
	Kind      string     `json:"kind"` // open, reminder, resolved, digest or test
	Event     string     `json:"event"`
	Severity  string     `json:"severity"`
	Channel   string     `json:"channel" gorm:"-"`
	Recipient string     `json:"recipient"`
	State     string     `json:"state"`
	LastError string     `json:"error"`
	Attempts  int        `json:"attempts"`
	RuleID    int64      `json:"rule_id"`
	Scope     string     `json:"scope"`
	ClientID  *int64     `json:"client_id"`
	SiteID    *int64     `json:"site_id"`
	Client    string     `json:"client"`
	Site      string     `json:"site"`
	Host      string     `json:"host"`
	Subject   string     `json:"subject"`
}

// present uses the words of the interface.
func (r *backupNotifyHistoryRow) present() {
	switch r.State {
	case "pending", "sending":
		r.State = "queued"
	case "canceled":
		r.State = "suppressed"
	case "uncertain":
		r.State = "failed"
	}
	r.Channel = "email"
	if strings.HasPrefix(r.Recipient, "matrix:") {
		r.Channel = "matrix"
	}
	if r.Event == "" {
		r.Event = r.Kind
	}
}

const backupNotifyHistoryRows = 200

// backupNotifyHistory shows what was sent in scopes the user may manage, also by
// deleted rules, and never message texts.
func (s *Server) backupNotifyHistory(c fiber.Ctx) error {
	db := s.attachmentDB(c)
	out, allowed := []backupNotifyHistoryRow{}, map[string]bool{}
	const page = 1000
	for before := int64(0); len(out) < backupNotifyHistoryRows; {
		var rows []backupNotifyHistoryRow
		q := db.Table("qdt_backup_notify_outbox").Order("id DESC").Limit(page)
		if before > 0 {
			q = q.Where("id<?", before)
		}
		if err := q.Find(&rows).Error; err != nil {
			return fiber.NewError(503, "Verlauf nicht verfügbar.")
		}
		for _, row := range rows {
			before = row.ID
			key := row.Scope
			if row.ClientID != nil {
				key += fmt.Sprint(":c", *row.ClientID)
			}
			if row.SiteID != nil {
				key += fmt.Sprint(":s", *row.SiteID)
			}
			ok, known := allowed[key]
			if !known {
				var err error
				if ok, err = backupNotifyAllowed(principal(c), db, row.Scope, row.ClientID, row.SiteID); err != nil {
					return fiber.NewError(503, "Verlauf nicht verfügbar.")
				}
				allowed[key] = ok
			}
			if ok && len(out) < backupNotifyHistoryRows {
				row.present()
				out = append(out, row)
			}
		}
		if len(rows) < page {
			break
		}
	}
	return c.JSON(out)
}

var backupNotifyRoom = regexp.MustCompile(`(?i)@room`)

// backupNotifyText keeps stored names from adding lines or headers to a message, from
// hiding or turning text, and from calling a whole Matrix room.
func backupNotifyText(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			return -1
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, "?"))
	return strings.TrimSpace(backupNotifyRoom.ReplaceAllStringFunc(text, func(m string) string { return "@ " + m[1:] }))
}

// backupNotifyStored also bounds what a controller may put into our tables.
func backupNotifyStored(text string) string {
	if runes := []rune(backupNotifyText(text)); len(runes) > 200 {
		return string(runes[:200])
	}
	return backupNotifyText(text)
}
