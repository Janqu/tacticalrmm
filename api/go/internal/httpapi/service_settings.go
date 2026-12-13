package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/sys/unix"
)

type serviceDeskDocument struct {
	PortalMicrosoft   portalMicrosoftConfig  `json:"portal_microsoft"`
	SecretExpiresAt   *time.Time             `json:"secret_expires_at,omitempty"`
	Version           int64                  `json:"version"`
	PortalURL         string                 `json:"portal_url"`
	MailEnabled       bool                   `json:"mail_enabled"`
	MailProvider      string                 `json:"mail_provider"`
	Mailbox           string                 `json:"mailbox"`
	Inboxes           []string               `json:"inboxes"`
	TenantID          string                 `json:"tenant_id"`
	ClientID          string                 `json:"client_id"`
	ClientSecret      string                 `json:"client_secret,omitempty"`
	OAuthRefreshToken string                 `json:"oauth_refresh_token,omitempty"`
	IMAP              servicemail.IMAPConfig `json:"imap"`
	// Credentials of the additional inboxes in IMAP mode, keyed by address.
	IMAPInboxes map[string]servicemail.IMAPConfig `json:"imap_inboxes,omitempty"`
	// Authserv-id of our receiving server per inbox address (sender verification).
	TrustedAuthServIDs map[string]string `json:"trusted_authserv_ids,omitempty"`
	WhatsApp           whatsappDocument  `json:"whatsapp"`
	Telegram           telegramDocument  `json:"telegram"`
	Twilio             twilioDocument    `json:"twilio_whatsapp"`
}

// Like AndroidSettings, credentials stay in a server-owned 0700 directory.
type ServiceDeskSettings struct {
	path     string
	mu       sync.Mutex
	raw      []byte
	document serviceDeskDocument
	runtime  ServiceDeskConfig
}

func validServicePortalURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 2048 && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.Path == ""
}
func (d *serviceDeskDocument) normalize() error {
	if err := d.PortalMicrosoft.validate(); err != nil {
		return err
	}
	d.PortalURL = strings.TrimRight(strings.TrimSpace(d.PortalURL), "/")
	d.Mailbox = strings.ToLower(strings.TrimSpace(d.Mailbox))
	if len(d.Inboxes) > 19 {
		return fiber.NewError(400, "Höchstens 19 zusätzliche Postfächer sind möglich.")
	}
	seen := map[string]bool{d.Mailbox: true}
	inboxes := []string{}
	for _, raw := range d.Inboxes {
		address, err := normalizedServiceEmail(raw)
		if err != nil {
			return err
		}
		if !seen[address] {
			inboxes = append(inboxes, address)
			seen[address] = true
		}
	}
	d.Inboxes = inboxes
	// Build a new map: d may share it with the live document.
	imapInboxes := map[string]servicemail.IMAPConfig{}
	for _, address := range inboxes {
		if cfg, ok := d.IMAPInboxes[address]; ok {
			imapInboxes[address] = cfg
		}
	}
	d.IMAPInboxes = imapInboxes
	trusted := map[string]string{}
	for address, id := range d.TrustedAuthServIDs {
		address, id = strings.ToLower(strings.TrimSpace(address)), strings.TrimSpace(id)
		if id == "" || !seen[address] {
			continue
		}
		if len(id) > 255 || strings.ContainsAny(id, " ;()\"\t\r\n\x00") {
			return fiber.NewError(400, "Vertrauenswürdige authserv-id für "+address+" prüfen.")
		}
		trusted[address] = id
	}
	d.TrustedAuthServIDs = trusted
	d.TenantID = strings.TrimSpace(d.TenantID)
	d.ClientID = strings.TrimSpace(d.ClientID)
	if d.MailProvider == "" {
		d.MailProvider = "microsoft"
	}
	if d.MailProvider == "microsoft_oauth" && d.TenantID == "" && strings.Contains(d.Mailbox, "@") {
		d.TenantID = d.Mailbox[strings.LastIndex(d.Mailbox, "@")+1:]
	}
	if d.MailProvider != "microsoft" && d.MailProvider != "microsoft_oauth" && d.MailProvider != "imap" {
		return fiber.NewError(400, "Mailanbieter prüfen.")
	}
	if err := d.WhatsApp.validate(); err != nil {
		return err
	}
	if err := d.validateProviders(); err != nil {
		return err
	}
	if !validServicePortalURL(d.PortalURL) || len(d.TenantID) > 200 || len(d.ClientID) > 200 || len(d.ClientSecret) > 4096 || strings.ContainsAny(d.TenantID+d.ClientID+d.ClientSecret, "\x00\r\n") {
		return fiber.NewError(400, "Portaladresse und Microsoft-Zugang prüfen. Die Portaladresse muss eine HTTPS-Adresse ohne Pfad sein.")
	}
	if d.Mailbox != "" {
		if _, err := normalizedServiceEmail(d.Mailbox); err != nil {
			return err
		}
	}
	if d.MailEnabled {
		if d.Mailbox == "" {
			return fiber.NewError(400, "Zum Aktivieren ist ein Supportpostfach erforderlich.")
		}
		if d.MailProvider == "imap" {
			for _, address := range d.Inboxes {
				if cfg, ok := d.IMAPInboxes[address]; !ok || cfg.Validate() != nil {
					return fiber.NewError(400, "IMAP-Zugang für "+address+" prüfen.")
				}
			}
			return d.IMAP.Validate()
		}
		if d.MailProvider == "microsoft_oauth" && d.OAuthRefreshToken == "" {
			return fiber.NewError(400, "Microsoft 365 zuerst im Browser verbinden.")
		}
		return d.mailConfig().Validate()
	}
	return nil
}
func (d serviceDeskDocument) mailConfig() servicemail.Config {
	cfg := servicemail.Config{TenantID: d.TenantID, ClientID: d.ClientID, ClientSecret: d.ClientSecret, Mailbox: d.Mailbox}
	if d.MailProvider == "microsoft_oauth" {
		cfg.RefreshToken = d.OAuthRefreshToken
	}
	return cfg
}
func (d serviceDeskDocument) config() ServiceDeskConfig {
	c := ServiceDeskConfig{PortalURL: d.PortalURL, PortalMicrosoft: d.PortalMicrosoft}
	if d.WhatsApp.Enabled {
		c.WhatsApp = d.WhatsApp.client()
	}
	if d.Telegram.Enabled {
		c.Telegram = d.Telegram.client()
	}
	if d.Twilio.Enabled {
		c.TwilioWhatsApp = d.Twilio.client()
	}
	if d.MailEnabled {
		c.Graph = &servicemail.Graph{Config: d.mailConfig(), TrustedAuthServID: d.TrustedAuthServIDs[d.Mailbox]}
		if d.MailProvider == "imap" {
			c.Graph.IMAP = &d.IMAP
			for _, address := range d.Inboxes {
				cfg := d.mailConfig()
				cfg.Mailbox = address
				imapCfg := d.IMAPInboxes[address]
				c.Inboxes = append(c.Inboxes, &servicemail.Graph{Config: cfg, IMAP: &imapCfg, TrustedAuthServID: d.TrustedAuthServIDs[address]})
			}
			return c
		}
		for _, address := range d.Inboxes {
			cfg := d.mailConfig()
			cfg.Mailbox = address
			c.Inboxes = append(c.Inboxes, &servicemail.Graph{Config: cfg, TrustedAuthServID: d.TrustedAuthServIDs[address]})
		}
	}
	return c
}

