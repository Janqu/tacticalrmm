package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ServiceDeskConfig struct {
	DocumentPreviewSocket string
	PortalMicrosoft       portalMicrosoftConfig
	PortalURL             string
	Graph                 *servicemail.Graph
	Inboxes               []*servicemail.Graph
	WhatsApp              *servicemail.WhatsApp
	Telegram              *servicemail.Telegram
	TwilioWhatsApp        *servicemail.TwilioWhatsApp
	Settings              *ServiceDeskSettings
}

func LoadServiceDeskConfig() (ServiceDeskConfig, error) {
	directory := os.Getenv("SERVICE_DESK_SETTINGS_DIR")
	if directory != "" {
		store, err := newServiceDeskSettings(directory, ServiceDeskConfig{})
		if err != nil {
			return ServiceDeskConfig{}, err
		}
		doc, config, err := store.current()
		if err != nil {
			return config, err
		}
		if doc.Version > 0 {
			config.Settings = store
			return config, nil
		}
	}
	config, err := loadServiceDeskEnvironment()
	if err != nil {
		return config, err
	}
	config.Settings, err = newServiceDeskSettings(directory, config)
	return config, err
}

func loadServiceDeskEnvironment() (ServiceDeskConfig, error) {
	c := ServiceDeskConfig{PortalURL: strings.TrimRight(os.Getenv("SERVICE_DESK_PORTAL_URL"), "/")}
	if c.PortalURL != "" {
		if !validServicePortalURL(c.PortalURL) {
			return c, errors.New("SERVICE_DESK_PORTAL_URL must be an HTTPS origin")
		}
	}
	mailConfig := servicemail.Config{TenantID: os.Getenv("SERVICE_DESK_M365_TENANT_ID"), ClientID: os.Getenv("SERVICE_DESK_M365_CLIENT_ID"), Mailbox: strings.ToLower(strings.TrimSpace(os.Getenv("SERVICE_DESK_M365_MAILBOX")))}
	if file := os.Getenv("SERVICE_DESK_M365_CLIENT_SECRET_FILE"); file != "" {
		secret, err := os.ReadFile(file)
		if err != nil {
			return c, errors.New("cannot read service-desk Microsoft credential file")
		}
		mailConfig.ClientSecret = strings.TrimSpace(string(secret))
	}
	if err := mailConfig.Validate(); err != nil {
		return c, err
	}
	if mailConfig.Enabled() {
		c.Graph = &servicemail.Graph{Config: mailConfig}
	}
	return c, nil
}

