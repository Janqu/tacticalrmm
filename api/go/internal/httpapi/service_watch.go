package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Watchers: staff users get a mail per change; contacts are Cc on public customer replies.
// Requester and assignee are implicit and never stored here.
type serviceWatcher struct {
	ID        int64  `json:"id"`
	UserID    *int64 `json:"user_id"`
	ContactID *int64 `json:"contact_id"`
	Name      string `json:"name"`
	Email     string `json:"email,omitempty"`
	// Staff watchers: "Vorname Nachname"; contacts: same as name.
	DisplayName string `json:"display_name"`
}

type serviceRating struct {
	Rating  int       `json:"rating"`
	Comment string    `json:"comment"`
	RatedAt time.Time `json:"rated_at"`
}

const serviceSurveyTTL = 14 * 24 * time.Hour

var serviceStatusNames = map[string]string{"open": "Offen", "progress": "In Bearbeitung", "waiting": "Wartet", "closed": "Geschlossen"}

func (s *Server) registerServiceWatch(app *fiber.App) {
	path := "/service_desk/:kind/:pk<regex(^[0-9]+$)>/watchers/"
	app.Post(path, s.authenticate, serviceRecordWritePermission, s.serviceWatcherAdd)
	app.Delete(path+":watcher<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.serviceWatcherRemove)
	app.Get("/service_desk/csat/", s.authenticate, ticketReadPermission, s.serviceCSATStats)
	app.Put("/service_desk/csat/", s.authenticate, serviceDeskAdminPermission, s.serviceCSATSettings)
}

// Runs inside registerServicePortal after the portal guard (X-Portal-Request on writes).
func (s *Server) registerPortalCSAT(app *fiber.App, base string, writeRate fiber.Handler) {
	surveyRate := limiter.New(limiter.Config{Max: 20, Expiration: 15 * time.Minute, KeyGenerator: loginIP})
	app.Post(base+"/survey/", surveyRate, s.portalSurvey)
	app.Post(base+"/tickets/:pk<regex(^[0-9]+$)>/rating/", s.portalAuthenticate, writeRate, s.portalRate)
}

func serviceWatchers(db *gorm.DB, id int64) ([]serviceWatcher, error) {
	rows := []serviceWatcher{}
	return rows, db.Raw(`SELECT w.id,w.user_id,w.contact_id,COALESCE(u.username,NULLIF(p.name,''),p.email) AS name,COALESCE(p.email,'') AS email,
 COALESCE(CASE WHEN u.id IS NOT NULL THEN `+staffDisplaySQL+` END,NULLIF(p.name,''),p.email) AS display_name
 FROM go_service_watcher w LEFT JOIN accounts_user u ON u.id=w.user_id LEFT JOIN go_service_contact p ON p.id=w.contact_id
 WHERE w.record_id=? ORDER BY w.contact_id IS NOT NULL,name,w.id`, id).Scan(&rows).Error
}

func serviceRatingFor(db *gorm.DB, id int64) (*serviceRating, error) {
	rows := []serviceRating{}
	if err := db.Raw("SELECT rating,comment,rated_at FROM go_service_csat WHERE record_id=? AND rating IS NOT NULL", id).Scan(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func serviceCSATEnabled(db *gorm.DB) (bool, error) {
	var enabled bool
	return enabled, db.Raw("SELECT COALESCE((SELECT enabled FROM go_service_csat_config),false)").Scan(&enabled).Error
}

func (s *Server) serviceWatcherAdd(c fiber.Ctx) error {
	var input struct {
		UserID    int64 `json:"user_id"`
		ContactID int64 `json:"contact_id"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || (input.UserID > 0) == (input.ContactID > 0) {
		return fiber.NewError(400, "Genau einen Benutzer oder Kontakt angeben.")
	}
	var rows []serviceWatcher
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceLoad(tx, c, true)
		if err != nil {
			return err
		}
		if r.Kind != "tickets" {
			return fiber.NewError(405, "Beobachter gibt es nur für Tickets.")
		}
		row := map[string]any{"record_id": r.ID}
		if input.UserID > 0 {
			// Same rule as assignment: the user must be able to work tickets at this site.
			if _, err := serviceAssignable(tx, input.UserID, r.SiteID); err != nil {
				return err
			}
			row["user_id"] = input.UserID
		} else {
			// Only enabled contacts of the ticket's own client; no free-form addresses.
			var count int64
			if err := tx.Table("go_service_contact").Where("id=? AND enabled AND client_id=(SELECT client_id FROM clients_site WHERE id=?)", input.ContactID, r.SiteID).Count(&count).Error; err != nil {
				return err
			}
			if count != 1 {
				return fiber.NewError(400, "Der Kontakt muss zum Kunden des Tickets gehören und freigeschaltet sein.")
			}
			row["contact_id"] = input.ContactID
		}
		var total int64
		if err := tx.Table("go_service_watcher").Where("record_id=?", r.ID).Count(&total).Error; err != nil {
			return err
		}
		if total >= 50 {
			return fiber.NewError(400, "Höchstens 50 Beobachter je Ticket.")
		}
		if err := tx.Table("go_service_watcher").Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
			return err
		}
		if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Ticket watcher added", AfterValue: map[string]any{"id": r.ID, "user_id": input.UserID, "contact_id": input.ContactID}}); err != nil {
			return err
		}
		rows, err = serviceWatchers(tx, r.ID)
		return err
	})
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) serviceWatcherRemove(c fiber.Ctx) error {
	watcher, err := strconv.ParseInt(c.Params("watcher"), 10, 64)
	if err != nil {
		return fiber.ErrNotFound
	}
	var rows []serviceWatcher
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceLoad(tx, c, true)
		if err != nil {
			return err
		}
		result := tx.Exec("DELETE FROM go_service_watcher WHERE id=? AND record_id=?", watcher, r.ID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.ErrNotFound
		}
		if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Ticket watcher removed", AfterValue: map[string]any{"id": r.ID, "watcher_id": watcher}}); err != nil {
			return err
		}
		rows, err = serviceWatchers(tx, r.ID)
		return err
	})
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

// serviceWatchEvent queues a staff notification. Tickets without staff watchers or
// assignee queue nothing; the actor is skipped when the mail goes out.
func serviceWatchEvent(tx *gorm.DB, id int64, actor, summary string) error {
	return tx.Exec(`INSERT INTO go_service_watch_event(record_id,actor,summary) SELECT id,?,? FROM go_service_record
 WHERE id=? AND kind='tickets' AND merged_into_id IS NULL AND (assignee_id IS NOT NULL OR EXISTS(SELECT 1 FROM go_service_watcher WHERE record_id=? AND user_id IS NOT NULL))`, actor, summary, id, id).Error
}

func serviceStatusEvent(tx *gorm.DB, id int64, actor, before, after string) error {
	if after == "" || after == before {
		return nil
	}
	return serviceWatchEvent(tx, id, actor, fmt.Sprintf("Status: %s → %s (%s)", serviceStatusNames[before], serviceStatusNames[after], actor))
}

// serviceCC lists Cc addresses for a public customer reply: enabled contacts of the ticket's client.
func serviceCC(tx *gorm.DB, id int64, recipient string) ([]string, error) {
	cc := []string{}
	return cc, tx.Raw(`SELECT p.email FROM go_service_watcher w JOIN go_service_contact p ON p.id=w.contact_id
 JOIN go_service_record r ON r.id=w.record_id JOIN clients_site s ON s.id=r.site_id
 WHERE w.record_id=? AND p.enabled AND p.client_id=s.client_id AND p.email<>? ORDER BY p.email`, id, recipient).Scan(&cc).Error
}

// SendServiceWatchEvents claims queued events and mails each staff watcher once per ticket.
func (s *Server) SendServiceWatchEvents(ctx context.Context) error {
	db := s.DB.WithContext(ctx)
	var events []struct {
		RecordID       int64
		Actor, Summary string
	}
	// ponytail: at most once; claimed events are gone even if the mail fails.
	if err := db.Raw("DELETE FROM go_service_watch_event WHERE id IN (SELECT id FROM go_service_watch_event ORDER BY id LIMIT 500 FOR UPDATE SKIP LOCKED) RETURNING record_id,actor,summary").Scan(&events).Error; err != nil || len(events) == 0 || !s.EmailDeliveriesEnabled {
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
	done := map[int64]bool{}
	for _, event := range events {
		if done[event.RecordID] {
			continue
		}
		done[event.RecordID] = true
		var r serviceRecord
		if err := db.Table("go_service_record").Select("id,site_id,title,assignee_id,merged_into_id").Where("id=? AND kind='tickets'", event.RecordID).Take(&r).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		if r.MergedIntoID != nil {
			continue
		}
		var users []int64
		if err := db.Table("go_service_watcher").Where("record_id=? AND user_id IS NOT NULL", r.ID).Pluck("user_id", &users).Error; err != nil {
			return err
		}
		if r.AssigneeID != nil {
			users = append(users, *r.AssigneeID)
		}
		sent := map[string]bool{}
		for _, id := range users {
			user, err := serviceAssignable(db, id, r.SiteID)
			if serviceUnavailable(err) {
				continue
			}
			if err != nil {
				return err
			}
			lines := []string{}
			for _, e := range events {
				if e.RecordID == r.ID && e.Actor != user.Username {
					lines = append(lines, e.Summary)
				}
			}
			if len(lines) == 0 || user.Email == "" || sent[user.Email] {
				continue
			}
			sent[user.Email] = true
			message := mailer.Message{Subject: fmt.Sprintf("QDT RMM · Ticket #%d aktualisiert", r.ID), Body: strings.Join(lines, "\n") + fmt.Sprintf("\n\nTicket #%d: %s", r.ID, r.Title), Recipients: []string{user.Email}, AutoSubmitted: true}
			if err := mailer.Send(ctx, settings, message); err != nil && s.Logger != nil {
				s.Logger.Error("Ticket watcher mail failed", "ticket", r.ID)
			}
		}
	}
	return nil
}

func serviceSurveyHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// serviceSurveyBody issues the one-time token for a closed ticket and returns the mail text,
// or "" when no survey may be sent (reopened, merged, already rated, no portal).
func serviceSurveyBody(tx *gorm.DB, r serviceRecord, portalURL string, now time.Time) (string, error) {
	if portalURL == "" || r.Status != "closed" || r.MergedIntoID != nil {
		return "", nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	result := tx.Exec("UPDATE go_service_csat SET token_hash=?,expires_at=? WHERE record_id=? AND rating IS NULL", serviceSurveyHash(token), now.Add(serviceSurveyTTL), r.ID)
	if result.Error != nil || result.RowsAffected != 1 {
		return "", result.Error
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Ihr Ticket #%d wurde abgeschlossen. Wie zufrieden waren Sie mit unserer Unterstützung?\n\n", r.ID)
	for i, label := range []string{"sehr unzufrieden", "unzufrieden", "neutral", "zufrieden", "sehr zufrieden"} {
		fmt.Fprintf(&b, "%d – %s: %s/#survey=%s&rating=%d\n", i+1, label, portalURL, token, i+1)
	}
	b.WriteString("\nAuf der Seite können Sie optional einen Kommentar hinterlassen. Der Link ist 14 Tage gültig und einmal verwendbar.")
	return b.String(), nil
}

func serviceRatingInput(body []byte, input any) error {
	if len(body) > 8192 || json.Unmarshal(body, input) != nil {
		return fiber.NewError(400, "Ungültige Bewertung.")
	}
	return nil
}

func validServiceRating(rating int, comment string) (string, error) {
	comment = strings.TrimSpace(comment)
	if rating < 1 || rating > 5 || utf8.RuneCountInString(comment) > 2000 || strings.ContainsRune(comment, 0) {
		return "", fiber.NewError(400, "Bewertung 1–5 und Kommentar mit höchstens 2000 Zeichen angeben.")
	}
	return comment, nil
}

// portalSurvey is the token-bound public endpoint. Without a rating it only describes the
// ticket (number and title); with a rating it consumes the token. First submission wins.
func (s *Server) portalSurvey(c fiber.Ctx) error {
	var input struct {
		Token   string `json:"token"`
		Rating  int    `json:"rating"`
		Comment string `json:"comment"`
	}
	if err := serviceRatingInput(c.Body(), &input); err != nil {
		return err
	}
	invalid := fiber.NewError(404, "Dieser Bewertungslink ist ungültig, abgelaufen oder wurde bereits verwendet.")
	if len(input.Token) != 43 {
		return invalid
	}
	if _, err := base64.RawURLEncoding.DecodeString(input.Token); err != nil {
		return invalid
	}
	db := s.DB.WithContext(c.Context())
	hash := serviceSurveyHash(input.Token)
	var ticket struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	}
	if err := db.Raw("SELECT r.id,r.title FROM go_service_csat q JOIN go_service_record r ON r.id=q.record_id WHERE q.token_hash=? AND q.expires_at>now() AND q.rating IS NULL", hash).Scan(&ticket).Error; err != nil {
		return err
	}
	if ticket.ID == 0 {
		return invalid
	}
	if input.Rating == 0 {
		return c.JSON(ticket)
	}
	comment, err := validServiceRating(input.Rating, input.Comment)
	if err != nil {
		return err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		result := tx.Exec("UPDATE go_service_csat SET rating=?,comment=?,rated_at=now(),token_hash=NULL WHERE token_hash=? AND expires_at>now() AND rating IS NULL", input.Rating, comment, hash)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return invalid
		}
		return audit.Write(tx, audit.Entry{Username: "survey", ObjectType: "service_desk", Action: "modify", Message: "Ticket rated by survey link", AfterValue: map[string]any{"id": ticket.ID, "rating": input.Rating}})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": ticket.ID, "title": ticket.Title, "rated": true})
}

// portalRate lets a signed-in contact rate a closed ticket they can see; first rating wins.
func (s *Server) portalRate(c fiber.Ctx) error {
	var input struct {
		Rating  int    `json:"rating"`
		Comment string `json:"comment"`
	}
	if err := serviceRatingInput(c.Body(), &input); err != nil {
		return err
	}
	comment, err := validServiceRating(input.Rating, input.Comment)
	if err != nil {
		return err
	}
	contact := portalContact(c)
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := s.portalLoad(tx, c, false)
		if err != nil {
			return err
		}
		enabled, err := serviceCSATEnabled(tx)
		if err != nil {
			return err
		}
		if !enabled || r.Status != "closed" || r.MergedIntoID != nil {
			return fiber.NewError(409, "Dieses Ticket kann nicht bewertet werden.")
		}
		result := tx.Exec(`INSERT INTO go_service_csat(record_id,rating,comment,rated_at) VALUES(?,?,?,now())
 ON CONFLICT(record_id) DO UPDATE SET rating=EXCLUDED.rating,comment=EXCLUDED.comment,rated_at=now(),token_hash=NULL WHERE go_service_csat.rating IS NULL`, r.ID, input.Rating, comment)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(409, "Dieses Ticket wurde bereits bewertet.")
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "modify", Message: "Ticket rated in customer portal", AfterValue: map[string]any{"id": r.ID, "rating": input.Rating}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"rating": input.Rating, "comment": comment})
}

type serviceCSATRow struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	Average float64 `json:"average"`
	Count   int64   `json:"count"`
}

func (s *Server) serviceCSATStats(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	enabled, err := serviceCSATEnabled(db)
	if err != nil {
		return err
	}
	rated := func(group string) ([]serviceCSATRow, error) {
		rows := []serviceCSATRow{}
		visible := serviceVisible(db, c, "tickets").Select("id")
		return rows, db.Table("go_service_csat q").Joins("JOIN go_service_record r ON r.id=q.record_id").Joins("JOIN clients_site s ON s.id=r.site_id").
			Joins("JOIN clients_client k ON k.id=s.client_id").Joins("LEFT JOIN accounts_user u ON u.id=r.assignee_id").
			Where("q.rating IS NOT NULL AND q.record_id IN (?)", visible).Select(group + ",round(avg(q.rating),2) AS average,count(*) AS count").
			Group("1,2").Order("2").Scan(&rows).Error
	}
	clients, err := rated("k.id,k.name")
	if err != nil {
		return err
	}
	assignees, err := rated("COALESCE(u.id,0) AS id,COALESCE(u.username,'') AS name")
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"enabled": enabled, "clients": clients, "assignees": assignees})
}

func (s *Server) serviceCSATSettings(c fiber.Ctx) error {
	var input struct {
		Enabled bool `json:"enabled"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Ungültige Einstellung.")
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE go_service_csat_config SET enabled=?", input.Enabled).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Service desk satisfaction surveys updated", AfterValue: input})
	})
	if err != nil {
		return err
	}
	return c.JSON(input)
}
