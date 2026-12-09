package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fernet/fernet-go"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const inventoryAttachmentMax = 10 * 1024 * 1024

func (s *Server) registerInventoryAttachments(app *fiber.App) {
	base := "/qdt_inventory/assets/:pk<regex(^[0-9]+$)>/attachments/"
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, base, s.authenticate, inventoryReadPermission, s.inventoryAttachmentList)
	app.Post(base, s.authenticate, inventoryWritePermission, s.inventoryAttachmentUpload)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, base+":attachment<regex(^[0-9]+$)>/", s.authenticate, inventoryReadPermission, s.inventoryAttachmentDownload)
	app.Delete(base+":attachment<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.inventoryAttachmentDelete)
}

func attachmentUnavailable() error {
	return fiber.NewError(503, "Der verschlüsselte Dokumentenspeicher ist derzeit nicht verfügbar.")
}

func inventoryAttachmentKey(file string) (*fernet.Key, error) {
	input, err := os.Open(file)
	if err != nil {
		return nil, attachmentUnavailable()
	}
	defer input.Close()
	raw, err := io.ReadAll(io.LimitReader(input, 256))
	if err != nil {
		return nil, attachmentUnavailable()
	}
	raw = bytes.TrimSpace(raw)
	decoded, err := base64.URLEncoding.DecodeString(string(raw))
	if err != nil || len(decoded) != 32 {
		return nil, attachmentUnavailable()
	}
	key, err := fernet.DecodeKey(string(raw))
	if err != nil {
		return nil, attachmentUnavailable()
	}
	return key, nil
}

func attachmentHeaders(c fiber.Ctx) {
	c.Set("Cache-Control", "no-store")
	c.Set("X-Content-Type-Options", "nosniff")
}

func (s *Server) attachmentDB(c fiber.Ctx) *gorm.DB {
	// Never emit ciphertext or binary parameters through SQL error logging.
	return s.DB.WithContext(c.Context()).Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
}

func attachmentAsset(db *gorm.DB, c fiber.Ctx, lock bool) (int64, error) {
	id, err := identifier(c)
	if err != nil {
		return 0, err
	}
	var count int64
	visible := func() error {
		if err := inventoryVisibleAssets(db, c).Where("a.id=?", id).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fiber.NewError(404, "Not found.")
		}
		return nil
	}
	if err := visible(); err != nil {
		return 0, err
	}
	if lock {
		if _, err := readRow(db, "qdt_inventory_asset", id, true); err != nil {
			return 0, err
		}
		if err := visible(); err != nil {
			return 0, err
		}
	}
	return id, nil
}

type inventoryAttachment struct {
	ID         int64     `json:"id"`
	Name       []byte    `gorm:"column:encrypted_name" json:"-"`
	Content    []byte    `gorm:"column:encrypted_content" json:"-"`
	Size       int       `json:"size"`
	UploadedAt time.Time `json:"uploaded_at"`
}

func attachmentName(raw []byte, key *fernet.Key) (string, error) {
	if len(raw) > 2048 {
		return "", attachmentUnavailable()
	}
	plain := fernet.VerifyAndDecrypt(raw, 0, []*fernet.Key{key})
	if plain == nil || !utf8.Valid(plain) {
		return "", attachmentUnavailable()
	}
	name, err := validAttachmentName(string(plain))
	if err != nil || name != string(plain) {
		return "", attachmentUnavailable()
	}
	return name, nil
}

func validAttachmentName(name string) (string, error) {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "" || name == "." || utf8.RuneCountInString(name) > 255 || !utf8.ValidString(name) {
		return "", fiber.NewError(400, "Ungültiger Dateiname.")
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return "", fiber.NewError(400, "Ungültiger Dateiname.")
		}
	}
	if !slices.Contains([]string{".pdf", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".txt", ".csv", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".odp"}, strings.ToLower(path.Ext(name))) {
		return "", fiber.NewError(400, "Nicht unterstützter Dateityp.")
	}
	return name, nil
}

