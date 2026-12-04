package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type metaIncomingMedia struct {
	ID      string `json:"id"`
	Name    string `json:"filename"`
	MIME    string `json:"mime_type"`
	Caption string `json:"caption"`
}
type telegramIncomingMedia struct {
	ID   string `json:"file_id"`
	Name string `json:"file_name"`
	MIME string `json:"mime_type"`
}
type serviceMediaView struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	MIME  string `json:"mime"`
}

func mediaViews(refs []servicemail.MediaRef) []serviceMediaView {
	out := []serviceMediaView{}
	for i, r := range refs {
		out = append(out, serviceMediaView{i, r.Name, r.MIME})
	}
	return out
}

type serviceChannelFile struct {
	ID                       int64      `json:"id"`
	RecordID                 *int64     `json:"-"`
	MessageID                *int64     `json:"-"`
	MediaIndex               int        `json:"-"`
	Provider, Account, Actor string     `json:"-"`
	Name                     string     `json:"name"`
	MIME                     string     `json:"mime"`
	Data                     []byte     `json:"-"`
	TokenHash                string     `json:"-"`
	TokenUntil               *time.Time `json:"-"`
	CreatedAt                time.Time  `json:"-"`
}

const serviceFileTable = "go_service_channel_file"

type mediaMessenger interface {
	DownloadMedia(context.Context, servicemail.MediaRef) (servicemail.Media, error)
	SendMedia(context.Context, string, string, servicemail.Media, string) (string, error)
}
type templateMessenger interface {
	Templates(context.Context) ([]servicemail.MessageTemplate, bool, error)
	ApprovedTemplate(context.Context, string) (servicemail.MessageTemplate, error)
	SendTemplate(context.Context, string, servicemail.MessageTemplate, map[string]string) (string, error)
}