func newServiceDeskSettings(directory string, fallback ServiceDeskConfig) (*ServiceDeskSettings, error) {
	if directory == "" {
		return nil, nil
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("invalid service-desk settings directory")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("unsafe service-desk settings directory")
	}
	s := &ServiceDeskSettings{path: filepath.Join(directory, "service-desk.json"), runtime: fallback, document: serviceDeskDocument{PortalURL: fallback.PortalURL, PortalMicrosoft: fallback.PortalMicrosoft}}
	if fallback.Graph != nil {
		g := fallback.Graph.Config
		s.document.MailEnabled = true
		s.document.Mailbox = g.Mailbox
		s.document.TenantID = g.TenantID
		s.document.ClientID = g.ClientID
		s.document.ClientSecret = g.ClientSecret
		if fallback.Graph.IMAP != nil {
			s.document.MailProvider = "imap"
			s.document.IMAP = *fallback.Graph.IMAP
		}
	}
	_, _, err = s.current()
	return s, err
}
func (s *ServiceDeskSettings) load() error {
	info, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) && s.raw == nil {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 16384 {
		return errors.New("unsafe service-desk settings file")
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	if bytes.Equal(raw, s.raw) {
		return nil
	}
	var doc serviceDeskDocument
	if json.Unmarshal(raw, &doc) != nil || doc.Version < 1 {
		return errors.New("invalid service-desk settings file")
	}
	if err := doc.normalize(); err != nil {
		return errors.New("invalid service-desk settings")
	}
	s.raw, s.document, s.runtime = raw, doc, doc.config()
	s.attachOAuthTokenSaver()
	return nil
}
func (s *ServiceDeskSettings) attachOAuthTokenSaver() {
	if s.runtime.Graph != nil && s.document.MailProvider == "microsoft_oauth" {
		s.runtime.Graph.SaveRefreshToken = s.rotateOAuthToken
	}
}
func (s *ServiceDeskSettings) current() (serviceDeskDocument, ServiceDeskConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.load()
	return s.document, s.runtime, err
}
func (s *Server) serviceDeskConfig() (ServiceDeskConfig, error) {
	if s.ServiceDesk.Settings == nil {
		return s.ServiceDesk, nil
	}
	_, config, err := s.ServiceDesk.Settings.current()
	return config, err
}

type serviceDeskSettingsInput struct {
	PortalMicrosoft *portalMicrosoftSettingsInput `json:"portal_microsoft"`
	SecretExpiresAt *time.Time                    `json:"secret_expires_at"`
	PortalURL       string                        `json:"portal_url"`
	MailEnabled     bool                          `json:"mail_enabled"`
	MailProvider    string                        `json:"mail_provider"`
	Mailbox         string                        `json:"mailbox"`
	Inboxes         []string                      `json:"inboxes"`
	TenantID        string                        `json:"tenant_id"`
	ClientID        string                        `json:"client_id"`
	ClientSecret    string                        `json:"client_secret"`
	IMAP            *serviceIMAPInput             `json:"imap"`
	IMAPInboxes     []serviceIMAPInboxInput       `json:"imap_inboxes"`
	// nil keeps the stored map; an empty map clears it.
	TrustedAuthServIDs map[string]string       `json:"trusted_authserv_ids"`
	ClearSecret        bool                    `json:"clear_secret"`
	ExpectedVersion    int64                   `json:"expected_version"`
	WhatsApp           *whatsappSettingsInput  `json:"whatsapp"`
	Provider           *messengerSettingsInput `json:"provider_settings"`
}

type serviceIMAPInput struct {
	Host, Username, Password string
	Port                     int
	Folders                  []string `json:"folders"`
	SMTPHost                 string   `json:"smtp_host"`
	SMTPPort                 int      `json:"smtp_port"`
	SMTPUsername             string   `json:"smtp_username"`
	SMTPPassword             string   `json:"smtp_password"`
	ClearPasswords           bool     `json:"clear_passwords"`
}

type serviceIMAPInboxInput struct {
	Mailbox string `json:"mailbox"`
	serviceIMAPInput
}

// apply keeps stored passwords unless new ones are given or clearing is requested.
// A stored password only stays with the server and account it was entered for:
// changing host, port or username without a new password clears it, so the
// credential cannot be redirected to another server.
func (in serviceIMAPInput) apply(c servicemail.IMAPConfig) servicemail.IMAPConfig {
	old := c
	c.Host, c.Port, c.Username = strings.TrimSpace(in.Host), in.Port, strings.TrimSpace(in.Username)
	c.Folders = in.Folders
	c.SMTPHost, c.SMTPPort, c.SMTPUsername = strings.TrimSpace(in.SMTPHost), in.SMTPPort, strings.TrimSpace(in.SMTPUsername)
	if in.ClearPasswords || !strings.EqualFold(c.Host, old.Host) || c.Port != old.Port || c.Username != old.Username {
		c.Password = ""
	}
	if in.ClearPasswords || !strings.EqualFold(c.SMTPHost, old.SMTPHost) || c.SMTPPort != old.SMTPPort || c.SMTPUsername != old.SMTPUsername {
		c.SMTPPassword = ""
	}
	if in.Password != "" {
		c.Password = in.Password
	}
	if in.SMTPPassword != "" {
		c.SMTPPassword = in.SMTPPassword
	}
	return c
}

func imapSettingsView(c servicemail.IMAPConfig) fiber.Map {
	return fiber.Map{"host": c.Host, "port": c.Port, "username": c.Username, "folders": c.Folders, "password_configured": c.Password != "", "smtp_host": c.SMTPHost, "smtp_port": c.SMTPPort, "smtp_username": c.SMTPUsername, "smtp_password_configured": c.SMTPPassword != ""}
}

func (s *ServiceDeskSettings) save(input serviceDeskSettingsInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fd, err := unix.Open(filepath.Join(filepath.Dir(s.path), ".settings.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fiber.NewError(409, "Einstellungen werden gerade geändert. Bitte erneut versuchen.")
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	if err := s.load(); err != nil {
		return err
	}
	if input.ExpectedVersion != s.document.Version {
		return fiber.NewError(409, "Die Einstellungen wurden geändert. Bitte neu laden; Ihre Eingaben bleiben erhalten.")
	}
	next := serviceDeskDocument{Version: s.document.Version + 1, PortalURL: input.PortalURL, MailEnabled: input.MailEnabled, MailProvider: input.MailProvider, Mailbox: input.Mailbox, TenantID: input.TenantID, ClientID: input.ClientID, ClientSecret: s.document.ClientSecret, IMAP: s.document.IMAP, IMAPInboxes: s.document.IMAPInboxes, TrustedAuthServIDs: s.document.TrustedAuthServIDs}
	if input.TrustedAuthServIDs != nil {
		next.TrustedAuthServIDs = input.TrustedAuthServIDs
	}
	if next.MailProvider == "" {
		next.MailProvider = s.document.MailProvider
	}
	if input.IMAP != nil {
		next.IMAP = input.IMAP.apply(next.IMAP)
	}
	if input.IMAPInboxes != nil {
		next.IMAPInboxes = map[string]servicemail.IMAPConfig{}
		for _, in := range input.IMAPInboxes {
			address, err := normalizedServiceEmail(in.Mailbox)
			if err != nil {
				return err
			}
			next.IMAPInboxes[address] = in.apply(s.document.IMAPInboxes[address])
		}
	}
	next.SecretExpiresAt = s.document.SecretExpiresAt
	next.PortalMicrosoft = s.document.PortalMicrosoft
	if input.PortalMicrosoft != nil {
		p := input.PortalMicrosoft
		next.PortalMicrosoft.Enabled = p.Enabled
		next.PortalMicrosoft.ClientID = strings.ToLower(strings.TrimSpace(p.ClientID))
		if p.ClearSecret {
			next.PortalMicrosoft.ClientSecret = ""
		}
		if p.ClientSecret != "" {
			next.PortalMicrosoft.ClientSecret = p.ClientSecret
		}
		if err := next.PortalMicrosoft.validate(); err != nil {
			return fiber.NewError(400, "Microsoft-Portal-App-ID und Secret prüfen.")
		}
	}
	next.WhatsApp = s.document.WhatsApp
	next.Telegram, next.Twilio = s.document.Telegram, s.document.Twilio
	if input.Provider != nil {
		if err := next.applyProvider(*input.Provider); err != nil {
			return err
		}
	}
	if input.WhatsApp != nil {
		w := input.WhatsApp
		next.WhatsApp.BusinessID = strings.TrimSpace(w.BusinessID)
		next.WhatsApp.Enabled, next.WhatsApp.PhoneID, next.WhatsApp.APIVersion = w.Enabled, strings.TrimSpace(w.PhoneID), strings.TrimSpace(w.APIVersion)
		if w.ClearSecrets {
			next.WhatsApp.Token, next.WhatsApp.AppSecret, next.WhatsApp.VerifyToken = "", "", ""
		}
		if w.Token != "" {
			next.WhatsApp.Token = w.Token
		}
		if w.AppSecret != "" {
			next.WhatsApp.AppSecret = w.AppSecret
		}
		if w.VerifyToken != "" {
			next.WhatsApp.VerifyToken = w.VerifyToken
		}
	}
	next.Inboxes = input.Inboxes
	if next.Inboxes == nil {
		next.Inboxes = s.document.Inboxes
	}
	if input.ClearSecret {
		next.ClientSecret = ""
		next.SecretExpiresAt = nil
	}
	if input.ClientSecret != "" {
		next.ClientSecret = input.ClientSecret
		next.SecretExpiresAt = input.SecretExpiresAt
	}
	if next.MailProvider == "microsoft_oauth" && s.document.MailProvider == "microsoft_oauth" && next.Mailbox == s.document.Mailbox && next.TenantID == s.document.TenantID && next.ClientID == s.document.ClientID && next.ClientSecret == s.document.ClientSecret {
		next.OAuthRefreshToken = s.document.OAuthRefreshToken
	}
	if err := next.normalize(); err != nil {
		return fiber.NewError(400, "Die Einstellungen sind unvollständig oder ungültig. Die Zugangsdaten des zu aktivierenden Servicekanals prüfen.")
	}
	return s.write(next)
}

func (s *ServiceDeskSettings) write(next serviceDeskDocument) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if len(raw) > 16384 {
		return fiber.NewError(400, "Die Einstellungen überschreiten die zulässige Größe.")
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".service-desk-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	s.raw, s.document, s.runtime = raw, next, next.config()
	s.attachOAuthTokenSaver()
	return nil
}

func (s *ServiceDeskSettings) rotateOAuthToken(previous, next string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fd, err := unix.Open(filepath.Join(filepath.Dir(s.path), ".settings.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err = unix.Flock(fd, unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	if err = s.load(); err != nil {
		return err
	}
	if s.document.MailProvider != "microsoft_oauth" || s.document.OAuthRefreshToken != previous || next == "" {
		return errors.New("Microsoft connection changed during token renewal")
	}
	doc := s.document
	doc.OAuthRefreshToken = next
	return s.write(doc)
}

func (s *ServiceDeskSettings) connectOAuth(expectedVersion int64, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fd, err := unix.Open(filepath.Join(filepath.Dir(s.path), ".settings.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err = unix.Flock(fd, unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(fd, unix.LOCK_UN)
	if err = s.load(); err != nil {
		return err
	}
	if s.document.Version != expectedVersion || s.document.MailProvider != "microsoft_oauth" || token == "" {
		return errors.New("Microsoft settings changed during sign-in")
	}
	doc := s.document
	doc.Version++
	doc.OAuthRefreshToken = token
	doc.MailEnabled = true
	if err = doc.normalize(); err != nil {
		return err
	}
	return s.write(doc)
}

func serviceDeskAdminPermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || !p.Can("") {
		return errForbidden()
	}
	return c.Next()
}
func (s *Server) serviceDeskSettings(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	store := s.ServiceDesk.Settings
	if c.Method() == fiber.MethodPut {
		if store == nil {
			return fiber.NewError(503, "Die Einstellungsverwaltung benötigt einmalig SERVICE_DESK_SETTINGS_DIR auf dem Server.")
		}
		var input serviceDeskSettingsInput
		if len(c.Body()) > 16384 || json.Unmarshal(c.Body(), &input) != nil {
			return fiber.NewError(400, "Ungültige Einstellungen.")
		}
		if err := store.save(input); err != nil {
			return err
		}
		if s.Logger != nil {
			s.Logger.Info("Service-desk settings updated", "actor", principal(c).User.Username)
		}
	}
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.NewError(503, "Service-Desk-Einstellungen konnten nicht geladen werden.")
	}
	doc := serviceDeskDocument{PortalURL: config.PortalURL, PortalMicrosoft: config.PortalMicrosoft}
	if store != nil {
		doc, _, err = store.current()
		if err != nil {
			return fiber.NewError(503, "Service-Desk-Einstellungen konnten nicht geladen werden.")
		}
	} else if config.Graph != nil {
		g := config.Graph.Config
		doc.MailEnabled = true
		doc.Mailbox = g.Mailbox
		doc.TenantID = g.TenantID
		doc.ClientID = g.ClientID
		doc.ClientSecret = g.ClientSecret
	}
	imapInboxes := []fiber.Map{}
	for _, address := range doc.Inboxes {
		if cfg, ok := doc.IMAPInboxes[address]; ok {
			view := imapSettingsView(cfg)
			view["mailbox"] = address
			imapInboxes = append(imapInboxes, view)
		}
	}
	return c.JSON(fiber.Map{"version": doc.Version, "portal_url": doc.PortalURL, "mail_enabled": doc.MailEnabled, "mail_provider": doc.MailProvider, "mailbox": doc.Mailbox, "inboxes": doc.Inboxes, "tenant_id": doc.TenantID, "client_id": doc.ClientID, "secret_configured": doc.ClientSecret != "", "oauth_connected": doc.OAuthRefreshToken != "", "oauth_callback_url": strings.TrimRight(os.Getenv("AGENT_API_URL"), "/") + serviceMicrosoftOAuthCallback, "secret_expires_at": doc.SecretExpiresAt, "imap": imapSettingsView(doc.IMAP), "imap_inboxes": imapInboxes, "trusted_authserv_ids": doc.TrustedAuthServIDs, "can_configure": store != nil, "portal_microsoft": fiber.Map{"enabled": doc.PortalMicrosoft.Enabled, "client_id": doc.PortalMicrosoft.ClientID, "secret_configured": doc.PortalMicrosoft.ClientSecret != "", "callback_url": doc.PortalURL + portalMicrosoftCallback}})
}
