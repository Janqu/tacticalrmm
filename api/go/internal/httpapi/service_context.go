package httpapi

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type serviceRMMContext struct {
	ClientID   int64  `json:"client_id"`
	ClientName string `json:"client_name"`
	SiteID     int64  `json:"site_id"`
	SiteName   string `json:"site_name"`
	AgentPK    int64  `json:"agent_pk"`
	AgentRef   string `json:"agent_ref"`
	Hostname   string `json:"hostname"`
	// Ticket detail only: the RMM agent status ("online", "offline", "overdue") and last contact.
	Status   string     `json:"status,omitempty" gorm:"-"`
	LastSeen *time.Time `json:"last_seen,omitempty" gorm:"-"`
}

func serviceScopeID(c fiber.Ctx, key string) (int64, error) {
	raw := c.Query(key)
	if raw == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, fiber.NewError(400, "Ungültiger Kunden- oder Standortfilter.")
	}
	return id, nil
}

func serviceContextQuery(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return clientSiteScope(db.Table("clients_site x"), c, false, false).
		Joins("JOIN clients_client cl ON cl.id=x.client_id")
}

func serviceContextProjection(q *gorm.DB, agent bool) (serviceRMMContext, error) {
	var out serviceRMMContext
	columns := "x.client_id,cl.name AS client_name,x.id AS site_id,x.name AS site_name"
	if agent {
		columns += ",a.id AS agent_pk,a.agent_id AS agent_ref,a.hostname"
	}
	err := q.Select(columns).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, fiber.NewError(404, "Kunde, Standort oder Gerät nicht verfügbar.")
	}
	return out, err
}

func serviceRequestContext(db *gorm.DB, c fiber.Ctx) (serviceRMMContext, error) {
	var out serviceRMMContext
	client, err := serviceScopeID(c, "client")
	if err != nil {
		return out, err
	}
	site, err := serviceScopeID(c, "site")
	if err != nil {
		return out, err
	}
	agent := c.Query("agent")
	if client == 0 && site == 0 && agent == "" {
		return out, fiber.NewError(400, "Kunde, Standort oder Gerät auswählen.")
	}
	q := serviceContextQuery(db, c)
	if client > 0 {
		q = q.Where("x.client_id=?", client)
	}
	if site > 0 {
		q = q.Where("x.id=?", site)
	}
	if agent != "" {
		if !principal(c).Can("can_list_agents") && !principal(c).Can("can_edit_agent") {
			return out, errForbidden()
		}
		if len(agent) > 255 || strings.ContainsRune(agent, 0) {
			return out, fiber.NewError(400, "Ungültiges Gerät.")
		}
		q = q.Joins("JOIN agents_agent a ON a.site_id=x.id").Where("a.agent_id=?", agent)
	}
	out, err = serviceContextProjection(q, agent != "")
	if site == 0 && agent == "" {
		out.SiteID = 0
		out.SiteName = ""
	}
	return out, err
}
func (s *Server) serviceContext(c fiber.Ctx) error {
	context, err := serviceRequestContext(s.DB.WithContext(c.Context()), c)
	if err != nil {
		return err
	}
	return c.JSON(context)
}
func (s *Server) serviceRecordDevice(c fiber.Ctx, pk *int64) (*serviceRMMContext, error) {
	if pk == nil || (!principal(c).Can("can_list_agents") && !principal(c).Can("can_edit_agent")) {
		return nil, nil
	}
	device, err := serviceContextProjection(serviceContextQuery(s.DB.WithContext(c.Context()), c).
		Joins("JOIN agents_agent a ON a.site_id=x.id").Where("a.id=?", *pk), true)
	if err != nil {
		return nil, err
	}
	if err := serviceDeviceStatus(s.DB.WithContext(c.Context()), &device); err != nil {
		return nil, err
	}
	return &device, nil
}

func serviceScopeRecords(q, db *gorm.DB, c fiber.Ctx) (*gorm.DB, error) {
	for _, key := range []string{"site", "client"} {
		id, err := serviceScopeID(c, key)
		if err != nil {
			return q, err
		}
		if id > 0 {
			if key == "site" {
				q = q.Where("site_id=?", id)
			} else {
				q = q.Where("site_id IN (SELECT id FROM clients_site WHERE client_id=?)", id)
			}
		}
	}
	if c.Query("agent") != "" {
		context, err := serviceRequestContext(db, c)
		if err != nil {
			return q, err
		}
		q = q.Where("agent_id=?", context.AgentPK)
	}
	return q, nil
}
