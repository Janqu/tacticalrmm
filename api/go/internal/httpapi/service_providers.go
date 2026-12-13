package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerServiceProviders(app *fiber.App) {
	s.registerServiceMedia(app)
	s.registerServiceReply(app)
	base := "/service_desk/channels/:provider"
	app.Post("/service_desk/channels/telegram/webhook/", s.serviceTelegramWebhook)
	app.Post("/service_desk/channels/twilio/webhook/", s.serviceTwilioWebhook)
	app.Get(base+"/settings/", s.authenticate, serviceDeskAdminPermission, s.serviceProviderSettings)
	app.Put(base+"/settings/", s.authenticate, serviceDeskAdminPermission, s.serviceProviderSettings)
	rate := limiter.New(limiter.Config{Max: 20, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Post("/service_desk/channels/telegram/register/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceTelegramRegister)
	app.Get(base+"/inbox/", s.authenticate, serviceDeskAdminPermission, s.serviceWhatsAppInbox)
	app.Post(base+"/inbox/:pk<regex(^[0-9]+$)>/import/", s.authenticate, serviceDeskAdminPermission, s.serviceWhatsAppImport)
	app.Get(base+"/tickets/:pk<regex(^[0-9]+$)>/", s.authenticate, ticketReadPermission, s.serviceWhatsAppThread)
	app.Post(base+"/tickets/:pk<regex(^[0-9]+$)>/reply/", s.authenticate, ticketWritePermission, rate, s.serviceWhatsAppReply)
}

func storeServiceMessage(tx *gorm.DB, row whatsappMessage) error {
	if row.Provider == "" {
		row.Provider = "meta"
	}
	result := tx.Table(whatsappTable).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "provider_id"}}, DoNothing: true}).Create(&row)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return nil
	}
	var prior whatsappMessage
	lookup := tx.Table(whatsappTable).Where("provider=? AND phone_id=? AND sender=? AND direction='in' AND state='imported' AND record_id IS NOT NULL AND id<>? AND sent_at BETWEEN ? AND ?", row.Provider, row.PhoneID, row.Sender, row.ID, row.SentAt.Add(-24*time.Hour), row.SentAt).Order("sent_at DESC,id DESC").Take(&prior)
	if errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
		return nil
	}
	if lookup.Error != nil {
		return lookup.Error
	}
	if utf8.RuneCountInString(row.Body) > 10000 {
		return nil
	}
	var record serviceRecord
	if err := tx.Table("go_service_record").Where("id=? AND kind='tickets'", prior.RecordID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&record).Error; err != nil {
		return err
	}
	comment := serviceComment{RecordID: record.ID, Body: plainServiceText(row.Body), Author: channelName(row.Provider) + " " + row.Sender, Public: false, CreatedAt: time.Now().UTC()}
	if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
		return err
	}
	status := record.Status
	if status == "closed" {
		status = "open"
	}
	if err := tx.Table("go_service_record").Where("id=?", record.ID).Updates(map[string]any{"status": status, "version": record.Version + 1, "updated_at": comment.CreatedAt}).Error; err != nil {
		return err
	}
	if err := serviceWatchEvent(tx, record.ID, comment.Author, "Neue Kundennachricht von "+comment.Author); err != nil {
		return err
	}
	if err := tx.Table(whatsappTable).Where("id=?", row.ID).Updates(map[string]any{"record_id": record.ID, "state": "imported"}).Error; err != nil {
		return err
	}
	return audit.Write(tx, audit.Entry{Username: "messaging-service", ObjectType: "service_desk", Action: "add", Message: channelName(row.Provider) + " reply received", AfterValue: map[string]any{"id": record.ID, "message_id": row.ID, "provider": row.Provider}})
}

func (s *Server) serviceTelegramWebhook(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	cfg, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	t := cfg.Telegram
	if t == nil {
		return fiber.ErrNotFound
	}
	if len(c.Body()) > 512*1024 || subtle.ConstantTimeCompare([]byte(c.Get("X-Telegram-Bot-Api-Secret-Token")), []byte(t.Secret)) != 1 {
		return fiber.ErrUnauthorized
	}
	var update struct {
		UpdateID *int64 `json:"update_id"`
		Message  *struct {
			ID       int64                   `json:"message_id"`
			Date     int64                   `json:"date"`
			Text     string                  `json:"text"`
			Caption  string                  `json:"caption"`
			Document telegramIncomingMedia   `json:"document"`
			Photo    []telegramIncomingMedia `json:"photo"`
			Chat     struct {
				ID   int64  `json:"id"`
				Type string `json:"type"`
			} `json:"chat"`
			From struct {
				ID    int64 `json:"id"`
				IsBot bool  `json:"is_bot"`
			} `json:"from"`
		} `json:"message"`
	}
	if json.Unmarshal(c.Body(), &update) != nil || update.UpdateID == nil || *update.UpdateID < 0 {
		return fiber.ErrBadRequest
	}
	m := update.Message
	if m == nil || m.Chat.Type != "private" || m.From.IsBot {
		return c.JSON(fiber.Map{"received": true})
	}
	if m.ID < 1 || m.Chat.ID < 1 || m.Chat.ID != m.From.ID || m.Date < 1 || m.Date > time.Now().Add(5*time.Minute).Unix() {
		return fiber.ErrBadRequest
	}
	refs := []servicemail.MediaRef{}
	if m.Document.ID != "" {
		d := m.Document
		refs = append(refs, servicemail.MediaRef{RemoteID: d.ID, Name: servicemail.MediaName(d.Name, d.MIME), MIME: d.MIME})
	} else if len(m.Photo) > 0 {
		d := m.Photo[len(m.Photo)-1]
		refs = append(refs, servicemail.MediaRef{RemoteID: d.ID, Name: "telegram-photo.jpg", MIME: "image/jpeg"})
	}
	body := m.Text
	if body == "" {
		body = "[Telegram: Nicht unterstützter Nachrichtentyp.]"
		if len(refs) > 0 {
			body = "[Dateianhang: " + refs[0].Name + "]"
		}
		if m.Caption != "" {
			body += "\n" + m.Caption
		}
	}
	if utf8.RuneCountInString(body) > 100000 || strings.ContainsRune(body, 0) {
		return fiber.ErrBadRequest
	}
	providerID := fmt.Sprintf("telegram-in:%s:%d", t.Account(), *update.UpdateID)
	row := whatsappMessage{Media: refs, Provider: "telegram", ProviderID: &providerID, PhoneID: t.Account(), Sender: strconv.FormatInt(m.Chat.ID, 10), Body: body, Direction: "in", State: "pending", SentAt: time.Unix(m.Date, 0).UTC()}
	if err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error { return storeServiceMessage(tx, row) }); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"received": true})
}

