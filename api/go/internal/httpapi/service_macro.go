package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// serviceAction is one ticket change. Value: status/priority/ticket_type/team value, assignee user id
// ("" unassigns), tag for add_tag/remove_tag, plain text with placeholders for note/reply.
type serviceAction struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type serviceMacro struct {
	ID        int64           `json:"id" gorm:"primaryKey"`
	Name      string          `json:"name"`
	OwnerID   *int64          `json:"owner_id"`
	Actions   json.RawMessage `json:"actions" gorm:"type:jsonb"`
	UpdatedAt time.Time       `json:"updated_at"`
}

const serviceMacroTable = "go_service_macro"

func (s *Server) registerServiceMacros(app *fiber.App) {
	pk := ":pk<regex(^[0-9]+$)>/"
	app.Get("/service_desk/macros/", s.authenticate, ticketWritePermission, s.serviceMacros)
	app.Post("/service_desk/macros/", s.authenticate, ticketWritePermission, s.serviceMacroSave)
	app.Put("/service_desk/macros/"+pk, s.authenticate, ticketWritePermission, s.serviceMacroSave)
	app.Delete("/service_desk/macros/"+pk, s.authenticate, ticketWritePermission, s.serviceMacroDelete)
	app.Post("/service_desk/tickets/"+pk+"macro/", s.authenticate, ticketWritePermission, s.serviceMacroApply)
	app.Post("/service_desk/tickets/"+pk+"render/", s.authenticate, ticketReadPermission, s.serviceRenderSnippet)
}

// Shared macros plus the caller's personal ones; other users' personal macros do not exist for the caller.
func serviceMacroQuery(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return db.Table(serviceMacroTable).Where("owner_id IS NULL OR owner_id=?", principal(c).User.ID)
}

// serviceRenderPlaceholders fills {kunde} {firma} {ticket} {titel} {techniker} {standort} as plain text.
// Control characters in values become spaces (no header/line injection); HTML is escaped wherever plain
// text is displayed, and a result that would read as stored rich HTML is refused.
func serviceRenderPlaceholders(db *gorm.DB, r serviceRecord, p *accounts.Principal, text string) (string, error) {
	var v struct{ Kunde, Firma, Standort string }
	if err := db.Raw(`SELECT COALESCE((SELECT name FROM go_service_contact WHERE id=?),'') AS kunde,c.name AS firma,s.name AS standort
 FROM clients_site s JOIN clients_client c ON c.id=s.client_id WHERE s.id=?`, r.RequesterID, r.SiteID).Scan(&v).Error; err != nil {
		return "", err
	}
	tech := strings.TrimSpace(p.User.FirstName + " " + p.User.LastName)
	if tech == "" {
		tech = p.User.Username
	}
	clean := func(value string) string {
		return strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, value))
	}
	out := strings.NewReplacer("{kunde}", clean(v.Kunde), "{firma}", clean(v.Firma), "{ticket}", strconv.FormatInt(r.ID, 10),
		"{titel}", clean(r.Title), "{techniker}", clean(tech), "{standort}", clean(v.Standort)).Replace(text)
	return out, validateServiceComment(out)
}

func (s *Server) serviceRenderSnippet(c fiber.Ctx) error {
	var input struct {
		Text string `json:"text"`
	}
	if len(c.Body()) > 50000 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Vorlagentext prüfen.")
	}
	r, err := s.whatsappRecord(c)
	if err != nil {
		return err
	}
	text, err := serviceRenderPlaceholders(s.DB.WithContext(c.Context()), r, principal(c), input.Text)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"text": text})
}