func (s *Server) registerServiceMedia(app *fiber.App) {
	base := "/service_desk/channels/:provider"
	rate := limiter.New(limiter.Config{Max: 20, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Post(base+"/tickets/:pk<regex(^[0-9]+$)>/files/", s.authenticate, ticketWritePermission, rate, s.serviceMediaUpload)
	app.Get(base+"/messages/:pk<regex(^[0-9]+$)>/media/:index<regex(^[0-9]+$)>/", s.authenticate, ticketReadPermission, rate, s.serviceMediaDownload)
	app.Get(base+"/templates/", s.authenticate, ticketWritePermission, rate, s.serviceMessageTemplates)
	// The only unauthenticated file path is a short-lived capability for Twilio's media fetcher.
	publicRate := limiter.New(limiter.Config{Max: 120, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Get("/service_desk/channel-media/:pk<regex(^[0-9]+$)>/", publicRate, s.serviceTwilioMedia)
	app.Head("/service_desk/channel-media/:pk<regex(^[0-9]+$)>/", publicRate, s.serviceTwilioMedia)
}
func (s *Server) serviceMediaUpload(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	provider, err := serviceProvider(c)
	if err != nil {
		return err
	}
	r, err := s.whatsappRecord(c)
	if err != nil {
		return err
	}
	cfg, err := s.serviceDeskConfig()
	if err != nil || cfg.messenger(provider) == nil {
		return fiber.ErrServiceUnavailable
	}
	client := cfg.messenger(provider)
	var latest whatsappMessage
	if err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("record_id=? AND provider=? AND phone_id=? AND direction='in'", r.ID, provider, client.Account()).Order("sent_at DESC").Take(&latest).Error; err != nil {
		return fiber.NewError(400, "Keine aktive Unterhaltung für diesen Anhang.")
	}
	if provider != "telegram" && time.Now().After(latest.SentAt.Add(24*time.Hour)) {
		return fiber.NewError(400, "Das Antwortfenster ist geschlossen.")
	}
	part, err := c.FormFile("file")
	if err != nil || part.Size > servicemail.MaxMediaBytes {
		return fiber.NewError(400, "Eine Datei bis 10 MiB auswählen; Bilder bis 5 MiB.")
	}
	input, err := part.Open()
	if err != nil {
		return fiber.ErrBadRequest
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, servicemail.MaxMediaBytes+1))
	if err != nil {
		return fiber.ErrBadRequest
	}
	media, err := servicemail.ValidateMedia(servicemail.Media{Name: part.Filename, Data: data})
	if err == nil {
		err = servicemail.ValidateMediaFor(provider, media, "")
	}
	if err != nil {
		return fiber.NewError(400, "Dateityp oder Inhalt nicht unterstützt: JPG, PNG, PDF, TXT, DOCX, XLSX, PPTX. Bilder bis 5 MiB, Dateien bis 10 MiB; Twilio ohne TXT.")
	}
	if verdict := s.Scanner.Scan(c.Context(), media.Data); verdict.Status == avscan.Infected {
		if err := s.auditInfectedChannelFile(c, r.ID, media.Name, verdict.Signature); err != nil {
			return err
		}
		return fiber.NewError(422, "Virus gefunden: "+verdict.Signature+". Die Datei wurde nicht gespeichert.")
	}
	now := time.Now().UTC()
	file := serviceChannelFile{RecordID: &r.ID, Provider: provider, Account: client.Account(), Actor: principal(c).User.Username, Name: media.Name, MIME: media.MIME, Data: media.Data, CreatedAt: now}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// Serialise draft quotas per actor, including concurrent uploads.
		if e := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", "service-file:"+file.Actor).Error; e != nil {
			return e
		}
		if e := tx.Table(serviceFileTable).Where("actor=? AND message_id IS NULL AND created_at<?", file.Actor, now.Add(-24*time.Hour)).Delete(&serviceChannelFile{}).Error; e != nil {
			return e
		}
		var count int64
		if e := tx.Table(serviceFileTable).Where("actor=? AND message_id IS NULL", file.Actor).Count(&count).Error; e != nil {
			return e
		}
		if count >= 10 {
			return fiber.NewError(429, "Zu viele offene Datei-Entwürfe. Später erneut versuchen.")
		}
		return tx.Table(serviceFileTable).Create(&file).Error
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(file)
}
func (s *Server) serviceMediaDownload(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	provider, err := serviceProvider(c)
	if err != nil {
		return err
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	index, e := strconv.Atoi(c.Params("index"))
	if e != nil || index < 0 || index > 9 {
		return fiber.ErrNotFound
	}
	var message whatsappMessage
	if err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("id=? AND provider=?", id, provider).Take(&message).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.ErrNotFound
		}
		return err
	}
	if message.RecordID == nil {
		if err := serviceDeskAdminPermissionCheck(c); err != nil {
			return err
		}
	} else {
		var count int64
		if err := serviceVisible(s.DB.WithContext(c.Context()), c, "tickets").Where("id=?", *message.RecordID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fiber.ErrNotFound
		}
	}
	if index >= len(message.Media) {
		return fiber.ErrNotFound
	}
	var file serviceChannelFile
	err = s.DB.WithContext(c.Context()).Table(serviceFileTable).Where("message_id=? AND media_index=?", id, index).Take(&file).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		cfg, e := s.serviceDeskConfig()
		if e != nil || cfg.messenger(provider) == nil || cfg.messenger(provider).Account() != message.PhoneID {
			return fiber.NewError(409, "Das zugehörige Anbieter-Konto ist nicht aktiv.")
		}
		client, ok := cfg.messenger(provider).(mediaMessenger)
		if !ok {
			return fiber.ErrServiceUnavailable
		}
		media, e := client.DownloadMedia(c.Context(), message.Media[index])
		if e != nil {
			return fiber.NewError(502, "Anhang konnte nicht geladen werden: möglicherweise abgelaufen, zu groß oder nicht unterstützter Dateityp.")
		}
		file = serviceChannelFile{MessageID: &id, MediaIndex: index, RecordID: message.RecordID, Provider: provider, Account: message.PhoneID, Name: media.Name, MIME: media.MIME, Data: media.Data, CreatedAt: time.Now().UTC()}
		err = s.DB.WithContext(c.Context()).Table(serviceFileTable).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "message_id"}, {Name: "media_index"}}, DoNothing: true}).Create(&file).Error
	}
	if err != nil {
		return err
	}
	if err := s.channelFileServable(c, file); err != nil {
		return err
	}
	return sendServiceFile(c, file)
}

