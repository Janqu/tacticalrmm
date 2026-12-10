package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Customer user administration. Staff manage every contact in their site scope;
// customer admins manage the contacts of their own client through the portal.
// Rows outside the caller's scope answer 404, so their existence never leaks.
func (s *Server) registerPortalUsers(app *fiber.App, base string, writeRate fiber.Handler) {
	app.Get("/service_desk/customer-users/", s.authenticate, ticketReadPermission, s.portalUsers)
	app.Put("/service_desk/customer-users/:pk<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.portalUserSave)
	app.Put("/service_desk/contacts/:pk<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.portalUserSave)
	app.Post("/service_desk/customer-users/actions/", s.authenticate, inventoryWritePermission, writeRate, s.portalUserActions)
	app.Put("/service_desk/customer-clients/:pk<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.portalClientSave)

	users := base + "/users/"
	user := users + ":pk<regex(^[0-9]+$)>/"
	app.Get(users, s.portalAuthenticate, portalAdminGuard, s.portalAdminUsers)
	app.Post(users, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAdminInvite)
	app.Put(user, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAdminUserSave)
	app.Post(user+"logout/", s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAdminUserLogout)
}

var lockStaff, lockCustomer = "staff", "customer"

var portalVisibilityModes = []string{"company", "site", "own"}

type portalUserRow struct {
	ID            int64      `json:"id"`
	Email         string     `json:"email"`
	Name          string     `json:"name"`
	SiteID        int64      `json:"site_id"`
	ClientID      int64      `json:"client_id"`
	Enabled       bool       `json:"enabled"`
	CustomerAdmin bool       `json:"customer_admin"`
	DevicePower   bool       `json:"device_power"`
	TonerReport   bool       `json:"toner_report"`
	Origin        *string    `json:"origin"`
	CreatedAt     *time.Time `json:"created_at"`
	LastLoginAt   *time.Time `json:"last_login_at"`
	LockedBy      *string    `json:"locked_by"`
	SiteName      string     `json:"site_name"`
	ClientName    string     `json:"client_name,omitempty"`
}

var portalUserSorts = map[string]string{
	"name": "lower(NULLIF(p.name,'')) %s NULLS LAST, p.email", "email": "p.email %s", "client": "lower(k.name) %s, p.email", "site": "lower(s.name) %s, p.email",
	"last_login": "p.last_login_at %s NULLS LAST, p.email", "created": "p.created_at %s NULLS LAST, p.id",
}

func portalUserQuery(db *gorm.DB) *gorm.DB {
	return db.Table("go_service_contact p").Joins("JOIN clients_site s ON s.id=p.site_id AND s.client_id=p.client_id").Joins("JOIN clients_client k ON k.id=p.client_id")
}

// staffScopedContacts limits contacts to sites visible to the staff member.
func staffScopedContacts(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	return portalUserQuery(db).Where("p.site_id IN (?)", sites)
}

func (s *Server) portalUsers(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.NewError(503, "Service-Desk-Einstellungen konnten nicht geladen werden.")
	}
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 || page > 100000 {
		return fiber.NewError(400, "Ungültige Seite.")
	}
	search := strings.TrimSpace(c.Query("search"))
	if utf8.RuneCountInString(search) > 200 || strings.ContainsRune(search, 0) {
		return fiber.NewError(400, "Die Suche darf höchstens 200 Zeichen enthalten.")
	}
	db := s.DB.WithContext(c.Context())
	q := staffScopedContacts(db, c)
	if search != "" {
		q = q.Where("strpos(lower(p.name || ' ' || p.email),lower(?))>0", search)
	}
	for param, column := range map[string]string{"client": "p.client_id", "site": "p.site_id"} {
		if raw := c.Query(param); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return fiber.NewError(400, "Ungültiger Filter.")
			}
			q = q.Where(column+"=?", id)
		}
	}
	switch c.Query("status") {
	case "":
	case "active":
		q = q.Where("p.enabled")
	case "locked":
		q = q.Where("NOT p.enabled")
	default:
		return fiber.NewError(400, "Ungültiger Status.")
	}
	switch c.Query("admin") {
	case "":
	case "1":
		q = q.Where("p.customer_admin")
	case "0":
		q = q.Where("NOT p.customer_admin")
	default:
		return fiber.NewError(400, "Ungültiger Filter.")
	}
	sort, direction := strings.TrimPrefix(c.Query("sort", "email"), "-"), "ASC"
	if strings.HasPrefix(c.Query("sort"), "-") {
		direction = "DESC"
	}
	order, ok := portalUserSorts[sort]
	if !ok {
		return fiber.NewError(400, "Ungültige Sortierung.")
	}
	var total int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return err
	}
	rows := []portalUserRow{}
	if err := q.Select("p.*, s.name AS site_name, k.name AS client_name").Order(strings.ReplaceAll(order, "%s", direction)).Order("p.id").Offset((page - 1) * 50).Limit(50).Find(&rows).Error; err != nil {
		return err
	}
	clients := []struct {
		ID               int64  `json:"id"`
		Name             string `json:"name"`
		TicketVisibility string `json:"ticket_visibility"`
	}{}
	if err := clientSiteScope(db.Table("clients_client x"), c, true, false).Joins("LEFT JOIN go_service_portal_client v ON v.client_id=x.id").
		Select("x.id, x.name, COALESCE(v.ticket_visibility,'company') AS ticket_visibility").Order("lower(x.name), x.id").Find(&clients).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "count": total, "page": page, "page_size": 50, "clients": clients, "can_manage": inventoryWriteAllowed(c),
		"portal_url": config.PortalURL, "mail_configured": config.Graph != nil})
}