type serviceContact struct {
	AgentID  *int64 `json:"-" gorm:"-"`
	ID       int64  `json:"id" gorm:"primaryKey"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	SiteID   int64  `json:"site_id"`
	ClientID int64  `json:"client_id"`
	Enabled  bool   `json:"enabled"`
	// CustomerAdmin may view and edit floor plans that staff shared with the client,
	// manage the client's portal users and always sees all of its portal tickets.
	CustomerAdmin bool `json:"customer_admin"`
	// DevicePower lets an enabled customer admin reboot, shut down or wake
	// agent devices placed on a shared floor plan. Only QDT staff grant it.
	DevicePower bool `json:"device_power"`
	// TonerReport subscribes the contact to the weekly toner PDF (customer admins only).
	TonerReport bool `json:"toner_report"`
	// Origin is staff, registration, microsoft or invited; nil means unknown.
	Origin      *string    `json:"origin" gorm:"default:null"`
	CreatedAt   *time.Time `json:"created_at" gorm:"->"`
	LastLoginAt *time.Time `json:"last_login_at" gorm:"->"`
	// LockedBy is staff or customer while the contact is disabled.
	LockedBy *string `json:"locked_by" gorm:"->"`
}
type portalToken struct {
	Digest    string `gorm:"primaryKey"`
	ContactID int64
	Purpose   string
	ExpiresAt time.Time
}

const portalCookie = "__Host-qdt_portal_session"

func (s *Server) registerServicePortal(app *fiber.App) {
	base := "/service_desk/portal"
	guard := func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		config, err := s.serviceDeskConfig()
		if err != nil {
			return fiber.NewError(503, "Service-Desk-Einstellungen konnten nicht geladen werden.")
		}
		c.Locals("service_desk_config", config)
		if config.PortalURL == "" {
			return fiber.NewError(503, "Kundenportal ist noch nicht eingerichtet.")
		}
		if c.Method() != fiber.MethodGet && c.Get("X-Portal-Request") != "1" {
			return errForbidden()
		}
		return c.Next()
	}
	deviceRate := limiter.New(limiter.Config{Max: 30, Expiration: time.Minute, KeyGenerator: func(c fiber.Ctx) string {
		actor := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
		return fmt.Sprint(actor.UserID)
	}})
	app.Post("/api/v3/support/session/", func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.Next()
	}, s.authenticateAgentCallback, deviceRate, s.issueServiceDeviceSession)
	app.Use(base, guard)
	rate := limiter.New(limiter.Config{Max: 10, Expiration: 15 * time.Minute, KeyGenerator: loginIP})
	app.Post(base+"/login/", rate, s.portalLogin)
	app.Post(base+"/exchange/", rate, s.portalExchange)
	s.registerPortalRegistration(app, base, rate)
	app.Post(base+"/logout/", s.portalLogout)
	app.Get(base+"/me/", s.portalAuthenticate, s.portalMe)
	app.Get(base+"/articles/", s.portalAuthenticate, s.portalArticleList)
	app.Get(base+"/articles/:pk<regex(^[0-9]+$)>/", s.portalAuthenticate, s.portalArticleDetail)
	app.Get(base+"/tickets/", s.portalAuthenticate, s.portalList)
	writeRate := limiter.New(limiter.Config{Max: 30, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Post(base+"/tickets/", s.portalAuthenticate, writeRate, s.portalCreate)
	app.Post(base+"/tickets/callback/", s.portalAuthenticate, writeRate, s.portalCreateCallback)
	s.registerPortalScreenshots(app, base, writeRate)
	app.Get(base+"/tickets/:pk<regex(^[0-9]+$)>/", s.portalAuthenticate, s.portalDetail)
	app.Post(base+"/tickets/:pk<regex(^[0-9]+$)>/comments/", s.portalAuthenticate, writeRate, s.portalComment)
	s.registerPortalCSAT(app, base, writeRate)
	s.registerPortalFloorplans(app, base, writeRate)
	s.registerPortalDeviceGroups(app, base, writeRate)
	s.registerPortalNotes(app, base, writeRate)
	s.registerPortalCredentials(app, base, writeRate)
	s.registerPortalPrinters(app, base, writeRate)
	s.registerPortalUsers(app, base, writeRate)
	s.registerAvatars(app, base, writeRate)
	passwordPath := base + "/tickets/:pk<regex(^[0-9]+$)>/password-exchange/"
	portalPassword := func(c fiber.Ctx) error { return s.servicePassword(c, true) }
	app.Get(passwordPath, s.portalAuthenticate, portalPassword)
	app.Post(passwordPath+":action/", s.portalAuthenticate, writeRate, portalPassword)
	app.Get("/service_desk/contacts/", s.authenticate, ticketReadPermission, s.serviceContacts)
	app.Post("/service_desk/contacts/", s.authenticate, inventoryWritePermission, s.serviceContactSave)
	// PUT /service_desk/contacts/:pk is portalUserSave (registerPortalUsers): it carries the
	// identity, lock and session checks of the customer user management.
	app.Patch("/service_desk/contacts/:pk<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.serviceContactDetails)
	app.Get("/service_desk/settings/", s.authenticate, serviceDeskAdminPermission, s.serviceDeskSettings)
	app.Put("/service_desk/settings/", s.authenticate, serviceDeskAdminPermission, s.serviceDeskSettings)
}
func normalizedServiceEmail(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 254 || strings.ContainsAny(raw, "\r\n\x00") {
		return "", fiber.NewError(400, "Ungültige E-Mail-Adresse.")
	}
	return raw, nil
}
func newPortalToken(contactID int64, purpose string, lifetime time.Duration) (string, portalToken, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", portalToken{}, err
	}
	raw := hex.EncodeToString(random[:])
	return raw, portalToken{Digest: portalDigest(raw), ContactID: contactID, Purpose: purpose, ExpiresAt: time.Now().UTC().Add(lifetime)}, nil
}
func portalDigest(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}
func portalCredential(raw string) bool {
	decoded, err := hex.DecodeString(raw)
	return err == nil && len(decoded) == 32
}

func (s *Server) portalLogin(c fiber.Ctx) error {
	config := c.Locals("service_desk_config").(ServiceDeskConfig)
	if config.Graph == nil {
		return fiber.NewError(503, "Portal-E-Mail-Versand ist noch nicht eingerichtet.")
	}
	var input struct {
		Email string `json:"email"`
	}
	if len(c.Body()) > 2048 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	email, err := normalizedServiceEmail(input.Email)
	if err != nil {
		return err
	}
	if _, err := s.portalLoginLink(c.Context(), config, "email=?", email); err != nil {
		return err
	}
	return c.Status(202).JSON(fiber.Map{"detail": "Falls Ihre Adresse freigeschaltet ist, erhalten Sie einen Anmeldelink."})
}

// portalLoginLink mails a one-time login link to the enabled contact matching
// where, at most once per minute per contact. It reports whether a link was
// issued; unknown, locked or cooling-down contacts silently get none.
func (s *Server) portalLoginLink(ctx context.Context, config ServiceDeskConfig, where string, arg any) (bool, error) {
	if config.Graph == nil {
		return false, nil
	}
	var raw, email string
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var contact serviceContact
		result := tx.Table("go_service_contact").Clauses(clause.Locking{Strength: "UPDATE"}).Where(where+" AND enabled AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", arg).Take(&contact)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if result.Error != nil {
			return result.Error
		}
		updated := tx.Table("go_service_contact").Where("id=? AND (login_sent_at IS NULL OR login_sent_at < ?)", contact.ID, time.Now().Add(-time.Minute)).Update("login_sent_at", time.Now().UTC())
		if updated.Error != nil || updated.RowsAffected == 0 {
			return updated.Error
		}
		if err := tx.Table("go_service_portal_token").Where("expires_at < ? OR (contact_id=? AND purpose='login')", time.Now(), contact.ID).Delete(&portalToken{}).Error; err != nil {
			return err
		}
		var token portalToken
		var err error
		raw, token, err = newPortalToken(contact.ID, "login", 15*time.Minute)
		if err != nil {
			return err
		}
		email = contact.Email
		return tx.Table("go_service_portal_token").Create(&token).Error
	})
	if err != nil || raw == "" {
		return false, err
	}
	link := config.PortalURL + "/#login=" + raw
	// Keep transport timing from disclosing whether a customer address is registered.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := config.Graph.Notify(ctx, email, "Ihr Zugang zum QDT Kundenportal", "Mit diesem einmaligen Link können Sie sich innerhalb von 15 Minuten anmelden:\n\n"+link+"\n\nFalls Sie die Anmeldung nicht angefordert haben, ignorieren Sie diese Nachricht."); err != nil && s.Logger != nil {
			s.Logger.Warn("Portal login email delivery failed")
		}
	}()
	return true, nil
}

func (s *Server) portalExchange(c fiber.Ctx) error {
	var input struct {
		Token string `json:"token"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || !portalCredential(input.Token) {
		return fiber.NewError(401, "Anmeldelink ist ungültig oder abgelaufen.")
	}
	var raw string
	var session portalToken
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var login portalToken
		if err := tx.Table("go_service_portal_token").Clauses(clause.Locking{Strength: "UPDATE"}).Where("digest=? AND purpose='login' AND expires_at>?", portalDigest(input.Token), time.Now()).Take(&login).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(401, "Anmeldelink ist ungültig oder abgelaufen.")
			}
			return err
		}
		var contact serviceContact
		if err := tx.Table("go_service_contact").Where("id=? AND enabled AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", login.ContactID).Take(&contact).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errForbidden()
			}
			return err
		}
		var err error
		raw, session, err = newPortalToken(contact.ID, "session", 8*time.Hour)
		if err != nil {
			return err
		}
		if err := tx.Table("go_service_portal_token").Where("digest=?", login.Digest).Delete(&portalToken{}).Error; err != nil {
			return err
		}
		return storePortalSession(tx, session)
	})
	if err != nil {
		return err
	}
	setPortalSession(c, raw, session)
	return c.JSON(fiber.Map{"detail": "Angemeldet."})
}
func (s *Server) portalLogout(c fiber.Ctx) error {
	if c.Get("Authorization") != "" {
		identity, err := s.serviceDeviceIdentity(s.DB.WithContext(c.Context()), c, false)
		if err != nil {
			return err
		}
		if err := s.DB.WithContext(c.Context()).Table("go_service_device_session").Where("digest=?", identity.Session.Digest).Delete(&serviceDeviceSession{}).Error; err != nil {
			return err
		}
		return c.SendStatus(204)
	}
	if raw := c.Cookies(portalCookie); portalCredential(raw) {
		if err := s.DB.WithContext(c.Context()).Table("go_service_portal_token").Where("digest=? AND purpose='session'", portalDigest(raw)).Delete(&portalToken{}).Error; err != nil {
			return err
		}
	}
	c.Cookie(&fiber.Cookie{Name: portalCookie, Value: "", Path: "/", Secure: true, HTTPOnly: true, SameSite: "Strict", MaxAge: -1, Expires: time.Unix(1, 0)})
	return c.SendStatus(204)
}
func (s *Server) portalAuthenticate(c fiber.Ctx) error {
	if c.Get("Authorization") != "" {
		return s.authenticateServiceDevice(c)
	}
	raw := c.Cookies(portalCookie)
	if !portalCredential(raw) {
		return fiber.NewError(401, "Bitte melden Sie sich im Kundenportal an.")
	}
	var contact serviceContact
	result := s.DB.WithContext(c.Context()).Table("go_service_contact p").Joins("JOIN go_service_portal_token t ON t.contact_id=p.id").Joins("JOIN clients_site s ON s.id=p.site_id AND s.client_id=p.client_id").Where("t.digest=? AND t.purpose='session' AND t.expires_at>? AND p.enabled", portalDigest(raw), time.Now()).Select("p.*").Take(&contact)
	if errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return fiber.NewError(401, "Bitte melden Sie sich im Kundenportal an.")
	}
	if result.Error != nil {
		return result.Error
	}
	c.Locals("service_contact", contact)
	return c.Next()
}
func portalContact(c fiber.Ctx) serviceContact { return c.Locals("service_contact").(serviceContact) }
func portalVisible(db *gorm.DB, contact serviceContact) *gorm.DB {
	q := db.Table("go_service_record").Where("kind='tickets' AND portal_visible AND portal_client_id=? AND site_id IN (SELECT id FROM clients_site WHERE client_id=?)", contact.ClientID, contact.ClientID)
	if contact.AgentID != nil {
		return q.Where("agent_id=? AND site_id=?", *contact.AgentID, contact.SiteID)
	}
	// Customer admins always see the whole firm; everyone else follows the
	// client's setting, read in SQL so every caller gets the same scope.
	if !contact.CustomerAdmin {
		q = q.Where(`CASE COALESCE((SELECT ticket_visibility FROM go_service_portal_client WHERE client_id=?),'company')
 WHEN 'site' THEN site_id=? WHEN 'own' THEN COALESCE(requester_id=?,false) ELSE true END`, contact.ClientID, contact.SiteID, contact.ID)
	}
	return q
}

