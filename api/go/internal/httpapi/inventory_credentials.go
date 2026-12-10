package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Device credentials. Password and note are sealed together as one JSON secret with
// the attachment keyring, bound to "device-credential:<row id>", so ciphertext can be
// neither moved to another row nor confused with documentation media. Label, username
// and URL stay plaintext on purpose: they are listed and searched without decrypting.
// Lists never contain the secret; every reveal is audited (never the secret itself).
//
// Staff list with inventory read rights; reveal, create, edit and delete need
// can_view_device_credentials. Customer admins see, reveal and manage only shared
// credentials of devices on their shared plans; internal ones do not exist for them.

func credentialRevealRate() fiber.Handler {
	return limiter.New(limiter.Config{Max: 10, Expiration: time.Minute, KeyGenerator: func(c fiber.Ctx) string {
		if p, ok := c.Locals("principal").(*accounts.Principal); ok {
			return "u" + strconv.FormatInt(p.User.ID, 10) + p.User.Username
		}
		return "c" + strconv.FormatInt(portalContact(c).ID, 10)
	}})
}

func credentialPermission(c fiber.Ctx) error {
	if !principal(c).Can("can_view_device_credentials") {
		return errForbidden()
	}
	return c.Next()
}

func (s *Server) registerInventoryCredentials(app *fiber.App) {
	base := "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/credentials/"
	item := base + ":credential<regex(^[0-9]+$)>/"
	app.Get(base, s.authenticate, inventoryReadPermission, s.staffAssetCredentials)
	app.Post(base, s.authenticate, inventoryWritePermission, credentialPermission, s.staffAssetCredentials)
	app.Add([]string{fiber.MethodPut, fiber.MethodDelete}, item, s.authenticate, inventoryWritePermission, credentialPermission, s.staffAssetCredentials)
	app.Post(item+"reveal/", s.authenticate, inventoryReadPermission, credentialPermission, credentialRevealRate(), s.staffAssetCredentials)
}

func (s *Server) registerPortalCredentials(app *fiber.App, base string, writeRate fiber.Handler) {
	list := base + "/floorplans/:pk<regex(^[0-9]+$)>/devices/:asset<regex(^[0-9]+$)>/credentials/"
	item := list + ":credential<regex(^[0-9]+$)>/"
	app.Get(list, s.portalAuthenticate, portalAdminGuard, s.portalAssetCredentials)
	app.Post(list, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAssetCredentials)
	app.Add([]string{fiber.MethodPut, fiber.MethodDelete}, item, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalAssetCredentials)
	app.Post(item+"reveal/", s.portalAuthenticate, portalAdminGuard, credentialRevealRate(), s.portalAssetCredentials)
}

