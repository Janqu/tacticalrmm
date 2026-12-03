package httpapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fernet/fernet-go"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type backupControlConnection struct {
	CanEditConnection bool   `json:"can_edit_connection" gorm:"-"`
	CanManage         bool   `json:"can_manage" gorm:"-"`
	CanRestore        bool   `json:"can_restore" gorm:"-"`
	SiteID            int64  `json:"site_id"`
	Name              string `json:"name"`
	BaseURL           string `json:"base_url"`
	Tenant            string `json:"tenant"`
	Enabled           bool   `json:"enabled"`
	TokenCipher       string `json:"-"`
	CAPEM             string `json:"-" gorm:"column:ca_pem"`
	Version           int64  `json:"version"`
	TokenSet          bool   `json:"token_set" gorm:"-"`
	CASet             bool   `json:"ca_set" gorm:"-"`
}

func (s *Server) registerBackupControl(app *fiber.App) {
	app.Post("/qdt_backup/control/agent/claim/", s.authenticateAgentCallback, s.backupControlAgentCallback)
	for _, action := range []string{"renew", "finish", "data-token", "local-commit"} {
		app.Post("/qdt_backup/control/agent/runs/:run_id/"+action+"/", s.authenticateAgentCallback, s.backupControlAgentCallback)
	}
	base := "/qdt_backup/control/sites/:site_id/"
	s.registerBackupControlRescue(app, base)
	s.registerBackupControlHealth(app, base)
	s.registerBackupControlPlans(app)
	s.registerBackupControlAdmin(app, base)
	s.registerBackupControlKeys(app, base)
	s.registerBackupControlBrowse(app, base)
	s.registerBackupControlHooks(app, base)
	s.registerBackupControlDatabase(app, base)
	s.registerBackupControlAD(app, base)
	s.registerBackupNotify(app)
	app.Get("/qdt_backup/control/settings/", s.authenticate, backupControlReadPermission, s.backupSettingsGet)
	app.Put("/qdt_backup/control/settings/", s.authenticate, s.auditBackupControl("settings"), s.backupSettingsPut)
	app.Post(base+"runs/:run_id/recovery/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("recovery"), s.backupControlRecovery)
	app.Post(base+"runs/:run_id/recovery-key/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("recovery-key"), s.backupControlRecoveryKey)
	app.Post(base+"agents/:agent_id/image-config/", s.authenticate, require("can_manage_sites"), s.auditBackupControl("image-config"), s.backupControlImageConfig)
	app.Post(base+"agents/:agent_id/configure/", s.authenticate, require("can_manage_sites"), s.auditBackupControl("configure-agent"), s.backupControlConfigureAgent)
	app.Post(base+"profiles/:profile_id/key/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("profile-key"), s.backupControlProfileKey)
	app.Get("/qdt_backup/control/connections/", s.authenticate, backupControlReadPermission, s.backupControlConnections)
	app.Get(base+"connection/", s.authenticate, backupControlReadPermission, s.backupControlConnectionGet)
	app.Put(base+"connection/", s.authenticate, require("can_edit_core_settings"), s.auditBackupControl("connection"), s.backupControlConnectionPut)
	app.Post(base+"connection/test/", s.authenticate, require("can_edit_core_settings"), s.backupControlTest)
	for _, suffix := range []string{"profiles/", "runs/", "nodes/", "profiles/:profile_id/schedule/", "profiles/:profile_id/local-plan/"} {
		app.Get(base+suffix, s.authenticate, backupControlReadPermission, s.backupControlOperation)
	}
	for _, suffix := range []string{"profiles/", "profiles/:profile_id/runs/", "runs/:run_id/cancel/"} {
		app.Post(base+suffix, s.authenticate, require("can_manage_sites"), s.auditBackupControl(suffix), s.backupControlOperation)
	}
	for _, suffix := range []string{"profiles/:profile_id/", "profiles/:profile_id/schedule/", "profiles/:profile_id/local-plan/"} {
		app.Put(base+suffix, s.authenticate, require("can_manage_sites"), s.auditBackupControl(suffix), s.backupControlOperation)
	}
}

func (s *Server) backupControlSite(c fiber.Ctx) (int64, error) {
	attachmentHeaders(c)
	id, err := strconv.ParseInt(c.Params("site_id"), 10, 64)
	if err != nil || id < 1 {
		return 0, fiber.ErrNotFound
	}
	var n int64
	err = clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Where("x.id=?", id).Count(&n).Error
	if err != nil {
		return 0, fiber.NewError(503, "Standortprüfung nicht verfügbar.")
	}
	if n != 1 {
		return 0, fiber.ErrNotFound
	}
	return id, nil
}

func (s *Server) backupControlConnections(c fiber.Ctx) error {
	attachmentHeaders(c)
	rows := []backupControlConnection{}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	if err := s.attachmentDB(c).Table("qdt_backup_control_connection").Where("site_id IN (?)", sites).Find(&rows).Error; err != nil {
		return fiber.NewError(503, "Verbindungen nicht verfügbar.")
	}
	for i := range rows {
		rows[i].CanEditConnection = principal(c).Can("can_edit_core_settings")
		rows[i].CanManage = principal(c).Can("can_manage_sites")
		rows[i].CanRestore = principal(c).Can("can_restore_backups")
		rows[i].TokenSet = rows[i].TokenCipher != ""
		rows[i].CASet = rows[i].CAPEM != ""
	}
	return c.JSON(rows)
}

func (s *Server) backupControlLoad(c fiber.Ctx, id int64) (backupControlConnection, error) {
	var row backupControlConnection
	err := s.attachmentDB(c).Table("qdt_backup_control_connection").Where("site_id=?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, fiber.ErrNotFound
	}
	if err != nil {
		return row, fiber.NewError(503, "Verbindung nicht verfügbar.")
	}
	row.CanEditConnection = principal(c).Can("can_edit_core_settings")
	row.CanManage = principal(c).Can("can_manage_sites")
	row.CanRestore = principal(c).Can("can_restore_backups")
	row.TokenSet = row.TokenCipher != ""
	row.CASet = row.CAPEM != ""
	return row, nil
}

func (s *Server) backupControlConnectionGet(c fiber.Ctx) error {
	id, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	row, err := s.backupControlLoad(c, id)
	if errors.Is(err, fiber.ErrNotFound) {
		row = backupControlConnection{SiteID: id, CanEditConnection: principal(c).Can("can_edit_core_settings"), CanManage: principal(c).Can("can_manage_sites"), CanRestore: principal(c).Can("can_restore_backups")}
		err = nil
	}
	if err != nil {
		return err
	}
	if !principal(c).Can("can_edit_core_settings") {
		return c.JSON(row)
	}
	return c.JSON(struct {
		backupControlConnection
		CAPEM string `json:"ca_pem"`
	}{row, row.CAPEM})
}

var backupControlTenant = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func backupControlOrigin(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", fiber.NewError(400, "HTTPS-Adresse ohne Pfad, Zugangsdaten oder Parameter erforderlich.")
	}
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "443" {
		u.Host = u.Hostname()
		if strings.Contains(u.Host, ":") {
			u.Host = "[" + u.Host + "]"
		}
	}
	u.Path = ""
	if len(u.String()) > 255 {
		return "", fiber.NewError(400, "Die Adresse darf höchstens 255 Zeichen lang sein.")
	}
	return u.String(), nil
}

func backupControlTLS(pem string) (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if pem != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if len(pem) > 65536 || !pool.AppendCertsFromPEM([]byte(pem)) {
			return nil, fiber.NewError(400, "Ungültiges CA-Zertifikat.")
		}
		config.RootCAs = pool
	}
	return config, nil
}

type backupControlSecret struct {
	SiteID                 int64
	BaseURL, Tenant, Token string
}

func (s *Server) backupControlKey() (*fernet.Key, error) {
	file := s.BackupControlKeyFile
	if file == "" {
		file = s.InventoryAttachmentKeyFile
	}
	return inventoryAttachmentKey(file)
}
func (s *Server) backupControlEncrypt(row backupControlConnection, token string) (string, error) {
	key, err := s.backupControlKey()
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(backupControlSecret{row.SiteID, row.BaseURL, row.Tenant, token})
	cipher, err := fernet.EncryptAndSign(raw, key)
	return string(cipher), err
}
func (s *Server) backupControlDecrypt(row backupControlConnection) (string, error) {
	key, err := s.backupControlKey()
	if err != nil {
		return "", err
	}
	raw := fernet.VerifyAndDecrypt([]byte(row.TokenCipher), 0, []*fernet.Key{key})
	var secret backupControlSecret
	if json.Unmarshal(raw, &secret) != nil || secret.SiteID != row.SiteID || secret.BaseURL != row.BaseURL || secret.Tenant != row.Tenant || secret.Token == "" {
		return "", fiber.NewError(503, "Verbindungsschlüssel nicht verfügbar.")
	}
	return secret.Token, nil
}
func backupControlDecode(c fiber.Ctx, v any) error {
	if len(c.Body()) > 131072 {
		return fiber.ErrRequestEntityTooLarge
	}
	d := json.NewDecoder(bytes.NewReader(c.Body()))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return fiber.ErrBadRequest
	}
	if d.Decode(new(any)) != io.EOF {
		return fiber.ErrBadRequest
	}
	return nil
}
func (s *Server) backupControlConnectionPut(c fiber.Ctx) error {
	id, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	var input struct {
		Name    string `json:"name"`
		BaseURL string `json:"base_url"`
		Tenant  string `json:"tenant"`
		Enabled bool   `json:"enabled"`
		Token   string `json:"token"`
		CAPEM   string `json:"ca_pem"`
		Version int64  `json:"version"`
	}
	if err = backupControlDecode(c, &input); err != nil {
		return err
	}
	origin, err := backupControlOrigin(input.BaseURL)
	if err != nil {
		return err
	}
	if strings.TrimSpace(input.Name) == "" || len(input.Name) > 200 || !backupControlTenant.MatchString(input.Tenant) || input.Version < 0 || len(input.Token) > 4096 || strings.ContainsAny(input.Token, "\r\n\x00") {
		return fiber.ErrBadRequest
	}
	if _, err = backupControlTLS(input.CAPEM); err != nil {
		return err
	}
	row := backupControlConnection{SiteID: id, Name: strings.TrimSpace(input.Name), BaseURL: origin, Tenant: input.Tenant, Enabled: input.Enabled, CAPEM: input.CAPEM, Version: input.Version + 1}
	old, loadErr := s.backupControlLoad(c, id)
	if loadErr != nil && !errors.Is(loadErr, fiber.ErrNotFound) {
		return loadErr
	}
	if loadErr == nil && old.Version != input.Version || loadErr != nil && input.Version != 0 {
		return backupControlProblem(409, "version_conflict", "Verbindung wurde geändert; bitte neu laden.")
	}
	if input.Token == "" {
		if loadErr != nil || old.BaseURL != origin || old.Tenant != input.Tenant {
			return fiber.NewError(400, "Für diese Verbindung ist ein neuer API-Schlüssel erforderlich.")
		}
		input.Token, err = s.backupControlDecrypt(old)
		if err != nil {
			return err
		}
	}
	row.TokenCipher, err = s.backupControlEncrypt(row, input.Token)
	if err != nil {
		return fiber.NewError(503, "Verschlüsselung nicht verfügbar.")
	}
	db := s.attachmentDB(c).Table("qdt_backup_control_connection")
	var result *gorm.DB
	if input.Version == 0 {
		result = db.Create(&row)
	} else {
		result = db.Where("site_id=? AND version=?", id, input.Version).Select("name", "base_url", "tenant", "enabled", "token_cipher", "ca_pem", "version").Updates(&row)
	}
	if result.Error != nil || result.RowsAffected != 1 {
		return backupControlProblem(409, "name_taken", "Verbindung geändert oder Mandant bereits einem Standort zugeordnet.")
	}
	row.CanEditConnection = principal(c).Can("can_edit_core_settings")
	row.CanManage = principal(c).Can("can_manage_sites")
	row.CanRestore = principal(c).Can("can_restore_backups")
	row.TokenSet = true
	row.CASet = row.CAPEM != ""
	return c.JSON(row)
}

