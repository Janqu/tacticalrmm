package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The RMM manages tenants of one backup controller with an admin token. Site
// tokens are issued here, stored encrypted and never leave the backend.

const (
	// No valid tenant name, so this secret can never pass as a site connection.
	backupControlAdminTenant = "@admin"
	// Only a limit for crashes: a finished rotation ends the old token at once.
	backupControlOverlap = 24 * 60 * 60
)

var backupControlIssuedToken = regexp.MustCompile(`^[\x21-\x7e]{32,256}$`)
var backupControlTokenID = regexp.MustCompile(`^[0-9a-f]{32}$`)
var errBackupControlChanged = errors.New("connection changed")

type backupControlAdmin struct {
	ID          int    `json:"-"`
	BaseURL     string `json:"base_url"`
	TokenCipher string `json:"-"`
	CAPEM       string `json:"ca_pem" gorm:"column:ca_pem"`
	Instance    string `json:"-"`
	Version     int64  `json:"version"`
	TokenSet    bool   `json:"token_set" gorm:"-"`
}

func (a backupControlAdmin) connection() backupControlConnection {
	return backupControlConnection{BaseURL: a.BaseURL, Tenant: backupControlAdminTenant, TokenCipher: a.TokenCipher, CAPEM: a.CAPEM}
}

// backupControlSiteMeta belongs to a connection with the same address and tenant.
type backupControlSiteMeta struct {
	SiteID        int64
	BaseURL       string
	Tenant        string
	TokenID       string
	TokenIssuedAt *time.Time
	TestVersion   int64
	TestedAt      *time.Time
	TestError     string
}

func (m backupControlSiteMeta) manages(row backupControlConnection) bool {
	return m.Tenant != "" && m.Tenant == row.Tenant && m.BaseURL == row.BaseURL
}

type backupControlSiteState struct {
	SiteID        int64      `json:"site_id"`
	Site          string     `json:"site"`
	Client        string     `json:"client"`
	State         string     `json:"state"` // not_connected, connected, error, unchecked, disabled or manual
	Managed       bool       `json:"managed"`
	Enabled       bool       `json:"enabled"`
	BaseURL       string     `json:"base_url"`
	Tenant        string     `json:"tenant"`
	TestedAt      *time.Time `json:"tested_at"`
	TestError     string     `json:"test_error"`
	TokenIssuedAt *time.Time `json:"token_issued_at"`
	Warning       string     `json:"warning,omitempty" gorm:"-"`
}

func (s *Server) registerBackupControlAdmin(app *fiber.App, base string) {
	edit := require("can_edit_core_settings")
	app.Get("/qdt_backup/control/admin/", s.authenticate, edit, s.backupControlAdminGet)
	app.Put("/qdt_backup/control/admin/", s.authenticate, edit, s.auditBackupControl("admin-connection"), s.backupControlAdminPut)
	app.Post("/qdt_backup/control/admin/test/", s.authenticate, edit, s.backupControlAdminTest)
	app.Get("/qdt_backup/control/sites/", s.authenticate, backupControlReadPermission, s.backupControlSites)
	app.Post(base+"provision/", s.authenticate, edit, s.auditBackupControl("provision"), s.backupControlProvision)
	app.Post(base+"rotate-token/", s.authenticate, edit, s.auditBackupControl("rotate-token"), s.backupControlRotate)
	app.Post(base+"enable/", s.authenticate, edit, s.auditBackupControl("enable"), s.backupControlSetEnabled(true))
	app.Post(base+"disable/", s.authenticate, edit, s.auditBackupControl("disable"), s.backupControlSetEnabled(false))
}

func (s *Server) backupControlAdminLoad(c fiber.Ctx) (backupControlAdmin, error) {
	var row backupControlAdmin
	err := s.attachmentDB(c).Table("qdt_backup_control_admin").Where("id=1").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, fiber.NewError(409, "Der Backup Controller ist noch nicht eingerichtet.")
	}
	if err != nil {
		return row, fiber.NewError(503, "Controller-Einstellung nicht verfügbar.")
	}
	row.TokenSet = row.TokenCipher != ""
	return row, nil
}

