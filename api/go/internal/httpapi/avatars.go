package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/png"
	"strings"

	_ "image/jpeg"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Avatars for staff users and portal contacts. Uploads are fully decoded and
// re-encoded as a 256x256 PNG, which drops metadata and any trailing payload.
// The result (well under 100 KB for photos) is stored in the database: a small
// blob needs neither the attachment key nor file cleanup, and deletes cascade
// with the user or contact. Every avatar URL requires a session.
const (
	avatarMaxUpload = 5 << 20
	avatarMaxSide   = 4096
	avatarMaxPixels = 16_000_000
	avatarSize      = 256
)

// avatarDecodes bounds concurrent decodes: each may hold up to ~64 MB of pixels.
var avatarDecodes = make(chan struct{}, 2)

func processAvatar(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > avatarMaxUpload {
		return nil, fiber.NewError(400, "Ein PNG-, JPEG- oder WebP-Bild bis 5 MiB auswählen.")
	}
	// Check dimensions from the header before allocating the decoded image.
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "webp") {
		return nil, fiber.NewError(400, "Ungültiges PNG-, JPEG- oder WebP-Bild.")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > avatarMaxSide || config.Height > avatarMaxSide || config.Width*config.Height > avatarMaxPixels {
		return nil, fiber.NewError(400, "Bildabmessungen sind zu groß.")
	}
	select {
	case avatarDecodes <- struct{}{}:
		defer func() { <-avatarDecodes }()
	default:
		return nil, fiber.NewError(503, "Gerade werden zu viele Bilder verarbeitet. Bitte gleich erneut versuchen.")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fiber.NewError(400, "Unvollständiges Bild.")
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	origin := image.Pt(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2)
	crop := image.Rectangle{Min: origin, Max: origin.Add(image.Pt(side, side))}
	dst := image.NewNRGBA(image.Rect(0, 0, avatarSize, avatarSize))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Src, nil)
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (s *Server) registerAvatars(app *fiber.App, base string, writeRate fiber.Handler) {
	staff := "/service_desk/avatars/"
	contact := staff + "contacts/:pk<regex(^[0-9]+$)>/"
	app.Get(staff+"me/", s.authenticate, staffAvatarPermission, s.staffOwnAvatar)
	app.Put(staff+"me/", s.authenticate, staffAvatarPermission, writeRate, s.staffOwnAvatar)
	app.Delete(staff+"me/", s.authenticate, staffAvatarPermission, s.staffOwnAvatar)
	app.Get(staff+"users/:pk<regex(^[0-9]+$)>/", s.authenticate, staffAvatarPermission, s.staffUserAvatar)
	app.Get(contact, s.authenticate, ticketReadPermission, s.staffContactAvatar)
	app.Put(contact, s.authenticate, inventoryWritePermission, writeRate, s.staffContactAvatar)
	app.Delete(contact, s.authenticate, inventoryWritePermission, s.staffContactAvatar)

	app.Get(base+"/avatar/", s.portalAuthenticate, portalPersonGuard, s.portalOwnAvatar)
	app.Put(base+"/avatar/", s.portalAuthenticate, portalPersonGuard, writeRate, s.portalOwnAvatar)
	app.Delete(base+"/avatar/", s.portalAuthenticate, portalPersonGuard, s.portalOwnAvatar)
	app.Get(base+"/avatars/users/:pk<regex(^[0-9]+$)>/", s.portalAuthenticate, s.portalUserAvatar)
	app.Get(base+"/avatars/contacts/:pk<regex(^[0-9]+$)>/", s.portalAuthenticate, portalPersonGuard, s.portalContactAvatar)
	app.Delete(base+"/users/:pk<regex(^[0-9]+$)>/avatar/", s.portalAuthenticate, portalAdminGuard, s.portalAdminRemoveAvatar)
}

// avatarLargeUpload admits the 5 MiB avatar uploads past the 4 MiB API limit.
func avatarLargeUpload(method, path string) bool {
	if method != "PUT" {
		return false
	}
	if path == "/service_desk/avatars/me/" || path == "/service_desk/portal/avatar/" {
		return true
	}
	id, ok := strings.CutPrefix(path, "/service_desk/avatars/contacts/")
	id, ok2 := strings.CutSuffix(id, "/")
	return ok && ok2 && digits(id)
}

func staffAvatarPermission(c fiber.Ctx) error {
	p := principal(c)
	if p == nil || p.User.ID == 0 || p.User.AgentID != nil || p.User.IsInstallerUser {
		return errForbidden()
	}
	return c.Next()
}

// Device sessions are a shared machine, not a person.
func portalPersonGuard(c fiber.Ctx) error {
	if portalContact(c).AgentID != nil {
		return fiber.NewError(404, "Nicht gefunden.")
	}
	return c.Next()
}

func sendAvatar(c fiber.Ctx, db *gorm.DB, column string, id int64) error {
	var row struct {
		Data []byte
		ETag string `gorm:"column:etag"`
	}
	err := db.Table("go_avatar").Select("data, etag").Where(column+"=?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Nicht gefunden.")
	}
	if err != nil {
		return err
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// Revalidate every time so a changed or removed picture shows at once.
	c.Set("Cache-Control", "private, no-cache")
	etag := `"` + row.ETag + `"`
	c.Set("ETag", etag)
	if c.Get("If-None-Match") == etag {
		return c.SendStatus(304)
	}
	c.Set("Content-Type", "image/png")
	return c.Send(row.Data)
}

// changeAvatar stores the processed upload (PUT) or removes the avatar (DELETE).
func changeAvatar(c fiber.Ctx, tx *gorm.DB, column string, id int64, entry audit.Entry) error {
	if c.Method() == fiber.MethodDelete {
		if err := tx.Exec("DELETE FROM go_avatar WHERE "+column+"=?", id).Error; err != nil {
			return err
		}
		entry.Action, entry.Message = "delete", entry.Message+" removed"
	} else {
		data, err := processAvatar(c.Body())
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		row := map[string]any{column: id, "data": data, "etag": hex.EncodeToString(digest[:16])}
		if err := tx.Table("go_avatar").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: column}}, DoUpdates: clause.Assignments(map[string]any{"data": data, "etag": row["etag"], "updated_at": gorm.Expr("now()")})}).Create(row).Error; err != nil {
			return err
		}
		entry.Action, entry.Message = "modify", entry.Message+" changed"
	}
	entry.ObjectType = "service_desk"
	entry.AfterValue = map[string]any{column: id}
	return audit.Write(tx, entry)
}