// storePortalSession records a new portal session and the contact's login time.
func storePortalSession(tx *gorm.DB, session portalToken) error {
	if err := tx.Table("go_service_portal_token").Create(&session).Error; err != nil {
		return err
	}
	return tx.Table("go_service_contact").Where("id=?", session.ContactID).Update("last_login_at", time.Now().UTC()).Error
}
func (s *Server) portalMe(c fiber.Ctx) error {
	contact := portalContact(c)
	var company struct {
		Name string `json:"name"`
	}
	if err := s.DB.WithContext(c.Context()).Table("clients_client").Where("id=?", contact.ClientID).Take(&company).Error; err != nil {
		return err
	}
	mode := "personal"
	if contact.AgentID != nil {
		mode = "device"
	}
	articles, err := portalArticlesEnabled(s.DB.WithContext(c.Context()), contact.ClientID)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"mode": mode, "email": contact.Email, "name": contact.Name, "company": company.Name, "articles": articles, "can_floorplans": portalCustomerAdmin(contact), "can_manage_users": portalCustomerAdmin(contact), "can_power_devices": portalDevicePower(contact), "can_printers": portalCustomerAdmin(contact)})
}
func (s *Server) portalList(c fiber.Ctx) error {
	page, err := strconv.ParseInt(c.Query("page", "1"), 10, 64)
	if err != nil || page < 1 || page > 100000 {
		return fiber.NewError(400, "Ungültige Seite.")
	}
	search := strings.TrimSpace(c.Query("search"))
	if utf8.RuneCountInString(search) > 200 || strings.ContainsRune(search, 0) {
		return fiber.NewError(400, "Die Suche darf höchstens 200 Zeichen enthalten.")
	}
	q := portalVisible(s.DB.WithContext(c.Context()), portalContact(c))
	if search != "" {
		q = q.Where("strpos(lower(title || chr(10) || body),lower(?))>0", search)
	}
	counts := struct {
		Total   int64 `json:"all"`
		Active  int64 `json:"active"`
		Waiting int64 `json:"waiting"`
		Closed  int64 `json:"closed"`
	}{}
	if err := q.Session(&gorm.Session{}).Select("count(*) AS total,count(*) FILTER(WHERE status<>'closed') AS active,count(*) FILTER(WHERE status='waiting') AS waiting,count(*) FILTER(WHERE status='closed') AS closed").Scan(&counts).Error; err != nil {
		return err
	}
	switch c.Query("status") {
	case "", "all":
	case "active":
		q = q.Where("status<>'closed'")
	case "open", "progress", "waiting", "closed":
		q = q.Where("status=?", c.Query("status"))
	default:
		return fiber.NewError(400, "Ungültiger Ticketstatus.")
	}
	rows := []map[string]any{}
	if err := q.Select("id,title,status,priority,created_at,updated_at").Order("updated_at DESC,id DESC").Offset(int(page-1) * 50).Limit(51).Find(&rows).Error; err != nil {
		return err
	}
	more := len(rows) > 50
	if more {
		rows = rows[:50]
	}
	return c.JSON(fiber.Map{"results": rows, "has_more": more, "counts": counts})
}
func (s *Server) portalLoad(db *gorm.DB, c fiber.Ctx, lock bool) (serviceRecord, error) {
	var record serviceRecord
	id, err := identifier(c)
	if err != nil {
		return record, err
	}
	if lock && portalContact(c).AgentID != nil {
		if _, err := s.serviceDeviceIdentity(db, c, true); err != nil {
			return record, err
		}
	}
	q := portalVisible(db, portalContact(c)).Where("id=?", id)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err = q.Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = fiber.NewError(404, "Ticket nicht gefunden.")
	}
	// Writes to a merged ticket go to its target, if this contact may see it.
	if err == nil && lock && record.MergedIntoID != nil {
		err = portalVisible(db, portalContact(c)).Where("id=?", *record.MergedIntoID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&record).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = fiber.NewError(409, "Dieses Ticket wurde geschlossen. Bitte erstellen Sie bei Bedarf ein neues Ticket.")
		}
	}
	return record, err
}
func (s *Server) portalDetail(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	r, err := s.portalLoad(db, c, false)
	if err != nil {
		return err
	}
	// Explicit projection prevents device IDs, internal ownership and author data leaking.
	record := fiber.Map{"id": r.ID, "title": r.Title, "body": r.Body, "status": r.Status, "priority": r.Priority, "created_at": r.CreatedAt, "updated_at": r.UpdatedAt}
	record["password_exchange_available"] = portalContact(c).AgentID == nil && r.RequesterID != nil && *r.RequesterID == portalContact(c).ID && r.AssigneeID != nil
	if r.MergedIntoID != nil {
		record["merged"] = true
		var visible int64
		if err := portalVisible(db, portalContact(c)).Where("id=?", *r.MergedIntoID).Count(&visible).Error; err != nil {
			return err
		}
		if visible > 0 {
			record["merged_into_id"] = *r.MergedIntoID
		}
	}
	rating, err := serviceRatingFor(db, r.ID)
	if err != nil {
		return err
	}
	enabled, err := serviceCSATEnabled(db)
	if err != nil {
		return err
	}
	record["csat"] = rating
	record["can_rate"] = enabled && rating == nil && r.Status == "closed" && r.MergedIntoID == nil
	comments := []serviceComment{}
	if err := db.Table("go_service_comment").Select("id,record_id,body,author,created_at,public,source,"+commentAuthorUserID).Where("record_id=? AND public", r.ID).Order("id DESC").Limit(200).Find(&comments).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"record": record, "comments": comments})
}
func (s *Server) portalCreate(c fiber.Ctx) error {
	var input struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if len(c.Body()) > 512*1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültiges Ticket.")
	}
	return s.savePortalTicket(c, input.Title, input.Body, "normal", "")
}

