package httpapi

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

const servicePasswordLifetime = 15 * time.Minute

// A handoff is bound to the exact ticket, requester, and assignee. Direction
// determines which of those two accounts can consume it.
type servicePasswordKey struct {
	ticket, requester, assignee, site, client int64
	fromPortal                                bool
}

type servicePasswordEntry struct {
	password []byte
	expires  time.Time
	timer    *time.Timer
}

// Keep pending handoffs out of the database, backups and ticket history.
type servicePasswordExchange struct {
	mu      sync.Mutex
	entries map[servicePasswordKey]*servicePasswordEntry
}

func (x *servicePasswordExchange) remove(key servicePasswordKey) {
	if entry := x.entries[key]; entry != nil {
		entry.timer.Stop()
		clear(entry.password)
		delete(x.entries, key)
	}
}

func (x *servicePasswordExchange) put(key servicePasswordKey, password []byte) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if current := x.entries[key]; current != nil {
		if time.Now().Before(current.expires) {
			return fiber.NewError(409, "Für diesen Empfänger liegt bereits ein Passwort bereit.")
		}
		x.remove(key)
	}
	if len(x.entries) >= 1024 {
		return fiber.NewError(503, "Passwortübergabe ist gerade ausgelastet.")
	}
	if x.entries == nil {
		x.entries = make(map[servicePasswordKey]*servicePasswordEntry)
	}
	entry := &servicePasswordEntry{password: append([]byte(nil), password...), expires: time.Now().Add(servicePasswordLifetime)}
	entry.timer = time.AfterFunc(servicePasswordLifetime, func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		if x.entries[key] == entry {
			x.remove(key)
		}
	})
	x.entries[key] = entry
	return nil
}

func (x *servicePasswordExchange) lookup(key servicePasswordKey) *servicePasswordEntry {
	entry := x.entries[key]
	if entry != nil && !time.Now().Before(entry.expires) {
		x.remove(key)
		return nil
	}
	return entry
}

func (x *servicePasswordExchange) take(key servicePasswordKey) (string, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	entry := x.lookup(key)
	if entry == nil {
		return "", false
	}
	password := string(entry.password)
	x.remove(key)
	return password, true
}

func (s *Server) servicePassword(c fiber.Ctx, portal bool) error {
	c.Set("Cache-Control", "no-store")
	c.Set("Pragma", "no-cache")
	if s.passwordExchange == nil {
		return fiber.NewError(503, "Passwortübergabe ist nicht verfügbar.")
	}
	db := s.DB.WithContext(c.Context())
	var r serviceRecord
	var err error
	if portal {
		if portalContact(c).AgentID != nil {
			return errForbidden()
		}
		r, err = s.portalLoad(db, c, false)
	} else {
		p := principal(c)
		if p.Token == nil || p.User.IsInstallerUser || p.User.AgentID != nil {
			return errForbidden()
		}
		r, err = serviceLoad(db, c, false)
	}
	if err != nil {
		return err
	}
	if r.Kind != "tickets" || !r.PortalVisible || r.RequesterID == nil || r.AssigneeID == nil || r.PortalClientID == nil {
		return fiber.NewError(404, "Für dieses Ticket ist keine Passwortübergabe verfügbar.")
	}
	if (portal && portalContact(c).ID != *r.RequesterID) || (!portal && principal(c).User.ID != *r.AssigneeID) {
		return errForbidden()
	}

	var eligible bool
	if err := db.Raw(`SELECT EXISTS (
		SELECT 1 FROM go_service_contact c
		JOIN clients_site cs ON cs.id = c.site_id AND cs.client_id = c.client_id
		JOIN clients_site ts ON ts.id = ? AND ts.client_id = c.client_id
		JOIN accounts_user u ON u.id = ? AND u.is_active
		WHERE c.id = ? AND c.client_id = ? AND c.enabled
	)`, r.SiteID, *r.AssigneeID, *r.RequesterID, *r.PortalClientID).Scan(&eligible).Error; err != nil {
		return err
	}
	if !eligible {
		return fiber.NewError(404, "Für dieses Ticket ist keine Passwortübergabe verfügbar.")
	}
	outgoing := servicePasswordKey{
		ticket: r.ID, requester: *r.RequesterID, assignee: *r.AssigneeID,
		site: r.SiteID, client: *r.PortalClientID, fromPortal: portal,
	}
	incoming := outgoing
	incoming.fromPortal = !portal
	x := s.passwordExchange
	if c.Method() == fiber.MethodGet {
		x.mu.Lock()
		defer x.mu.Unlock()
		return c.JSON(fiber.Map{"incoming": x.lookup(incoming) != nil, "outgoing": x.lookup(outgoing) != nil})
	}
	switch c.Params("action") {
	case "send":
		var body struct {
			Password string `json:"password"`
		}
		if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &body) != nil || len(body.Password) == 0 || len(body.Password) > 1024 {
			return fiber.NewError(400, "Das Passwort muss zwischen 1 und 1024 Byte lang sein.")
		}
		password := []byte(body.Password)
		defer clear(password)
		if err := x.put(outgoing, password); err != nil {
			return err
		}
		return c.SendStatus(204)
	case "reveal":
		password, ok := x.take(incoming)
		if !ok {
			return fiber.NewError(404, "Es liegt kein abrufbares Passwort vor.")
		}
		return c.JSON(fiber.Map{"password": password})
	case "revoke":
		x.mu.Lock()
		defer x.mu.Unlock()
		x.remove(outgoing)
		return c.SendStatus(204)
	default:
		return fiber.ErrNotFound
	}
}