func inventoryWriteAllowed(c fiber.Ctx) bool {
	p := principal(c)
	return !p.User.IsInstallerUser && p.User.AgentID == nil && p.Can("can_manage_sites")
}

func staffAudit(c fiber.Ctx, message string, before, after map[string]any) audit.Entry {
	return audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: message, BeforeValue: before, AfterValue: after}
}

func contactAuditValue(p serviceContact) map[string]any {
	return map[string]any{"contact_id": p.ID, "email": p.Email, "name": p.Name, "site_id": p.SiteID, "enabled": p.Enabled, "customer_admin": p.CustomerAdmin, "device_power": p.DevicePower, "toner_report": p.TonerReport}
}

func validPortalUserName(name string) bool {
	return utf8.RuneCountInString(name) <= 200 && !strings.ContainsAny(name, "\x00\r\n")
}

func revokePortalTokens(tx *gorm.DB, contactID int64) error {
	return tx.Table("go_service_portal_token").Where("contact_id=?", contactID).Delete(&portalToken{}).Error
}

func (s *Server) portalUserSave(c fiber.Ctx) error {
	var input struct {
		Email         string `json:"email"`
		Name          string `json:"name"`
		SiteID        int64  `json:"site_id"`
		CustomerAdmin bool   `json:"customer_admin"`
		Enabled       bool   `json:"enabled"`
		// nil keeps the flag: the contact list PUTs rows without it.
		DevicePower *bool `json:"device_power"`
		TonerReport *bool `json:"toner_report"`
	}
	// 8 KiB like serviceContactSave: the contact list PUTs whole rows incl. phone and note.
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültiger Kontakt.")
	}
	email, err := normalizedServiceEmail(input.Email)
	if err != nil {
		return err
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.SiteID < 1 || !validPortalUserName(input.Name) {
		return fiber.NewError(400, "Name und Standort prüfen.")
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var saved serviceContact
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var old serviceContact
		if err := staffScopedContacts(tx, c).Where("p.id=?", id).Select("p.*").Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).Take(&old).Error; err != nil {
			return lookupError(err, "Kontakt")
		}
		var site struct{ ID, ClientID int64 }
		if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", input.SiteID).Select("x.id,x.client_id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			return lookupError(err, "Standort")
		}
		if site.ClientID != old.ClientID {
			return fiber.NewError(400, "Der Standort muss zur Firma des Kundenbenutzers gehören.")
		}
		if email != old.Email {
			var taken int64
			if err := tx.Table("go_service_contact").Where("email=? AND id<>?", email, id).Count(&taken).Error; err != nil {
				return err
			}
			if taken > 0 {
				return fiber.NewError(409, "Diese Adresse ist bereits einem Portalzugang zugeordnet.")
			}
		}
		saved = old
		saved.Email, saved.Name, saved.SiteID, saved.CustomerAdmin, saved.Enabled = email, input.Name, input.SiteID, input.CustomerAdmin, input.Enabled
		if input.DevicePower != nil {
			saved.DevicePower = *input.DevicePower
		}
		if input.TonerReport != nil {
			saved.TonerReport = *input.TonerReport
		}
		// A new lock is QDT's; an existing lock keeps its origin, unlocking clears it.
		lockedBy := old.LockedBy
		if saved.Enabled {
			lockedBy = nil
		} else if old.Enabled {
			lockedBy = &lockStaff
		}
		saved.LockedBy = lockedBy
		if err := tx.Table("go_service_contact").Where("id=?", id).Updates(map[string]any{"email": saved.Email, "name": saved.Name, "site_id": saved.SiteID, "customer_admin": saved.CustomerAdmin, "device_power": saved.DevicePower, "toner_report": saved.TonerReport, "enabled": saved.Enabled, "locked_by": lockedBy}).Error; err != nil {
			return err
		}
		// A Microsoft link was proved for the old address; the new one must be proved again.
		if email != old.Email {
			if err := tx.Table("go_service_portal_identity").Where("contact_id=?", id).Delete(&portalMicrosoftIdentity{}).Error; err != nil {
				return err
			}
		}
		// A new address or a lock ends every session and pending login link.
		if email != old.Email || !saved.Enabled {
			if err := revokePortalTokens(tx, id); err != nil {
				return err
			}
		}
		return audit.Write(tx, staffAudit(c, "Customer portal user updated", contactAuditValue(old), contactAuditValue(saved)))
	})
	if err != nil {
		return err
	}
	return c.JSON(saved)
}

