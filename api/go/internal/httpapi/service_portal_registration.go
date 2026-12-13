package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/net/idna"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type portalDomain struct {
	ID                int64   `json:"id"`
	Domain            string  `json:"domain"`
	SiteID            int64   `json:"site_id"`
	ClientID          int64   `json:"client_id" gorm:"->"`
	Enabled           bool    `json:"enabled"`
	MicrosoftTenantID *string `json:"microsoft_tenant_id"`
	Version           int64   `json:"version"`
}

type portalRegistration struct {
	Digest            string
	Email             string
	Name              string
	DomainID          int64
	DomainVersion     int64
	ClientID          int64
	MicrosoftTenantID *string
	MicrosoftOID      *string `gorm:"column:microsoft_oid"`
	BrowserDigest     string
	CreatedAt         time.Time
	ExpiresAt         time.Time
}

func normalizePortalDomain(raw string) (string, error) {
	domain, err := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSpace(raw)))
	if err != nil || net.ParseIP(domain) != nil || len(domain) > 253 || !strings.Contains(domain, ".") || strings.HasSuffix(domain, ".") || strings.ContainsAny(domain, "@/:* \\?#") {
		return "", fiber.NewError(400, "Eine vollständige Firmen-Maildomain ohne @, Pfad oder Platzhalter angeben.")
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fiber.ErrBadRequest
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return "", fiber.ErrBadRequest
			}
		}
	}
	return domain, nil
}

func portalDomainQuery(db *gorm.DB) *gorm.DB {
	return db.Table("go_service_portal_domain d").Joins("JOIN clients_site s ON s.id=d.site_id").Select("d.*,s.client_id")
}

func normalizedPortalRegistrationEmail(raw string) (string, error) {
	email, err := normalizedServiceEmail(raw)
	if err != nil {
		return "", err
	}
	domain, err := normalizePortalDomain(portalEmailDomain(email))
	if err != nil {
		return "", err
	}
	return normalizedServiceEmail(email[:strings.LastIndex(email, "@")] + "@" + domain)
}

func portalEmailDomain(email string) string { return email[strings.LastIndex(email, "@")+1:] }

func (s *Server) registerPortalRegistration(app *fiber.App, base string, rate fiber.Handler) {
	app.Get(base+"/registration/", s.portalRegistrationOptions)
	app.Post(base+"/registration/", rate, s.portalRegister)
	app.Post(base+"/registration/verify/", rate, s.portalRegisterVerify)
	app.Post(base+"/microsoft/start/", rate, s.portalMicrosoftStart)
	app.Get(base+"/microsoft/callback/", rate, s.portalMicrosoftCallback)
	app.Get("/service_desk/registration-domains/", s.authenticate, serviceDeskAdminPermission, s.portalDomains)
	app.Post("/service_desk/registration-domains/", s.authenticate, serviceDeskAdminPermission, s.portalDomainSave)
	app.Put("/service_desk/registration-domains/:pk<regex(^[0-9]+$)>/", s.authenticate, serviceDeskAdminPermission, s.portalDomainSave)
}

func (s *Server) portalDomains(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var rows []portalDomain
	if err := portalDomainQuery(s.DB.WithContext(c.Context())).Order("d.domain").Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows})
}

func (s *Server) portalDomainSave(c fiber.Ctx) error {
	var input struct {
		Domain  string `json:"domain"`
		SiteID  int64  `json:"site_id"`
		Enabled bool   `json:"enabled"`
		Tenant  string `json:"microsoft_tenant_id"`
		Version int64  `json:"expected_version"`
	}
	if len(c.Body()) > 2048 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	domain, err := normalizePortalDomain(input.Domain)
	if err != nil {
		return err
	}
	var tenant *string
	if input.Tenant != "" {
		if !validMicrosoftID(input.Tenant) || input.Tenant == "9188040d-6c67-4c5b-b112-36a304b66dad" {
			return fiber.NewError(400, "Die Microsoft-Tenant-ID der Kundenfirma prüfen.")
		}
		normalized := strings.ToLower(input.Tenant)
		tenant = &normalized
	}
	var row portalDomain
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var site struct{ ID, ClientID int64 }
		if err := tx.Table("clients_site").Where("id=?", input.SiteID).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.ErrBadRequest
			}
			return err
		}
		row = portalDomain{Domain: domain, SiteID: input.SiteID, ClientID: site.ClientID, Enabled: input.Enabled, MicrosoftTenantID: tenant, Version: 1}
		if c.Method() == fiber.MethodPost {
			result := tx.Table("go_service_portal_domain").Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return fiber.NewError(409, "Diese Domain ist bereits einer Firma zugeordnet.")
			}
			return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "add", Message: "Customer portal domain approved", AfterValue: map[string]any{"domain_id": row.ID, "domain": row.Domain, "site_id": row.SiteID, "enabled": row.Enabled}})
		}
		id, err := strconv.ParseInt(c.Params("pk"), 10, 64)
		if err != nil {
			return fiber.ErrBadRequest
		}
		var old portalDomain
		if err := tx.Table("go_service_portal_domain").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", id).Take(&old).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.ErrNotFound
			}
			return err
		}
		if old.Version != input.Version {
			return fiber.NewError(409, "Die Domain wurde geändert. Bitte neu laden.")
		}
		// Reassignment would make existing identities ambiguous; add a new domain instead.
		if old.Domain != domain || old.SiteID != input.SiteID {
			return fiber.NewError(400, "Domain und Firmenstandort sind nach Freigabe unveränderlich. Bestehende Freigabe sperren und eine neue Domain anlegen.")
		}
		row.ID, row.Version = old.ID, old.Version+1
		if err := tx.Table("go_service_portal_domain").Where("id=?", row.ID).Updates(map[string]any{"enabled": row.Enabled, "microsoft_tenant_id": tenant, "version": row.Version}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Customer portal domain approval updated", AfterValue: map[string]any{"domain_id": row.ID, "site_id": row.SiteID, "enabled": row.Enabled, "microsoft_tenant_id": tenant}})
	})
	if err != nil {
		return err
	}
	if c.Method() == fiber.MethodPost {
		c.Status(201)
	}
	return c.JSON(row)
}

