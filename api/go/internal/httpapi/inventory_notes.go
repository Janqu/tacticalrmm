package httpapi

import (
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

// Device notes with visibility:
//   - shared: customer admins of the asset's client and staff see and edit them.
//   - internal: staff only; customers never learn such a note exists.
//   - customer: customer-private; staff see only that one exists (no body) unless
//     their role has can_view_customer_private_notes, and never edit its body.
//
// Audit entries never contain note bodies.

func (s *Server) registerInventoryNotes(app *fiber.App) {
	base := "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/notes/"
	note := base + ":note<regex(^[0-9]+$)>/"
	app.Get(base, s.authenticate, inventoryReadPermission, s.staffAssetNotes)
	app.Post(base, s.authenticate, inventoryWritePermission, s.staffAssetNotes)
	app.Add([]string{fiber.MethodPut, fiber.MethodDelete}, note, s.authenticate, inventoryWritePermission, s.staffAssetNotes)
}

func (s *Server) registerPortalNotes(app *fiber.App, base string, writeRate fiber.Handler) {
	notes := base + "/floorplans/:pk<regex(^[0-9]+$)>/devices/:asset<regex(^[0-9]+$)>/notes/"
	note := notes + ":note<regex(^[0-9]+$)>/"
	app.Get(notes, s.portalAuthenticate, portalAdminGuard, s.portalAssetNotes)
	app.Post(notes, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAssetNotes)
	app.Add([]string{fiber.MethodPut, fiber.MethodDelete}, note, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAssetNotes)
}

type assetNote struct {
	ID                 int64     `json:"id"`
	AssetID            int64     `json:"-"`
	Body               string    `json:"body"`
	Visibility         string    `json:"visibility"`
	CreatedBy          string    `json:"created_by"`
	CreatedByContactID *int64    `json:"-"`
	CreatedByUserID    *int64    `json:"-"`
	UpdatedBy          string    `json:"updated_by"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
	// Redacted: a customer-private note shown to staff without the permission.
	Redacted bool `json:"redacted,omitempty" gorm:"-"`
}

func (assetNote) TableName() string { return "go_inventory_asset_note" }

// noteActor is a portal customer admin (customer) or a staff user.
type noteActor struct {
	customer    bool
	privateBody bool // staff role with can_view_customer_private_notes
	name        string
	contactID   *int64
	userID      *int64
	debug       map[string]any
}

// visible lists the visibilities the actor may see at all.
func (a noteActor) visible() []string {
	if a.customer {
		return []string{"shared", "customer"}
	}
	return []string{"shared", "internal", "customer"}
}

// settable lists the visibilities the actor may create, edit or set.
func (a noteActor) settable() []string {
	if a.customer {
		return []string{"shared", "customer"}
	}
	return []string{"shared", "internal"}
}

func (s *Server) portalAssetNotes(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	asset, err := portalPhotoAsset(db, c, false)
	if err != nil {
		return err
	}
	contact := portalContact(c)
	return s.assetNotes(c, asset, noteActor{customer: true, name: contact.Email, contactID: &contact.ID, debug: portalAuditInfo(c, contact)})
}

func (s *Server) staffAssetNotes(c fiber.Ctx) error {
	asset, err := attachmentAsset(s.DB.WithContext(c.Context()), c, false)
	if err != nil {
		return err
	}
	p := principal(c)
	actor := noteActor{privateBody: p.Can("can_view_customer_private_notes"), name: p.User.Username, debug: debugInfo(c, "AssetNotes", map[string]any{"pk": asset})}
	if p.User.ID != 0 {
		actor.userID = &p.User.ID
	}
	return s.assetNotes(c, asset, actor)
}

func (s *Server) assetNotes(c fiber.Ctx, asset int64, actor noteActor) error {
	db := s.DB.WithContext(c.Context())
	if c.Method() == fiber.MethodGet {
		notes := []assetNote{}
		if err := db.Where("asset_id=? AND visibility IN ?", asset, actor.visible()).Order("created_at DESC, id DESC").Limit(500).Find(&notes).Error; err != nil {
			return err
		}
		for i := range notes {
			if notes[i].Visibility == "customer" && !actor.customer && !actor.privateBody {
				notes[i].Body, notes[i].Redacted = "", true
			}
		}
		if actor.customer {
			return c.JSON(fiber.Map{"results": notes})
		}
		return c.JSON(fiber.Map{"results": notes, "can_view_private": actor.privateBody})
	}
	var input struct {
		Body       *string `json:"body"`
		Visibility *string `json:"visibility"`
	}
	if c.Method() != fiber.MethodDelete {
		if len(c.Body()) > 32*1024 || json.Unmarshal(c.Body(), &input) != nil {
			return fiber.NewError(400, "Ungültige Notiz.")
		}
		if input.Body != nil && strings.ContainsRune(*input.Body, 0) {
			return fiber.NewError(400, "Die Notiz enthält unzulässige Zeichen.")
		}
		if input.Body != nil && (strings.TrimSpace(*input.Body) == "" || utf8.RuneCountInString(*input.Body) > 4000) {
			return fiber.NewError(400, "Die Notiz muss 1 bis 4000 Zeichen lang sein.")
		}
		if input.Visibility != nil && !slices.Contains(actor.settable(), *input.Visibility) {
			return fiber.NewError(400, "Diese Sichtbarkeit ist nicht erlaubt.")
		}
	}
	now := time.Now().UTC()
	if c.Method() == fiber.MethodPost {
		if input.Body == nil {
			return fiber.NewError(400, "Die Notiz muss 1 bis 4000 Zeichen lang sein.")
		}
		note := assetNote{AssetID: asset, Body: *input.Body, Visibility: actor.settable()[0], CreatedBy: actor.name, UpdatedBy: actor.name,
			CreatedByContactID: actor.contactID, CreatedByUserID: actor.userID, CreatedAt: now, UpdatedAt: now}
		if !actor.customer {
			note.Visibility = "internal" // staff notes stay internal unless shared on purpose
		}
		if input.Visibility != nil {
			note.Visibility = *input.Visibility
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&note).Error; err != nil {
				return err
			}
			return writeNoteAudit(tx, actor, "add", nil, &note)
		})
		if err != nil {
			return err
		}
		return c.Status(201).JSON(note)
	}
	id, err := strconv.ParseInt(c.Params("note"), 10, 64)
	if err != nil {
		return fiber.NewError(404, "Not found.")
	}
	var note assetNote
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND asset_id=? AND visibility IN ?", id, asset, actor.visible()).Take(&note).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Not found.")
			}
			return err
		}
		before := note
		if !slices.Contains(actor.settable(), note.Visibility) {
			// Staff and a customer-private note: delete only with the permission, never edit.
			if c.Method() != fiber.MethodDelete || !actor.privateBody {
				return fiber.NewError(403, "Private Kundennotizen kann nur der Kunde bearbeiten.")
			}
		}
		if c.Method() == fiber.MethodDelete {
			if err := tx.Delete(&note).Error; err != nil {
				return err
			}
			return writeNoteAudit(tx, actor, "delete", &before, nil)
		}
		if input.Body != nil {
			note.Body = *input.Body
		}
		if input.Visibility != nil {
			note.Visibility = *input.Visibility
		}
		note.UpdatedBy, note.UpdatedAt = actor.name, now
		if err := tx.Model(&note).Select("body", "visibility", "updated_by", "updated_at").Updates(&note).Error; err != nil {
			return err
		}
		return writeNoteAudit(tx, actor, "modify", &before, &note)
	})
	if err != nil {
		return err
	}
	if c.Method() == fiber.MethodDelete {
		return c.SendStatus(204)
	}
	return c.JSON(note)
}

func writeNoteAudit(tx *gorm.DB, actor noteActor, action string, before, after *assetNote) error {
	value := func(n *assetNote) map[string]any {
		return map[string]any{"asset_id": n.AssetID, "note_id": n.ID, "visibility": n.Visibility}
	}
	entry := audit.Entry{Username: actor.name, ObjectType: "inventory", Action: action, DebugInfo: actor.debug}
	note := after
	if before != nil {
		entry.BeforeValue, note = value(before), before
	}
	if after != nil {
		entry.AfterValue = value(after)
	}
	source := "Staff"
	if actor.customer {
		source = "Customer portal"
	}
	entry.Message = source + " device note " + map[string]string{"add": "added", "modify": "changed", "delete": "deleted"}[action] + " on asset " + strconv.FormatInt(note.AssetID, 10)
	return audit.Write(tx, entry)
}