var portalCallbackPhone = regexp.MustCompile(`^\+?[0-9][0-9 ()/.-]{5,39}$`)

func (s *Server) portalCreateCallback(c fiber.Ctx) error {
	var input struct {
		Phone string `json:"phone"`
		Body  string `json:"body"`
	}
	if len(c.Body()) > 32768 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültige Rückrufanfrage.")
	}
	phone, body := strings.TrimSpace(input.Phone), strings.TrimSpace(input.Body)
	digits := len(strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone))
	if !portalCallbackPhone.MatchString(phone) || digits < 6 || digits > 20 || body == "" {
		return fiber.NewError(400, "Eine gültige Rückrufnummer und eine Beschreibung sind erforderlich.")
	}
	return s.savePortalTicket(c, "Dringende Rückrufanfrage", "Rückrufnummer: "+phone+"\n\n"+body, "urgent", "Rückruf")
}

func (s *Server) savePortalTicket(c fiber.Ctx, title, body, priority, category string) error {
	contact := portalContact(c)
	now := time.Now().UTC()
	var requesterID *int64
	if contact.AgentID == nil {
		requesterID = &contact.ID
	}
	r := serviceRecord{Kind: "tickets", SiteID: contact.SiteID, AgentID: contact.AgentID, Title: title, Body: body, Status: "open", Priority: priority, Category: category, Version: 1, Author: contact.Email, PortalVisible: true, RequesterID: requesterID, PortalClientID: &contact.ClientID, CreatedAt: now, UpdatedAt: now}
	if err := validateServiceRecord(&r); err != nil {
		return err
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if contact.AgentID != nil {
			if _, err := s.serviceDeviceIdentity(tx, c, true); err != nil {
				return err
			}
		}
		var site struct{ ID int64 }
		if err := tx.Table("clients_site").Where("id=? AND client_id=?", contact.SiteID, contact.ClientID).Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			return err
		}
		if err := tx.Table("go_service_record").Create(&r).Error; err != nil {
			return err
		}
		if err := serviceAutoAssign(tx, r.ID, "portal"); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "add", Message: "Customer portal ticket created", AfterValue: map[string]any{"id": r.ID}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": r.ID})
}
func (s *Server) portalComment(c fiber.Ctx) error {
	var input struct {
		Body string `json:"body"`
	}
	if len(c.Body()) > 50000 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültiger Kommentar.")
	}
	input.Body = strings.TrimSpace(input.Body)
	if err := validateServiceComment(input.Body); err != nil {
		return err
	}
	contact := portalContact(c)
	var comment serviceComment
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := s.portalLoad(tx, c, true)
		if err != nil {
			return err
		}
		comment = serviceComment{Source: "portal", RecordID: r.ID, Body: input.Body, Author: contact.Email, Public: true, CreatedAt: time.Now().UTC()}
		if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
			return err
		}
		status := r.Status
		if status == "closed" {
			status = "open"
		}
		if err := tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"updated_at": comment.CreatedAt, "version": r.Version + 1, "status": status}).Error; err != nil {
			return err
		}
		if err := serviceWatchEvent(tx, r.ID, contact.Email, "Neue Kundennachricht im Portal von "+contact.Email); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "add", Message: "Customer portal reply added", AfterValue: map[string]any{"id": r.ID, "comment_id": comment.ID}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(comment)
}
func (s *Server) serviceContacts(c fiber.Ctx) error {
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.NewError(503, "Service-Desk-Einstellungen konnten nicht geladen werden.")
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	rows := []serviceContactStaff{}
	if err := s.DB.WithContext(c.Context()).Table("go_service_contact").Where("site_id IN (?) AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", sites).Order("email,id").Find(&rows).Error; err != nil {
		return err
	}
	p := principal(c)
	canEdit := !p.User.IsInstallerUser && p.User.AgentID == nil && p.Can("can_manage_sites")
	return c.JSON(fiber.Map{"results": rows, "portal_url": config.PortalURL, "mail_configured": config.Graph != nil, "can_route_mail": p.Can(""), "can_edit_contacts": canEdit})
}
func (s *Server) serviceContactSave(c fiber.Ctx) error {
	var contact serviceContact
	var details serviceContactDetailsInput
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &contact) != nil || json.Unmarshal(c.Body(), &details) != nil {
		return fiber.NewError(400, "Ungültiger Kontakt.")
	}
	detailUpdates, err := details.updates()
	if err != nil {
		return err
	}
	email, err := normalizedServiceEmail(contact.Email)
	if err != nil {
		return err
	}
	contact.Email = email
	if contact.SiteID < 1 || len([]rune(contact.Name)) > 200 || strings.ContainsRune(contact.Name, 0) {
		return fiber.NewError(400, "Name und Standort prüfen.")
	}
	contact.ID = 0
	origin := "staff"
	contact.Origin = &origin
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var site struct{ ID, ClientID int64 }
		if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", contact.SiteID).Select("x.id,x.client_id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Standort nicht gefunden.")
			}
			return err
		}
		contact.ClientID = site.ClientID
		// The unique email constraint prevents ambiguous company routing.
		result := tx.Table("go_service_contact").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "email"}}, DoNothing: true}).Create(&contact)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fiber.NewError(409, "Diese Adresse ist bereits einem Portalzugang zugeordnet.")
		}
		if len(detailUpdates) > 0 {
			if err := tx.Table("go_service_contact").Where("id=?", contact.ID).Updates(detailUpdates).Error; err != nil {
				return err
			}
		}
		after := map[string]any{"contact_id": contact.ID, "site_id": contact.SiteID, "enabled": contact.Enabled, "customer_admin": contact.CustomerAdmin}
		for key, value := range detailUpdates {
			if key == "note" {
				after["note_changed"] = true // the note text stays out of the audit log
			} else {
				after[key] = value
			}
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Customer portal access updated", AfterValue: after})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(contact)
}

func serviceMailSubject(id int64, title string) string {
	return fmt.Sprintf("[QDT #%d] %s", id, strings.NewReplacer("\r", " ", "\n", " ").Replace(title))
}
