package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
)

// Technician messages to one device, shown by the QDT Hilfe app (migration 106).
const (
	deviceMessageTitleMax = 120
	deviceMessageBodyMax  = 4000
	deviceMessageOpenMax  = 20 // unacknowledged, unexpired messages per device
	deviceMessageHoursMax = 24 * 30
)

type deviceMessage struct {
	ID        int64      `json:"id"`
	AgentID   int64      `json:"-"`
	SiteID    int64      `json:"-"`
	CreatedBy string     `json:"created_by"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Level     string     `json:"level"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	ReadAt    *time.Time `json:"read_at"`
	AckedAt   *time.Time `json:"acked_at"`
	AckedBy   *string    `json:"acked_by"`
}

func (deviceMessage) TableName() string { return "go_device_message" }

func (s *Server) registerDeviceMessages(app *fiber.App) {
	staff := "/service_desk/agents/:agent_id/messages/"
	app.Get(staff, s.authenticate, deviceMessageListPermission, s.deviceMessageList)
	app.Post(staff, s.authenticate, deviceMessageSendPermission, deviceMessageSendRate(), s.deviceMessageSend)
	// Device routes sit below the portal guard (no-store, X-Portal-Request on writes) and
	// accept only a device session: a personal portal login has no device to address.
	device := "/service_desk/portal/device/messages/"
	rate := deviceMessagePollRate()
	app.Get(device, s.authenticateServiceDevice, rate, s.deviceMessageInbox)
	for _, action := range []string{"read", "ack"} {
		app.Post(device+":pk<regex(^[0-9]+$)>/"+action+"/", s.authenticateServiceDevice, rate, s.deviceMessageMark(action == "ack"))
	}
}

func deviceMessageStaff(c fiber.Ctx) error {
	p := principal(c)
	if p.User.AgentID != nil || p.User.IsInstallerUser {
		return errForbidden()
	}
	return nil
}

// Listing needs the agent list right; site access is checked per agent in the handler.
func deviceMessageListPermission(c fiber.Ctx) error {
	if err := deviceMessageStaff(c); err != nil {
		return err
	}
	if !principal(c).Can("can_list_agents") {
		return errForbidden()
	}
	return c.Next()
}

// A message appears on the user's screen, so sending needs its own role right
// (migration 109) on top of seeing the agent; site access is checked in the handler.
func canSendDeviceMessages(p *accounts.Principal) bool {
	return p.Can("can_list_agents") && p.Can("can_send_device_messages")
}

func deviceMessageSendPermission(c fiber.Ctx) error {
	if err := deviceMessageStaff(c); err != nil {
		return err
	}
	if !canSendDeviceMessages(principal(c)) {
		return errForbidden()
	}
	return c.Next()
}

// ponytail: in-process limiter; per-replica counts if the service desk is ever scaled out.
func deviceMessageSendRate() fiber.Handler {
	return limiter.New(limiter.Config{Max: 20, Expiration: time.Minute, KeyGenerator: func(c fiber.Ctx) string {
		return fmt.Sprint(principal(c).User.ID, ":", principal(c).User.Username)
	}})
}

func deviceMessagePollRate() fiber.Handler {
	return limiter.New(limiter.Config{Max: 120, Expiration: time.Minute, KeyGenerator: func(c fiber.Ctx) string {
		return fmt.Sprint(*portalContact(c).AgentID)
	}})
}

type messageAgent struct {
	ID       int64
	SiteID   int64
	AgentID  string
	Hostname string
}

// staffMessageAgent resolves the path agent after the per-agent site check.
func (s *Server) staffMessageAgent(c fiber.Ctx) (messageAgent, error) {
	var agent messageAgent
	id, err := agentID(c)
	if err != nil {
		return agent, err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return agent, err
	}
	res := s.DB.WithContext(c.Context()).Table("agents_agent").Select("id,site_id,agent_id,hostname").Where("agent_id=?", id).Limit(1).Scan(&agent)
	if res.Error != nil {
		return agent, res.Error
	}
	if res.RowsAffected == 0 {
		return agent, agentNotFound()
	}
	return agent, nil
}

func (s *Server) deviceMessageList(c fiber.Ctx) error {
	agent, err := s.staffMessageAgent(c)
	if err != nil {
		return err
	}
	results := []deviceMessage{}
	if err := s.DB.WithContext(c.Context()).Where("agent_id=?", agent.ID).Order("created_at DESC, id DESC").Limit(100).Find(&results).Error; err != nil {
		return err
	}
	// can_send lets the web app offer the send dialog only to those who may use it.
	return c.JSON(fiber.Map{"results": results, "can_send": canSendDeviceMessages(principal(c))})
}

type deviceMessageInput struct {
	Title        string `json:"title"`
	Body         string `json:"body"`
	Level        string `json:"level"`
	ExpiresHours int    `json:"expires_hours"`
}