// serviceActionFields applies the field actions to r with the manual-edit validation and returns the
// note and reply texts. The assignee's site access is checked by serviceRunActions.
func serviceActionFields(r *serviceRecord, actions []serviceAction) (notes, replies []string, err error) {
	if len(actions) == 0 || len(actions) > 20 {
		return nil, nil, fiber.NewError(400, "Ein Makro benötigt 1–20 Aktionen.")
	}
	tags := []string{}
	if len(r.Tags) > 0 && string(r.Tags) != "null" {
		if json.Unmarshal(r.Tags, &tags) != nil {
			return nil, nil, fiber.NewError(400, "Schlagwörter des Tickets sind ungültig.")
		}
	}
	for _, a := range actions {
		switch a.Type {
		case "status":
			r.Status = a.Value
		case "priority":
			r.Priority = a.Value
		case "team":
			r.Team = a.Value
		case "ticket_type":
			r.TicketType = a.Value
		case "assignee":
			r.AssigneeID = nil
			if a.Value != "" {
				id, e := strconv.ParseInt(a.Value, 10, 64)
				if e != nil || id < 1 {
					return nil, nil, fiber.NewError(400, "Ungültiger Bearbeiter.")
				}
				r.AssigneeID = &id
			}
		case "add_tag":
			tags = append(tags, a.Value)
		case "remove_tag":
			drop := strings.ToLower(strings.TrimSpace(a.Value))
			if !serviceTagPattern.MatchString(drop) {
				return nil, nil, fiber.NewError(400, "Ungültiges Schlagwort.")
			}
			kept := []string{}
			for _, tag := range tags {
				if tag != drop {
					kept = append(kept, tag)
				}
			}
			tags = kept
		case "note", "reply":
			if e := validateServiceComment(a.Value); e != nil {
				return nil, nil, e
			}
			if a.Type == "note" {
				notes = append(notes, a.Value)
			} else {
				replies = append(replies, a.Value)
			}
		default:
			return nil, nil, fiber.NewError(400, "Unbekannte Makro-Aktion.")
		}
	}
	if len(replies) > 1 {
		return nil, nil, fiber.NewError(400, "Höchstens eine Kundenantwort pro Makro.")
	}
	switch r.Status {
	case "open", "progress", "waiting", "closed":
	default:
		return nil, nil, fiber.NewError(400, "Ungültiger Status.")
	}
	switch r.Priority {
	case "low", "normal", "high", "urgent":
	default:
		return nil, nil, fiber.NewError(400, "Ungültige Priorität.")
	}
	r.Tags, _ = json.Marshal(tags)
	return notes, replies, validateServiceWorkflow(r)
}

// serviceRunActions applies actions to r inside tx. The caller loads r with serviceLoadID(tx, c,
// "tickets", id, true) (scope + row lock) and checks the version. One version bump; the UPDATE and
// comment/reply INSERTs fire the SLA triggers; the reply uses the reply outbox (channel, CC, mail
// worker); watcher events and audit are written. Bulk actions call this once per ticket; label names
// the change in notifications and audit.
func serviceRunActions(tx *gorm.DB, c fiber.Ctx, cfg ServiceDeskConfig, r serviceRecord, actions []serviceAction, label string) error {
	if r.Kind != "tickets" {
		return fiber.NewError(405, "Makros gelten nur für Tickets.")
	}
	p := principal(c)
	actor := p.User.Username
	next := r
	notes, replies, err := serviceActionFields(&next, actions)
	if err != nil {
		return err
	}
	if next.AssigneeID != nil && (r.AssigneeID == nil || *r.AssigneeID != *next.AssigneeID) {
		if _, err := serviceAssignable(tx, *next.AssigneeID, r.SiteID); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	if err := tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"status": next.Status, "priority": next.Priority, "team": next.Team, "ticket_type": next.TicketType, "assignee_id": next.AssigneeID, "tags": string(next.Tags), "version": r.Version + 1, "updated_at": now}).Error; err != nil {
		return err
	}
	for _, text := range notes {
		body, err := serviceRenderPlaceholders(tx, next, p, text)
		if err != nil {
			return err
		}
		if err := tx.Table("go_service_comment").Create(&serviceComment{RecordID: r.ID, Body: body, Author: actor, CreatedAt: now}).Error; err != nil {
			return err
		}
	}
	for _, text := range replies {
		route, err := resolveServiceReply(tx, next, cfg)
		if err != nil {
			return err
		}
		if route.Channel != "email" && route.Channel != "portal" {
			return fiber.NewError(409, "Makro-Antworten gehen nur über E-Mail oder das Kundenportal. Diesen Kanal bitte manuell beantworten.")
		}
		if !route.Ready {
			return fiber.NewError(409, route.Reason)
		}
		body, err := serviceRenderPlaceholders(tx, next, p, text)
		if err != nil {
			return err
		}
		out := serviceChannelReply{RecordID: r.ID, Channel: route.Channel, RoutingKey: route.Key, SourceID: route.SourceID, Target: route.Recipient, Mailbox: route.Mailbox, Body: body, RequestID: uuid.NewString(), Actor: actor, State: "pending", CreatedAt: now}
		if err := serviceInsertChannelReply(tx, &out); err != nil {
			return err
		}
	}
	if err := serviceStatusEvent(tx, r.ID, actor, r.Status, next.Status); err != nil {
		return err
	}
	if err := serviceWatchEvent(tx, r.ID, actor, "„"+label+"“ angewendet von "+actor); err != nil {
		return err
	}
	return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "modify", Message: "Ticket actions applied", AfterValue: map[string]any{"id": r.ID, "label": label, "version": r.Version + 1, "actions": actions}})
}