type backupControlClient struct {
	client                *http.Client
	origin, token, tenant string
	actor                 string // who asks, for the controller's log
}

func (s *Server) backupControlClientFor(row backupControlConnection) (*backupControlClient, error) {
	origin, err := backupControlOrigin(row.BaseURL)
	if err != nil {
		return nil, fiber.NewError(503, "Ungültige gespeicherte Verbindung.")
	}
	token, err := s.backupControlDecrypt(row)
	if err != nil {
		return nil, err
	}
	config, err := backupControlTLS(row.CAPEM)
	if err != nil {
		return nil, err
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = config
	tr.Proxy = nil
	return &backupControlClient{client: &http.Client{Timeout: 5 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, origin: origin, token: token, tenant: row.Tenant}, nil
}
func (b *backupControlClient) call(ctx context.Context, method, path, key string, input, output any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return fiber.ErrBadRequest
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.origin+path, body)
	if err != nil {
		return fiber.ErrBadGateway
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	if b.actor != "" && strings.IndexFunc(b.actor, unicode.IsControl) < 0 {
		req.Header.Set("X-QDT-Actor", b.actor) // unknown to older controllers
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := b.client.Do(req)
	if err != nil {
		return backupControlProblem(502, "unavailable", "Backup-Control nicht erreichbar oder TLS-Prüfung fehlgeschlagen.")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return backupControlAnswer(res)
	}
	if res.StatusCode == 204 && strings.HasSuffix(path, "/claim") {
		return errBackupControlNoWork
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1048577))
	if err != nil || len(raw) > 1048576 {
		return fiber.ErrBadGateway
	}
	if output != nil && json.Unmarshal(raw, output) != nil {
		return fiber.ErrBadGateway
	}
	return nil
}
func (b *backupControlClient) identity(ctx context.Context) error {
	var identity struct {
		Tenant string `json:"tenant"`
		Role   string `json:"role"`
	}
	if err := b.call(ctx, "GET", "/v1/identity", "", nil, &identity); err != nil {
		return err
	}
	if identity.Tenant != b.tenant || identity.Role != "operator" {
		return backupControlProblem(502, "token_rejected", "API-Schlüssel passt nicht zum konfigurierten Mandanten oder besitzt keine Operator-Rolle.")
	}
	return nil
}
func (s *Server) backupControlTest(c fiber.Ctx) error {
	id, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	row, err := s.backupControlLoad(c, id)
	if err != nil {
		return err
	}
	err = s.backupControlIdentityTest(c, row)
	s.backupControlRecordTest(c, row, err)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"ok": true, "tenant": row.Tenant, "role": "operator"})
}

func backupControlReadPermission(c fiber.Ctx) error {
	p := principal(c)
	if !p.Can("can_list_sites") && !p.Can("can_manage_sites") && !p.Can("can_edit_core_settings") {
		return fiber.ErrForbidden
	}
	return c.Next()
}

// BackupControlKeyReady reports whether stored credentials can be read here.
func (s *Server) BackupControlKeyReady() error {
	_, err := s.backupControlKey()
	return err
}
