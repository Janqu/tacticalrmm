package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type serviceTimeEntry struct {
	ID          int64  `json:"id" gorm:"primaryKey"`
	RecordID    int64  `json:"record_id"`
	WorkDate    string `json:"work_date" gorm:"type:date"`
	Minutes     int    `json:"minutes"`
	Description string `json:"description"`
	Author      string `json:"author"`
	// "Vorname Nachname" of the booking technician, the username as fallback.
	AuthorDisplayName string    `json:"author_display_name" gorm:"->;-:migration"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

const serviceTimeColumns = "id,record_id,work_date::text AS work_date,minutes,description,author,created_at,updated_at," +
	"COALESCE((SELECT " + staffDisplaySQL + " FROM accounts_user u WHERE u.username=go_service_time_entry.author),author) AS author_display_name"

func (serviceTimeEntry) TableName() string { return "go_service_time_entry" }

func (e serviceTimeEntry) auditValue() map[string]any {
	return map[string]any{"id": e.ID, "record_id": e.RecordID, "work_date": e.WorkDate, "minutes": e.Minutes, "author": e.Author}
}

type serviceTimeInput struct {
	WorkDate        string `json:"work_date"`
	Minutes         int    `json:"minutes"`
	Description     string `json:"description"`
	ExpectedVersion int64  `json:"expected_version"`
}

func (in *serviceTimeInput) validate() error {
	in.Description = strings.TrimSpace(in.Description)
	date, err := time.Parse("2006-01-02", in.WorkDate)
	if err != nil || date.Format("2006-01-02") != in.WorkDate || date.Year() < 1900 || date.Year() > 2100 || in.Minutes < 1 || in.Minutes > 1440 || in.Description == "" || utf8.RuneCountInString(in.Description) > 10000 || strings.ContainsRune(in.Description, 0) || in.ExpectedVersion < 1 {
		return fiber.NewError(400, "Leistungsdatum, Dauer (1–1440 Minuten), Beschreibung und Ticketversion prüfen.")
	}
	return nil
}

func serviceTimePage(db *gorm.DB, recordID, before int64) ([]serviceTimeEntry, bool, error) {
	rows := []serviceTimeEntry{}
	query := db.Table("go_service_time_entry").Select(serviceTimeColumns).Where("record_id=?", recordID)
	if before > 0 {
		query = query.Where("id<?", before)
	}
	if err := query.Order("id DESC").Limit(101).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	more := len(rows) > 100
	if more {
		rows = rows[:100]
	}
	return rows, more, nil
}

func serviceTimeTicket(tx *gorm.DB, c fiber.Ctx, lock bool) (serviceRecord, error) {
	r, err := serviceLoad(tx, c, lock)
	if err == nil && r.Kind != "tickets" {
		err = fiber.NewError(405, "Zeitbuchungen sind nur für Tickets verfügbar.")
	}
	return r, err
}

func (s *Server) serviceTimeList(c fiber.Ctx) error {
	r, err := serviceTimeTicket(s.DB.WithContext(c.Context()), c, false)
	if err != nil {
		return err
	}
	var before int64
	if raw := c.Query("before"); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			return fiber.NewError(400, "Ungültiger Buchungscursor.")
		}
	}
	rows, more, err := serviceTimePage(s.DB.WithContext(c.Context()), r.ID, before)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "has_more": more})
}

func serviceTimeDecode(c fiber.Ctx) (serviceTimeInput, error) {
	var in serviceTimeInput
	if len(c.Body()) > 50000 || json.Unmarshal(c.Body(), &in) != nil {
		return in, fiber.NewError(400, "Ungültige Zeitbuchung.")
	}
	return in, in.validate()
}

func (s *Server) serviceTimeCreate(c fiber.Ctx) error {
	in, err := serviceTimeDecode(c)
	if err != nil {
		return err
	}
	var entry serviceTimeEntry
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceTimeTicket(tx, c, true)
		if err != nil {
			return err
		}
		if in.ExpectedVersion != r.Version {
			return fiber.NewError(409, "Das Ticket wurde zwischenzeitlich geändert. Bitte neu laden.")
		}
		entry = serviceTimeEntry{RecordID: r.ID, WorkDate: in.WorkDate, Minutes: in.Minutes, Description: in.Description, Author: principal(c).User.Username}
		if err = tx.Create(&entry).Error; err != nil {
			return err
		}
		if err = tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"version": r.Version + 1, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: entry.Author, ObjectType: "service_desk", Action: "add", Message: "Ticket time entry added", AfterValue: entry.auditValue()})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(entry)
}

func (s *Server) serviceTimeUpdate(c fiber.Ctx) error { return s.serviceTimeChange(c, false) }
func (s *Server) serviceTimeDelete(c fiber.Ctx) error { return s.serviceTimeChange(c, true) }

func (s *Server) serviceTimeChange(c fiber.Ctx, remove bool) error {
	var in serviceTimeInput
	var err error
	if remove {
		var body struct {
			ExpectedVersion int64 `json:"expected_version"`
		}
		if len(c.Body()) > 50000 || json.Unmarshal(c.Body(), &body) != nil || body.ExpectedVersion < 1 {
			return fiber.NewError(400, "Ticketversion erforderlich.")
		}
		in.ExpectedVersion = body.ExpectedVersion
	} else if in, err = serviceTimeDecode(c); err != nil {
		return err
	}
	id, err := strconv.ParseInt(c.Params("entry"), 10, 64)
	if err != nil || id < 1 {
		return fiber.NewError(400, "Ungültige Zeitbuchung.")
	}
	var entry serviceTimeEntry
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceTimeTicket(tx, c, true)
		if err != nil {
			return err
		}
		if in.ExpectedVersion != r.Version {
			return fiber.NewError(409, "Das Ticket wurde zwischenzeitlich geändert. Bitte neu laden.")
		}
		if err = tx.Table("go_service_time_entry").Select(serviceTimeColumns).Where("id=? AND record_id=?", id, r.ID).Take(&entry).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.ErrNotFound
			}
			return err
		}
		before := entry
		actor := principal(c).User.Username
		if remove {
			if err = tx.Delete(&entry).Error; err != nil {
				return err
			}
		} else {
			entry.WorkDate, entry.Minutes, entry.Description, entry.UpdatedAt = in.WorkDate, in.Minutes, in.Description, time.Now().UTC()
			if err = tx.Save(&entry).Error; err != nil {
				return err
			}
		}
		if err = tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"version": r.Version + 1, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		action := "change"
		var after map[string]any
		if remove {
			action = "delete"
		} else {
			after = entry.auditValue()
		}
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: action, Message: "Ticket time entry " + action, BeforeValue: before.auditValue(), AfterValue: after})
	})
	if err != nil {
		return err
	}
	if remove {
		return c.SendStatus(204)
	}
	return c.JSON(entry)
}