func (s *Server) serviceTwilioWebhook(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	cfg, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	t := cfg.TwilioWhatsApp
	if t == nil {
		return fiber.ErrNotFound
	}
	contentType, _, _ := mime.ParseMediaType(c.Get("Content-Type"))
	if contentType != "application/x-www-form-urlencoded" || len(c.Body()) > 512*1024 || len(c.Request().URI().QueryString()) != 0 {
		return fiber.ErrBadRequest
	}
	params, err := url.ParseQuery(string(c.Body()))
	if err != nil || !t.Verify(params, c.Get("X-Twilio-Signature")) {
		return fiber.ErrUnauthorized
	}
	for _, values := range params {
		if len(values) != 1 {
			return fiber.ErrBadRequest
		}
	}
	id, from := params.Get("MessageSid"), params.Get("From")
	if params.Get("AccountSid") != t.SID || params.Get("To") != t.From || !servicemail.TwilioMessageID.MatchString(id) || !servicemail.WhatsAppNumber.MatchString(from) {
		return fiber.ErrBadRequest
	}
	providerID := "twilio:" + id
	var count int64
	if err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("provider_id=?", providerID).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return c.Type("xml").SendString("<Response/>")
	}
	created, err := t.ReceivedAt(c.Context(), id, from)
	if err != nil {
		return fiber.NewError(502, "Twilio-Eingang konnte noch nicht bestätigt werden.")
	}
	refs := []servicemail.MediaRef{}
	number := params.Get("NumMedia")
	if number == "" {
		number = "0"
	}
	num, e := strconv.Atoi(number)
	if e != nil || num < 0 || num > 10 {
		return fiber.ErrBadRequest
	}
	for i := 0; i < num; i++ {
		remote := params.Get(fmt.Sprintf("MediaUrl%d", i))
		u, e := url.Parse(remote)
		if e != nil || u.Host != "api.twilio.com" || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/2010-04-01/Accounts/"+t.SID+"/Messages/"+id+"/Media/") {
			return fiber.ErrBadRequest
		}
		mime := params.Get(fmt.Sprintf("MediaContentType%d", i))
		refs = append(refs, servicemail.MediaRef{RemoteID: remote, Name: servicemail.MediaName("", mime), MIME: mime})
	}
	body := params.Get("Body")
	if params.Get("NumMedia") != "" && params.Get("NumMedia") != "0" {
		body += "\n[Dateianhang über Twilio WhatsApp]"
	}
	if strings.TrimSpace(body) == "" {
		body = "(WhatsApp-Nachricht ohne Text)"
	}
	if utf8.RuneCountInString(body) > 100000 || strings.ContainsRune(body, 0) {
		return fiber.ErrBadRequest
	}
	row := whatsappMessage{Media: refs, Provider: "twilio", ProviderID: &providerID, PhoneID: t.Account(), Sender: from, Body: body, Direction: "in", State: "pending", SentAt: created}
	if err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error { return storeServiceMessage(tx, row) }); err != nil {
		return err
	}
	return c.Type("xml").SendString("<Response/>")
}

func (s *Server) serviceTelegramRegister(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	cfg, err := s.serviceDeskConfig()
	if err != nil || cfg.Telegram == nil {
		return fiber.NewError(400, "Telegram zuerst speichern und aktivieren.")
	}
	if err := cfg.Telegram.Register(c.Context()); err != nil {
		return fiber.NewError(502, "Telegram-Webhook konnte nicht eingerichtet werden. Zugang und HTTPS-Adresse prüfen.")
	}
	return c.JSON(fiber.Map{"message": "Webhook bei Telegram registriert. Bereits wartende Updates werden beibehalten. Es wurde keine Kundennachricht gesendet."})
}