func (s *Server) portalRegistrationOptions(c fiber.Ctx) error {
	config := c.Locals("service_desk_config").(ServiceDeskConfig)
	return c.JSON(fiber.Map{"email": config.Graph != nil, "microsoft": config.PortalMicrosoft.Enabled})
}

const portalRegistrationNotice = "Wenn Ihre Firmenadresse für das Portal freigegeben ist, erhalten Sie einen Bestätigungslink. Bitte prüfen Sie auch den Spamordner."

func (s *Server) portalRegister(c fiber.Ctx) error {
	config := c.Locals("service_desk_config").(ServiceDeskConfig)
	if config.Graph == nil {
		return fiber.NewError(503, "Der Bestätigungsversand ist noch nicht eingerichtet.")
	}
	var input struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if len(c.Body()) > 2048 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	email, err := normalizedPortalRegistrationEmail(input.Email)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(input.Name)
	if utf8.RuneCountInString(name) > 200 || strings.ContainsAny(name, "\x00\r\n") {
		return fiber.ErrBadRequest
	}
	var domain portalDomain
	err = portalDomainQuery(s.DB.WithContext(c.Context())).Where("d.domain=? AND d.enabled", portalEmailDomain(email)).Take(&domain).Error
	if err == nil {
		err = s.sendPortalRegistration(c.Context(), config, domain, email, name, nil, nil, "")
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return c.Status(202).JSON(fiber.Map{"detail": portalRegistrationNotice})
}

// Email ownership is proved even after Microsoft sign-in; email claims are only hints.
func (s *Server) sendPortalRegistration(ctx context.Context, config ServiceDeskConfig, domain portalDomain, email, name string, tenant, oid *string, browserDigest string) error {
	raw, token, err := newPortalToken(0, "", 15*time.Minute)
	if err != nil {
		return err
	}
	shouldSend := false
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize first-time requests too, so concurrent registration cannot bypass cooldown.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", "portal-registration:"+email).Error; err != nil {
			return err
		}
		var contact serviceContact
		result := tx.Table("go_service_contact").Where("email=?", email).Take(&contact)
		if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return result.Error
		}
		if result.Error == nil && (!contact.Enabled || contact.ClientID != domain.ClientID) {
			return nil
		}
		var previous portalRegistration
		result = tx.Table("go_service_portal_registration").Where("email=?", email).Take(&previous)
		if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return result.Error
		}
		if result.Error == nil && previous.CreatedAt.After(time.Now().Add(-time.Minute)) {
			return nil
		}
		if err := tx.Table("go_service_portal_registration").Where("email=? OR expires_at<?", email, time.Now()).Delete(&portalRegistration{}).Error; err != nil {
			return err
		}
		row := portalRegistration{Digest: token.Digest, Email: email, Name: name, DomainID: domain.ID, DomainVersion: domain.Version, ClientID: domain.ClientID, MicrosoftTenantID: tenant, MicrosoftOID: oid, BrowserDigest: browserDigest, CreatedAt: time.Now().UTC(), ExpiresAt: token.ExpiresAt}
		if err := tx.Table("go_service_portal_registration").Create(&row).Error; err != nil {
			return err
		}
		shouldSend = true
		return nil
	})
	if err != nil || !shouldSend {
		return err
	}
	link := config.PortalURL + "/#verify=" + raw
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := config.Graph.Notify(ctx, email, "E-Mail-Adresse für das QDT Kundenportal bestätigen", "Bestätigen Sie Ihre Firmenadresse innerhalb von 15 Minuten über diesen einmaligen Link:\n\n"+link+"\n\nDamit erhalten Sie Zugang zu den freigegebenen Tickets Ihrer Firma. Falls Sie diese Registrierung nicht angefordert haben, ignorieren Sie diese Nachricht."); err != nil && s.Logger != nil {
			s.Logger.Warn("Portal verification email delivery failed")
		}
	}()
	return nil
}