func portalUserIDs(raw []int64) ([]int64, error) {
	ids := slices.Compact(slices.Sorted(slices.Values(raw)))
	if len(ids) == 0 || len(ids) > 200 || ids[0] < 1 {
		return nil, fiber.NewError(400, "Zwischen 1 und 200 Kundenbenutzer auswählen.")
	}
	return ids, nil
}

// portalUserActions applies one action to selected contacts. Each row is
// checked against the caller's scope; rows outside it count as skipped.
func (s *Server) portalUserActions(c fiber.Ctx) error {
	var input struct {
		Action string  `json:"action"`
		IDs    []int64 `json:"ids"`
	}
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültige Aktion.")
	}
	ids, err := portalUserIDs(input.IDs)
	if err != nil {
		return err
	}
	messages := map[string]string{"login_link": "Customer portal login link sent", "logout": "Customer portal sessions revoked", "lock": "Customer portal user locked", "unlock": "Customer portal user unlocked"}
	if messages[input.Action] == "" {
		return fiber.NewError(400, "Ungültige Aktion.")
	}
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.NewError(503, "Service-Desk-Einstellungen konnten nicht geladen werden.")
	}
	if input.Action == "login_link" && config.Graph == nil {
		return fiber.NewError(503, "Portal-E-Mail-Versand ist noch nicht eingerichtet.")
	}
	affected := 0
	if input.Action == "login_link" {
		// Each link is its own short transaction; mails go out only after commit.
		rows := []serviceContact{}
		if err := staffScopedContacts(s.DB.WithContext(c.Context()), c).Where("p.id IN ? AND p.enabled", ids).Select("p.*").Order("p.id").Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			sent, err := s.portalLoginLink(c.Context(), config, "id=?", row.ID)
			if err != nil {
				return err
			}
			if sent {
				affected++
				if err := audit.Write(s.DB.WithContext(c.Context()), staffAudit(c, messages[input.Action], nil, map[string]any{"contact_id": row.ID, "email": row.Email})); err != nil {
					return err
				}
			}
		}
		return c.JSON(fiber.Map{"affected": affected, "skipped": len(ids) - affected})
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		rows := []serviceContact{}
		if err := staffScopedContacts(tx, c).Where("p.id IN ?", ids).Select("p.*").Order("p.id").Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if input.Action == "logout" {
				if err := revokePortalTokens(tx, row.ID); err != nil {
					return err
				}
			} else {
				enabled := input.Action == "unlock"
				if row.Enabled == enabled {
					continue
				}
				lockedBy := &lockStaff
				if enabled {
					lockedBy = nil
				}
				if err := tx.Table("go_service_contact").Where("id=?", row.ID).Updates(map[string]any{"enabled": enabled, "locked_by": lockedBy}).Error; err != nil {
					return err
				}
				if !enabled {
					if err := revokePortalTokens(tx, row.ID); err != nil {
						return err
					}
				}
			}
			affected++
			if err := audit.Write(tx, staffAudit(c, messages[input.Action], nil, map[string]any{"contact_id": row.ID, "email": row.Email})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"affected": affected, "skipped": len(ids) - affected})
}

