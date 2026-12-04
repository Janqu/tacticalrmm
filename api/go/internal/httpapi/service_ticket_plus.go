package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

// Technician-only contact fields (migration 104). serviceContact stays the portal/Hilfe-app
// shape; only staff routes read these columns.
type serviceContactStaff struct {
	ID       int64  `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	SiteID   int64  `json:"site_id"`
	ClientID int64  `json:"client_id"`
	Enabled  bool   `json:"enabled"`
	Phone    string `json:"phone"`
	Note     string `json:"note"`
}

const contactNoteMax = 2000

// serviceContactDetailsInput: absent fields stay unchanged, so older clients never clear them.
type serviceContactDetailsInput struct {
	Phone *string `json:"phone"`
	Note  *string `json:"note"`
}

func (in serviceContactDetailsInput) updates() (map[string]any, error) {
	out := map[string]any{}
	if in.Phone != nil {
		phone := strings.TrimSpace(*in.Phone)
		if phone != "" && !portalCallbackPhone.MatchString(phone) {
			return nil, fiber.NewError(400, "Bitte eine gültige Telefonnummer mit höchstens 40 Zeichen angeben (Ziffern, Leerzeichen, + ( ) / . -).")
		}
		out["phone"] = phone
	}
	if in.Note != nil {
		note := strings.TrimSpace(strings.ReplaceAll(*in.Note, "\r\n", "\n"))
		if utf8.RuneCountInString(note) > contactNoteMax || strings.ContainsRune(note, 0) {
			return nil, fiber.NewError(400, "Die interne Notiz darf höchstens 2000 Zeichen enthalten.")
		}
		out["note"] = note
	}
	return out, nil
}

// serviceContactDetails (PATCH) changes only phone and note, last write wins, with audit.
// The contact has no version column; the audit entry keeps the previous phone.
func (s *Server) serviceContactDetails(c fiber.Ctx) error {
	var input serviceContactDetailsInput
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültiger Kontakt.")
	}
	updates, err := input.updates()
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return fiber.NewError(400, "Telefonnummer oder Notiz angeben.")
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var contact serviceContactStaff
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		sites := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
		err := tx.Table("go_service_contact").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id=? AND site_id IN (?) AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", id, sites).Take(&contact).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "Kontakt nicht gefunden.")
		}
		if err != nil {
			return err
		}
		before := map[string]any{"phone": contact.Phone}
		after := map[string]any{"contact_id": id}
		if phone, ok := updates["phone"].(string); ok {
			contact.Phone, after["phone"] = phone, phone
		}
		if note, ok := updates["note"].(string); ok {
			// Only whether it changed: the note may hold anything a technician typed.
			after["note_changed"], contact.Note = note != contact.Note, note
		}
		if err := tx.Table("go_service_contact").Where("id=?", id).Updates(updates).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Service contact details updated", BeforeValue: before, AfterValue: after})
	})
	if err != nil {
		return err
	}
	return c.JSON(contact)
}

func (s *Server) registerServiceTicketPlus(app *fiber.App) {
	record := "/service_desk/:kind/:pk<regex(^[0-9]+$)>/"
	app.Get(record+"related/", s.authenticate, serviceRecordReadPermission, s.serviceRelatedTickets)
	// Same permission as commenting on the ticket.
	app.Post(record+"attachments/", s.authenticate, serviceRecordWritePermission, s.staffAttachmentUpload)
	app.Delete(record+"attachments/:file<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.staffAttachmentDelete)
}

const relatedTicketsPage = 20

// serviceRelatedTickets lists other tickets of the same requester or device across every site
// the caller may see, newest first, keyset-paginated by ?before=<id>.
func (s *Server) serviceRelatedTickets(c fiber.Ctx) error {
	if c.Params("kind") != "tickets" {
		return fiber.ErrNotFound
	}
	db := s.DB.WithContext(c.Context())
	r, err := serviceLoad(db, c, false)
	if err != nil {
		return err
	}
	rows := []serviceRecord{}
	if r.RequesterID == nil && r.AgentID == nil {
		return c.JSON(fiber.Map{"results": rows, "has_more": false})
	}
	q := serviceVisible(db, c, "tickets").Where("id<>?", r.ID)
	switch {
	case r.RequesterID != nil && r.AgentID != nil:
		q = q.Where("(requester_id=? OR agent_id=?)", *r.RequesterID, *r.AgentID)
	case r.RequesterID != nil:
		q = q.Where("requester_id=?", *r.RequesterID)
	default:
		q = q.Where("agent_id=?", *r.AgentID)
	}
	if raw := c.Query("before"); raw != "" {
		before, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			return fiber.NewError(400, "Ungültiger Cursor.")
		}
		q = q.Where("id<?", before)
	}
	columns := "id,kind,site_id,agent_id,title,status,priority,version,author,created_at,updated_at,requester_id,assignee_id,team,ticket_type,first_response_at,merged_into_id," + serviceAssigneeName
	if err := q.Select(columns).Order("id DESC").Limit(relatedTicketsPage + 1).Find(&rows).Error; err != nil {
		return err
	}
	more := len(rows) > relatedTicketsPage
	if more {
		rows = rows[:relatedTicketsPage]
	}
	return c.JSON(fiber.Map{"results": rows, "has_more": more})
}

// staffAttachmentUpload: raw body, ?name=…, Idempotency-Key. Same scan, storage and limits as
// the portal route; the file stays internal until it is sent with a public comment.
func (s *Server) staffAttachmentUpload(c fiber.Ctx) error {
	if c.Params("kind") != "tickets" {
		return fiber.ErrNotFound
	}
	requestID, err := uploadRequestID(c.Get("Idempotency-Key"))
	if err != nil {
		return err
	}
	data := c.Body()
	if len(data) == 0 || len(data) > attachmentMaxBytes {
		return fiber.NewError(413, "Pro Datei sind 1 Byte bis 25 MiB möglich.")
	}
	name, err := portalAttachmentName(c.Query("name"))
	if err != nil {
		return err
	}
	file := portalScreenshotFile{Kind: "file", Name: name, MIME: attachmentMIME(name), Data: bytes.Clone(data), Staff: true}
	return s.saveTicketAttachment(c, requestID, file, principal(c).User.Username, func(tx *gorm.DB) (serviceRecord, error) {
		r, err := serviceLoad(tx, c, true)
		if err == nil && r.Kind != "tickets" {
			err = fiber.ErrNotFound
		}
		return r, err
	})
}

// staffAttachmentDelete removes the caller's own upload that has not been sent yet.
func (s *Server) staffAttachmentDelete(c fiber.Ctx) error {
	if c.Params("kind") != "tickets" {
		return fiber.ErrNotFound
	}
	fileID, err := strconv.ParseInt(c.Params("file"), 10, 64)
	if err != nil || fileID < 1 {
		return fiber.ErrNotFound
	}
	actor := principal(c).User.Username
	var file portalScreenshotFile
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceLoad(tx, c, true)
		if err != nil {
			return err
		}
		err = tx.Table(portalScreenshotTable).Select("id,record_id,name,storage,object_key").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id=? AND record_id=? AND staff AND comment_id IS NULL AND actor=? AND storage<>'uploading'", fileID, r.ID, actor).Take(&file).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "Nur eigene, noch nicht gesendete Anhänge können entfernt werden.")
		}
		if err != nil {
			return err
		}
		if err := tx.Table(portalScreenshotTable).Where("id=?", file.ID).Delete(&portalScreenshotFile{}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "delete", Message: "Unsent staff ticket attachment removed", BeforeValue: map[string]any{"id": r.ID, "file_id": file.ID}})
	})
	if err != nil {
		return err
	}
	// The row is gone; a failed object delete is picked up by the janitor (object without row).
	if file.Storage == "s3" && file.ObjectKey != nil && s.Attachments != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 30*time.Second)
		defer cancel()
		_ = s.Attachments.Delete(ctx, *file.ObjectKey)
	}
	return c.SendStatus(204)
}

// attachmentIDs validates the attachment_ids of a comment or reply.
func attachmentIDs(ids []int64) ([]int64, error) {
	if len(ids) > attachmentTicketFiles {
		return nil, fiber.NewError(400, "Zu viele Anhänge.")
	}
	out := slices.Clone(ids)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > 0 && out[0] < 1 {
		return nil, fiber.NewError(400, "Ungültiger Anhang.")
	}
	return out, nil
}

// linkStaffAttachments ties the caller's unsent uploads to the comment inside its transaction.
// Visibility follows the comment: public comments make them visible in portal and Hilfe app,
// internal notes keep them internal. Missing, foreign, infected or sent files refuse the whole
// comment, so the draft stays with the technician.
func linkStaffAttachments(tx *gorm.DB, recordID, commentID int64, actor string, ids []int64, public bool) error {
	if len(ids) == 0 {
		return nil
	}
	result := tx.Table(portalScreenshotTable).
		Where("record_id=? AND id IN ? AND staff AND comment_id IS NULL AND actor=? AND storage<>'uploading' AND scan_status<>'infected'", recordID, ids, actor).
		Updates(map[string]any{"comment_id": commentID, "internal": !public})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(ids)) {
		return fiber.NewError(409, "Mindestens ein Anhang ist nicht mehr verfügbar (entfernt, bereits gesendet oder gesperrt). Bitte die Anhänge prüfen.")
	}
	return nil
}

// serviceDeviceStatus adds the RMM's own agent status (agentStatus: last_seen against the
// agent's offline/overdue minutes) to the ticket's device card.
func serviceDeviceStatus(db *gorm.DB, device *serviceRMMContext) error {
	var row agentListRow
	if err := db.Table("agents_agent").Select("last_seen,offline_time,overdue_time").Where("id=?", device.AgentPK).Take(&row).Error; err != nil {
		return err
	}
	device.Status, device.LastSeen = agentStatus(&row, time.Now().UTC()), row.LastSeen
	return nil
}

// staffDisplaySQL is "Vorname Nachname" of accounts_user u, or the username when both are empty.
const staffDisplaySQL = "COALESCE(NULLIF(btrim(concat_ws(' ', btrim(u.first_name), btrim(u.last_name))),''), u.username)"

func staffDisplayName(first, last, username string) string {
	if name := strings.TrimSpace(strings.TrimSpace(first) + " " + strings.TrimSpace(last)); name != "" {
		return name
	}
	return username
}

// fillCommentAuthors sets author_display_name for comments written by technicians.
// Staff responses only: portal and Hilfe-app projections never call it.
func fillCommentAuthors(db *gorm.DB, comments []serviceComment) error {
	names := []string{}
	for _, comment := range comments {
		if comment.Source == "" || comment.Source == "staff" {
			names = append(names, comment.Author)
		}
	}
	if len(names) == 0 {
		return nil
	}
	rows := []struct{ Username, Display string }{}
	if err := db.Table("accounts_user u").Select("u.username,"+staffDisplaySQL+" AS display").Where("u.username IN ?", names).Scan(&rows).Error; err != nil {
		return err
	}
	display := map[string]string{}
	for _, row := range rows {
		display[row.Username] = row.Display
	}
	for i := range comments {
		if comments[i].Source == "" || comments[i].Source == "staff" {
			comments[i].AuthorDisplayName = display[comments[i].Author]
		}
	}
	return nil
}