func (s *Server) portalRegisterVerify(c fiber.Ctx) error {
	var input struct {
		Token string `json:"token"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || !portalCredential(input.Token) {
		return fiber.NewError(401, "Bestätigungslink ist ungültig oder abgelaufen.")
	}
	var raw string
	var session portalToken
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var pending portalRegistration
		if err := tx.Table("go_service_portal_registration").Clauses(clause.Locking{Strength: "UPDATE"}).Where("digest=? AND expires_at>?", portalDigest(input.Token), time.Now()).Take(&pending).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(401, "Bestätigungslink ist ungültig oder abgelaufen.")
			}
			return err
		}
		var domain portalDomain
		if err := portalDomainQuery(tx).Clauses(clause.Locking{Strength: "SHARE", Table: clause.Table{Name: "d"}}).Where("d.id=? AND d.version=? AND d.enabled AND s.client_id=?", pending.DomainID, pending.DomainVersion, pending.ClientID).Take(&domain).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errForbidden()
			}
			return err
		}
		if domain.Domain != portalEmailDomain(pending.Email) {
			return errForbidden()
		}
		if pending.MicrosoftTenantID != nil && (domain.MicrosoftTenantID == nil || *pending.MicrosoftTenantID != *domain.MicrosoftTenantID) {
			return errForbidden()
		}
		origin := "registration"
		if pending.MicrosoftTenantID != nil {
			origin = "microsoft"
		}
		contact := serviceContact{Email: pending.Email, Name: pending.Name, SiteID: domain.SiteID, ClientID: domain.ClientID, Enabled: true, Origin: &origin}
		if err := tx.Table("go_service_contact").Clauses(clause.OnConflict{DoNothing: true}).Create(&contact).Error; err != nil {
			return err
		}
		if err := tx.Table("go_service_contact").Clauses(clause.Locking{Strength: "UPDATE"}).Where("email=? AND enabled AND client_id=? AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", pending.Email, domain.ClientID).Take(&contact).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errForbidden()
			}
			return err
		}
		if pending.MicrosoftTenantID != nil {
			if !portalCredential(c.Cookies(portalMicrosoftCookie)) || portalDigest(c.Cookies(portalMicrosoftCookie)) != pending.BrowserDigest {
				return fiber.NewError(403, "Den Microsoft-Bestätigungslink im selben Browser wie die Registrierung öffnen.")
			}
			identity := portalMicrosoftIdentity{TenantID: *pending.MicrosoftTenantID, ObjectID: *pending.MicrosoftOID, ContactID: contact.ID}
			if err := tx.Table("go_service_portal_identity").Clauses(clause.OnConflict{DoNothing: true}).Create(&identity).Error; err != nil {
				return err
			}
			var matched int64
			if err := tx.Table("go_service_portal_identity").Where("tenant_id=? AND object_id=? AND contact_id=?", identity.TenantID, identity.ObjectID, contact.ID).Count(&matched).Error; err != nil {
				return err
			}
			if matched != 1 {
				return fiber.NewError(409, "Dieses Microsoft-Konto oder diese Portaladresse ist bereits anders verknüpft. Bitte den Service Desk kontaktieren.")
			}
		}
		var err error
		raw, session, err = newPortalToken(contact.ID, "session", 8*time.Hour)
		if err != nil {
			return err
		}
		if err := tx.Table("go_service_portal_registration").Where("digest=?", pending.Digest).Delete(&portalRegistration{}).Error; err != nil {
			return err
		}
		if err := storePortalSession(tx, session); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "modify", Message: "Customer portal address verified", AfterValue: map[string]any{"contact_id": contact.ID, "client_id": contact.ClientID, "microsoft_linked": pending.MicrosoftTenantID != nil}})
	})
	if err != nil {
		return err
	}
	setPortalSession(c, raw, session)
	clearPortalMicrosoftCookie(c)
	return c.JSON(fiber.Map{"detail": "Firmenadresse bestätigt. Sie sind angemeldet."})
}

func setPortalSession(c fiber.Ctx, raw string, session portalToken) {
	c.Cookie(&fiber.Cookie{Name: portalCookie, Value: raw, Path: "/", Secure: true, HTTPOnly: true, SameSite: "Strict", Expires: session.ExpiresAt, MaxAge: 8 * 3600})
}
