package httpapi

import (
	"bytes"
	"fmt"
	"image/png"
	"strconv"
	"time"

	"github.com/fernet/fernet-go"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type floorplanBackground struct {
	ID        int64     `json:"id"`
	PlanID    int64     `json:"-"`
	Name      string    `json:"name"`
	Content   []byte    `json:"-" gorm:"column:encrypted_content"`
	Size      int       `json:"size"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	CreatedAt time.Time `json:"created_at"`
}

// Only decoded PNG previews enter the document store. PDFs and SVGs are
// rendered by the browser, never executed or served as active content.
func validateFloorplanPreview(raw []byte) (int, int, error) {
	bad := func() (int, int, error) {
		return 0, 0, fiber.NewError(400, "Eine gültige PNG-Vorschau mit maximal 8192 Pixeln je Seite und 16 Megapixeln ist erforderlich.")
	}
	if len(raw) == 0 || len(raw) > inventoryAttachmentMax {
		return bad()
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > 16000000 {
		return bad()
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		return bad()
	}
	return config.Width, config.Height, nil
}

func (s *Server) inventoryBackgroundUpload(c fiber.Ctx) error {
	attachmentHeaders(c)
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.attachmentDB(c)
	if _, err := loadFloorplan(db, c, id, false); err != nil {
		return err
	}
	name, raw, err := readAttachmentUpload(c.Get("Content-Type"), c.Body())
	if err != nil {
		return err
	}
	width, height, err := validateFloorplanPreview(raw)
	if err != nil {
		return err
	}
	key, err := inventoryAttachmentKey(s.InventoryAttachmentKeyFile)
	if err != nil {
		return err
	}
	encrypted, err := fernet.EncryptAndSign(raw, key)
	if err != nil {
		return attachmentUnavailable()
	}
	row := floorplanBackground{PlanID: id, Name: name, Content: encrypted, Size: len(raw), Width: width, Height: height, CreatedAt: time.Now().UTC()}
	err = db.Transaction(func(tx *gorm.DB) error {
		if _, err := loadFloorplan(tx, c, id, true); err != nil {
			return err
		}
		var count int64
		if err := tx.Table("go_inventory_planbackground").Where("plan_id=?", id).Count(&count).Error; err != nil {
			return err
		}
		if count >= 20 {
			return fiber.NewError(400, "Maximal 20 Vorlagenversionen pro Plan sind erlaubt.")
		}
		if err := tx.Table("go_inventory_planbackground").Create(&row).Error; err != nil {
			return err
		}
		return coreAudit(tx, c, "FloorplanBackground", "add", "inventory", fmt.Sprint(id), &row.ID, nil, map[string]any{"plan_id": id, "width": width, "height": height, "size": len(raw)}, nil)
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(row)
}

func (s *Server) inventoryBackgroundDownload(c fiber.Ctx) error {
	attachmentHeaders(c)
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.attachmentDB(c)
	if _, err := loadFloorplan(db, c, id, false); err != nil {
		return err
	}
	background, err := strconv.ParseInt(c.Params("background"), 10, 64)
	if err != nil || background <= 0 {
		return fiber.NewError(404, "Not found.")
	}
	return s.sendFloorplanBackground(c, db, id, background)
}

func (s *Server) sendFloorplanBackground(c fiber.Ctx, db *gorm.DB, id, background int64) error {
	var row floorplanBackground
	if err := db.Table("go_inventory_planbackground").Where("id=? AND plan_id=?", background, id).Take(&row).Error; err != nil {
		return lookupError(err, "Background")
	}
	if row.Size < 1 || row.Size > inventoryAttachmentMax || len(row.Content) > 14*1024*1024 {
		return attachmentUnavailable()
	}
	key, err := inventoryAttachmentKey(s.InventoryAttachmentKeyFile)
	if err != nil {
		return err
	}
	raw := fernet.VerifyAndDecrypt(row.Content, 0, []*fernet.Key{key})
	if raw == nil || len(raw) != row.Size {
		return attachmentUnavailable()
	}
	c.Set("Content-Type", "image/png")
	c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	return c.Send(raw)
}
