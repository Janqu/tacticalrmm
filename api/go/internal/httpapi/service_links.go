package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type serviceLink struct {
	ID       int64  `json:"id"`
	Role     string `json:"role"`
	TicketID int64  `json:"ticket_id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
}

type serviceLinkRow struct {
	ID               int64
	TicketA, TicketB int64
	Kind, Actor      string
	CreatedAt        time.Time
}

func (s *Server) registerServiceLinks(app *fiber.App) {
	base := "/service_desk/tickets/:pk<regex(^[0-9]+$)>/"
	app.Get(base+"links/", s.authenticate, ticketReadPermission, s.serviceLinks)
	app.Post(base+"links/", s.authenticate, ticketWritePermission, s.serviceLinkCreate)
	app.Delete(base+"links/:link<regex(^[0-9]+$)>/", s.authenticate, ticketWritePermission, s.serviceLinkDelete)
	app.Post(base+"merge/", s.authenticate, ticketWritePermission, s.serviceMerge)
}

// serviceLockTickets locks two tickets the caller may see, in id order to avoid deadlocks.
func serviceLockTickets(tx *gorm.DB, c fiber.Ctx, a, b int64) (serviceRecord, serviceRecord, error) {
	rows := []serviceRecord{}
	if err := serviceVisible(tx, c, "tickets").Where("id IN ?", []int64{a, b}).Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error; err != nil {
		return serviceRecord{}, serviceRecord{}, err
	}
	if a == b || len(rows) != 2 {
		return serviceRecord{}, serviceRecord{}, fiber.NewError(404, "Ticket nicht gefunden.")
	}
	if rows[0].ID != a {
		rows[0], rows[1] = rows[1], rows[0]
	}
	return rows[0], rows[1], nil
}

// ponytail: one global lock serialises link changes so cycle checks cannot race; per-tree locks if this ever contends.
func serviceLinkLock(tx *gorm.DB) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext('go_service_link'))").Error
}

// serviceLinkCycle reports whether walking up the parent chain from id returns to id.
func serviceLinkCycle(tx *gorm.DB, id int64) (bool, error) {
	var n int64
	err := tx.Raw(`WITH RECURSIVE up(id) AS (SELECT ticket_a FROM go_service_link WHERE kind='parent' AND ticket_b=?
 UNION SELECT l.ticket_a FROM go_service_link l JOIN up ON l.ticket_b=up.id WHERE l.kind='parent')
 SELECT count(*) FROM up WHERE id=?`, id, id).Scan(&n).Error
	return n > 0, err
}

func (s *Server) serviceLinks(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var count int64
	if err := serviceVisible(db, c, "tickets").Where("id=?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fiber.NewError(404, "Ticket nicht gefunden.")
	}
	// Linked tickets outside the caller's scope are left out entirely.
	rows := []serviceLink{}
	err = db.Raw(`SELECT l.id, CASE WHEN l.kind='related' THEN 'related' WHEN l.ticket_a=? THEN 'child' ELSE 'parent' END AS role, t.id AS ticket_id, t.title, t.status
 FROM go_service_link l JOIN go_service_record t ON t.id=CASE WHEN l.ticket_a=? THEN l.ticket_b ELSE l.ticket_a END
 WHERE ? IN (l.ticket_a,l.ticket_b) AND t.id IN (?) ORDER BY role,t.id`, id, id, id, serviceVisible(db, c, "tickets").Select("id")).Scan(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows})
}

func (s *Server) serviceLinkCreate(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var input struct {
		TicketID int64  `json:"ticket_id"`
		Role     string `json:"role"`
	}
	if len(c.Body()) > 4096 || json.Unmarshal(c.Body(), &input) != nil || input.TicketID < 1 {
		return fiber.NewError(400, "Ungültige Verknüpfung.")
	}
	if input.TicketID == id {
		return fiber.NewError(400, "Ein Ticket kann nicht mit sich selbst verknüpft werden.")
	}
	link := serviceLinkRow{}
	link.Actor, link.CreatedAt = principal(c).User.Username, time.Now().UTC()
	switch input.Role {
	case "related":
		link.TicketA, link.TicketB, link.Kind = id, input.TicketID, "related"
	case "parent": // the other ticket becomes the parent of this one
		link.TicketA, link.TicketB, link.Kind = input.TicketID, id, "parent"
	case "child":
		link.TicketA, link.TicketB, link.Kind = id, input.TicketID, "parent"
	default:
		return fiber.NewError(400, "Ungültige Art der Verknüpfung.")
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := serviceLinkLock(tx); err != nil {
			return err
		}
		current, other, err := serviceLockTickets(tx, c, id, input.TicketID)
		if err != nil {
			return err
		}
		if current.MergedIntoID != nil || other.MergedIntoID != nil {
			return fiber.NewError(409, "Zusammengeführte Tickets können nicht verknüpft werden.")
		}
		var n int64
		if err := tx.Table("go_service_link").Where("LEAST(ticket_a,ticket_b)=LEAST(?::bigint,?::bigint) AND GREATEST(ticket_a,ticket_b)=GREATEST(?::bigint,?::bigint)", id, input.TicketID, id, input.TicketID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return fiber.NewError(409, "Die Tickets sind bereits verknüpft.")
		}
		if link.Kind == "parent" {
			if err := tx.Table("go_service_link").Where("kind='parent' AND ticket_b=?", link.TicketB).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return fiber.NewError(409, fmt.Sprintf("Ticket #%d hat bereits ein übergeordnetes Ticket.", link.TicketB))
			}
		}
		if err := tx.Table("go_service_link").Create(&link).Error; err != nil {
			return err
		}
		if cycle, err := serviceLinkCycle(tx, link.TicketB); err != nil || cycle {
			if err == nil {
				err = fiber.NewError(409, "Die Verknüpfung würde einen Kreis aus über- und untergeordneten Tickets erzeugen.")
			}
			return err
		}
		return audit.Write(tx, audit.Entry{Username: link.Actor, ObjectType: "service_desk", Action: "add", Message: "Ticket link added", AfterValue: map[string]any{"id": id, "link_id": link.ID, "ticket_a": link.TicketA, "ticket_b": link.TicketB, "kind": link.Kind}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": link.ID})
}

func (s *Server) serviceLinkDelete(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var linkID int64
	if _, err := fmt.Sscan(c.Params("link"), &linkID); err != nil {
		return fiber.NewError(404, "Not found.")
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var link struct{ TicketA, TicketB int64 }
		if err := tx.Table("go_service_link").Where("id=? AND ? IN (ticket_a,ticket_b)", linkID, id).Take(&link).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Verknüpfung nicht gefunden.")
			}
			return err
		}
		// Both ends must be in scope, otherwise the link was never shown to the caller.
		if _, _, err := serviceLockTickets(tx, c, link.TicketA, link.TicketB); err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM go_service_link WHERE id=?", linkID).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "delete", Message: "Ticket link removed", BeforeValue: map[string]any{"id": id, "link_id": linkID, "ticket_a": link.TicketA, "ticket_b": link.TicketB}})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

// Tables whose rows follow a ticket into the merge target.
var serviceMergeTables = []string{"go_service_comment", "go_service_time_entry", "go_service_channel_reply", "go_service_whatsapp_message", "go_service_channel_file", "go_service_portal_screenshot", "go_service_inbound", "go_service_outbound", "go_service_rmm_ticket", "go_service_watcher", "go_service_rustdesk_session"}

// serviceMerge merges the ticket in the path into target_id. Both must be visible
// to the caller and belong to the same client; the source becomes a closed stub.
func (s *Server) serviceMerge(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var input struct {
		TargetID        int64 `json:"target_id"`
		ExpectedVersion int64 `json:"expected_version"`
	}
	if len(c.Body()) > 4096 || json.Unmarshal(c.Body(), &input) != nil || input.TargetID < 1 {
		return fiber.NewError(400, "Ungültiges Zielticket.")
	}
	if input.TargetID == id {
		return fiber.NewError(400, "Ein Ticket kann nicht mit sich selbst zusammengeführt werden.")
	}
	actor := principal(c).User.Username
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := serviceLinkLock(tx); err != nil {
			return err
		}
		source, target, err := serviceLockTickets(tx, c, id, input.TargetID)
		if err != nil {
			return err
		}
		if source.Version != input.ExpectedVersion {
			return fiber.NewError(409, "Der Eintrag wurde geändert. Bitte neu laden; Ihre Eingaben bleiben erhalten.")
		}
		if source.MergedIntoID != nil || target.MergedIntoID != nil {
			return fiber.NewError(409, "Bereits zusammengeführte Tickets können nicht erneut zusammengeführt werden.")
		}
		var clients int64
		if err := tx.Table("clients_site").Where("id IN ?", []int64{source.SiteID, target.SiteID}).Distinct("client_id").Count(&clients).Error; err != nil {
			return err
		}
		if clients != 1 {
			return fiber.NewError(400, "Tickets können nur innerhalb desselben Kunden zusammengeführt werden.")
		}
		// Watchers follow the merge; drop the ones the target already has.
		if err := tx.Exec("DELETE FROM go_service_watcher w WHERE record_id=? AND EXISTS(SELECT 1 FROM go_service_watcher t WHERE t.record_id=? AND (t.user_id=w.user_id OR t.contact_id=w.contact_id))", source.ID, target.ID).Error; err != nil {
			return err
		}
		for _, table := range serviceMergeTables {
			if err := tx.Table(table).Where("record_id=?", source.ID).Update("record_id", target.ID).Error; err != nil {
				return err
			}
		}
		// Links: drop the pair itself and duplicates, then re-point the rest at the target.
		if err := tx.Exec("DELETE FROM go_service_link WHERE ticket_a IN (?,?) AND ticket_b IN (?,?)", source.ID, target.ID, source.ID, target.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec(`DELETE FROM go_service_link l WHERE ? IN (l.ticket_a,l.ticket_b) AND EXISTS(SELECT 1 FROM go_service_link m
 WHERE ? IN (m.ticket_a,m.ticket_b) AND CASE WHEN l.ticket_a=? THEN l.ticket_b ELSE l.ticket_a END IN (m.ticket_a,m.ticket_b))`, source.ID, target.ID, source.ID).Error; err != nil {
			return err
		}
		var parents int64
		if err := tx.Table("go_service_link").Where("kind='parent' AND ticket_b IN ?", []int64{source.ID, target.ID}).Count(&parents).Error; err != nil {
			return err
		}
		if parents > 1 {
			return fiber.NewError(409, "Beide Tickets haben ein übergeordnetes Ticket. Bitte zuerst eine Verknüpfung lösen.")
		}
		if err := tx.Exec("UPDATE go_service_link SET ticket_a=? WHERE ticket_a=?", target.ID, source.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE go_service_link SET ticket_b=? WHERE ticket_b=?", target.ID, source.ID).Error; err != nil {
			return err
		}
		if cycle, err := serviceLinkCycle(tx, target.ID); err != nil || cycle {
			if err == nil {
				err = fiber.NewError(409, "Das Zusammenführen würde einen Kreis aus über- und untergeordneten Tickets erzeugen.")
			}
			return err
		}
		// Older stubs follow, so every merged ticket points at a live ticket in one hop.
		if err := tx.Table("go_service_record").Where("merged_into_id=?", source.ID).Update("merged_into_id", target.ID).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := tx.Table("go_service_record").Where("id=?", source.ID).Updates(map[string]any{"status": "closed", "merged_into_id": target.ID, "version": source.Version + 1, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Table("go_service_record").Where("id=?", target.ID).Updates(map[string]any{"version": target.Version + 1, "updated_at": now}).Error; err != nil {
			return err
		}
		notes := []serviceComment{
			{RecordID: target.ID, Body: fmt.Sprintf("Ticket #%d „%s“ wurde in dieses Ticket zusammengeführt.", source.ID, source.Title), Author: actor, CreatedAt: now},
			{RecordID: source.ID, Body: fmt.Sprintf("In Ticket #%d zusammengeführt.", target.ID), Author: actor, CreatedAt: now},
		}
		if err := tx.Table("go_service_comment").Create(&notes).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "modify", Message: "Tickets merged", AfterValue: map[string]any{"id": target.ID, "merged_id": source.ID, "version": target.Version + 1}})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"target_id": input.TargetID})
}
