package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math/bits"
	"mime"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The screenshot table holds every portal/Hilfe-app ticket attachment since migration 102.
const portalScreenshotTable = "go_service_portal_screenshot"

// Limits for files and device diagnoses; screenshots keep their own 5 MiB / 20 per ticket.
const (
	attachmentMaxBytes    = 25 << 20
	attachmentTicketFiles = 50
	attachmentTicketBytes = 100 << 20
	diagnosisMaxBytes     = 2 << 20
)

// Executables, scripts and disk images run or mount on double-click; customers send them zipped.
var blockedAttachmentExtensions = map[string]bool{}

func init() {
	for _, ext := range strings.Fields(`exe com scr pif cpl msi msp mst dll sys drv ocx bat cmd ps1 psm1 psd1 ps1xml vbs vbe js jse wsf wsh wsc hta lnk url scf
		reg inf jar msc gadget application appref-ms msix msixbundle appx appxbundle iso img vhd vhdx sh command app dmg pkg chm`) {
		blockedAttachmentExtensions[ext] = true
	}
}

type portalScreenshotFile struct {
	RequestID     *string    `json:"-"`
	ID            int64      `json:"id"`
	RecordID      *int64     `json:"-"`
	Actor         string     `json:"-"`
	Kind          string     `json:"kind"`
	Name          string     `json:"name"`
	MIME          string     `json:"mime"`
	Size          int64      `json:"size"`
	Data          []byte     `json:"-"`
	Storage       string     `json:"-"` // db, uploading or s3 (migration 103)
	ObjectKey     *string    `json:"-"`
	KeyID         *string    `json:"-"`
	EncKey        []byte     `json:"-"`
	ScanStatus    string     `json:"scan_status"`
	ScanSignature string     `json:"scan_signature,omitempty"`
	ScanAttempts  int        `json:"-"`
	ScannedAt     *time.Time `json:"scanned_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	Staff         bool       `json:"staff"`                // uploaded by a technician (migration 104)
	Internal      bool       `json:"internal"`             // hidden from portal and Hilfe app
	CommentID     *int64     `json:"comment_id,omitempty"` // the comment it was sent with
}

func (s *Server) registerPortalScreenshots(app *fiber.App, base string, rate fiber.Handler) {
	ticket := base + "/tickets/:pk<regex(^[0-9]+$)>/"
	app.Post(ticket+"screenshots/", s.portalAuthenticate, rate, s.portalScreenshotUpload)
	app.Post(ticket+"attachments/", s.portalAuthenticate, rate, s.portalAttachmentUpload)
	staff := "/service_desk/:kind/:pk<regex(^[0-9]+$)>/"
	for _, sub := range []string{"screenshots/", "attachments/"} {
		app.Get(ticket+sub, s.portalAuthenticate, s.portalScreenshots)
		app.Get(ticket+sub+":file<regex(^[0-9]+$)>/", s.portalAuthenticate, s.portalScreenshotDownload)
		app.Get(staff+sub, s.authenticate, serviceRecordReadPermission, s.portalScreenshots)
		app.Get(staff+sub+":file<regex(^[0-9]+$)>/", s.authenticate, serviceRecordReadPermission, s.portalScreenshotDownload)
	}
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

// portalAttachmentName keeps a plain base name and rejects types that execute on open.
func portalAttachmentName(raw string) (string, error) {
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"|?*`, r) {
			return -1
		}
		return r
	}, filepath.Base(strings.ReplaceAll(raw, `\`, "/")))
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return "", fiber.NewError(400, "Bitte einen Dateinamen mit höchstens 120 Zeichen verwenden.")
	}
	// Every extension counts, so "rechnung.pdf.exe" and "setup.exe.txt" are both refused.
	for _, ext := range strings.Split(strings.ToLower(name), ".")[1:] {
		if blockedAttachmentExtensions[strings.TrimSpace(ext)] {
			return "", fiber.NewError(400, "Programme und Skripte (."+ext+") bitte als ZIP-Archiv senden.")
		}
	}
	return name, nil
}

func attachmentMIME(name string) string {
	kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if kind == "" || strings.Contains(kind, "html") || strings.Contains(kind, "javascript") || strings.Contains(kind, "svg") || strings.Contains(kind, "xml") {
		return "application/octet-stream"
	}
	return kind
}

func uploadRequestID(raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 || id == uuid.Nil {
		return "", fiber.NewError(400, "Ungültige Upload-Kennung. Datei erneut auswählen.")
	}
	return id.String(), nil
}

// ebmlVint decodes an EBML variable-length size; n is 0 when b holds no valid vint.
func ebmlVint(b []byte) (size uint64, n int) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0
	}
	n = bits.LeadingZeros8(b[0]) + 1
	if len(b) < n {
		return 0, 0
	}
	size = uint64(b[0]) & (0xff >> n)
	for _, x := range b[1:n] {
		size = size<<8 | uint64(x)
	}
	return size, n
}

// validWebM checks the EBML magic and a DocType "webm" inside the EBML header.
func validWebM(data []byte) bool {
	if !bytes.HasPrefix(data, []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return false
	}
	size, n := ebmlVint(data[4:])
	if n == 0 || size > 1024 || uint64(len(data)-4-n) < size {
		return false
	}
	header := data[4+n : 4+n+int(size)]
	for i := 0; i+2 < len(header); i++ {
		if header[i] != 0x42 || header[i+1] != 0x82 {
			continue
		}
		size, n := ebmlVint(header[i+2:])
		if start := i + 2 + n; n > 0 && size == 4 && start+4 <= len(header) && string(header[start:start+4]) == "webm" {
			return true
		}
	}
	return false
}

// Name prefixes of the kinds the QDT Hilfe app sends as JSON (migration 144).
var portalUploadPrefixes = map[string]string{"screenshot": "Screenshot", "video": "Video", "eventlog": "Ereignisprotokoll", "problems": "Probleme"}

// validatePortalAttachment returns the file extension and MIME type for an accepted Hilfe-app upload.
func validatePortalAttachment(kind string, data []byte) (string, string, error) {
	switch kind {
	case "screenshot":
		format, err := validatePortalScreenshot(data)
		return format, "image/" + format, err
	case "video":
		if len(data) == 0 || len(data) > 8*1024*1024 {
			return "", "", fiber.NewError(400, "Ein WebM-Video bis 8 MiB senden.")
		}
		if !validWebM(data) {
			return "", "", fiber.NewError(400, "Ungültiges WebM-Video.")
		}
		return "webm", "video/webm", nil
	case "eventlog", "problems":
		label := "Das Ereignisprotokoll"
		if kind == "problems" {
			label = "Der Problembericht"
		}
		if len(data) == 0 || len(data) > 2*1024*1024 {
			return "", "", fiber.NewError(400, label+" muss zwischen 1 Byte und 2 MiB groß sein.")
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return "", "", fiber.NewError(400, label+" ist kein gültiger UTF-8-Text.")
		}
		return "txt", "text/plain; charset=utf-8", nil
	}
	return "", "", fiber.NewError(400, "Unbekannte Dateiart.")
}

// portalScreenshotUpload takes base64 JSON {data, request_id, kind}; kind defaults to screenshot.
func (s *Server) portalScreenshotUpload(c fiber.Ctx) error {
	var input struct {
		Data      []byte `json:"data"`
		RequestID string `json:"request_id"`
		Kind      string `json:"kind"`
	}
	// 8 MiB of video is about 10.7 MiB as base64 JSON; the service-desk guard allows 11 MiB.
	if len(c.Body()) > 11*1024*1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	if input.Kind == "" {
		input.Kind = "screenshot"
	}
	prefix, ok := portalUploadPrefixes[input.Kind]
	if !ok {
		return fiber.NewError(400, "Unbekannte Dateiart.")
	}
	requestID, err := uploadRequestID(input.RequestID)
	if err != nil {
		return err
	}
	ext, mimeType, err := validatePortalAttachment(input.Kind, input.Data)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	file := portalScreenshotFile{Kind: input.Kind, Name: prefix + "-" + now.Format("20060102-150405") + "." + ext, MIME: mimeType, Data: input.Data}
	return s.savePortalAttachment(c, requestID, file)
}

// portalAttachmentUpload takes the raw file as body: ?kind=file|diagnosis&name=… plus Idempotency-Key.
func (s *Server) portalAttachmentUpload(c fiber.Ctx) error {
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
	file := portalScreenshotFile{Kind: c.Query("kind", "file"), Name: name, MIME: attachmentMIME(name), Data: bytes.Clone(data)}
	switch file.Kind {
	case "file":
	case "diagnosis":
		// Technicians read the diagnosis inline, so it must be a plain JSON object.
		if len(data) > diagnosisMaxBytes || !strings.HasSuffix(strings.ToLower(name), ".json") || !json.Valid(data) || bytes.TrimSpace(data)[0] != '{' {
			return fiber.NewError(400, "Die Gerätediagnose muss eine JSON-Datei bis 2 MiB sein.")
		}
		file.MIME = "application/json"
	default:
		return fiber.NewError(400, "Ungültige Anhangsart.")
	}
	return s.savePortalAttachment(c, requestID, file)
}

// savePortalAttachment scans first, then stores. With S3 the row is reserved as 'uploading'
// (hidden) before the encrypted upload and announced only after it, so a crash leaves at
// most a reservation and an object that RunAttachmentScanner's janitor removes.
func (s *Server) savePortalAttachment(c fiber.Ctx, requestID string, file portalScreenshotFile) error {
	return s.saveTicketAttachment(c, requestID, file, portalContact(c).Email, func(tx *gorm.DB) (serviceRecord, error) { return s.portalLoad(tx, c, true) })
}

// saveTicketAttachment is the one upload pipeline for portal, Hilfe app and technicians:
// scan, reserve, store (S3 or PostgreSQL), announce. file.Staff marks technician uploads,
// which start internal and are announced only by the comment they are sent with.
func (s *Server) saveTicketAttachment(c fiber.Ctx, requestID string, file portalScreenshotFile, actor string, load func(*gorm.DB) (serviceRecord, error)) error {
	now := time.Now().UTC()
	file.Internal = file.Staff
	// Scan before storing so the uploader learns the verdict at once; failures are retried by RunAttachmentScanner.
	verdict := s.Scanner.Scan(c.Context(), file.Data)
	file.RequestID, file.Actor, file.CreatedAt = &requestID, actor, now
	file.ScanStatus, file.ScanSignature, file.ScannedAt = verdict.Status, verdict.Signature, &now
	if verdict.Status == avscan.Unscanned && s.Scanner.Configured() {
		file.ScanAttempts = 1
	}
	plain := file.Data
	file.Size, file.Storage = int64(len(plain)), "db"
	// Infected files are never uploaded; they stay blocked in PostgreSQL as before.
	if s.Attachments != nil && verdict.Status != avscan.Infected {
		key, err := s.Attachments.newObjectKey()
		if err != nil {
			return err
		}
		file.Storage, file.ObjectKey, file.Data = "uploading", &key, nil
	}
	created := false
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		record, err := load(tx)
		if err != nil {
			return err
		}
		var existing portalScreenshotFile
		err = tx.Table(portalScreenshotTable).Where("request_id=?", requestID).Take(&existing).Error
		if err == nil {
			if existing.RecordID == nil || *existing.RecordID != record.ID || existing.Actor != actor || existing.Staff != file.Staff || existing.Kind != file.Kind {
				return fiber.NewError(409, "Diese Upload-Kennung wurde bereits für eine andere Datei verwendet.")
			}
			if existing.Storage == "uploading" {
				return fiber.NewError(409, "Upload wird bereits verarbeitet. Bitte erneut versuchen.")
			}
			data, err := s.attachmentData(c.Context(), existing)
			if err != nil {
				return err
			}
			if !bytes.Equal(data, plain) {
				return fiber.NewError(409, "Diese Upload-Kennung wurde bereits für eine andere Datei verwendet.")
			}
			file = existing
			file.Size = int64(len(data))
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var usage struct{ Count, Bytes int64 }
		screenshot := file.Kind == "screenshot"
		if err := tx.Table(portalScreenshotTable).Select("count(*) AS count, coalesce(sum(coalesce(octet_length(data),size)),0) AS bytes").
			Where("record_id=? AND (kind='screenshot')=?", record.ID, screenshot).Scan(&usage).Error; err != nil {
			return err
		}
		if screenshot && usage.Count >= 20 {
			return fiber.NewError(429, "Pro Ticket sind bis zu 20 Screenshots möglich.")
		}
		if !screenshot && (usage.Count >= attachmentTicketFiles || usage.Bytes+file.Size > attachmentTicketBytes) {
			return fiber.NewError(429, "Pro Ticket sind bis zu 50 Dateien mit zusammen 100 MiB möglich.")
		}
		file.RecordID = &record.ID
		result := tx.Table(portalScreenshotTable).Clauses(clause.OnConflict{DoNothing: true}).Create(&file)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(409, "Upload wird bereits verarbeitet. Bitte erneut versuchen.")
		}
		created = true
		if file.Storage == "uploading" {
			return nil
		}
		return announcePortalAttachment(tx, actor, record, file, now)
	})
	if err == nil && created && file.Storage == "uploading" {
		err = s.finishAttachmentUpload(c.Context(), &file, plain, now)
	}
	if err != nil {
		return err
	}
	return c.Status(201).JSON(file)
}

// finishAttachmentUpload encrypts and uploads a reserved row, then announces it in the ticket.
// On failure it removes object and reservation, so the client can simply retry.
func (s *Server) finishAttachmentUpload(ctx context.Context, file *portalScreenshotFile, plain []byte, now time.Time) error {
	keyID, wrapped, err := s.Attachments.Put(ctx, *file.ObjectKey, file.ID, plain)
	if err == nil {
		err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var record serviceRecord
			if err := tx.Table("go_service_record").Where("id=?", *file.RecordID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&record).Error; err != nil {
				return err
			}
			result := tx.Table(portalScreenshotTable).Where("id=? AND storage='uploading'", file.ID).Updates(map[string]any{"storage": "s3", "key_id": keyID, "enc_key": wrapped})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("attachment reservation expired")
			}
			file.Storage, file.KeyID, file.EncKey = "s3", &keyID, wrapped
			return announcePortalAttachment(tx, file.Actor, record, *file, now)
		})
	}
	if err == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = s.Attachments.Delete(cleanup, *file.ObjectKey)
	_ = s.DB.WithContext(cleanup).Table(portalScreenshotTable).Where("id=? AND storage='uploading'", file.ID).Delete(&portalScreenshotFile{}).Error
	if s.Logger != nil {
		s.Logger.Warn("ticket attachment upload to S3 failed", "file_id", file.ID, "reason", err.Error())
	}
	return fiber.NewError(503, "Die Datei konnte nicht gespeichert werden. Bitte erneut versuchen.")
}

// announcePortalAttachment writes the ticket comment (or virus note), reopens and audits.
// Technician uploads only get the virus note (internal) and an audit entry: the comment they
// are sent with announces them, and the ticket version stays so "Senden als" is not refused.
func announcePortalAttachment(tx *gorm.DB, actor string, record serviceRecord, file portalScreenshotFile, now time.Time) error {
	if file.Staff {
		if file.ScanStatus == avscan.Infected {
			if err := recordInfectedAttachment(tx, file); err != nil {
				return err
			}
		}
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "add", Message: "Staff ticket attachment uploaded",
			AfterValue: map[string]any{"id": record.ID, "file_id": file.ID, "size": file.Size, "scan_status": file.ScanStatus}})
	}
	if file.ScanStatus == avscan.Infected {
		if err := recordInfectedAttachment(tx, file); err != nil {
			return err
		}
	} else {
		label := map[string]string{"screenshot": "Screenshot gesendet", "file": "Datei angehängt", "diagnosis": "Gerätediagnose angehängt",
			"video": "Video gesendet", "eventlog": "Ereignisprotokoll gesendet", "problems": "Problembericht gesendet"}[file.Kind]
		comment := serviceComment{Source: "portal", RecordID: record.ID, Body: fmt.Sprintf("%s: %s", label, file.Name), Author: actor, Public: true, CreatedAt: now}
		if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
			return err
		}
	}
	status := record.Status
	if status == "closed" {
		status = "open"
	}
	if err := tx.Table("go_service_record").Where("id=?", record.ID).Updates(map[string]any{"version": record.Version + 1, "updated_at": now, "status": status}).Error; err != nil {
		return err
	}
	return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "add", Message: "Customer portal attachment added",
		AfterValue: map[string]any{"id": record.ID, "file_id": file.ID, "kind": file.Kind, "size": file.Size}})
}

// attachmentData returns the plaintext of a row: from PostgreSQL, or fetched from S3,
// decrypted and verified. Rows still uploading have no content yet.
func (s *Server) attachmentData(ctx context.Context, file portalScreenshotFile) ([]byte, error) {
	switch {
	case file.Storage == "" || file.Storage == "db":
		return file.Data, nil
	case file.Storage != "s3" || file.ObjectKey == nil || file.KeyID == nil:
		return nil, fiber.ErrNotFound
	case s.Attachments == nil:
		return nil, fiber.NewError(503, "Der Anhangspeicher (S3) ist nicht konfiguriert.")
	}
	data, err := s.Attachments.Get(ctx, *file.ObjectKey, file.ID, *file.KeyID, file.EncKey, attachmentMaxBytes)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Error("ticket attachment could not be read from S3", "file_id", file.ID, "reason", err.Error())
		}
		return nil, fiber.NewError(502, "Die Datei konnte nicht aus dem Anhangspeicher geladen werden.")
	}
	return data, nil
}

// scanPortalAttachment records a verdict for one queued attachment; concurrent workers skip locked rows.
func (s *Server) scanPortalAttachment(ctx context.Context, id int64) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var file portalScreenshotFile
		err := tx.Table(portalScreenshotTable).Select("id,record_id,name,kind,data,storage,object_key,key_id,enc_key,scan_status,scan_attempts,staff,internal").
			Where("id=? AND scan_status IN ('pending','unscanned') AND storage<>'uploading'", id).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Take(&file).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		data, err := s.attachmentData(ctx, file)
		if err != nil {
			return err
		}
		result := s.Scanner.Scan(ctx, data)
		updates := map[string]any{"scan_status": result.Status, "scan_signature": result.Signature, "scanned_at": time.Now().UTC()}
		if result.Status == avscan.Unscanned && s.Scanner.Configured() {
			updates["scan_attempts"] = file.ScanAttempts + 1
		}
		if err := tx.Table(portalScreenshotTable).Where("id=?", id).Updates(updates).Error; err != nil {
			return err
		}
		if result.Status != avscan.Infected || file.RecordID == nil {
			return nil
		}
		file.ScanSignature = result.Signature
		return recordInfectedAttachment(tx, file)
	})
}

// recordInfectedAttachment tells customer and technicians in the ticket and writes the audit entry.
// For internal attachments the note is internal too.
func recordInfectedAttachment(tx *gorm.DB, file portalScreenshotFile) error {
	note := serviceComment{Source: "system", RecordID: *file.RecordID, Author: "Virenscanner", Public: !file.Internal, CreatedAt: time.Now().UTC(),
		Body: fmt.Sprintf("Virus gefunden: %s in Anhang %s. Die Datei wurde gesperrt und wird nicht ausgeliefert.", file.ScanSignature, file.Name)}
	if err := tx.Table("go_service_comment").Create(&note).Error; err != nil {
		return err
	}
	return audit.Write(tx, audit.Entry{Username: "virenscanner", ObjectType: "service_desk", Action: "virus_found", Message: "Infected ticket attachment blocked",
		AfterValue: map[string]any{"id": *file.RecordID, "file_id": file.ID, "kind": file.Kind, "name": file.Name, "signature": file.ScanSignature}})
}

// RunAttachmentScanner scans queued attachments, retries scanner failures with backoff and,
// with S3 storage, removes orphaned objects and stale upload reservations every 15 minutes.
func (s *Server) RunAttachmentScanner(ctx context.Context) error {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var swept time.Time
	for {
		if s.Attachments != nil && time.Since(swept) > 15*time.Minute {
			swept = time.Now()
			if err := s.sweepAttachmentObjects(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Warn("ticket attachment janitor failed", "reason", err.Error())
			}
			s.runArticleMediaWork(ctx, true)
		} else {
			s.runArticleMediaWork(ctx, false)
		}
		var ids []int64
		err := s.DB.WithContext(ctx).Table(portalScreenshotTable).Where(`storage<>'uploading' AND (scan_status='pending' OR (? AND scan_status='unscanned' AND scan_attempts<6
			AND (scanned_at IS NULL OR scanned_at < now() - make_interval(mins => power(2, scan_attempts)::int))))`, s.Scanner.Configured()).
			Order("id").Limit(20).Pluck("id", &ids).Error
		if err == nil {
			for _, id := range ids {
				if ctx.Err() == nil {
					_ = s.scanPortalAttachment(ctx, id)
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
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

// screenshotsOnly keeps the old screenshots/ paths to what the QDT Hilfe app can show:
// images, screen videos and text reports, never arbitrary files or diagnoses.
func screenshotsOnly(c fiber.Ctx) bool { return strings.Contains(c.Path(), "/screenshots/") }

const hilfeKinds = "kind IN ('screenshot','video','eventlog','problems')"

func (s *Server) portalScreenshots(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	record, err := s.screenshotRecord(c)
	if err != nil {
		return err
	}
	q := s.DB.WithContext(c.Context()).Table(portalScreenshotTable).
		Select("id,kind,name,mime,coalesce(octet_length(data),size) AS size,scan_status,scan_signature,scanned_at,created_at,staff,internal,comment_id").Where("record_id=? AND storage<>'uploading'", record.ID)
	if c.Locals("service_contact") != nil {
		q = q.Where("NOT internal") // portal and Hilfe app never see internal attachments
	}
	limit := attachmentTicketFiles + 20
	if screenshotsOnly(c) {
		q = q.Where(hilfeKinds)
	}
	files := []portalScreenshotFile{}
	if err := q.Order("id").Limit(limit).Find(&files).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": files, "scanner": s.Scanner.Configured()})
}

// attachmentServable is the single download gate for contacts, devices and technicians.
func attachmentServable(c fiber.Ctx, file portalScreenshotFile) error {
	switch file.ScanStatus {
	case avscan.Clean:
		return nil
	case avscan.Infected:
		return fiber.NewError(403, "Virus gefunden: "+file.ScanSignature+". Die Datei wird nicht ausgeliefert.")
	case avscan.Pending:
		return fiber.NewError(409, "Die Datei wird noch auf Viren geprüft. Bitte in einer Minute erneut versuchen.")
	}
	// Screenshots were fully decoded as PNG/JPEG on upload, so they stay viewable without a verdict.
	if file.Kind == "screenshot" {
		return nil
	}
	if c.Locals("service_contact") != nil {
		return fiber.NewError(409, "Die Datei konnte nicht auf Viren geprüft werden und wird deshalb nur dem QDT-Support angeboten.")
	}
	if c.Query("unscanned") != "1" {
		return fiber.NewError(409, "Die Datei wurde nicht auf Viren geprüft. Nur nach ausdrücklicher Bestätigung herunterladen.")
	}
	return nil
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
	q := s.DB.WithContext(c.Context()).Table(portalScreenshotTable).Where("id=? AND record_id=? AND storage<>'uploading'", id, record.ID)
	if c.Locals("service_contact") != nil {
		q = q.Where("NOT internal")
	}
	if screenshotsOnly(c) {
		q = q.Where(hilfeKinds)
	}
	var file portalScreenshotFile
	err = q.Take(&file).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := attachmentServable(c, file); err != nil {
		return err
	}
	if file.ScanStatus != avscan.Clean && file.Kind != "screenshot" {
		if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "download",
			Message: "Unscanned ticket attachment downloaded after confirmation", AfterValue: map[string]any{"id": record.ID, "file_id": file.ID, "scan_status": file.ScanStatus}}); err != nil {
			return err
		}
	}
	data, err := s.attachmentData(c.Context(), file)
	if err != nil {
		return err
	}
	c.Set("X-QDT-Scan", file.ScanStatus)
	return sendServiceFile(c, serviceChannelFile{Name: file.Name, MIME: file.MIME, Data: data})
}