func (s *Server) backupControlAdminGet(c fiber.Ctx) error {
	attachmentHeaders(c)
	row, err := s.backupControlAdminLoad(c)
	var missing *fiber.Error
	if errors.As(err, &missing) && missing.Code == 409 {
		err = nil
	}
	if err != nil {
		return err
	}
	return c.JSON(row)
}

func (s *Server) backupControlAdminPut(c fiber.Ctx) error {
	attachmentHeaders(c)
	var input struct {
		BaseURL string `json:"base_url"`
		Token   string `json:"token"`
		CAPEM   string `json:"ca_pem"`
		Version int64  `json:"version"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	origin, err := backupControlOrigin(input.BaseURL)
	if err != nil {
		return err
	}
	if _, err = backupControlTLS(input.CAPEM); err != nil {
		return err
	}
	if input.Version < 0 || input.Token != "" && !backupControlIssuedToken.MatchString(input.Token) {
		return fiber.NewError(400, "Admin-Schlüssel ungültig (32 bis 256 Zeichen ohne Leerzeichen).")
	}
	old, loadErr := s.backupControlAdminLoad(c)
	var missing *fiber.Error
	if loadErr != nil && (!errors.As(loadErr, &missing) || missing.Code != 409) {
		return loadErr
	}
	if old.Version != input.Version {
		return backupControlProblem(409, "version_conflict", "Controller-Einstellung wurde geändert; bitte neu laden.")
	}
	row := backupControlAdmin{ID: 1, BaseURL: origin, CAPEM: input.CAPEM, Instance: old.Instance, Version: input.Version + 1, TokenSet: true}
	if input.Token == "" {
		if loadErr != nil || old.BaseURL != origin {
			return fiber.NewError(400, "Für diese Adresse ist der Admin-Schlüssel erforderlich.")
		}
		if input.Token, err = s.backupControlDecrypt(old.connection()); err != nil {
			return err
		}
	}
	if row.TokenCipher, err = s.backupControlEncrypt(row.connection(), input.Token); err != nil {
		return fiber.NewError(503, "Verschlüsselung nicht verfügbar.")
	}
	if row.Instance == "" {
		var raw [16]byte
		if _, err = rand.Read(raw[:]); err != nil {
			return err
		}
		row.Instance = hex.EncodeToString(raw[:])
	}
	db := s.attachmentDB(c).Table("qdt_backup_control_admin")
	var result *gorm.DB
	if input.Version == 0 {
		result = db.Create(&row)
	} else {
		result = db.Where("id=1 AND version=?", input.Version).Select("base_url", "token_cipher", "ca_pem", "version").Updates(&row)
	}
	if result.Error != nil || result.RowsAffected != 1 {
		return backupControlProblem(409, "version_conflict", "Controller-Einstellung wurde geändert; bitte neu laden.")
	}
	return c.JSON(row)
}

func (s *Server) backupControlAdminClient(c fiber.Ctx) (backupControlAdmin, *backupControlClient, error) {
	row, err := s.backupControlAdminLoad(c)
	if err != nil {
		return row, nil, err
	}
	client, err := s.backupControlClientFor(row.connection())
	return row, client, err
}

func (s *Server) backupControlAdminTest(c fiber.Ctx) error {
	attachmentHeaders(c)
	_, client, err := s.backupControlAdminClient(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	var tenants []struct {
		Disabled bool `json:"disabled"`
	}
	if err = client.call(c.Context(), "GET", "/v1/admin/tenants", "", nil, &tenants); err != nil {
		return backupControlAdminError(err)
	}
	disabled := 0
	for _, t := range tenants {
		if t.Disabled {
			disabled++
		}
	}
	// Names may belong to sites this user does not see.
	return c.JSON(fiber.Map{"ok": true, "tenants": len(tenants), "disabled": disabled})
}

// A missing route is no missing record: the controller lacks the admin role.
func backupControlAdminError(err error) error {
	var httpError *fiber.Error
	if errors.As(err, &httpError) && httpError.Code == 404 {
		return fiber.NewError(502, "Der Controller bietet keine Mandantenverwaltung: Admin-Zugang in clients.json anlegen oder Controller aktualisieren.")
	}
	return err
}

func backupControlSiteQuery(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return clientSiteScope(db.Table("clients_site x"), c, false, false).
		Joins("JOIN clients_client c ON c.id=x.client_id").
		Joins("LEFT JOIN qdt_backup_control_connection k ON k.site_id=x.id").
		Joins("LEFT JOIN qdt_backup_control_site m ON m.site_id=k.site_id").
		Select(`x.id AS site_id,x.name AS site,c.name AS client,
 COALESCE(k.enabled,false) AS enabled,COALESCE(k.base_url,'') AS base_url,COALESCE(k.tenant,'') AS tenant,
 COALESCE(m.tenant<>'' AND m.tenant=k.tenant AND m.base_url=k.base_url,false) AS managed,
 CASE WHEN m.test_version=k.version THEN m.tested_at END AS tested_at,
 CASE WHEN m.test_version=k.version THEN m.test_error ELSE '' END AS test_error,
 CASE WHEN m.tenant<>'' AND m.tenant=k.tenant AND m.base_url=k.base_url THEN m.token_issued_at END AS token_issued_at`)
}

func (r *backupControlSiteState) classify() {
	switch {
	case r.BaseURL == "":
		r.State = "not_connected"
	case !r.Enabled:
		r.State = "disabled"
	case r.TestError != "":
		r.State = "error"
	case !r.Managed:
		r.State = "manual"
	case r.TestedAt == nil:
		r.State = "unchecked"
	default:
		r.State = "connected"
	}
}

// backupControlSites reports the stored state; nothing is contacted.
func (s *Server) backupControlSites(c fiber.Ctx) error {
	attachmentHeaders(c)
	rows := []backupControlSiteState{}
	if err := backupControlSiteQuery(s.attachmentDB(c), c).Order("c.name,x.name,x.id").Find(&rows).Error; err != nil {
		return fiber.NewError(503, "Standorte nicht verfügbar.")
	}
	for i := range rows {
		rows[i].classify()
	}
	return c.JSON(rows)
}

func (s *Server) backupControlSiteAnswer(c fiber.Ctx, site int64, warning string) error {
	var row backupControlSiteState
	if err := backupControlSiteQuery(s.attachmentDB(c), c).Where("x.id=?", site).Take(&row).Error; err != nil {
		return fiber.NewError(503, "Standort nicht verfügbar.")
	}
	row.classify()
	row.Warning = warning
	return c.JSON(row)
}

func (s *Server) backupControlMeta(c fiber.Ctx, site int64) (backupControlSiteMeta, error) {
	var meta backupControlSiteMeta
	err := s.attachmentDB(c).Table("qdt_backup_control_site").Where("site_id=?", site).Limit(1).Find(&meta).Error
	if err != nil {
		return meta, fiber.NewError(503, "Standort nicht verfügbar.")
	}
	return meta, nil
}

// backupControlRecordTest remembers the result for exactly this connection version.
func (s *Server) backupControlRecordTest(c fiber.Ctx, row backupControlConnection, testErr error) {
	text := ""
	if testErr != nil {
		text = "Test fehlgeschlagen."
		var httpError *fiber.Error
		if errors.As(testErr, &httpError) {
			text = httpError.Message
		}
	}
	now := time.Now().UTC()
	err := s.attachmentDB(c).Table("qdt_backup_control_site").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "site_id"}}, DoUpdates: clause.AssignmentColumns([]string{"test_version", "tested_at", "test_error"})}).
		Create(&backupControlSiteMeta{SiteID: row.SiteID, TestVersion: row.Version, TestedAt: &now, TestError: text}).Error
	if err != nil && s.Logger != nil {
		s.Logger.Error("backup connection test not recorded", "site_id", row.SiteID)
	}
}

func (s *Server) backupControlIdentityTest(c fiber.Ctx, row backupControlConnection) error {
	client, err := s.backupControlClientFor(row)
	if err == nil {
		defer client.client.CloseIdleConnections()
		err = client.identity(c.Context())
	}
	return err
}

// The name follows from this server and the site alone, so a repeated attempt
// finds the same tenant. The creation time keeps a site ID that returns after a
// database restore from meeting another customer's backups.
func (s *Server) backupControlTenantName(c fiber.Ctx, instance string, site int64) (string, error) {
	var created string
	if err := s.DB.WithContext(c.Context()).Raw("SELECT COALESCE(to_char(created_time AT TIME ZONE 'UTC','YYYYMMDDHH24MISSUS'),'') FROM clients_site WHERE id=?", site).Scan(&created).Error; err != nil {
		return "", fiber.NewError(503, "Standort nicht verfügbar.")
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\n%d\n%s", instance, site, created)))
	return fmt.Sprintf("rmm-%d-%s", site, hex.EncodeToString(sum[:12])), nil
}

// backupControlStore writes a connection and its token facts together.
func (s *Server) backupControlStore(c fiber.Ctx, old, next backupControlConnection, meta backupControlSiteMeta) error {
	err := s.attachmentDB(c).Transaction(func(tx *gorm.DB) error {
		var result *gorm.DB
		if old.Version == 0 {
			result = tx.Table("qdt_backup_control_connection").Create(&next)
		} else {
			result = tx.Table("qdt_backup_control_connection").Where("site_id=? AND version=?", next.SiteID, old.Version).Select("base_url", "tenant", "enabled", "token_cipher", "ca_pem", "version").Updates(&next)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errBackupControlChanged
		}
		return tx.Table("qdt_backup_control_site").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "site_id"}}, DoUpdates: clause.AssignmentColumns([]string{"base_url", "tenant", "token_id", "token_issued_at"})}).Create(&meta).Error
	})
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) && pgError.Code == "23505" {
		return errBackupControlChanged
	}
	return err
}

// backupControlReissue replaces the token of a managed connection: issue, store,
// test, end the old one. Whatever fails, one valid token stays stored. old.Version
// 0 means a new connection.
func (s *Server) backupControlReissue(c fiber.Ctx, admin backupControlAdmin, client *backupControlClient, old backupControlConnection, oldMeta backupControlSiteMeta, enabled bool) (string, error) {
	ctx, path := c.Context(), "/v1/admin/tenants/"+old.Tenant+"/tokens"
	// Only tokens older than ours are ended later, never one of a parallel request.
	var previous []struct {
		ID string `json:"id"`
	}
	if err := client.call(ctx, "GET", path, "", nil, &previous); err != nil {
		var httpError *fiber.Error
		if errors.As(err, &httpError) && httpError.Code == 404 {
			err = fiber.NewError(409, "Der Mandant fehlt auf dem Controller. Bitte den Standort neu verbinden.")
		}
		return "", err
	}
	var issued struct {
		ID     string `json:"id"`
		Tenant string `json:"tenant"`
		Token  string `json:"token"`
	}
	if err := client.call(ctx, "POST", path, "", fiber.Map{"overlap_seconds": backupControlOverlap}, &issued); err != nil {
		return "", err
	}
	if issued.Tenant != old.Tenant || !backupControlTokenID.MatchString(issued.ID) || !backupControlIssuedToken.MatchString(issued.Token) {
		return "", fiber.ErrBadGateway
	}
	withdraw := func() error {
		return client.call(ctx, "DELETE", path+"/"+issued.ID+"?rollback=true", "", nil, nil)
	}
	next := old
	next.Enabled, next.Version = enabled, old.Version+1
	next.BaseURL, next.CAPEM = admin.BaseURL, admin.CAPEM
	var err error
	if next.TokenCipher, err = s.backupControlEncrypt(next, issued.Token); err != nil {
		_ = withdraw()
		return "", fiber.NewError(503, "Verschlüsselung nicht verfügbar.")
	}
	now := time.Now().UTC()
	meta := backupControlSiteMeta{SiteID: old.SiteID, BaseURL: next.BaseURL, Tenant: next.Tenant, TokenID: issued.ID, TokenIssuedAt: &now}
	if err = s.backupControlStore(c, old, next, meta); err != nil {
		if errors.Is(err, errBackupControlChanged) {
			_ = withdraw()
			return "", fiber.NewError(409, "Verbindung wurde gleichzeitig geändert oder der Mandant gehört bereits zu einem anderen Standort. Bitte neu laden.")
		}
		// The commit may have happened: keep both tokens valid.
		return "", fiber.NewError(503, "Verbindung konnte nicht gespeichert werden. Bitte erneut ausführen.")
	}
	if err = s.backupControlIdentityTest(c, next); err != nil {
		if old.Version == 0 {
			s.backupControlRecordTest(c, next, err)
			return "", fiber.NewError(502, "Verbindung gespeichert, Test fehlgeschlagen. Bitte erneut verbinden.")
		}
		back := old
		back.Version = next.Version + 1
		oldMeta.SiteID, oldMeta.BaseURL, oldMeta.Tenant = old.SiteID, old.BaseURL, old.Tenant
		if s.backupControlStore(c, next, back, oldMeta) != nil {
			// The new token stays stored and valid.
			return "", fiber.NewError(502, "Test des neuen Schlüssels fehlgeschlagen; der bisherige konnte nicht zurückgesetzt werden. Beide bleiben vorerst gültig. Bitte erneut ausführen.")
		}
		s.backupControlRecordTest(c, back, err)
		if withdraw() != nil {
			return "", fiber.NewError(502, "Test des neuen Schlüssels fehlgeschlagen; der bisherige ist wieder eingesetzt, läuft aber ohne erneuten Versuch innerhalb von 24 Stunden ab.")
		}
		return "", fiber.NewError(502, "Test des neuen Schlüssels fehlgeschlagen; der bisherige Schlüssel gilt weiter.")
	}
	s.backupControlRecordTest(c, next, nil)
	if s.Logger != nil {
		s.Logger.Info("backup site token issued", "site_id", old.SiteID, "token_id", issued.ID, "user", principal(c).User.Username)
	}
	warning := ""
	for _, p := range previous {
		if !backupControlTokenID.MatchString(p.ID) || p.ID == issued.ID {
			continue
		}
		err = client.call(ctx, "DELETE", path+"/"+p.ID, "", nil, nil)
		var httpError *fiber.Error
		if err != nil && !(errors.As(err, &httpError) && httpError.Code == 404) {
			warning = "Neuer Schlüssel aktiv. Ein alter konnte nicht sofort beendet werden und läuft spätestens in 24 Stunden ab."
		}
	}
	return warning, nil
}

func (s *Server) backupControlManaged(c fiber.Ctx, admin backupControlAdmin, row backupControlConnection) (backupControlSiteMeta, error) {
	meta, err := s.backupControlMeta(c, row.SiteID)
	if err != nil {
		return meta, err
	}
	if !meta.manages(row) {
		return meta, fiber.NewError(409, "Dieser Standort ist manuell verbunden. Er wird nicht automatisch umgestellt, weil sein Mandant sonst wechseln würde.")
	}
	if row.BaseURL != admin.BaseURL {
		return meta, fiber.NewError(409, "Dieser Standort gehört zu einem anderen Controller als dem eingestellten.")
	}
	return meta, nil
}

// backupControlProvision is repeatable: every step finds what an earlier,
// interrupted attempt already did.
func (s *Server) backupControlProvision(c fiber.Ctx) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	admin, client, err := s.backupControlAdminClient(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	row, err := s.backupControlLoad(c, site)
	if err != nil && !errors.Is(err, fiber.ErrNotFound) {
		return err
	}
	var meta backupControlSiteMeta
	fresh := err != nil
	if fresh {
		row = backupControlConnection{SiteID: site, BaseURL: admin.BaseURL, CAPEM: admin.CAPEM}
		if row.Name, err = s.backupControlRescueSiteLabel(c, site); err == nil {
			row.Tenant, err = s.backupControlTenantName(c, admin.Instance, site)
		}
	} else {
		meta, err = s.backupControlManaged(c, admin, row)
	}
	if err != nil {
		return err
	}
	var tenant struct {
		Name    string `json:"name"`
		Created bool   `json:"created"`
	}
	if err = client.call(c.Context(), "POST", "/v1/admin/tenants", "", fiber.Map{"name": row.Tenant}, &tenant); err != nil {
		var httpError *fiber.Error
		if errors.As(err, &httpError) && httpError.Code == 409 {
			return fiber.NewError(409, "Der Mandantenname ist auf dem Controller bereits anderweitig vergeben.")
		}
		return backupControlAdminError(err)
	}
	if tenant.Name != row.Tenant {
		return fiber.ErrBadGateway
	}
	warning := ""
	if !fresh && tenant.Created {
		warning = "Der Mandant fehlte auf dem Controller und wurde leer neu angelegt. Frühere Pläne sind dort nicht mehr vorhanden."
	}
	if err = client.call(c.Context(), "POST", "/v1/admin/tenants/"+row.Tenant+"/enable", "", nil, nil); err != nil {
		return err
	}
	if !fresh && s.backupControlIdentityTest(c, row) == nil {
		if !row.Enabled {
			if row, err = s.backupControlSwitch(c, row, true); err != nil {
				return err
			}
		}
		s.backupControlRecordTest(c, row, nil)
		return s.backupControlSiteAnswer(c, site, warning)
	}
	late, err := s.backupControlReissue(c, admin, client, row, meta, true)
	if err != nil {
		return err
	}
	return s.backupControlSiteAnswer(c, site, strings.TrimSpace(warning+" "+late))
}

func (s *Server) backupControlRotate(c fiber.Ctx) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	row, err := s.backupControlLoad(c, site)
	if err != nil {
		return err
	}
	admin, client, err := s.backupControlAdminClient(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	meta, err := s.backupControlManaged(c, admin, row)
	if err != nil {
		return err
	}
	if !row.Enabled {
		return backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	}
	warning, err := s.backupControlReissue(c, admin, client, row, meta, true)
	if err != nil {
		return err
	}
	return s.backupControlSiteAnswer(c, site, warning)
}

func (s *Server) backupControlSwitch(c fiber.Ctx, row backupControlConnection, enabled bool) (backupControlConnection, error) {
	result := s.attachmentDB(c).Table("qdt_backup_control_connection").Where("site_id=? AND version=?", row.SiteID, row.Version).Updates(map[string]any{"enabled": enabled, "version": row.Version + 1})
	if result.Error != nil {
		return row, fiber.NewError(503, "Verbindung nicht verfügbar.")
	}
	if result.RowsAffected != 1 {
		return row, backupControlProblem(409, "version_conflict", "Verbindung wurde geändert; bitte neu laden.")
	}
	row.Enabled, row.Version = enabled, row.Version+1
	return row, nil
}

// backupControlSetEnabled also locks or opens the tenant of a managed site. The
// local switch works without the controller; access is closed here first.
func (s *Server) backupControlSetEnabled(enabled bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		site, err := s.backupControlSite(c)
		if err != nil {
			return err
		}
		row, err := s.backupControlLoad(c, site)
		if err != nil {
			return err
		}
		meta, err := s.backupControlMeta(c, site)
		if err != nil {
			return err
		}
		remote := func() error {
			admin, client, err := s.backupControlAdminClient(c)
			if err != nil {
				return err
			}
			defer client.client.CloseIdleConnections()
			if admin.BaseURL != row.BaseURL {
				return fiber.NewError(409, "Dieser Standort gehört zu einem anderen Controller als dem eingestellten.")
			}
			action := "/disable"
			if enabled {
				action = "/enable"
			}
			return client.call(c.Context(), "POST", "/v1/admin/tenants/"+row.Tenant+action, "", nil, nil)
		}
		managed := meta.manages(row)
		if managed && enabled {
			if err = remote(); err != nil {
				return err
			}
		}
		if row.Enabled != enabled {
			if row, err = s.backupControlSwitch(c, row, enabled); err != nil {
				return err
			}
		}
		warning := ""
		if managed && !enabled && remote() != nil {
			warning = "Im RMM deaktiviert. Der Controller war nicht erreichbar; dort ist der Mandant noch offen. Bitte erneut deaktivieren."
		}
		if enabled {
			s.backupControlRecordTest(c, row, s.backupControlIdentityTest(c, row))
		}
		return s.backupControlSiteAnswer(c, site, warning)
	}
}