func (s *Server) staffOwnAvatar(c fiber.Ctx) error {
	id := principal(c).User.ID
	if c.Method() == fiber.MethodGet {
		return sendAvatar(c, s.DB.WithContext(c.Context()), "user_id", id)
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		return changeAvatar(c, tx, "user_id", id, audit.Entry{Username: principal(c).User.Username, Message: "Staff avatar"})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (s *Server) staffUserAvatar(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	return sendAvatar(c, s.DB.WithContext(c.Context()), "user_id", id)
}

func (s *Server) staffContactAvatar(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	scoped := func(tx *gorm.DB) error {
		var row struct{ ID int64 }
		return lookupError(staffScopedContacts(tx, c).Where("p.id=?", id).Select("p.id").Take(&row).Error, "Kontakt")
	}
	if c.Method() == fiber.MethodGet {
		if err := scoped(db); err != nil {
			return err
		}
		return sendAvatar(c, db, "contact_id", id)
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := scoped(tx); err != nil {
			return err
		}
		return changeAvatar(c, tx, "contact_id", id, audit.Entry{Username: principal(c).User.Username, Message: "Customer portal avatar"})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (s *Server) portalOwnAvatar(c fiber.Ctx) error {
	contact := portalContact(c)
	if c.Method() == fiber.MethodGet {
		return sendAvatar(c, s.DB.WithContext(c.Context()), "contact_id", contact.ID)
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		return changeAvatar(c, tx, "contact_id", contact.ID, audit.Entry{Username: contact.Email, Message: "Customer portal avatar", DebugInfo: portalAuditInfo(c, contact)})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

// portalUserAvatar serves a technician's picture only if the technician is
// assigned to, or publicly commented on, a ticket the contact may see.
func (s *Server) portalUserAvatar(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	contact := portalContact(c)
	commented := db.Table("go_service_comment").Select("author").Where("public AND source='staff' AND record_id IN (?)", portalVisible(db, contact).Select("id"))
	var related int64
	if err := db.Table("accounts_user").Where("id=? AND (id IN (?) OR username IN (?))", id, portalVisible(db, contact).Where("assignee_id IS NOT NULL").Select("assignee_id"), commented).Count(&related).Error; err != nil {
		return err
	}
	if related == 0 {
		return fiber.NewError(404, "Nicht gefunden.")
	}
	return sendAvatar(c, db, "user_id", id)
}

func (s *Server) portalContactAvatar(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var same int64
	if err := portalUserQuery(db).Where("p.id=? AND p.client_id=?", id, portalContact(c).ClientID).Count(&same).Error; err != nil {
		return err
	}
	if same == 0 {
		return fiber.NewError(404, "Nicht gefunden.")
	}
	return sendAvatar(c, db, "contact_id", id)
}

func (s *Server) portalAdminRemoveAvatar(c fiber.Ctx) error {
	contact := portalContact(c)
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		target, err := portalAdminContact(tx, c)
		if err != nil {
			return err
		}
		return changeAvatar(c, tx, "contact_id", target.ID, audit.Entry{Username: contact.Email, Message: "Customer portal avatar", DebugInfo: portalAuditInfo(c, contact)})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}
