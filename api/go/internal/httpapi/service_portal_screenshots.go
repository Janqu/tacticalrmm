package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const portalScreenshotTable = "go_service_portal_screenshot"

type portalScreenshotFile struct {
	RequestID *string   `json:"-"`
	ID        int64     `json:"id"`
	RecordID  *int64    `json:"-"`
	Actor     string    `json:"-"`
	Name      string    `json:"name"`
	MIME      string    `json:"mime"`
	Data      []byte    `json:"-"`
	CreatedAt time.Time `json:"-"`
}

func (s *Server) registerPortalScreenshots(app *fiber.App, base string, rate fiber.Handler) {
	path := base + "/tickets/:pk<regex(^[0-9]+$)>/screenshots/"
	app.Post(path, s.portalAuthenticate, rate, s.portalScreenshotUpload)
	app.Get(path, s.portalAuthenticate, s.portalScreenshots)
	app.Get(path+":file<regex(^[0-9]+$)>/", s.portalAuthenticate, s.portalScreenshotDownload)
	staff := "/service_desk/:kind/:pk<regex(^[0-9]+$)>/screenshots/"
	app.Get(staff, s.authenticate, serviceRecordReadPermission, s.portalScreenshots)
	app.Get(staff+":file<regex(^[0-9]+$)>/", s.authenticate, serviceRecordReadPermission, s.portalScreenshotDownload)
}

func validatePortalScreenshot(data []byte) (string, error) {
	if len(data) == 0 || len(data) > 5*1024*1024 {
		return "", fiber.NewError(400, "Ein PNG- oder JPEG-Bild bis 5 MiB auswählen.")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return "", fiber.NewError(400, "Ungültiges PNG- oder JPEG-Bild.")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 16000 || config.Height > 16000 || int64(config.Width)*int64(config.Height) > 40000000 {
		return "", fiber.NewError(400, "Bildabmessungen sind zu groß.")
	}
	// Fully decode within the checked dimensions to reject truncated image data.
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", fiber.NewError(400, "Unvollständiges Bild.")
	}
	return format, nil
}

func (s *Server) portalScreenshotUpload(c fiber.Ctx) error {
	var input struct {
		Data      []byte `json:"data"`
		RequestID string `json:"request_id"`
	}
	if len(c.Body()) > 7*1024*1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	id, err := uuid.Parse(input.RequestID)
	if err != nil || len(input.RequestID) != 36 || id == uuid.Nil {
		return fiber.NewError(400, "Ungültige Upload-Kennung. Bild erneut auswählen.")
	}
	input.RequestID = id.String()
	format, err := validatePortalScreenshot(input.Data)
	if err != nil {
		return err
	}
	contact := portalContact(c)
	now := time.Now().UTC()
	file := portalScreenshotFile{RequestID: &input.RequestID, Actor: contact.Email, Name: "Screenshot-" + now.Format("20060102-150405") + "." + format, MIME: "image/" + format, Data: input.Data, CreatedAt: now}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		record, err := s.portalLoad(tx, c, true)
		if err != nil {
			return err
		}
		var existing portalScreenshotFile
		err = tx.Table(portalScreenshotTable).Where("request_id=?", input.RequestID).Take(&existing).Error
		if err == nil {
			if existing.RecordID == nil || *existing.RecordID != record.ID || existing.Actor != contact.Email || !bytes.Equal(existing.Data, input.Data) {
				return fiber.NewError(409, "Diese Upload-Kennung wurde bereits für ein anderes Bild verwendet.")
			}
			file = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var count int64
		if err := tx.Table(portalScreenshotTable).Where("record_id=?", record.ID).Count(&count).Error; err != nil {
			return err
		}
		if count >= 20 {
			return fiber.NewError(429, "Pro Ticket sind bis zu 20 Screenshots möglich.")
		}
		file.RecordID = &record.ID
		result := tx.Table(portalScreenshotTable).Clauses(clause.OnConflict{DoNothing: true}).Create(&file)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(409, "Upload wird bereits verarbeitet. Bitte erneut versuchen.")
		}
		comment := serviceComment{Source: "portal", RecordID: record.ID, Body: fmt.Sprintf("Screenshot gesendet: %s", file.Name), Author: contact.Email, Public: true, CreatedAt: now}
		if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
			return err
		}
		status := record.Status
		if status == "closed" {
			status = "open"
		}
		if err := tx.Table("go_service_record").Where("id=?", record.ID).Updates(map[string]any{"version": record.Version + 1, "updated_at": now, "status": status}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "add", Message: "Customer portal screenshot added", AfterValue: map[string]any{"id": record.ID, "file_id": file.ID}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(file)
}

func (s *Server) screenshotRecord(c fiber.Ctx) (serviceRecord, error) {
	db := s.DB.WithContext(c.Context())
	if c.Locals("service_contact") != nil {
		return s.portalLoad(db, c, false)
	}
	if c.Params("kind") != "tickets" {
		return serviceRecord{}, fiber.ErrNotFound
	}
	return serviceLoad(db, c, false)
}
func (s *Server) portalScreenshots(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	record, err := s.screenshotRecord(c)
	if err != nil {
		return err
	}
	files := []portalScreenshotFile{}
	if err := s.DB.WithContext(c.Context()).Table(portalScreenshotTable).Select("id,name,mime").Where("record_id=?", record.ID).Order("id").Limit(20).Find(&files).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": files})
}
func (s *Server) portalScreenshotDownload(c fiber.Ctx) error {
	record, err := s.screenshotRecord(c)
	if err != nil {
		return err
	}
	id, err := strconv.ParseInt(c.Params("file"), 10, 64)
	if err != nil || id < 1 {
		return fiber.ErrNotFound
	}
	var file portalScreenshotFile
	err = s.DB.WithContext(c.Context()).Table(portalScreenshotTable).Where("id=? AND record_id=?", id, record.ID).Take(&file).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.ErrNotFound
	}
	if err != nil {
		return err
	}
	return sendServiceFile(c, serviceChannelFile{Name: file.Name, MIME: file.MIME, Data: file.Data})
}