func readAttachmentUpload(contentType string, body []byte) (string, []byte, error) {
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil || media != "multipart/form-data" || params["boundary"] == "" {
		return "", nil, fiber.NewError(400, "Multipart-Dateiupload erforderlich.")
	}
	// NextPart/ReadAll never invokes multipart.ReadForm or its disk spill path.
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	part, err := reader.NextPart()
	if err != nil {
		return "", nil, fiber.NewError(400, "Bitte genau eine Datei auswählen.")
	}
	defer part.Close()
	if part.FormName() != "file" || part.FileName() == "" {
		return "", nil, fiber.NewError(400, "Bitte genau eine Datei auswählen.")
	}
	name, err := validAttachmentName(part.FileName())
	if err != nil {
		return "", nil, err
	}
	content, err := io.ReadAll(io.LimitReader(part, inventoryAttachmentMax+1))
	if err != nil {
		return "", nil, fiber.NewError(400, "Ungültiger Dateiupload.")
	}
	if len(content) == 0 || len(content) > inventoryAttachmentMax {
		return "", nil, fiber.NewError(400, "Dateien müssen zwischen 1 Byte und 10 MiB groß sein.")
	}
	if _, err := reader.NextPart(); err != io.EOF {
		return "", nil, fiber.NewError(400, "Bitte genau eine Datei auswählen.")
	}
	// Declared multipart MIME is untrusted. Check signatures, and always download
	// as octet-stream attachment rather than serving potentially active content.
	detected := strings.Split(http.DetectContentType(content), ";")[0]
	extension := strings.ToLower(path.Ext(name))
	matches := false
	switch extension {
	case ".png":
		matches = detected == "image/png"
	case ".jpg", ".jpeg":
		matches = detected == "image/jpeg"
	case ".gif":
		matches = detected == "image/gif"
	case ".webp":
		matches = detected == "image/webp"
	case ".pdf":
		matches = detected == "application/pdf"
	case ".txt", ".csv":
		matches = detected == "text/plain" || detected == "text/csv"
	case ".doc", ".xls", ".ppt":
		matches = bytes.HasPrefix(content, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1})
	default:
		matches = detected == "application/zip"
	}
	if !matches {
		return "", nil, fiber.NewError(400, "Dateiinhalt und Dateiendung passen nicht zusammen.")
	}
	return name, content, nil
}

func (s *Server) inventoryAttachmentList(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	id, err := attachmentAsset(db, c, false)
	if err != nil {
		return err
	}
	output, err := s.listAssetAttachments(db, id, false)
	if err != nil {
		return err
	}
	return c.JSON(output)
}

// The customer portal sees only device photos staff took for a floor plan or
// customers uploaded; other attachments (labels, password stickers) stay internal.
const portalAttachmentSources = "source IN ('plan','portal')"

// portalPhotoUploadMax caps customer uploads per device below the overall
// 50-attachment limit, so customers cannot exhaust it for staff.
const portalPhotoUploadMax = 20

// imageMatchesName reports whether content decodes as the image format its
// extension names.
func imageMatchesName(name string, content []byte) bool {
	_, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return format == "png"
	case ".jpg", ".jpeg":
		return format == "jpeg"
	case ".webp":
		return format == "webp"
	case ".gif":
		return format == "gif"
	}
	return false
}