// portalClientSave sets which portal tickets a client's ordinary contacts see.
func (s *Server) portalClientSave(c fiber.Ctx) error {
	var input struct {
		TicketVisibility string `json:"ticket_visibility"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || !slices.Contains(portalVisibilityModes, input.TicketVisibility) {
		return fiber.NewError(400, "Ungültige Ticket-Sichtbarkeit.")
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var client struct{ ID int64 }
		if err := clientSiteScope(tx.Table("clients_client x"), c, true, false).Where("x.id=?", id).Select("x.id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&client).Error; err != nil {
			return lookupError(err, "Kunde")
		}
		if err := tx.Exec(`INSERT INTO go_service_portal_client(client_id,ticket_visibility) VALUES(?,?)
 ON CONFLICT(client_id) DO UPDATE SET ticket_visibility=EXCLUDED.ticket_visibility`, id, input.TicketVisibility).Error; err != nil {
			return err
		}
		return audit.Write(tx, staffAudit(c, "Customer portal ticket visibility updated", nil, map[string]any{"client_id": id, "ticket_visibility": input.TicketVisibility}))
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"client_id": id, "ticket_visibility": input.TicketVisibility})
}

// Portal side: customer admins manage their own client's users.

func portalAdminContact(tx *gorm.DB, c fiber.Ctx) (serviceContact, error) {
	var row serviceContact
	id, err := identifier(c)
	if err != nil {
		return row, err
	}
	err = portalUserQuery(tx).Where("p.id=? AND p.client_id=?", id, portalContact(c).ClientID).Select("p.*").Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "p"}}).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = fiber.NewError(404, "Nicht gefunden.")
	}
	// Customer admins are peers; only QDT changes another admin's account.
	if err == nil && row.CustomerAdmin && row.ID != portalContact(c).ID {
		err = fiber.NewError(403, "Andere Kunden-Admins verwaltet ausschließlich QDT.")
	}
	return row, err
}

func portalAdminAudit(c fiber.Ctx, message string, before, after map[string]any) audit.Entry {
	contact := portalContact(c)
	return audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "modify", Message: message, BeforeValue: before, AfterValue: after, DebugInfo: portalAuditInfo(c, contact)}
}

func portalOwnSite(tx *gorm.DB, c fiber.Ctx, siteID int64) error {
	var site struct{ ID int64 }
	err := tx.Table("clients_site").Where("id=? AND client_id=?", siteID, portalContact(c).ClientID).Select("id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Standort nicht gefunden.")
	}
	return err
}

func (s *Server) portalAdminUsers(c fiber.Ctx) error {
	contact := portalContact(c)
	db := s.DB.WithContext(c.Context())
	rows := []portalUserRow{}
	if err := portalUserQuery(db).Where("p.client_id=?", contact.ClientID).Select("p.id,p.email,p.name,p.site_id,p.client_id,p.enabled,p.customer_admin,p.device_power,p.toner_report,p.origin,p.created_at,p.last_login_at,p.locked_by,s.name AS site_name").
		Order("lower(NULLIF(p.name,'')) NULLS LAST, p.email").Limit(2000).Find(&rows).Error; err != nil {
		return err
	}
	sites := []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}{}
	if err := db.Table("clients_site").Where("client_id=?", contact.ClientID).Select("id,name").Order("lower(name), id").Find(&sites).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "sites": sites, "self_id": contact.ID})
}

const (
	portalInviteForeign = "Diese Adresse kann nur QDT anlegen."
	portalInviteNotice  = "Falls die Adresse noch keinen Zugang hat, wurde sie eingeladen und erhält einen Anmeldelink."
)

// portalInviteDaily caps invitations per client and 24 hours (a variable for tests).
var portalInviteDaily int64 = 20

// portalAdminInvite lets customer admins add colleagues, but only with an
// address on a portal domain staff approved for their own client: anything
// else could claim another firm's or a private address, whose inbound mail
// would then be filed under this client. New and existing addresses get the
// same answer, so the endpoint does not enumerate registrations.
func (s *Server) portalAdminInvite(c fiber.Ctx) error {
	var input struct {
		Email  string `json:"email"`
		Name   string `json:"name"`
		SiteID int64  `json:"site_id"`
	}
	if len(c.Body()) > 2048 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültige Einladung.")
	}
	email, err := normalizedServiceEmail(input.Email)
	if err != nil {
		return err
	}
	input.Name = strings.TrimSpace(input.Name)
	if !validPortalUserName(input.Name) {
		return fiber.NewError(400, "Name prüfen.")
	}
	clientID := portalContact(c).ClientID
	origin := "invited"
	invited := serviceContact{Email: email, Name: input.Name, SiteID: input.SiteID, ClientID: clientID, Enabled: true, Origin: &origin}
	created := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := portalOwnSite(tx, c, input.SiteID); err != nil {
			return err
		}
		var own int64
		if err := portalDomainQuery(tx).Where("d.domain=? AND d.enabled AND s.client_id=?", portalEmailDomain(email), clientID).Count(&own).Error; err != nil {
			return err
		}
		if own == 0 {
			return fiber.NewError(400, portalInviteForeign)
		}
		// Serialize per client so the daily cap holds under concurrent requests.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("portal-invite:%d", clientID)).Error; err != nil {
			return err
		}
		var recent int64
		if err := tx.Table("go_service_contact").Where("client_id=? AND origin='invited' AND created_at>now()-interval '24 hours'", clientID).Count(&recent).Error; err != nil {
			return err
		}
		if recent >= portalInviteDaily {
			return fiber.NewError(429, "Das Tageslimit für Einladungen ist erreicht. Bitte morgen erneut versuchen oder den Service Desk kontaktieren.")
		}
		result := tx.Table("go_service_contact").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "email"}}, DoNothing: true}).Create(&invited)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		created = true
		return audit.Write(tx, portalAdminAudit(c, "Customer portal user invited", nil, contactAuditValue(invited)))
	})
	if err != nil {
		return err
	}
	if created {
		if _, err := s.portalLoginLink(c.Context(), c.Locals("service_desk_config").(ServiceDeskConfig), "id=?", invited.ID); err != nil {
			return err
		}
	}
	return c.Status(202).JSON(fiber.Map{"detail": portalInviteNotice})
}

func (s *Server) portalAdminUserSave(c fiber.Ctx) error {
	var input struct {
		SiteID        *int64 `json:"site_id"`
		Enabled       *bool  `json:"enabled"`
		CustomerAdmin *bool  `json:"customer_admin"`
		DevicePower   *bool  `json:"device_power"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültige Änderung.")
	}
	if input.CustomerAdmin != nil || input.DevicePower != nil {
		return fiber.NewError(403, "Kunden-Admin-Rechte vergibt ausschließlich QDT.")
	}
	self := portalContact(c)
	var saved serviceContact
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		old, err := portalAdminContact(tx, c)
		if err != nil {
			return err
		}
		saved = old
		if input.Enabled != nil {
			if old.ID == self.ID && !*input.Enabled {
				return fiber.NewError(400, "Das eigene Konto kann nicht gesperrt werden.")
			}
			// Customer admins lift only their own locks, never one set by QDT.
			if *input.Enabled && !old.Enabled && (old.LockedBy == nil || *old.LockedBy != lockCustomer) {
				return fiber.NewError(403, "Diese Sperre kann nur QDT aufheben.")
			}
			saved.Enabled = *input.Enabled
			if saved.Enabled {
				saved.LockedBy = nil
			} else if old.Enabled {
				saved.LockedBy = &lockCustomer
			}
		}
		if input.SiteID != nil {
			if err := portalOwnSite(tx, c, *input.SiteID); err != nil {
				return err
			}
			saved.SiteID = *input.SiteID
		}
		if err := tx.Table("go_service_contact").Where("id=?", old.ID).Updates(map[string]any{"enabled": saved.Enabled, "site_id": saved.SiteID, "locked_by": saved.LockedBy}).Error; err != nil {
			return err
		}
		if !saved.Enabled {
			if err := revokePortalTokens(tx, old.ID); err != nil {
				return err
			}
		}
		return audit.Write(tx, portalAdminAudit(c, "Customer portal user updated by customer admin", contactAuditValue(old), contactAuditValue(saved)))
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": saved.ID, "site_id": saved.SiteID, "enabled": saved.Enabled})
}

func (s *Server) portalAdminUserLogout(c fiber.Ctx) error {
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		target, err := portalAdminContact(tx, c)
		if err != nil {
			return err
		}
		if err := revokePortalTokens(tx, target.ID); err != nil {
			return err
		}
		return audit.Write(tx, portalAdminAudit(c, "Customer portal sessions revoked by customer admin", nil, map[string]any{"contact_id": target.ID, "email": target.Email}))
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}
