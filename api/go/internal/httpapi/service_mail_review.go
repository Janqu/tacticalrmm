package httpapi

import (
	"errors"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Mail from a known contact whose sender could not be verified waits here
// (migration 136) until an admin approves or rejects it.
type serviceMailReview struct {
	ID           int64     `json:"id" gorm:"primaryKey"`
	InboundID    int64     `json:"inbound_id"`
	Mailbox      string    `json:"mailbox"`
	Sender       string    `json:"sender"`
	Subject      string    `json:"subject"`
	Body         string    `json:"body"`
	ContactID    *int64    `json:"contact_id"`
	RecordID     *int64    `json:"record_id"`
	Verification string    `json:"verification"`
	ReceivedAt   time.Time `json:"received_at" gorm:"->;-:migration"`
	CreatedAt    time.Time `json:"created_at"`
}

func (s *Server) registerServiceMailReview(app *fiber.App) {
	app.Get("/service_desk/mail/review/", s.authenticate, serviceDeskAdminPermission, s.serviceMailReviewList)
	app.Post("/service_desk/mail/review/:pk<regex(^[0-9]+$)>/approve/", s.authenticate, serviceDeskAdminPermission, s.serviceMailReviewDecide(true))
	app.Post("/service_desk/mail/review/:pk<regex(^[0-9]+$)>/reject/", s.authenticate, serviceDeskAdminPermission, s.serviceMailReviewDecide(false))
}

func serviceQueueMailReview(tx *gorm.DB, in serviceInbound, body string, contact serviceContact, recordID int64) error {
	row := serviceMailReview{InboundID: in.ID, Mailbox: in.Mailbox, Sender: in.Sender, Subject: in.Subject, Body: body, ContactID: &contact.ID, Verification: in.SenderVerification, CreatedAt: time.Now().UTC()}
	if recordID != 0 {
		row.RecordID = &recordID
	}
	if err := tx.Table("go_service_mail_review").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "inbound_id"}}, DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	return tx.Table("go_service_inbound").Where("id=?", in.ID).Update("state", "review").Error
}

func (s *Server) serviceMailReviewList(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	rows := []serviceMailReview{}
	if err := s.DB.WithContext(c.Context()).Table("go_service_mail_review r").Joins("JOIN go_service_inbound i ON i.id=r.inbound_id").Select("r.*, i.received_at").Order("r.id DESC").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows})
}

// Approval puts the mail back into the normal import path as if verified.
func (s *Server) serviceMailReviewDecide(approve bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		id, err := identifier(c)
		if err != nil {
			return err
		}
		var row serviceMailReview
		err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			if err := tx.Table("go_service_mail_review").Where("id=?", id).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fiber.NewError(404, "E-Mail nicht gefunden. Bitte die Liste aktualisieren.")
				}
				return err
			}
			updates, message := map[string]any{"state": "rejected"}, "Unverified inbound email rejected"
			if approve {
				updates, message = map[string]any{"state": "pending", "review_approved": true}, "Unverified inbound email approved"
			}
			result := tx.Table("go_service_inbound").Where("id=? AND state='review'", row.InboundID).Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return fiber.NewError(409, "Diese E-Mail wurde bereits verarbeitet. Bitte die Liste aktualisieren.")
			}
			if err := tx.Exec("DELETE FROM go_service_mail_review WHERE id=?", row.ID).Error; err != nil {
				return err
			}
			return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: message, AfterValue: map[string]any{"inbound_id": row.InboundID, "sender": row.Sender, "verification": row.Verification, "record_id": row.RecordID}})
		})
		if err != nil {
			return err
		}
		if approve {
			// Import now; on failure the mail stays pending for the next worker pass.
			if config, err := s.serviceDeskConfig(); err == nil {
				for _, g := range config.incomingGraphs() {
					if g.Config.Mailbox == row.Mailbox {
						worker := &Server{DB: s.DB, Logger: s.Logger, ServiceDesk: ServiceDeskConfig{Graph: g, Inboxes: config.incomingGraphs(), PortalURL: config.PortalURL}}
						_ = worker.importServiceMail(c.Context())
					}
				}
			}
		}
		var in serviceInbound
		if err := s.DB.WithContext(c.Context()).Table("go_service_inbound").Where("id=?", row.InboundID).Take(&in).Error; err != nil {
			return err
		}
		return c.JSON(fiber.Map{"inbound_id": in.ID, "state": in.State, "record_id": in.RecordID})
	}
}