type assetCredential struct {
	ID                 int64     `json:"id"`
	AssetID            int64     `json:"-"`
	Label              string    `json:"label"`
	Username           string    `json:"username"`
	URL                string    `json:"url" gorm:"column:url"`
	Visibility         string    `json:"visibility"`
	SecretCiphertext   []byte    `json:"-"`
	SecretKeyID        string    `json:"-"`
	SecretWrapped      []byte    `json:"-"`
	CreatedBy          string    `json:"created_by"`
	CreatedByContactID *int64    `json:"-"`
	CreatedByUserID    *int64    `json:"-"`
	UpdatedBy          string    `json:"updated_by"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (assetCredential) TableName() string { return "go_inventory_asset_credential" }

const credentialListColumns = "id, asset_id, label, username, url, visibility, created_by, updated_by, created_at, updated_at"

type credentialSecret struct {
	Password string `json:"password"`
	Note     string `json:"note"`
}

func credentialContext(id int64) []byte {
	return []byte("device-credential:" + strconv.FormatInt(id, 10))
}

func sealCredential(keys *attachcrypt.Keyring, id int64, secret credentialSecret) (ciphertext []byte, keyID string, wrapped []byte, err error) {
	plain, err := json.Marshal(secret)
	if err != nil {
		return nil, "", nil, err
	}
	var out bytes.Buffer
	keyID, wrapped, err = keys.Seal(&out, bytes.NewReader(plain), credentialContext(id))
	return out.Bytes(), keyID, wrapped, err
}

func openCredential(keys *attachcrypt.Keyring, row assetCredential) (credentialSecret, error) {
	var secret credentialSecret
	reader, err := keys.Open(bytes.NewReader(row.SecretCiphertext), row.SecretKeyID, row.SecretWrapped, credentialContext(row.ID))
	if err != nil {
		return secret, err
	}
	plain, err := io.ReadAll(reader)
	if err != nil {
		return secret, err
	}
	return secret, json.Unmarshal(plain, &secret)
}

func (s *Server) portalAssetCredentials(c fiber.Ctx) error {
	asset, err := portalPhotoAsset(s.attachmentDB(c), c, false)
	if err != nil {
		return err
	}
	contact := portalContact(c)
	return s.assetCredentials(c, asset, noteActor{customer: true, name: contact.Email, contactID: &contact.ID, debug: portalAuditInfo(c, contact)})
}

func (s *Server) staffAssetCredentials(c fiber.Ctx) error {
	asset, err := attachmentAsset(s.attachmentDB(c), c, false)
	if err != nil {
		return err
	}
	p := principal(c)
	actor := noteActor{name: p.User.Username, debug: debugInfo(c, "AssetCredentials", map[string]any{"pk": asset})}
	if p.User.ID != 0 {
		actor.userID = &p.User.ID
	}
	return s.assetCredentials(c, asset, actor)
}

func (s *Server) assetCredentials(c fiber.Ctx, asset int64, actor noteActor) error {
	if s.CredentialKeys == nil {
		return fiber.NewError(503, "Verschlüsselung nicht eingerichtet. Zugangsdaten sind derzeit nicht verfügbar.")
	}
	// Silent SQL logging: ciphertext never reaches the log.
	db := s.attachmentDB(c)
	visible := []string{"shared", "internal"}
	if actor.customer {
		visible = []string{"shared"}
	}
	if c.Method() == fiber.MethodGet {
		rows := []assetCredential{}
		if err := db.Select(credentialListColumns).Where("asset_id=? AND visibility IN ?", asset, visible).Order("label, id").Limit(500).Find(&rows).Error; err != nil {
			return err
		}
		if actor.customer {
			return c.JSON(fiber.Map{"results": rows})
		}
		return c.JSON(fiber.Map{"results": rows, "can_reveal": principal(c).Can("can_view_device_credentials")})
	}
	var input struct {
		Label      *string `json:"label"`
		Username   *string `json:"username"`
		URL        *string `json:"url"`
		Visibility *string `json:"visibility"`
		Password   *string `json:"password"`
		Note       *string `json:"note"`
	}
	reveal := strings.HasSuffix(c.Path(), "/reveal/")
	if c.Method() != fiber.MethodDelete && !reveal {
		if len(c.Body()) > 16*1024 || json.Unmarshal(c.Body(), &input) != nil {
			return fiber.NewError(400, "Ungültige Zugangsdaten.")
		}
		for _, f := range []struct {
			value    *string
			min, max int
			message  string
		}{
			{input.Label, 1, 200, "Die Bezeichnung muss 1 bis 200 Zeichen lang sein."},
			{input.Username, 0, 200, "Der Benutzername darf höchstens 200 Zeichen lang sein."},
			{input.URL, 0, 500, "Die Adresse darf höchstens 500 Zeichen lang sein."},
			{input.Password, 0, 1000, "Das Passwort darf höchstens 1000 Zeichen lang sein."},
			{input.Note, 0, 4000, "Die Notiz darf höchstens 4000 Zeichen lang sein."},
		} {
			if f.value != nil && strings.ContainsRune(*f.value, 0) {
				return fiber.NewError(400, "Die Zugangsdaten enthalten unzulässige Zeichen.")
			}
			if f.value != nil && (utf8.RuneCountInString(strings.TrimSpace(*f.value)) < f.min || utf8.RuneCountInString(*f.value) > f.max) {
				return fiber.NewError(400, f.message)
			}
		}
		if input.Visibility != nil && !slices.Contains(visible, *input.Visibility) {
			return fiber.NewError(400, "Diese Sichtbarkeit ist nicht erlaubt.")
		}
	}
	now := time.Now().UTC()
	if c.Method() == fiber.MethodPost && !reveal {
		if input.Label == nil {
			return fiber.NewError(400, "Die Bezeichnung muss 1 bis 200 Zeichen lang sein.")
		}
		row := assetCredential{AssetID: asset, Label: strings.TrimSpace(*input.Label), Visibility: "internal", CreatedBy: actor.name, UpdatedBy: actor.name,
			CreatedByContactID: actor.contactID, CreatedByUserID: actor.userID, CreatedAt: now, UpdatedAt: now}
		if actor.customer {
			row.Visibility = "shared"
		}
		if input.Visibility != nil {
			row.Visibility = *input.Visibility
		}
		if input.Username != nil {
			row.Username = *input.Username
		}
		if input.URL != nil {
			row.URL = strings.TrimSpace(*input.URL)
		}
		secret := credentialSecret{}
		if input.Password != nil {
			secret.Password = *input.Password
		}
		if input.Note != nil {
			secret.Note = *input.Note
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			// The row id is the encryption context, so reserve it before sealing.
			if err := tx.Raw("SELECT nextval(pg_get_serial_sequence('go_inventory_asset_credential','id'))").Scan(&row.ID).Error; err != nil {
				return err
			}
			var err error
			if row.SecretCiphertext, row.SecretKeyID, row.SecretWrapped, err = sealCredential(s.CredentialKeys, row.ID, secret); err != nil {
				return err
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			return writeCredentialAudit(tx, actor, "add", nil, &row)
		})
		if err != nil {
			return err
		}
		return c.Status(201).JSON(row)
	}
	id, err := strconv.ParseInt(c.Params("credential"), 10, 64)
	if err != nil {
		return fiber.NewError(404, "Not found.")
	}
	var row assetCredential
	var revealed credentialSecret
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND asset_id=? AND visibility IN ?", id, asset, visible).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Not found.")
			}
			return err
		}
		before := row
		switch {
		case reveal:
			if revealed, err = openCredential(s.CredentialKeys, row); err != nil {
				return fiber.NewError(503, "Die Zugangsdaten können nicht entschlüsselt werden.")
			}
			return writeCredentialAudit(tx, actor, "credential_reveal", &before, nil)
		case c.Method() == fiber.MethodDelete:
			if err := tx.Delete(&row).Error; err != nil {
				return err
			}
			return writeCredentialAudit(tx, actor, "delete", &before, nil)
		}
		if input.Label != nil {
			row.Label = strings.TrimSpace(*input.Label)
		}
		if input.Username != nil {
			row.Username = *input.Username
		}
		if input.URL != nil {
			row.URL = strings.TrimSpace(*input.URL)
		}
		if input.Visibility != nil {
			row.Visibility = *input.Visibility
		}
		// The secret is replaced only when a new password or note is sent.
		if input.Password != nil || input.Note != nil {
			secret, err := openCredential(s.CredentialKeys, row)
			if err != nil {
				return fiber.NewError(503, "Die Zugangsdaten können nicht entschlüsselt werden.")
			}
			if input.Password != nil {
				secret.Password = *input.Password
			}
			if input.Note != nil {
				secret.Note = *input.Note
			}
			if row.SecretCiphertext, row.SecretKeyID, row.SecretWrapped, err = sealCredential(s.CredentialKeys, row.ID, secret); err != nil {
				return err
			}
		}
		row.UpdatedBy, row.UpdatedAt = actor.name, now
		if err := tx.Model(&row).Select("label", "username", "url", "visibility", "secret_ciphertext", "secret_key_id", "secret_wrapped", "updated_by", "updated_at").Updates(&row).Error; err != nil {
			return err
		}
		return writeCredentialAudit(tx, actor, "modify", &before, &row)
	})
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	switch {
	case reveal:
		return c.JSON(revealed)
	case c.Method() == fiber.MethodDelete:
		return c.SendStatus(204)
	}
	return c.JSON(row)
}

// writeCredentialAudit records who touched which credential; never the secret.
func writeCredentialAudit(tx *gorm.DB, actor noteActor, action string, before, after *assetCredential) error {
	value := func(r *assetCredential) map[string]any {
		return map[string]any{"asset_id": r.AssetID, "credential_id": r.ID, "label": r.Label, "username": r.Username, "url": r.URL, "visibility": r.Visibility}
	}
	entry := audit.Entry{Username: actor.name, ObjectType: "inventory", Action: action, DebugInfo: actor.debug}
	row := after
	if before != nil {
		entry.BeforeValue, row = value(before), before
	}
	if after != nil {
		entry.AfterValue = value(after)
		if before != nil {
			entry.AfterValue.(map[string]any)["secret_changed"] = !bytes.Equal(before.SecretCiphertext, after.SecretCiphertext)
		}
	}
	source := "Staff"
	if actor.customer {
		source = "Customer portal"
	}
	verb := map[string]string{"add": "added", "modify": "changed", "delete": "deleted", "credential_reveal": "revealed"}[action]
	entry.Message = source + " device credential " + verb + " on asset " + strconv.FormatInt(row.AssetID, 10)
	return audit.Write(tx, entry)
}