// normalize accepts plain text only: the device shows it as text, never as markup.
func (in *deviceMessageInput) normalize() error {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(strings.ReplaceAll(in.Body, "\r\n", "\n"))
	if in.Level == "" {
		in.Level = "info"
	}
	switch {
	case in.Title == "" || utf8.RuneCountInString(in.Title) > deviceMessageTitleMax || !utf8.ValidString(in.Title) || strings.IndexFunc(in.Title, unicode.IsControl) >= 0:
		return fiber.NewError(400, fmt.Sprintf("Bitte einen Titel mit höchstens %d Zeichen ohne Zeilenumbruch angeben.", deviceMessageTitleMax))
	case in.Body == "" || utf8.RuneCountInString(in.Body) > deviceMessageBodyMax || !utf8.ValidString(in.Body) || strings.IndexFunc(in.Body, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0:
		return fiber.NewError(400, fmt.Sprintf("Bitte einen Text mit höchstens %d Zeichen angeben.", deviceMessageBodyMax))
	case in.Level != "info" && in.Level != "wichtig":
		return fiber.NewError(400, "Stufe muss „info“ oder „wichtig“ sein.")
	case in.ExpiresHours < 0 || in.ExpiresHours > deviceMessageHoursMax:
		return fiber.NewError(400, "Die Gültigkeit darf höchstens 30 Tage betragen.")
	}
	return nil
}

func (s *Server) deviceMessageSend(c fiber.Ctx) error {
	var in deviceMessageInput
	if len(c.Body()) > 32*1024 || json.Unmarshal(c.Body(), &in) != nil {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	if err := in.normalize(); err != nil {
		return err
	}
	agent, err := s.staffMessageAgent(c)
	if err != nil {
		return err
	}
	actor := principal(c).User.Username
	message := deviceMessage{AgentID: agent.ID, SiteID: agent.SiteID, CreatedBy: actor, Title: in.Title, Body: in.Body, Level: in.Level}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// Serialize sends per device so the open-message cap holds under concurrency.
		if err := tx.Exec("SELECT 1 FROM agents_agent WHERE id=? FOR UPDATE", agent.ID).Error; err != nil {
			return err
		}
		var open int64
		if err := tx.Model(&deviceMessage{}).Where("agent_id=? AND acked_at IS NULL AND (expires_at IS NULL OR expires_at>now())", agent.ID).Count(&open).Error; err != nil {
			return err
		}
		if open >= deviceMessageOpenMax {
			return fiber.NewError(409, fmt.Sprintf("Auf diesem Gerät warten bereits %d unbestätigte Nachrichten.", open))
		}
		now := time.Now().UTC()
		message.CreatedAt = now
		if in.ExpiresHours > 0 {
			expires := now.Add(time.Duration(in.ExpiresHours) * time.Hour)
			message.ExpiresAt = &expires
		}
		if err := tx.Create(&message).Error; err != nil {
			return err
		}
		// The text itself stays out of the audit log; the message row keeps it.
		return audit.Write(tx, audit.Entry{
			Username: actor, Agent: &agent.Hostname, AgentID: &agent.AgentID, ObjectType: "agent", Action: "device_message",
			Message:   fmt.Sprintf("%s sent a %s message to %s.", actor, in.Level, agent.Hostname),
			DebugInfo: map[string]any{"message_id": message.ID, "level": in.Level, "title_length": utf8.RuneCountInString(in.Title), "body_length": utf8.RuneCountInString(in.Body), "ip": clientIP(c)},
		})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(message)
}

// deviceMessageScope limits every device query to the session's own agent and site.
func deviceMessageScope(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	contact := portalContact(c)
	return db.Model(&deviceMessage{}).Where("agent_id=? AND site_id=?", *contact.AgentID, contact.SiteID)
}

func (s *Server) deviceMessageInbox(c fiber.Ctx) error {
	results := []deviceMessage{}
	err := deviceMessageScope(s.DB.WithContext(c.Context()), c).
		Where("acked_at IS NULL AND (expires_at IS NULL OR expires_at>now())").
		Order("created_at, id").Limit(deviceMessageOpenMax).Find(&results).Error
	if err != nil {
		return err
	}
	out := make([]fiber.Map, 0, len(results))
	for _, m := range results {
		out = append(out, fiber.Map{"id": m.ID, "title": m.Title, "body": m.Body, "level": m.Level, "created_at": m.CreatedAt, "read_at": m.ReadAt})
	}
	return c.JSON(fiber.Map{"results": out})
}

func (s *Server) deviceMessageMark(ack bool) fiber.Handler {
	return func(c fiber.Ctx) error { return s.markDeviceMessage(c, ack) }
}

func (s *Server) markDeviceMessage(c fiber.Ctx, ack bool) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	updates := map[string]any{"read_at": gorm.Expr("COALESCE(read_at, now())")}
	if ack {
		var in struct {
			WindowsUser string `json:"windows_user"`
		}
		if len(c.Body()) > 2048 || (len(c.Body()) > 0 && json.Unmarshal(c.Body(), &in) != nil) {
			return fiber.NewError(400, "Ungültige Anfrage.")
		}
		user := strings.TrimSpace(in.WindowsUser)
		if utf8.RuneCountInString(user) > 256 || !utf8.ValidString(user) || strings.IndexFunc(user, unicode.IsControl) >= 0 {
			return fiber.NewError(400, "Ungültiger Benutzername.")
		}
		updates["acked_at"] = gorm.Expr("COALESCE(acked_at, now())")
		// The first acknowledgement wins; later ones from other sessions do not rewrite it.
		updates["acked_by"] = gorm.Expr("CASE WHEN acked_at IS NULL THEN ? ELSE acked_by END", nullIfEmpty(user))
	}
	res := deviceMessageScope(s.DB.WithContext(c.Context()), c).Where("id=?", id).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fiber.NewError(404, "Nachricht nicht gefunden.")
	}
	return c.SendStatus(204)
}

func nullIfEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
