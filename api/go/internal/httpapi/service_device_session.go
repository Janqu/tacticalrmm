package httpapi

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type serviceDeviceSession struct {
	Digest           string `gorm:"primaryKey"`
	AgentID          int64
	UserID           int64
	SiteID           int64
	ClientID         int64
	AgentTokenDigest string
	ExpiresAt        time.Time
}

type serviceDeviceIdentity struct {
	Session  serviceDeviceSession `gorm:"embedded"`
	Hostname string
	AgentKey string
}

func deviceSessionScope(session serviceDeviceSession) string {
	return portalDigest(fmt.Sprintf("%d:%d:%d:%d:%s", session.AgentID, session.UserID, session.SiteID, session.ClientID, session.AgentTokenDigest))
}

func (s *Server) issueServiceDeviceSession(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	actor := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if actor.AgentID == nil {
		return errForbidden()
	}
	// Die Sitzung hängt am key_hash des Tokens. Das alte Token der Schonfrist ist schon ersetzt;
	// eine damit gebundene Sitzung wäre sofort ungültig.
	if actor.Match == "previous" {
		return fiber.NewError(409, "Das Agent-Token wurde ersetzt. Gerätesitzung bitte mit dem neuen Token anfordern.")
	}
	var device struct {
		SiteID   int64
		ClientID int64
		Hostname string
		Company  string
	}
	err := s.DB.WithContext(c.Context()).Table("agents_agent a").
		Joins("JOIN clients_site cs ON cs.id=a.site_id").Joins("JOIN clients_client cc ON cc.id=cs.client_id").
		Select("a.site_id,cs.client_id,a.hostname,cc.name AS company").Where("a.id=?", *actor.AgentID).Take(&device).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errForbidden()
	}
	if err != nil {
		return err
	}
	raw, token, err := newPortalToken(0, "device", 15*time.Minute)
	if err != nil {
		return err
	}
	fields := strings.Fields(c.Get("Authorization"))
	if len(fields) != 2 {
		return errForbidden()
	}
	session := serviceDeviceSession{
		Digest: token.Digest, AgentID: *actor.AgentID, UserID: actor.UserID,
		SiteID: device.SiteID, ClientID: device.ClientID,
		AgentTokenDigest: portalDigest(fields[1]), ExpiresAt: token.ExpiresAt,
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("go_service_device_session").Where("agent_id=? AND expires_at<=?", session.AgentID, time.Now()).Delete(&serviceDeviceSession{}).Error; err != nil {
			return err
		}
		return tx.Table("go_service_device_session").Create(&session).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"token": raw, "expires_at": session.ExpiresAt, "scope": deviceSessionScope(session), "name": device.Hostname, "company": device.Company})
}

func deviceBearer(c fiber.Ctx) (string, bool) {
	fields := strings.Fields(c.Get("Authorization"))
	if len(fields) != 2 || fields[0] != "Bearer" || !portalCredential(fields[1]) {
		return "", false
	}
	return fields[1], true
}

func (s *Server) serviceDeviceIdentity(db *gorm.DB, c fiber.Ctx, lock bool) (serviceDeviceIdentity, error) {
	var identity serviceDeviceIdentity
	raw, ok := deviceBearer(c)
	if !ok {
		return identity, fiber.NewError(401, "Gerätesitzung ist ungültig oder abgelaufen.")
	}
	q := db.Table("go_service_device_session ds").
		Joins("JOIN accounts_user u ON u.id=ds.user_id AND u.agent_id=ds.agent_id AND u.is_active").
		Joins("JOIN authtoken_token t ON t.user_id=u.id").
		Joins("JOIN agents_agent a ON a.id=ds.agent_id AND a.site_id=ds.site_id").
		Joins("JOIN clients_site cs ON cs.id=a.site_id AND cs.client_id=ds.client_id").
		Select("ds.*,a.hostname,t.key_hash AS agent_key").
		Where("ds.digest=? AND ds.expires_at>?", portalDigest(raw), time.Now())
	if lock {
		q = q.Clauses(clause.Locking{Strength: "SHARE"})
	}
	err := q.Take(&identity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && identity.AgentKey != "sha256:"+identity.Session.AgentTokenDigest) {
		return identity, fiber.NewError(401, "Gerätesitzung wurde beendet. Bitte erneut verbinden.")
	}
	return identity, err
}

func (s *Server) authenticateServiceDevice(c fiber.Ctx) error {
	identity, err := s.serviceDeviceIdentity(s.DB.WithContext(c.Context()), c, false)
	if err != nil {
		return err
	}
	// Device principals have no contact row and cannot access requester-only features.
	c.Locals("service_contact", serviceContact{AgentID: &identity.Session.AgentID, Name: identity.Hostname,
		Email:  fmt.Sprintf("Gerät %s (#%d)", identity.Hostname, identity.Session.AgentID),
		SiteID: identity.Session.SiteID, ClientID: identity.Session.ClientID})
	return c.Next()
}