func (s *Server) serviceMacroApply(c fiber.Ctx) error {
	var input struct {
		MacroID         int64 `json:"macro_id"`
		ExpectedVersion int64 `json:"expected_version"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || input.MacroID < 1 || input.ExpectedVersion < 1 {
		return fiber.NewError(400, "Makro und Ticketversion angeben.")
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	cfg, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	var out serviceRecord
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var m serviceMacro
		if err := serviceMacroQuery(tx, c).Where("id=?", input.MacroID).Take(&m).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Makro nicht gefunden.")
			}
			return err
		}
		var actions []serviceAction
		if json.Unmarshal(m.Actions, &actions) != nil {
			return fiber.NewError(400, "Makro ist ungültig.")
		}
		r, err := serviceLoadID(tx, c, "tickets", id, true)
		if err != nil {
			return err
		}
		if r.Version != input.ExpectedVersion {
			return fiber.NewError(409, "Das Ticket wurde zwischenzeitlich geändert. Bitte neu laden.")
		}
		if err := serviceRunActions(tx, c, cfg, r, actions, m.Name); err != nil {
			return err
		}
		out, err = serviceLoadID(tx, c, "tickets", id, false)
		return err
	})
	if err != nil {
		return err
	}
	out.SLA = serviceSLAFor(out, time.Now().UTC())
	return c.JSON(out)
}

func (s *Server) serviceMacros(c fiber.Ctx) error {
	rows := []serviceMacro{}
	if err := serviceMacroQuery(s.DB.WithContext(c.Context()), c).Order("lower(name),id").Limit(500).Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "can_manage": serviceDeskAdminPermissionCheck(c) == nil, "current_user_id": principal(c).User.ID})
}

// serviceMacroFor locks a macro the caller may edit: personal ones by their owner, shared ones by admins.
func serviceMacroFor(tx *gorm.DB, c fiber.Ctx) (serviceMacro, error) {
	var m serviceMacro
	id, err := identifier(c)
	if err != nil {
		return m, err
	}
	if err := serviceMacroQuery(tx, c).Where("id=?", id).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&m).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return m, fiber.NewError(404, "Makro nicht gefunden.")
		}
		return m, err
	}
	if m.OwnerID == nil {
		return m, serviceDeskAdminPermissionCheck(c)
	}
	return m, nil
}

func (s *Server) serviceMacroSave(c fiber.Ctx) error {
	var input struct {
		Name     string          `json:"name"`
		Personal bool            `json:"personal"`
		Actions  []serviceAction `json:"actions"`
	}
	if len(c.Body()) > 256*1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Makro prüfen.")
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 120 || strings.ContainsFunc(input.Name, unicode.IsControl) {
		return fiber.NewError(400, "Name benötigt 1–120 Zeichen.")
	}
	dummy := serviceRecord{Kind: "tickets", Status: "open", Priority: "normal"}
	if _, _, err := serviceActionFields(&dummy, input.Actions); err != nil {
		return err
	}
	var m serviceMacro
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		if c.Method() == fiber.MethodPut {
			if m, err = serviceMacroFor(tx, c); err != nil {
				return err
			}
		} else if input.Personal {
			m.OwnerID = &principal(c).User.ID
		} else if err := serviceDeskAdminPermissionCheck(c); err != nil {
			return err
		}
		m.Name, m.UpdatedAt = input.Name, time.Now().UTC()
		m.Actions, _ = json.Marshal(input.Actions)
		if m.ID == 0 {
			err = tx.Table(serviceMacroTable).Create(&m).Error
		} else {
			err = tx.Table(serviceMacroTable).Where("id=?", m.ID).Updates(map[string]any{"name": m.Name, "actions": string(m.Actions), "updated_at": m.UpdatedAt}).Error
		}
		if err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Service desk macro saved", AfterValue: map[string]any{"macro_id": m.ID, "name": m.Name, "personal": m.OwnerID != nil}})
	})
	if err != nil {
		return err
	}
	return c.JSON(m)
}

func (s *Server) serviceMacroDelete(c fiber.Ctx) error {
	return s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		m, err := serviceMacroFor(tx, c)
		if err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM go_service_macro WHERE id=?", m.ID).Error; err != nil {
			return err
		}
		if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "delete", Message: "Service desk macro deleted", AfterValue: map[string]any{"macro_id": m.ID, "name": m.Name}}); err != nil {
			return err
		}
		return c.SendStatus(204)
	})
}