// listAssetAttachments returns the decrypted metadata of an asset's attachments;
// portal limits them to customer-visible photos.
func (s *Server) listAssetAttachments(db *gorm.DB, assetID int64, portal bool) ([]fiber.Map, error) {
	key, err := inventoryAttachmentKey(s.InventoryAttachmentKeyFile)
	if err != nil {
		return nil, err
	}
	rows := []inventoryAttachment{}
	q := db.Table("qdt_inventory_assetattachment").Select("id,encrypted_name,size,uploaded_at").Where("asset_id=?", assetID)
	if portal {
		q = q.Where(portalAttachmentSources)
	}
	if err := q.Order("uploaded_at DESC,id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	output := make([]fiber.Map, 0, len(rows))
	for _, row := range rows {
		name, err := attachmentName(row.Name, key)
		if err != nil {
			return nil, err
		}
		if !portal || portalPhoto(name) {
			output = append(output, fiber.Map{"id": row.ID, "name": name, "size": row.Size, "uploaded_at": row.UploadedAt.Format(time.RFC3339Nano)})
		}
	}
	return output, nil
}

func attachmentEvent(tx *gorm.DB, c fiber.Ctx, assetID, attachmentID int64, deleted bool) error {
	actor := principal(c).User
	return assetAttachmentEvent(tx, assetID, attachmentID, deleted, &actor.ID, actor.Username)
}

func assetAttachmentEvent(tx *gorm.DB, assetID, attachmentID int64, deleted bool, actorID *int64, actorName string) error {
	before, after := any(nil), any(fmt.Sprintf("Anhang #%d hinzugefügt", attachmentID))
	if deleted {
		before, after = fmt.Sprintf("Anhang #%d", attachmentID), "Entfernt"
	}
	raw, _ := json.Marshal(map[string]any{"attachment": map[string]any{"before": before, "after": after}})
	return tx.Exec(`INSERT INTO qdt_inventory_assetevent(asset_id,actor_id,actor_name,timestamp,changes) VALUES(?,?,?,?,?::jsonb)`, assetID, actorID, actorName, time.Now().UTC(), string(raw)).Error
}

// encryptedAttachment is a validated upload, encrypted before any transaction starts.
type encryptedAttachment struct {
	name          string
	size          int
	encryptedName []byte
	content       []byte
}

// readEncryptedAttachment validates and encrypts an upload; images requires a
// photo whose content decodes in the format its extension names.
func (s *Server) readEncryptedAttachment(c fiber.Ctx, images bool) (encryptedAttachment, error) {
	var upload encryptedAttachment
	key, err := inventoryAttachmentKey(s.InventoryAttachmentKeyFile)
	if err != nil {
		return upload, err
	}
	name, content, err := readAttachmentUpload(c.Get("Content-Type"), c.Body())
	if err != nil {
		return upload, err
	}
	if images && (!portalPhoto(name) || !imageMatchesName(name, content)) {
		return upload, fiber.NewError(400, "Bitte ein Bild im Format PNG, JPEG, WebP oder GIF hochladen.")
	}
	upload.name, upload.size = name, len(content)
	if upload.encryptedName, err = fernet.EncryptAndSign([]byte(name), key); err != nil {
		return upload, attachmentUnavailable()
	}
	if upload.content, err = fernet.EncryptAndSign(content, key); err != nil {
		return upload, attachmentUnavailable()
	}
	return upload, nil
}

// insertAssetAttachment stores an upload for a locked asset; uploadedBy is nil for portal contacts.
func insertAssetAttachment(tx *gorm.DB, assetID int64, upload encryptedAttachment, now time.Time, uploadedBy *int64, source *string) (int64, error) {
	var count int64
	if err := tx.Table("qdt_inventory_assetattachment").Where("asset_id=?", assetID).Count(&count).Error; err != nil {
		return 0, err
	}
	if count >= 50 {
		return 0, fiber.NewError(400, "Maximal 50 Anhänge pro Gerät sind erlaubt.")
	}
	if source != nil && *source == "portal" {
		if err := tx.Table("qdt_inventory_assetattachment").Where("asset_id=? AND source='portal'", assetID).Count(&count).Error; err != nil {
			return 0, err
		}
		if count >= portalPhotoUploadMax {
			return 0, fiber.NewError(400, fmt.Sprintf("Maximal %d Kundenfotos pro Gerät sind erlaubt.", portalPhotoUploadMax))
		}
	}
	var id int64
	err := tx.Raw(`INSERT INTO qdt_inventory_assetattachment(asset_id,encrypted_name,encrypted_content,size,uploaded_at,uploaded_by_id,source) VALUES(?,?,?,?,?,?,?) RETURNING id`, assetID, upload.encryptedName, upload.content, upload.size, now, uploadedBy, source).Scan(&id).Error
	return id, err
}

func (s *Server) inventoryAttachmentUpload(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	if _, err := attachmentAsset(db, c, false); err != nil {
		return err
	}
	// Floor-plan photos (?source=plan) are images the customer portal may show.
	var source *string
	if c.Query("source") == "plan" {
		plan := "plan"
		source = &plan
	}
	upload, err := s.readEncryptedAttachment(c, source != nil)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var attachmentID int64
	err = db.Transaction(func(tx *gorm.DB) error {
		assetID, err := attachmentAsset(tx, c, true)
		if err != nil {
			return err
		}
		if attachmentID, err = insertAssetAttachment(tx, assetID, upload, now, &principal(c).User.ID, source); err != nil {
			return err
		}
		return attachmentEvent(tx, c, assetID, attachmentID, false)
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": attachmentID, "name": upload.name, "size": upload.size, "uploaded_at": now.Format(time.RFC3339Nano)})
}

func attachmentID(c fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Params("attachment"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fiber.NewError(404, "Not found.")
	}
	return id, nil
}

func (s *Server) inventoryAttachmentDownload(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	asset, err := attachmentAsset(db, c, false)
	if err != nil {
		return err
	}
	id, err := attachmentID(c)
	if err != nil {
		return err
	}
	return s.sendAssetAttachment(c, db, asset, id, false)
}

// sendAssetAttachment always downloads as an octet-stream attachment; names
// failing keep are reported as missing.
func (s *Server) sendAssetAttachment(c fiber.Ctx, db *gorm.DB, asset, id int64, portal bool) error {
	var row inventoryAttachment
	q := db.Table("qdt_inventory_assetattachment").Where("id=? AND asset_id=?", id, asset)
	if portal {
		q = q.Where(portalAttachmentSources)
	}
	if err := q.Take(&row).Error; err != nil {
		return lookupError(err, "Attachment")
	}
	key, err := inventoryAttachmentKey(s.InventoryAttachmentKeyFile)
	if err != nil {
		return err
	}
	name, err := attachmentName(row.Name, key)
	if err != nil {
		return err
	}
	if portal && !portalPhoto(name) {
		return fiber.NewError(404, "Not found.")
	}
	if row.Size <= 0 || row.Size > inventoryAttachmentMax || len(row.Content) > 14*1024*1024 {
		return attachmentUnavailable()
	}
	content := fernet.VerifyAndDecrypt(row.Content, 0, []*fernet.Key{key})
	if content == nil || len(content) != row.Size {
		return attachmentUnavailable()
	}
	c.Set("Content-Type", "application/octet-stream")
	c.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	return c.Send(content)
}

func (s *Server) inventoryAttachmentDelete(c fiber.Ctx) error {
	attachmentHeaders(c)
	id, err := attachmentID(c)
	if err != nil {
		return err
	}
	err = s.attachmentDB(c).Transaction(func(tx *gorm.DB) error {
		asset, err := attachmentAsset(tx, c, true)
		if err != nil {
			return err
		}
		result := tx.Table("qdt_inventory_assetattachment").Where("id=? AND asset_id=?", id, asset).Delete(&struct{}{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(404, "Not found.")
		}
		return attachmentEvent(tx, c, asset, id, true)
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}
