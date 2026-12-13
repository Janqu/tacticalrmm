package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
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

type serviceInbound struct {
	ID             int64     `json:"id" gorm:"primaryKey"`
	Mailbox        string    `json:"mailbox"`
	MessageID      string    `json:"message_id"`
	ConversationID string    `json:"conversation_id"`
	Sender         string    `json:"sender"`
	Subject        string    `json:"subject"`
	Body           string    `json:"body"`
	HasAttachments bool      `json:"has_attachments"`
	ReceivedAt     time.Time `json:"received_at"`
	RecordID       *int64    `json:"record_id"`
	State          string    `json:"state"`
	ImportError    string    `json:"import_error"`
	// See migration 136 and servicemail.SenderVerification.
	SenderVerification   string `json:"sender_verification" gorm:"default:unknown"`
	VerificationEnforced bool   `json:"verification_enforced"`
	ReviewApproved       bool   `json:"review_approved"`
}
type serviceMailbox struct {
	Mailbox       string     `json:"mailbox"`
	StartedAt     time.Time  `json:"started_at"`
	Cursor        string     `json:"-"`
	LastSuccessAt *time.Time `json:"last_success_at"`
}

func (s *Server) registerServiceMail(app *fiber.App) {
	app.Get("/service_desk/mail/", s.authenticate, serviceDeskAdminPermission, s.serviceMailStatus)
	rate := limiter.New(limiter.Config{Max: 6, Expiration: time.Minute, KeyGenerator: loginIP})
	s.registerServiceMicrosoft(app, rate)
	app.Post("/service_desk/mail/check/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMailAction)
	app.Post("/service_desk/mail/sync/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMailAction)
	app.Get("/service_desk/mail/folders/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMailFolders)
	app.Post("/service_desk/mail/:pk<regex(^[0-9]+$)>/import/", s.authenticate, serviceDeskAdminPermission, s.serviceMailImport)
	s.registerServiceMailReview(app)
}

func (s *Server) serviceMailFolders(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	config, err := s.serviceDeskConfig()
	if err != nil || config.Graph == nil || config.Graph.IMAP == nil {
		return fiber.NewError(400, "IMAP-Verbindung zuerst speichern und aktivieren.")
	}
	ctx, cancel := context.WithTimeout(c.Context(), 35*time.Second)
	defer cancel()
	folders, err := config.Graph.ListFolders(ctx)
	if err != nil {
		return fiber.NewError(502, "IMAP-Ordner konnten nicht geladen werden.")
	}
	return c.JSON(fiber.Map{"folders": folders})
}

func (c ServiceDeskConfig) incomingGraphs() []*servicemail.Graph {
	if c.Graph == nil {
		return nil
	}
	return append([]*servicemail.Graph{c.Graph}, c.Inboxes...)
}

func (s *Server) serviceMailAction(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var input struct {
		Mailbox string `json:"mailbox"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Postfach auswählen.")
	}
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.NewError(503, "Mail-Einstellungen konnten nicht geladen werden.")
	}
	var graph *servicemail.Graph
	for _, g := range config.incomingGraphs() {
		if g.Config.Mailbox == strings.ToLower(strings.TrimSpace(input.Mailbox)) {
			graph = g
			break
		}
	}
	if graph == nil {
		return fiber.NewError(400, "Dieses Postfach ist nicht aktiviert. Bitte zuerst die Einstellungen speichern.")
	}
	ctx, cancel := context.WithTimeout(c.Context(), 35*time.Second)
	defer cancel()
	if strings.HasSuffix(c.Path(), "/check/") {
		inbox, err := graph.CheckInbox(ctx)
		if err != nil {
			if s.Logger != nil {
				s.Logger.Warn("Service-desk mailbox check failed", "mailbox", graph.Config.Mailbox, "error", err)
			}
			return fiber.NewError(502, "Verbindung fehlgeschlagen. Mail-Zugang und Postfachberechtigungen prüfen.")
		}
		return c.JSON(fiber.Map{"mailbox": graph.Config.Mailbox, "inbox": inbox, "message": "Posteingang erreichbar. Es wurden keine E-Mails importiert oder versendet."})
	}
	worker := &Server{DB: s.DB, Logger: s.Logger, ServiceDesk: ServiceDeskConfig{Graph: graph, Inboxes: config.incomingGraphs(), PortalURL: config.PortalURL}}
	if err := worker.syncServiceMail(ctx); err != nil {
		if s.Logger != nil {
			s.Logger.Warn("Service-desk manual sync failed", "mailbox", graph.Config.Mailbox, "error", err)
		}
		return fiber.NewError(502, "Abruf fehlgeschlagen. Der bisherige Abrufstand bleibt erhalten.")
	}
	latest, err := s.serviceDeskConfig()
	if err != nil || latest.Graph != config.Graph {
		return fiber.NewError(409, "Die Einstellungen wurden während des Abrufs geändert. Bitte neu laden.")
	}
	if err := worker.importServiceMail(ctx); err != nil {
		return fiber.NewError(502, "E-Mails wurden abgerufen; die Ticketzuordnung muss erneut geprüft werden.")
	}
	return c.JSON(fiber.Map{"mailbox": graph.Config.Mailbox, "message": "Abruf durchgeführt. Zugeordnete Absender werden als Tickets übernommen; weitere Seiten folgen automatisch."})
}

func (s *Server) serviceMailStatus(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	config, err := s.serviceDeskConfig()
	if err != nil {
		return fiber.NewError(503, "Mail-Einstellungen konnten nicht geladen werden.")
	}
	rows := []serviceInbound{}
	page, _ := strconv.Atoi(c.Query("page", "1"))
	search := strings.TrimSpace(c.Query("search"))
	if page < 1 || page > 100000 || utf8.RuneCountInString(search) > 200 {
		return fiber.NewError(400, "Suchbegriff oder Seite prüfen.")
	}
	q := s.DB.WithContext(c.Context()).Table("go_service_inbound").Where("state='pending'")
	if box := c.Query("mailbox"); box != "" {
		address, err := normalizedServiceEmail(box)
		if err != nil {
			return err
		}
		q = q.Where("mailbox=?", address)
	}
	if search != "" {
		q = q.Where("strpos(lower(sender || chr(10) || subject || chr(10) || body),lower(?))>0", search)
	}
	var total, pending int64
	if err := q.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Table("go_service_inbound").Where("state='pending'").Count(&pending).Error; err != nil {
		return err
	}
	if err := q.Order("id DESC").Offset((page - 1) * 25).Limit(26).Find(&rows).Error; err != nil {
		return err
	}
	hasMore := len(rows) > 25
	if hasMore {
		rows = rows[:25]
	}
	mailboxes := []serviceMailbox{}
	if err := s.DB.WithContext(c.Context()).Table("go_service_mailbox").Find(&mailboxes).Error; err != nil {
		return err
	}
	var sending, failed int64
	if err := s.DB.WithContext(c.Context()).Table("go_service_outbound").Where("state='sending'").Count(&sending).Error; err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Table("go_service_outbound").Where("state='failed'").Count(&failed).Error; err != nil {
		return err
	}
	deliveries := []map[string]any{}
	if err := s.DB.WithContext(c.Context()).Table("go_service_outbound o").Joins("JOIN go_service_contact p ON p.id=o.recipient_id").Where("o.state IN ('pending','sending','failed')").Select("o.id,o.record_id,p.email,o.state,o.created_at,o.attempted_at").Order("o.id DESC").Limit(100).Find(&deliveries).Error; err != nil {
		return err
	}
	var routedFailed, routedSending int64
	if err := s.DB.WithContext(c.Context()).Table(serviceReplyTable).Where("channel='email' AND state='failed'").Count(&routedFailed).Error; err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Table(serviceReplyTable).Where("channel='email' AND state='sending'").Count(&routedSending).Error; err != nil {
		return err
	}
	routed := []map[string]any{}
	if err := s.DB.WithContext(c.Context()).Table(serviceReplyTable).Where("channel='email' AND state IN ('pending','sending','failed','cancelled')").Select("id,record_id,target AS email,mailbox,state,created_at,attempted_at").Order("id DESC").Limit(100).Find(&routed).Error; err != nil {
		return err
	}
	for _, entry := range routed {
		entry["id"] = fmt.Sprint("route-", entry["id"])
		deliveries = append(deliveries, entry)
	}
	failed += routedFailed
	sending += routedSending
	configured := []serviceMailbox{}
	for _, g := range config.incomingGraphs() {
		box := serviceMailbox{Mailbox: g.Config.Mailbox}
		for _, existing := range mailboxes {
			if existing.Mailbox == box.Mailbox {
				box = existing
				break
			}
		}
		configured = append(configured, box)
	}
	return c.JSON(fiber.Map{"enabled": config.Graph != nil, "pending": rows, "pending_count": pending, "pending_total": total, "page": page, "has_more": hasMore, "mailboxes": configured, "deliveries": deliveries, "failed_deliveries": failed, "uncertain_deliveries": sending})
}

// RunServiceDeskMail must run in one chosen service, never implicitly on an API read.
func (s *Server) RunServiceDeskMail(ctx context.Context) error {
	if s.ServiceDesk.Graph == nil && s.ServiceDesk.Settings == nil {
		return nil
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		config, err := s.serviceDeskConfig()
		if err != nil && s.Logger != nil {
			s.Logger.Warn("Service-desk settings unavailable; mail processing paused")
		}
		if err == nil && config.Graph != nil {
			for _, graph := range config.Inboxes {
				latest, err := s.serviceDeskConfig()
				if err != nil || latest.Graph != config.Graph {
					break
				}
				incoming := &Server{DB: s.DB, Logger: s.Logger, ServiceDesk: ServiceDeskConfig{Graph: graph, Inboxes: config.incomingGraphs()}}
				if err := incoming.syncServiceMail(ctx); err != nil && s.Logger != nil {
					s.Logger.Warn("Additional service-desk inbox sync failed; checkpoint retained", "mailbox", graph.Config.Mailbox, "error", err)
				} else if err == nil {
					latest, configErr := s.serviceDeskConfig()
					if configErr == nil && latest.Graph == config.Graph {
						_ = incoming.importServiceMail(ctx)
					}
				}
			}
			worker := &Server{DB: s.DB, Logger: s.Logger, ServiceDesk: config}
			if err := worker.syncServiceMail(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
				s.Logger.Warn("Service-desk mailbox sync failed; checkpoint retained", "mailbox", config.Graph.Config.Mailbox, "error", err)
			}
			latest, configErr := s.serviceDeskConfig()
			if configErr == nil && latest.Graph == config.Graph {
				if err := worker.importServiceMail(ctx); err != nil && ctx.Err() == nil && s.Logger != nil {
					s.Logger.Warn("Service-desk inbound import failed", "mailbox", config.Graph.Config.Mailbox, "error", err)
				}
				for i := 0; i < 50; i++ {
					latest, err := s.serviceDeskConfig()
					if err != nil || latest.Graph != config.Graph {
						break
					}
					processed, err := worker.deliverServiceMail(ctx)
					if err != nil && ctx.Err() == nil && s.Logger != nil {
						s.Logger.Warn("Service-desk outbound processing failed")
					}
					if err != nil || !processed {
						break
					}
				}
			}
		}
		if err == nil && config.Graph != nil {
			for i := 0; i < 50; i++ {
				worker := &Server{DB: s.DB, Logger: s.Logger, ServiceDesk: config}
				processed, e := worker.deliverServiceChannelMail(ctx)
				if e != nil || !processed {
					break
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
func (s *Server) syncServiceMail(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	g := s.ServiceDesk.Graph
	if err := s.DB.WithContext(ctx).Exec("INSERT INTO go_service_mailbox(mailbox) VALUES(?) ON CONFLICT DO NOTHING", g.Config.Mailbox).Error; err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var box serviceMailbox
		result := tx.Table("go_service_mailbox").Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("mailbox=?", g.Config.Mailbox).Take(&box)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if result.Error != nil {
			return result.Error
		}
		previousCursor := box.Cursor
		imapCursor := strings.HasPrefix(previousCursor, "imap:") || strings.HasPrefix(previousCursor, "imap2:")
		if g.IMAP != nil && previousCursor != "" && !imapCursor || g.IMAP == nil && imapCursor {
			previousCursor = ""
		}
		page, err := g.Fetch(ctx, previousCursor)
		if err != nil {
			return err
		}
		for _, msg := range page.Messages {
			if (len(msg.Removed) > 0 && string(msg.Removed) != "null") || msg.IsDraft || msg.ReceivedAt.Before(box.StartedAt) {
				continue
			}
			if msg.ID == "" || msg.ReceivedAt.IsZero() {
				return errors.New("incomplete mailbox message; checkpoint retained")
			}
			sender, err := normalizedServiceEmail(msg.From.EmailAddress.Address)
			if err != nil {
				sender = ""
			}
			state := "pending"
			if sender == g.Config.Mailbox {
				state = "ignored"
			}
			for _, other := range s.ServiceDesk.incomingGraphs() {
				if sender == other.Config.Mailbox {
					state = "ignored"
				}
			}
			for _, h := range msg.Headers {
				if (strings.EqualFold(h.Name, "Auto-Submitted") && !strings.EqualFold(strings.TrimSpace(h.Value), "no")) || (strings.EqualFold(h.Name, "Precedence") && (strings.EqualFold(h.Value, "bulk") || strings.EqualFold(h.Value, "list") || strings.EqualFold(h.Value, "junk"))) {
					state = "ignored"
				}
			}
			in := serviceInbound{Mailbox: box.Mailbox, MessageID: msg.ID, ConversationID: msg.ConversationID, Sender: sender, Subject: msg.Subject, Body: msg.Text(), HasAttachments: msg.HasAttachments, ReceivedAt: msg.ReceivedAt, State: state,
				SenderVerification: msg.SenderVerification(g.TrustedAuthServID, g.IMAP == nil), VerificationEnforced: g.TrustedAuthServID != ""}
			if err := tx.Table("go_service_inbound").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "mailbox"}, {Name: "message_id"}}, DoNothing: true}).Create(&in).Error; err != nil {
				return err
			}
		}
		cursor := page.Next
		if cursor == "" {
			cursor = page.Delta
		}
		return tx.Table("go_service_mailbox").Where("mailbox=?", box.Mailbox).Updates(map[string]any{"cursor": cursor, "last_success_at": time.Now().UTC()}).Error
	})
}

var serviceTicketMarker = regexp.MustCompile(`\[QDT #([1-9][0-9]*)\]`)

func serviceAckBody(id int64) string {
	return "Ihre Anfrage wurde als Ticket #" + strconv.FormatInt(id, 10) + " erfasst. Antworten Sie auf diese E-Mail, um weitere Informationen zu ergänzen."
}

func serviceReplyID(subject string) int64 {
	match := serviceTicketMarker.FindStringSubmatch(subject)
	if len(match) != 2 {
		return 0
	}
	id, _ := strconv.ParseInt(match[1], 10, 64)
	return id
}
func (s *Server) importServiceMail(ctx context.Context) error {
	// Unknown senders stay in the admin queue until an explicit company mapping exists.
	for i := 0; i < 50; i++ {
		found := false
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var in serviceInbound
			result := tx.Table("go_service_inbound i").Joins("JOIN go_service_contact p ON p.email=i.sender AND p.enabled").Joins("JOIN clients_site site ON site.id=p.site_id AND site.client_id=p.client_id").Where("i.state='pending' AND i.import_error='' AND i.mailbox=?", s.ServiceDesk.Graph.Config.Mailbox).Select("i.*").Order("i.id").Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "i"}, Options: "SKIP LOCKED"}).Take(&in)
			if errors.Is(result.Error, gorm.ErrRecordNotFound) {
				return nil
			}
			if result.Error != nil {
				return result.Error
			}
			found = true
			var contact serviceContact
			if err := tx.Table("go_service_contact").Where("email=? AND enabled AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", in.Sender).Clauses(clause.Locking{Strength: "SHARE"}).Take(&contact).Error; err != nil {
				return err
			}
			var site struct{ ID int64 }
			if err := tx.Table("clients_site").Where("id=? AND client_id=?", contact.SiteID, contact.ClientID).Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
				return err
			}
			body := strings.TrimSpace(plainServiceText(in.Body))
			if in.HasAttachments {
				body += "\n\n[Anhänge dieser E-Mail befinden sich im Supportpostfach.]"
			}
			if body == "" {
				body = "(E-Mail ohne Textinhalt)"
			}
			var record serviceRecord
			q := portalVisible(tx, contact)
			if id := serviceReplyID(in.Subject); id > 0 {
				// A merged ticket's marker threads into the ticket it was merged into.
				q = q.Where("id=(SELECT COALESCE(merged_into_id,id) FROM go_service_record WHERE id=?)", id)
			} else if in.ConversationID != "" {
				q = q.Where("id IN (SELECT record_id FROM go_service_inbound WHERE mailbox=? AND conversation_id=? AND state='imported')", in.Mailbox, in.ConversationID)
			} else {
				q = q.Where("false")
			}
			lookup := q.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Take(&record)
			if lookup.Error != nil && !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
				return lookup.Error
			}
			if strings.ContainsRune(body, 0) || utf8.RuneCountInString(body) > 100000 || (record.ID != 0 && utf8.RuneCountInString(body) > 10000) {
				return tx.Table("go_service_inbound").Where("id=?", in.ID).Update("import_error", "E-Mail überschreitet die Ticket-/Kommentarlänge oder enthält ungültige Zeichen; manuell im Postfach prüfen.").Error
			}
			verification := in.SenderVerification
			if in.ReviewApproved {
				verification = "approved"
			} else if in.VerificationEnforced && verification != servicemail.VerifyPass {
				// A forged From must not reach a ticket, reopen it or trigger an acknowledgement.
				return serviceQueueMailReview(tx, in, body, contact, record.ID)
			}
			now := time.Now().UTC()
			if record.ID == 0 {
				title := strings.TrimSpace(strings.ReplaceAll(in.Subject, "\x00", ""))
				if title == "" {
					title = "E-Mail-Anfrage"
				}
				if utf8.RuneCountInString(title) > 200 {
					title = string([]rune(title)[:200])
				}
				record = serviceRecord{Kind: "tickets", SiteID: contact.SiteID, Title: title, Body: body, Status: "open", Priority: "normal", Version: 1, Author: contact.Email, PortalVisible: true, RequesterID: &contact.ID, PortalClientID: &contact.ClientID, CreatedAt: now, UpdatedAt: now}
				if err := tx.Table("go_service_record").Create(&record).Error; err != nil {
					return err
				}
				if err := tx.Table("go_service_record").Where("id=?", record.ID).Update("sender_verification", verification).Error; err != nil {
					return err
				}
				if err := serviceAutoAssign(tx, record.ID, "email"); err != nil {
					return err
				}
				if err := tx.Exec("INSERT INTO go_service_outbound(record_id,recipient_id,body) VALUES(?,?,?)", record.ID, contact.ID, serviceAckBody(record.ID)).Error; err != nil {
					return err
				}
			} else {
				comment := serviceComment{Source: "email", RecordID: record.ID, Body: body, Author: contact.Email, Public: true, CreatedAt: now}
				if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
					return err
				}
				if err := tx.Table("go_service_comment").Where("id=?", comment.ID).Update("sender_verification", verification).Error; err != nil {
					return err
				}
				status := record.Status
				if status == "closed" {
					status = "open"
				}
				if err := tx.Table("go_service_record").Where("id=?", record.ID).Updates(map[string]any{"version": record.Version + 1, "updated_at": now, "status": status}).Error; err != nil {
					return err
				}
				if err := serviceWatchEvent(tx, record.ID, contact.Email, "Neue Kundennachricht per E-Mail von "+contact.Email); err != nil {
					return err
				}
			}
			if err := tx.Table("go_service_inbound").Where("id=?", in.ID).Updates(map[string]any{"record_id": record.ID, "state": "imported"}).Error; err != nil {
				return err
			}
			return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "add", Message: "Microsoft 365 message imported", AfterValue: map[string]any{"id": record.ID, "inbound_id": in.ID, "sender_verification": verification}})
		})
		if err != nil {
			return err
		}
		if !found {
			break
		}
	}
	return nil
}
func (s *Server) deliverServiceMail(ctx context.Context) (bool, error) {
	var out struct {
		ID, RecordID, RecipientID int64
		Body, State               string
		Survey                    bool
		CreatedAt                 time.Time
	}
	var contact serviceContact
	var record serviceRecord
	var cc []string
	body := ""
	ready := false
	deliveryGraph := s.ServiceDesk.Graph
	claimed := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Table("go_service_outbound").Where("state='pending'").Order("id").Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Take(&out)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil
		}
		if result.Error != nil {
			return result.Error
		}
		claimed = true
		cancel := func() error {
			return tx.Table("go_service_outbound").Where("id=?", out.ID).Updates(map[string]any{"state": "cancelled", "completed_at": time.Now().UTC()}).Error
		}
		if time.Since(out.CreatedAt) > 24*time.Hour {
			return cancel()
		}
		result = tx.Table("go_service_contact").Where("id=? AND enabled AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", out.RecipientID).Take(&contact)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return cancel()
		}
		if result.Error != nil {
			return result.Error
		}
		result = portalVisible(tx, contact).Where("id=? AND requester_id=?", out.RecordID, contact.ID).Take(&record)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return cancel()
		}
		if result.Error != nil {
			return result.Error
		}
		var origin serviceInbound
		lookup := tx.Table("go_service_inbound").Where("record_id=? AND sender=? AND state='imported'", record.ID, contact.Email).Order("received_at DESC,id DESC").Take(&origin)
		if lookup.Error != nil && !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
			return lookup.Error
		}
		if lookup.Error == nil {
			deliveryGraph = nil
			for _, g := range s.ServiceDesk.incomingGraphs() {
				if g.Config.Mailbox == origin.Mailbox {
					deliveryGraph = g
				}
			}
			if deliveryGraph == nil {
				return cancel()
			}
		}
		var err error
		if !out.Survey {
			body = out.Body
			cc, err = serviceCC(tx, record.ID, contact.Email)
		} else if body, err = serviceSurveyBody(tx, record, s.ServiceDesk.PortalURL, time.Now().UTC()); err == nil && body == "" {
			return cancel()
		}
		if err != nil {
			return err
		}
		if err := tx.Table("go_service_outbound").Where("id=?", out.ID).Updates(map[string]any{"state": "sending", "attempted_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		ready = true
		return nil
	})
	if err != nil || !ready {
		return claimed, err
	}
	if s.ServiceDesk.PortalURL != "" && !out.Survey {
		portalLink := s.ServiceDesk.PortalURL + "/?ticket=" + strconv.FormatInt(record.ID, 10)
		if strings.HasPrefix(body, servicemail.RichPrefix) {
			link := html.EscapeString(portalLink)
			body += `<p>Kundenportal: <a href="` + link + `">` + link + `</a></p>`
		} else {
			body += "\n\nKundenportal: " + portalLink
		}
	}
	send := deliveryGraph.Send
	if out.Survey || out.Body == serviceAckBody(record.ID) {
		// Generated mail; public staff comments share this queue and stay unmarked.
		send = deliveryGraph.Notify
	}
	deliveryErr := send(ctx, contact.Email, serviceMailSubject(record.ID, record.Title), body, cc...)
	state := "sent"
	if deliveryErr != nil {
		state = "failed"
	}
	// Graph acceptance is not recipient delivery; ambiguous sends are never replayed automatically.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return true, s.DB.WithContext(finishCtx).Table("go_service_outbound").Where("id=? AND state='sending'", out.ID).Updates(map[string]any{"state": state, "completed_at": time.Now().UTC()}).Error
}
