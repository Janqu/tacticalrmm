package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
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

type whatsappMessage struct {
	Media       []servicemail.MediaRef `json:"-" gorm:"serializer:json;type:jsonb;default:'[]'"`
	Attachments []serviceMediaView     `json:"attachments" gorm:"-"`
	PayloadHash string                 `json:"-"`
	TemplateRef string                 `json:"template_ref,omitempty"`
	ID          int64                  `json:"id"`
	Provider    string                 `json:"provider" gorm:"default:meta"`
	ProviderID  *string                `json:"-"`
	PhoneID     string                 `json:"-"`
	Sender      string                 `json:"sender"`
	Body        string                 `json:"body"`
	Direction   string                 `json:"direction"`
	State       string                 `json:"state"`
	RecordID    *int64                 `json:"record_id"`
	RequestID   *string                `json:"request_id,omitempty"`
	Actor       string                 `json:"actor"`
	SentAt      time.Time              `json:"sent_at"`
	CreatedAt   time.Time              `json:"created_at"`
}

const whatsappTable = "go_service_whatsapp_message"

func (s *Server) registerServiceWhatsApp(app *fiber.App) {
	base := "/service_desk/whatsapp"
	app.Get(base+"/webhook/", s.serviceWhatsAppWebhook)
	app.Post(base+"/webhook/", s.serviceWhatsAppWebhook)
	app.Get(base+"/settings/", s.authenticate, serviceDeskAdminPermission, s.serviceWhatsAppSettings)
	app.Put(base+"/settings/", s.authenticate, serviceDeskAdminPermission, s.serviceWhatsAppSettings)
	app.Get(base+"/inbox/", s.authenticate, serviceDeskAdminPermission, s.serviceWhatsAppInbox)
	app.Post(base+"/inbox/:pk<regex(^[0-9]+$)>/import/", s.authenticate, serviceDeskAdminPermission, s.serviceWhatsAppImport)
	app.Get(base+"/tickets/:pk<regex(^[0-9]+$)>/", s.authenticate, ticketReadPermission, s.serviceWhatsAppThread)
	rate := limiter.New(limiter.Config{Max: 20, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Post(base+"/tickets/:pk<regex(^[0-9]+$)>/reply/", s.authenticate, ticketWritePermission, rate, s.serviceWhatsAppReply)
}

func (s *Server) serviceWhatsAppWebhook(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	w := config.WhatsApp
	if w == nil {
		return fiber.ErrNotFound
	}
	if c.Method() == fiber.MethodGet {
		challenge := c.Query("hub.challenge")
		if c.Query("hub.mode") != "subscribe" || len(challenge) > 256 || challenge == "" || subtle.ConstantTimeCompare([]byte(c.Query("hub.verify_token")), []byte(w.VerifyToken)) != 1 {
			return fiber.ErrForbidden
		}
		return c.Type("txt").SendString(challenge)
	}
	if len(c.Body()) > 512*1024 || !w.Verify(c.Body(), c.Get("X-Hub-Signature-256")) {
		return fiber.ErrUnauthorized
	}
	var payload struct {
		Object string `json:"object"`
		Entry  []struct {
			Changes []struct {
				Field string `json:"field"`
				Value struct {
					Metadata struct {
						PhoneID string `json:"phone_number_id"`
					} `json:"metadata"`
					Messages []struct {
						ID, From, Timestamp, Type string
						Image                     metaIncomingMedia `json:"image"`
						Document                  metaIncomingMedia `json:"document"`
						Text                      struct {
							Body string `json:"body"`
						} `json:"text"`
					} `json:"messages"`
				} `json:"value"`
			} `json:"changes"`
		} `json:"entry"`
	}
	if json.Unmarshal(c.Body(), &payload) != nil || payload.Object != "whatsapp_business_account" {
		return fiber.ErrBadRequest
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		for _, entry := range payload.Entry {
			for _, change := range entry.Changes {
				if change.Field != "messages" || change.Value.Metadata.PhoneID != w.PhoneID {
					continue
				}
				for _, msg := range change.Value.Messages {
					seconds, err := strconv.ParseInt(msg.Timestamp, 10, 64)
					if err != nil || seconds < 1 || seconds > time.Now().Add(5*time.Minute).Unix() || len(msg.ID) > 512 || msg.ID == "" || !servicemail.WhatsAppID.MatchString(msg.From) {
						return fiber.ErrBadRequest
					}
					refs := []servicemail.MediaRef{}
					body := msg.Text.Body
					if msg.Type == "image" || msg.Type == "document" {
						m := msg.Image
						if msg.Type == "document" {
							m = msg.Document
						}
						if m.ID != "" {
							refs = append(refs, servicemail.MediaRef{RemoteID: m.ID, Name: servicemail.MediaName(m.Name, m.MIME), MIME: m.MIME})
							body = m.Caption
						}
					}
					if msg.Type != "text" && len(refs) == 0 {
						body = "[WhatsApp-Nachricht: Medien oder dieser Nachrichtentyp werden noch nicht übernommen.]"
					}
					if utf8.RuneCountInString(body) > 100000 || strings.ContainsRune(body, 0) {
						return fiber.ErrBadRequest
					}
					if strings.TrimSpace(body) == "" {
						body = "(WhatsApp-Nachricht ohne Text)"
						if len(refs) > 0 {
							body = "[Dateianhang: " + refs[0].Name + "]"
						}
					}
					row := whatsappMessage{Media: refs, Provider: "meta", ProviderID: &msg.ID, PhoneID: w.PhoneID, Sender: msg.From, Body: body, Direction: "in", State: "pending", SentAt: time.Unix(seconds, 0).UTC()}
					if err := storeServiceMessage(tx, row); err != nil {
						return err
					}

				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"received": true})
}

func (s *Server) serviceWhatsAppInbox(c fiber.Ctx) error {
	provider, err := serviceProvider(c)
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	rows := []whatsappMessage{}
	if err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("provider=? AND direction='in' AND state='pending'", provider).Order("id DESC").Limit(101).Find(&rows).Error; err != nil {
		return err
	}
	more := len(rows) > 100
	if more {
		rows = rows[:100]
	}
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	for i := range rows {
		rows[i].Attachments = mediaViews(rows[i].Media)
	}
	return c.JSON(fiber.Map{"enabled": config.messenger(provider) != nil, "results": rows, "has_more": more})
}

func (s *Server) serviceWhatsAppImport(c fiber.Ctx) error {
	provider, providerErr := serviceProvider(c)
	if providerErr != nil {
		return providerErr
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var input struct {
		SiteID int64 `json:"site_id"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || input.SiteID < 1 {
		return fiber.NewError(400, "Kundenstandort auswählen.")
	}
	var record serviceRecord
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var msg whatsappMessage
		if err := tx.Table(whatsappTable).Where("id=? AND provider=? AND direction='in'", id, provider).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&msg).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.ErrNotFound
			}
			return err
		}
		if msg.State != "pending" || msg.RecordID != nil {
			return fiber.NewError(409, "Nachricht bereits zugeordnet. Bitte aktualisieren.")
		}
		var site struct{ ID int64 }
		if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", input.SiteID).Select("x.id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.ErrNotFound
			}
			return err
		}
		now := time.Now().UTC()
		title := channelName(provider) + "-Anfrage " + msg.Sender
		record = serviceRecord{Kind: "tickets", SiteID: site.ID, Title: title, Body: msg.Body, Status: "open", Priority: "normal", Version: 1, Author: principal(c).User.Username, CreatedAt: now, UpdatedAt: now}
		if err := validateServiceRecord(&record); err != nil {
			return err
		}
		if err := tx.Table("go_service_record").Create(&record).Error; err != nil {
			return err
		}
		channel := provider
		if channel != "telegram" {
			channel = "whatsapp"
		}
		if err := serviceAutoAssign(tx, record.ID, channel); err != nil {
			return err
		}
		if err := tx.Table(whatsappTable).Where("id=?", id).Updates(map[string]any{"state": "imported", "record_id": record.ID}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: record.Author, ObjectType: "service_desk", Action: "add", Message: "WhatsApp message assigned to internal ticket", AfterValue: map[string]any{"id": record.ID, "message_id": id}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": record.ID, "site_id": record.SiteID})
}

func (s *Server) whatsappRecord(c fiber.Ctx) (serviceRecord, error) {
	id, err := identifier(c)
	if err != nil {
		return serviceRecord{}, err
	}
	var record serviceRecord
	err = serviceVisible(s.DB.WithContext(c.Context()), c, "tickets").Where("id=?", id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = fiber.ErrNotFound
	}
	return record, err
}

func (s *Server) serviceWhatsAppThread(c fiber.Ctx) error {
	provider, providerErr := serviceProvider(c)
	if providerErr != nil {
		return providerErr
	}
	c.Set("Cache-Control", "no-store")
	r, err := s.whatsappRecord(c)
	if err != nil {
		return err
	}
	rows := []whatsappMessage{}
	if err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("record_id=? AND provider=?", r.ID, provider).Order("id DESC").Limit(100).Find(&rows).Error; err != nil {
		return err
	}
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	var latest whatsappMessage
	client := config.messenger(provider)
	if client != nil {
		err := s.DB.WithContext(c.Context()).Table(whatsappTable).Where("record_id=? AND provider=? AND direction='in' AND phone_id=?", r.ID, provider, client.Account()).Order("sent_at DESC,id DESC").Take(&latest).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	canReply := client != nil && latest.ID != 0 && (provider == "telegram" || time.Now().Before(latest.SentAt.Add(24*time.Hour))) && principal(c).Can("can_manage_sites")
	var until *time.Time
	if provider != "telegram" && latest.ID != 0 {
		value := latest.SentAt.Add(24 * time.Hour)
		until = &value
	}
	for i := range rows {
		rows[i].Attachments = mediaViews(rows[i].Media)
	}
	return c.JSON(fiber.Map{"can_template": client != nil && latest.ID != 0 && provider != "telegram" && principal(c).Can("can_manage_sites"), "results": rows, "can_reply": canReply, "reply_until": until, "provider": provider, "label": channelName(provider), "max_length": channelMax(provider), "recipient": latest.Sender})
}

func (s *Server) serviceWhatsAppReply(c fiber.Ctx) error {
	provider, err := serviceProvider(c)
	if err != nil {
		return err
	}
	r, err := s.whatsappRecord(c)
	if err != nil {
		return err
	}
	var input struct {
		serviceWorkInput
		ExpectedRoute string            `json:"expected_route"`
		Consent       bool              `json:"consent"`
		Body          string            `json:"body"`
		RequestID     string            `json:"request_id"`
		FileID        int64             `json:"file_id"`
		TemplateID    string            `json:"template_id"`
		Variables     map[string]string `json:"variables"`
	}
	if len(c.Body()) > 20000 || json.Unmarshal(c.Body(), &input) != nil || len(input.RequestID) != 36 || input.FileID < 0 || len(input.TemplateID) > 600 || len(input.Variables) > 20 || strings.ContainsRune(input.Body, 0) || utf8.RuneCountInString(input.Body) > channelMax(provider) || (strings.TrimSpace(input.Body) == "" && input.FileID == 0 && input.TemplateID == "") || (input.TemplateID != "" && (input.FileID != 0 || input.Body != "")) {
		return fiber.NewError(400, "Antwort, Anhang oder Vorlage und Nachrichtenkennung prüfen.")
	}
	if err := input.serviceWorkInput.validate(); err != nil {
		return err
	}
	cfg, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	client := cfg.messenger(provider)
	if client == nil {
		return fiber.NewError(503, channelName(provider)+" ist nicht aktiviert.")
	}
	raw, _ := json.Marshal(struct {
		Body       string
		FileID     int64
		TemplateID string
		Variables  map[string]string
	}{input.Body, input.FileID, input.TemplateID, input.Variables})
	digest := sha256.Sum256(raw)
	if input.serviceWorkInput.requested() {
		work, _ := json.Marshal(struct {
			Payload string
			Minutes int
			Status  string
		}{string(raw), input.Minutes, input.Status})
		digest = sha256.Sum256(work)
	}
	payloadHash := hex.EncodeToString(digest[:])
	body, caption := input.Body, input.Body
	var tpl servicemail.MessageTemplate
	if input.TemplateID != "" {
		if !input.Consent {
			return fiber.NewError(400, "Einwilligung für WhatsApp-Benachrichtigungen bestätigen.")
		}
		sender, ok := client.(templateMessenger)
		if !ok {
			return fiber.NewError(400, "Dieser Kanal unterstützt keine WhatsApp-Vorlagen.")
		}
		tpl, err = sender.ApprovedTemplate(c.Context(), input.TemplateID)
		if err != nil {
			return fiber.NewError(400, "Die Textvorlage ist nicht freigegeben oder nicht mehr verfügbar. Vorlagen neu laden.")
		}
		body, err = servicemail.RenderTemplate(tpl, input.Variables)
		if err != nil {
			return fiber.NewError(400, "Alle Vorlagen-Platzhalter ausfüllen, jeweils höchstens 500 Zeichen ohne Zeilenumbrüche.")
		}
	}
	var file serviceChannelFile
	var media servicemail.Media
	if input.FileID != 0 {
		if err := s.DB.WithContext(c.Context()).Table(serviceFileTable).Where("id=? AND record_id=? AND provider=? AND account=? AND actor=?", input.FileID, r.ID, provider, client.Account(), principal(c).User.Username).Take(&file).Error; err != nil {
			return fiber.NewError(400, "Anhang gehört nicht zu diesem Ticket, Konto oder Benutzer.")
		}
		media = servicemail.Media{Name: file.Name, MIME: file.MIME, Data: file.Data}
		if servicemail.ValidateMediaFor(provider, media, caption) != nil {
			return fiber.NewError(400, "Dateibeschriftung prüfen: höchstens 1024 Zeichen. Twilio-Dokumente werden ohne Beschriftung versendet.")
		}
		if strings.TrimSpace(body) == "" {
			body = "[Dateianhang: " + file.Name + "]"
		}
	}
	var out whatsappMessage
	claimed := false
	mediaURL := ""
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if input.ExpectedRoute != "" || input.serviceWorkInput.requested() || input.ExpectedVersion > 0 {
			var locked serviceRecord
			if err := tx.Table("go_service_record").Where("id=?", r.ID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&locked).Error; err != nil {
				return err
			}
			if input.ExpectedRoute != "" {
				if err := checkServiceReply(tx, locked, cfg, input.ExpectedRoute, provider); err != nil {
					return err
				}
			}
			r = locked
		}
		var existing whatsappMessage
		lookup := tx.Table(whatsappTable).Where("request_id=?", input.RequestID).Take(&existing)
		if lookup.Error == nil {
			same := existing.PayloadHash == payloadHash
			if existing.PayloadHash == "" && !input.serviceWorkInput.requested() {
				same = existing.Body == input.Body && input.FileID == 0 && input.TemplateID == ""
			}
			if existing.RecordID == nil || *existing.RecordID != r.ID || existing.Actor != principal(c).User.Username || existing.Provider != provider || !same {
				return fiber.ErrConflict
			}
			out = existing
			return nil
		}
		if !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
			return lookup.Error
		}
		if _, err := input.serviceWorkInput.updates(r, time.Now().UTC()); err != nil {
			return err
		}
		var latest whatsappMessage
		if err := tx.Table(whatsappTable).Where("record_id=? AND provider=? AND direction='in' AND phone_id=?", r.ID, provider, client.Account()).Order("sent_at DESC,id DESC").Take(&latest).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(400, "Keine passende Unterhaltung.")
			}
			return err
		}
		if provider != "telegram" && input.TemplateID == "" && !time.Now().Before(latest.SentAt.Add(24*time.Hour)) {
			return fiber.NewError(400, "Das 24-Stunden-Antwortfenster ist geschlossen. Eine freigegebene WhatsApp-Vorlage verwenden oder auf eine Kundennachricht warten.")
		}
		out = whatsappMessage{Provider: provider, PhoneID: latest.PhoneID, Sender: latest.Sender, Body: body, Direction: "out", State: "sending", RecordID: &r.ID, RequestID: &input.RequestID, Actor: principal(c).User.Username, SentAt: time.Now().UTC(), PayloadHash: payloadHash, TemplateRef: input.TemplateID}
		if input.FileID != 0 {
			out.Media = []servicemail.MediaRef{{Name: file.Name, MIME: file.MIME}}
		}
		result := tx.Table(whatsappTable).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "request_id"}}, DoNothing: true}).Create(&out)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return fiber.NewError(409, "Nachricht wird bereits verarbeitet. Verlauf aktualisieren.")
		}
		if input.FileID != 0 {
			values := map[string]any{"message_id": out.ID}
			if provider == "twilio" {
				var hash string
				var e error
				mediaURL, hash, e = newMediaCapability(file.ID, cfg.TwilioWhatsApp.WebhookURL)
				if e != nil {
					return e
				}
				values["token_hash"] = hash
				values["token_until"] = time.Now().Add(time.Hour)
			}
			update := tx.Table(serviceFileTable).Where("id=? AND message_id IS NULL AND created_at>?", file.ID, time.Now().Add(-24*time.Hour)).Updates(values)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return fiber.NewError(409, "Anhang bereits verwendet oder abgelaufen. Datei erneut auswählen.")
			}
		}
		if err := serviceWatchEvent(tx, r.ID, out.Actor, "Antwort an den Kunden über "+channelName(provider)+" von "+out.Actor); err != nil {
			return err
		}
		if err := serviceStatusEvent(tx, r.ID, out.Actor, r.Status, input.Status); err != nil {
			return err
		}
		if input.serviceWorkInput.requested() {
			comment := serviceComment{RecordID: r.ID, Body: "Antwortversand über " + channelName(provider) + " angefordert.", Author: out.Actor, Minutes: input.Minutes, CreatedAt: out.SentAt}
			if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
				return err
			}
			updates, err := input.serviceWorkInput.updates(r, out.SentAt)
			if err != nil {
				return err
			}
			if err := tx.Table("go_service_record").Where("id=?", r.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
		claimed = true
		return audit.Write(tx, audit.Entry{Username: out.Actor, ObjectType: "service_desk", Action: "add", Message: channelName(provider) + " reply requested", AfterValue: map[string]any{"id": r.ID, "message_id": out.ID, "attachment": input.FileID != 0, "template": input.TemplateID != ""}})
	})
	if err != nil {
		return err
	}
	if claimed {
		var providerID string
		var sendErr error
		current, e := s.serviceDeskConfig()
		routeChanged := false
		if input.ExpectedRoute != "" {
			routeChanged = checkServiceReply(s.DB.WithContext(c.Context()), r, current, input.ExpectedRoute, provider) != nil
		}
		if e != nil || current.messenger(provider) != client || routeChanged {
			sendErr = errors.New("channel settings changed")
		} else if input.FileID != 0 {
			providerID, sendErr = client.(mediaMessenger).SendMedia(c.Context(), out.Sender, caption, media, mediaURL)
		} else if input.TemplateID != "" {
			providerID, sendErr = client.(templateMessenger).SendTemplate(c.Context(), out.Sender, tpl, input.Variables)
		} else {
			providerID, sendErr = client.Send(c.Context(), out.Sender, out.Body)
		}
		out.State = "sent"
		if sendErr != nil {
			out.State = "failed"
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 5*time.Second)
		defer cancel()
		updates := map[string]any{"state": out.State}
		if providerID != "" {
			updates["provider_id"] = providerID
		}
		if err := s.DB.WithContext(ctx).Table(whatsappTable).Where("id=? AND state='sending'", out.ID).Updates(updates).Error; err != nil {
			return err
		}
	}
	if out.State != "sent" {
		return fiber.NewError(409, "Versandergebnis nicht bestätigt. Verlauf prüfen; diese Nachrichtenkennung wird nicht erneut versendet.")
	}
	return c.JSON(fiber.Map{"id": out.ID, "state": out.State, "message": channelName(provider) + "-Antwort vom Anbieter angenommen."})
}