// channelFileServable scans customer media on every download (at most 10 MiB) and
// applies the same rule as ticket attachments: infected never, unscanned only on request.
func (s *Server) channelFileServable(c fiber.Ctx, file serviceChannelFile) error {
	verdict := s.Scanner.Scan(c.Context(), file.Data)
	c.Set("X-QDT-Scan", verdict.Status)
	switch verdict.Status {
	case avscan.Clean:
		return nil
	case avscan.Infected:
		var record int64
		if file.RecordID != nil {
			record = *file.RecordID
		}
		if err := s.auditInfectedChannelFile(c, record, file.Name, verdict.Signature); err != nil {
			return err
		}
		return fiber.NewError(403, "Virus gefunden: "+verdict.Signature+". Die Datei wird nicht ausgeliefert.")
	}
	if c.Query("unscanned") != "1" {
		return fiber.NewError(409, "Die Datei wurde nicht auf Viren geprüft. Nur nach ausdrücklicher Bestätigung herunterladen.")
	}
	return nil
}

func (s *Server) auditInfectedChannelFile(c fiber.Ctx, record int64, name, signature string) error {
	return audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "virus_found",
		Message: "Infected channel file blocked", AfterValue: map[string]any{"id": record, "name": name, "signature": signature}})
}

// Reuse the admin predicate without calling a middleware's Next chain.
func serviceDeskAdminPermissionCheck(c fiber.Ctx) error {
	p := principal(c)
	if p == nil || p.User.IsInstallerUser || p.User.AgentID != nil || !p.Can("") {
		return fiber.ErrForbidden
	}
	return nil
}
func sendServiceFile(c fiber.Ctx, file serviceChannelFile) error {
	c.Set("Content-Type", file.MIME)
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Set("Cache-Control", "no-store")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
	c.Set("Content-Length", strconv.Itoa(len(file.Data)))
	if c.Method() == "HEAD" {
		c.Response().Header.SetContentLength(len(file.Data))
		return nil
	}
	return c.Send(file.Data)
}
func (s *Server) serviceTwilioMedia(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id, err := identifier(c)
	if err != nil {
		return fiber.ErrNotFound
	}
	token := c.Query("media_token")
	if len(token) != 64 {
		return fiber.ErrNotFound
	}
	hash := sha256.Sum256([]byte(token))
	var file serviceChannelFile
	if err := s.DB.WithContext(c.Context()).Table(serviceFileTable).Where("id=? AND token_hash=? AND provider='twilio' AND message_id IS NOT NULL AND token_until>now()", id, hex.EncodeToString(hash[:])).Take(&file).Error; err != nil {
		return fiber.ErrNotFound
	}
	if subtle.ConstantTimeCompare([]byte(file.TokenHash), []byte(hex.EncodeToString(hash[:]))) != 1 {
		return fiber.ErrNotFound
	}
	var count int64
	if err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("id=? AND provider='twilio' AND direction='out' AND state IN ('sending','sent')", file.MessageID).Count(&count).Error; err != nil || count != 1 {
		return fiber.ErrNotFound
	}
	return sendServiceFile(c, file)
}
func newMediaCapability(fileID int64, webhookURL string) (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token := hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	u, err := url.Parse(webhookURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", "", errors.New("invalid media origin")
	}
	u.Path = fmt.Sprintf("/service_desk/channel-media/%d/", fileID)
	u.RawQuery = "media_token=" + token
	u.Fragment = ""
	return u.String(), hex.EncodeToString(hash[:]), nil
}
func (s *Server) serviceMessageTemplates(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	provider, err := serviceProvider(c)
	if err != nil {
		return err
	}
	cfg, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	client, ok := cfg.messenger(provider).(templateMessenger)
	if !ok {
		return fiber.NewError(400, "WhatsApp-Kanal zuerst aktivieren; bei Meta zusätzlich die Business-Account-ID speichern.")
	}
	list, more, err := client.Templates(c.Context())
	if err != nil {
		return fiber.NewError(502, "Vorlagen konnten nicht geladen werden. Konto, Business-Account-ID und Berechtigung für Vorlagen prüfen.")
	}
	return c.JSON(fiber.Map{"results": list, "has_more": more})
}
