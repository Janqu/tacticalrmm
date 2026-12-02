package httpapi

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Manual triage creates an internal ticket without granting portal access or queuing mail.
func (s *Server) serviceMailImport(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var input struct {
		SiteID int64 `json:"site_id"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || input.SiteID < 1 {
		return fiber.NewError(400, "Einen Kundenstandort auswählen.")
	}
	var record serviceRecord
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var mail serviceInbound
		if err := tx.Table("go_service_inbound").Where("id=?", id).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&mail).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "E-Mail nicht gefunden.")
			}
			return err
		}
		if mail.State != "pending" || mail.RecordID != nil {
			return fiber.NewError(409, "Diese E-Mail wurde bereits verarbeitet. Bitte den Posteingang aktualisieren.")
		}
		var site struct{ ID int64 }
		if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", input.SiteID).Select("x.id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Standort nicht verfügbar.")
			}
			return err
		}
		title := strings.TrimSpace(strings.ReplaceAll(mail.Subject, "\x00", ""))
		if title == "" {
			title = "E-Mail-Anfrage"
		}
		if len([]rune(title)) > 200 {
			title = string([]rune(title)[:200])
		}
		body := strings.TrimSpace(mail.Body)
		if body == "" {
			body = "(E-Mail ohne Textinhalt)"
		}
		body += "\n\nE-Mail-Eingang: " + mail.Mailbox + "\nAbsender: " + mail.Sender + "\nEmpfangen: " + mail.ReceivedAt.UTC().Format(time.RFC3339)
		if mail.HasAttachments {
			body += "\n[Anhänge befinden sich im Microsoft-365-Postfach.]"
		}
		now := time.Now().UTC()
		record = serviceRecord{Kind: "tickets", SiteID: site.ID, Title: title, Body: body, Status: "open", Priority: "normal", Version: 1, Author: principal(c).User.Username, CreatedAt: now, UpdatedAt: now}
		if err := validateServiceRecord(&record); err != nil {
			return err
		}
		if err := tx.Table("go_service_record").Create(&record).Error; err != nil {
			return err
		}
		if err := serviceAutoAssign(tx, record.ID, "email"); err != nil {
			return err
		}
		if err := tx.Table("go_service_inbound").Where("id=?", mail.ID).Updates(map[string]any{"record_id": record.ID, "state": "imported", "import_error": ""}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "add", Message: "Inbound email assigned to internal ticket", AfterValue: map[string]any{"id": record.ID, "inbound_id": mail.ID, "site_id": record.SiteID}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": record.ID, "site_id": record.SiteID, "message": "Internes Ticket angelegt. Es wurde kein Portalzugang freigeschaltet und keine E-Mail versendet."})
}
