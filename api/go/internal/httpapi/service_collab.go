package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Ticket collaboration: @mentions, presence (who has a ticket open or is
// replying) and the sensor context of sensor-alert tickets.

const (
	maxMentionsPerComment = 20
	// Views heartbeat every 15 s; a row older than this counts as gone.
	presenceTTL = 45 * time.Second
)

// A mention is "@username" after start, whitespace or an opening bracket.
// Usernames may hold dots and dashes; a trailing dot ends the sentence.
var mentionPattern = regexp.MustCompile(`(?:^|[\s(\[])@([A-Za-z0-9_][A-Za-z0-9_.@+\-]{0,149})`)

// parseMentions returns the distinct mentioned usernames in order, lower case.
func parseMentions(body string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionPattern.FindAllStringSubmatch(body, -1) {
		name := strings.ToLower(strings.TrimRight(m[1], ".-"))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
		if len(out) == maxMentionsPerComment {
			break
		}
	}
	return out
}

// recordMentions stores a mention for every technician named in the comment
// who may work the ticket's site, and makes them watchers. Unknown names and
// the author are ignored: a mention is a notification, never an error.
func recordMentions(tx *gorm.DB, r serviceRecord, commentID int64, actor, body string) error {
	names := parseMentions(body)
	if len(names) == 0 {
		return nil
	}
	var users []struct {
		ID       int64
		Username string
	}
	if err := tx.Table("accounts_user").Select("id,username").Where("lower(username) IN ? AND is_active AND NOT is_installer_user AND agent_id IS NULL", names).Scan(&users).Error; err != nil {
		return err
	}
	for _, u := range users {
		if strings.EqualFold(u.Username, actor) {
			continue
		}
		if _, err := serviceAssignable(tx, u.ID, r.SiteID); serviceUnavailable(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := tx.Table("go_service_mention").Clauses(clause.OnConflict{DoNothing: true}).
			Create(map[string]any{"record_id": r.ID, "comment_id": commentID, "user_id": u.ID, "actor": actor}).Error; err != nil {
			return err
		}
		// Watchers keep the mentioned colleague informed about later changes;
		// the 50-watcher cap of serviceWatcherAdd still applies.
		if err := tx.Exec(`INSERT INTO go_service_watcher(record_id,user_id) SELECT ?,? WHERE (SELECT count(*) FROM go_service_watcher WHERE record_id=?) < 50
 AND NOT EXISTS(SELECT 1 FROM go_service_watcher WHERE record_id=? AND user_id=?)`, r.ID, u.ID, r.ID, r.ID, u.ID).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) registerServiceCollab(app *fiber.App) {
	app.Get("/service_desk/mentions/", s.authenticate, ticketReadPermission, s.serviceMentions)
	app.Post("/service_desk/mentions/seen/", s.authenticate, ticketReadPermission, s.serviceMentionsSeen)
	app.Post("/service_desk/:kind/:pk<regex(^[0-9]+$)>/presence/", s.authenticate, serviceRecordReadPermission, s.servicePresence)
}

type serviceMentionRow struct {
	ID        int64     `json:"id"`
	RecordID  int64     `json:"record_id"`
	CommentID int64     `json:"comment_id"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	Actor     string    `json:"actor"`
	ActorName string    `json:"actor_display_name"`
	Excerpt   string    `json:"excerpt"`
	CreatedAt time.Time `json:"created_at"`
}

// serviceMentions lists the caller's unseen mentions on tickets still in scope.
func (s *Server) serviceMentions(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	visible := serviceVisible(db, c, "tickets").Select("id")
	rows := []serviceMentionRow{}
	err := db.Raw(`SELECT m.id,m.record_id,m.comment_id,r.title,r.status,m.actor,m.created_at,left(cm.body,200) AS excerpt,
 COALESCE((SELECT `+staffDisplaySQL+` FROM accounts_user u WHERE u.username=m.actor LIMIT 1),m.actor) AS actor_name
 FROM go_service_mention m JOIN go_service_record r ON r.id=m.record_id JOIN go_service_comment cm ON cm.id=m.comment_id
 WHERE m.user_id=? AND m.seen_at IS NULL AND m.record_id IN (?) ORDER BY m.id DESC LIMIT 50`, principal(c).User.ID, visible).Scan(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"mentions": rows})
}

// serviceMentionsSeen marks the caller's mentions of one ticket (or all) seen.
func (s *Server) serviceMentionsSeen(c fiber.Ctx) error {
	var input struct {
		RecordID int64 `json:"record_id"`
	}
	if len(c.Body()) > 256 || json.Unmarshal(c.Body(), &input) != nil || input.RecordID < 0 {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	q := s.DB.WithContext(c.Context()).Table("go_service_mention").Where("user_id=? AND seen_at IS NULL", principal(c).User.ID)
	if input.RecordID > 0 {
		q = q.Where("record_id=?", input.RecordID)
	}
	if err := q.Update("seen_at", time.Now().UTC()).Error; err != nil {
		return err
	}
	return c.SendStatus(204)
}

type servicePresenceRow struct {
	UserID      int64     `json:"user_id"`
	Name        string    `json:"name"`
	DisplayName string    `json:"display_name"`
	Mode        string    `json:"mode"`
	SeenAt      time.Time `json:"seen_at"`
}

type servicePresenceResult struct {
	Others        []servicePresenceRow `json:"others"`
	LastCommentID int64                `json:"last_comment_id"`
	Version       int64                `json:"version"`
}

// servicePresence is the heartbeat of an open ticket: mode "viewing" or
// "typing" (writing a reply), "left" removes it. It answers who else is
// there and the newest comment, so the composer can warn before a second
// technician answers the same customer. Viewing a ticket marks its mentions
// of the caller seen.
func (s *Server) servicePresence(c fiber.Ctx) error {
	var input struct {
		Mode string `json:"mode"`
	}
	if len(c.Body()) > 256 || json.Unmarshal(c.Body(), &input) != nil || (input.Mode != "viewing" && input.Mode != "typing" && input.Mode != "left") {
		return fiber.NewError(400, "Modus muss viewing, typing oder left sein.")
	}
	me := principal(c).User.ID
	now := time.Now().UTC()
	result := servicePresenceResult{Others: []servicePresenceRow{}}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceLoad(tx, c, false)
		if err != nil {
			return err
		}
		if r.Kind != "tickets" {
			return fiber.NewError(405, "Nur für Tickets.")
		}
		if input.Mode == "left" {
			return tx.Exec("DELETE FROM go_service_presence WHERE record_id=? AND user_id=?", r.ID, me).Error
		}
		if err := tx.Exec(`INSERT INTO go_service_presence(record_id,user_id,mode,seen_at) VALUES(?,?,?,?)
 ON CONFLICT (record_id,user_id) DO UPDATE SET mode=EXCLUDED.mode,seen_at=EXCLUDED.seen_at`, r.ID, me, input.Mode, now).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE go_service_mention SET seen_at=? WHERE record_id=? AND user_id=? AND seen_at IS NULL", now, r.ID, me).Error; err != nil {
			return err
		}
		if err := tx.Raw(`SELECT p.user_id,u.username AS name,`+staffDisplaySQL+` AS display_name,p.mode,p.seen_at
 FROM go_service_presence p JOIN accounts_user u ON u.id=p.user_id
 WHERE p.record_id=? AND p.user_id<>? AND p.seen_at>? ORDER BY p.mode DESC,display_name`, r.ID, me, now.Add(-presenceTTL)).Scan(&result.Others).Error; err != nil {
			return err
		}
		result.Version = r.Version
		return tx.Raw("SELECT COALESCE(max(id),0) FROM go_service_comment WHERE record_id=?", r.ID).Scan(&result.LastCommentID).Error
	})
	if err != nil {
		return err
	}
	if input.Mode == "left" {
		return c.SendStatus(204)
	}
	return c.JSON(result)
}

// prunePresence drops heartbeats of views closed without "left".
func (s *Server) prunePresence(ctx context.Context, now time.Time) error {
	return s.DB.WithContext(ctx).Exec("DELETE FROM go_service_presence WHERE seen_at<?", now.Add(-10*time.Minute)).Error
}

// SendServiceMentions mails every mentioned technician once per mention.
func (s *Server) SendServiceMentions(ctx context.Context) error {
	db := s.DB.WithContext(ctx)
	var rows []struct {
		RecordID, UserID, SiteID int64
		Actor, Title, Body       string
	}
	// ponytail: at most once like the watcher mails; a failed mail is not retried.
	if err := db.Raw(`UPDATE go_service_mention m SET mailed_at=now() FROM go_service_record r, go_service_comment cm
 WHERE m.id IN (SELECT id FROM go_service_mention WHERE mailed_at IS NULL ORDER BY id LIMIT 200 FOR UPDATE SKIP LOCKED)
 AND r.id=m.record_id AND cm.id=m.comment_id
 RETURNING m.record_id,m.user_id,r.site_id,m.actor,r.title,cm.body`).Scan(&rows).Error; err != nil || len(rows) == 0 || !s.EmailDeliveriesEnabled {
		return err
	}
	core, err := readCore(db, false)
	if err != nil {
		return err
	}
	settings := coreMailSettings(core)
	if !settings.Configured() {
		return nil
	}
	for _, row := range rows {
		user, err := serviceAssignable(db, row.UserID, row.SiteID)
		if serviceUnavailable(err) {
			continue
		}
		if err != nil {
			return err
		}
		if user.Email == "" {
			continue
		}
		message := mailer.Message{
			Subject:       fmt.Sprintf("QDT RMM · %s hat dich in Ticket #%d erwähnt", row.Actor, row.RecordID),
			Body:          fmt.Sprintf("%s schreibt in Ticket #%d (%s):\n\n%s", row.Actor, row.RecordID, row.Title, serviceRMMText(row.Body, 2000)),
			Recipients:    []string{user.Email},
			AutoSubmitted: true,
		}
		if err := mailer.Send(ctx, settings, message); err != nil && s.Logger != nil {
			s.Logger.Error("Ticket mention mail failed", "ticket", row.RecordID)
		}
	}
	return nil
}

type serviceSensorContext struct {
	AgentID     string          `json:"agent_id"`
	Sensor      string          `json:"sensor"`
	Subject     string          `json:"subject"`
	Metric      string          `json:"metric"`
	Value       *float64        `json:"value"`
	Text        string          `json:"text"`
	Unit        string          `json:"unit"`
	State       string          `json:"state"`
	Message     string          `json:"message"`
	Attrs       json.RawMessage `json:"attrs"`
	UpdatedAt   *time.Time      `json:"updated_at"`
	StateSince  *time.Time      `json:"state_since"`
	RecoveredAt *time.Time      `json:"recovered_at"`
}

// serviceSensorContexts returns the current reading of every sensor whose
// alert created this ticket.
func serviceSensorContexts(db *gorm.DB, recordID int64) ([]serviceSensorContext, error) {
	rows := []serviceSensorContext{}
	return rows, db.Raw(`SELECT a.agent_id,t.sensor,t.subject,t.metric,l.value,COALESCE(l.text,'') AS text,COALESCE(l.unit,'') AS unit,
 COALESCE(l.state,'unknown') AS state,COALESCE(l.message,'') AS message,COALESCE(l.attrs,'{}'::jsonb) AS attrs,l.updated_at,l.state_since,t.recovered_at
 FROM go_service_rmm_ticket t JOIN go_service_record r ON r.id=t.record_id JOIN agents_agent a ON a.id=r.agent_id
 LEFT JOIN qdt_sensor_latest l ON l.agent_id=r.agent_id AND l.sensor=t.sensor AND l.subject=t.subject AND l.metric=t.metric
 WHERE t.record_id=? AND t.sensor IS NOT NULL ORDER BY t.alert_id LIMIT 20`, recordID).Scan(&rows).Error
}

// linkSensorTicket copies the sensor key of an alert onto its ticket link.
func linkSensorTicket(tx *gorm.DB, alertID int64) error {
	return tx.Exec(`UPDATE go_service_rmm_ticket t SET sensor=l.sensor,subject=l.subject,metric=l.metric FROM qdt_sensor_latest l
 WHERE t.alert_id=? AND l.alert_id=t.alert_id AND t.sensor IS NULL`, alertID).Error
}
