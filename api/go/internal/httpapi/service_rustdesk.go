package httpapi

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// RustDesk-Sitzung aus einem Ticket: Der Klick merkt sich {Ticket, Gerät,
// Benutzer, Zeit}; nach Sitzungsende bucht sync-rustdesk die Dauer als
// Zeitbuchung und interne Notiz (GET /api/integration/sessions).

var rustDeskRecordingPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,195}\.(webm|mp4)$`)

type rustDeskSession struct {
	ID        int64     `json:"id"`
	DeviceID  string    `json:"device_id"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
	RMMUserID *string   `json:"rmm_user_id"`
	Recording *string   `json:"recording"`
}

func (s *Server) serviceRustDeskStart(c fiber.Ctx) error {
	p := principal(c)
	if c.Params("kind") != "tickets" || !remoteProxyPermissions(p, "vnc") {
		return errForbidden()
	}
	cfg, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	if cfg.Host == "" || cfg.Key == "" {
		return fiber.NewError(409, "RustDesk ist nicht eingerichtet.")
	}
	var dev struct {
		AgentID    string
		Hostname   string
		RustDeskID string `gorm:"column:rustdesk_id"`
		// Nur über den Hostnamen zugeordnet: die ID könnte zu einem anderen Gerät gehören.
		Guessed         bool
		ConsentRequired bool
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceLoad(tx, c, true)
		if err != nil {
			return err
		}
		if r.AgentID == nil {
			return fiber.NewError(409, "Dem Ticket ist kein Gerät zugeordnet.")
		}
		err = agentScope(tx.Table("qdt_rustdesk_device d").Joins("JOIN agents_agent a ON a.agent_id=d.agent_id").Joins("JOIN clients_site s ON s.id=a.site_id").Joins(remoteConsentJoins), c).
			Where("a.id=? AND a.site_id=? AND d.rustdesk_id IS NOT NULL", *r.AgentID, r.SiteID).Select("d.agent_id, a.hostname, d.rustdesk_id, COALESCE(d.match_source,'')='hostname' AS guessed, " + remoteConsentMode + "<>'off' AS consent_required").Take(&dev).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && !rustDeskIDPattern.MatchString(dev.RustDeskID) {
			return fiber.NewError(409, "Für dieses Gerät ist keine RustDesk-ID bekannt.")
		}
		if err != nil {
			return err
		}
		if dev.ConsentRequired {
			return fiber.NewError(409, remoteConsentBlocked)
		}
		if _, err := serviceAssignable(tx, p.User.ID, r.SiteID); err != nil {
			return err
		}
		return tx.Exec("INSERT INTO go_service_rustdesk_session(record_id,agent_id,rustdesk_id,user_id) VALUES(?,?,?,?)", r.ID, dev.AgentID, dev.RustDeskID, p.User.ID).Error
	})
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	result := fiber.Map{}
	password := ""
	if !dev.Guessed {
		if password, err = s.rustDeskSessionPassword(c.Context(), cfg, dev.AgentID, dev.Hostname, p.User.Username); err != nil {
			result["password_error"] = err.Error()
		}
	}
	result["url"] = rustDeskConnectURL(cfg, dev.RustDeskID, password)
	return c.JSON(result)
}

func rustDeskSessionMinutes(start, end time.Time) int {
	return max(1, int(math.Ceil(end.Sub(start).Seconds()/60)))
}

// rustDeskRecordingURL points at the recording in the RustDesk console; the
// file itself never passes through the RMM.
func rustDeskRecordingURL(cfg rustDeskSettings, file *string) string {
	base, err := url.Parse(cfg.API)
	if file == nil || !rustDeskRecordingPattern.MatchString(*file) || err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return ""
	}
	return strings.TrimRight(base.String(), "/") + "/?" + url.Values{"tab": {"records"}, "record": {*file}}.Encode()
}

// bookRustDeskSessions runs as a step of sync-rustdesk: finished sessions are
// matched to pending ticket links, pending links expire after 24 hours.
func (s *Server) bookRustDeskSessions(ctx context.Context, cfg rustDeskSettings, now time.Time, stats map[string]any) error {
	db := s.DB.WithContext(ctx)
	var sessions []rustDeskSession
	booked := 0
	// A RustDesk server without the endpoint must not break the device sync.
	if err := rustDeskGet(ctx, cfg, "api/integration/sessions", url.Values{"since": {now.Add(-25 * time.Hour).Format(time.RFC3339)}}, &sessions); err != nil {
		stats["sessions_error"] = err.Error()
	} else {
		var zoneName string
		db.Raw("SELECT default_time_zone FROM core_coresettings ORDER BY id LIMIT 1").Scan(&zoneName)
		zone, err := time.LoadLocation(zoneName)
		if err != nil {
			zone = time.UTC
		}
		for _, session := range sessions {
			ok, err := s.bookRustDeskSession(db, cfg, session, zone, now)
			if err != nil {
				return err
			}
			if ok {
				booked++
			}
		}
	}
	res := db.Exec("DELETE FROM go_service_rustdesk_session WHERE session_id IS NULL AND started_at < ?", now.Add(-24*time.Hour))
	stats["sessions_booked"], stats["sessions_expired"] = booked, res.RowsAffected
	return res.Error
}

func (s *Server) bookRustDeskSession(db *gorm.DB, cfg rustDeskSettings, rs rustDeskSession, zone *time.Location, now time.Time) (bool, error) {
	var userID int64 = -1
	if rs.RMMUserID != nil {
		if id, err := strconv.ParseInt(*rs.RMMUserID, 10, 64); err == nil {
			userID = id
		}
	}
	minutes := rustDeskSessionMinutes(rs.StartedAt, rs.EndedAt)
	if rs.ID < 1 || userID < 1 || !rustDeskIDPattern.MatchString(rs.DeviceID) || rs.EndedAt.Before(rs.StartedAt) || minutes > 1440 {
		return false, nil
	}
	booked := false
	err := db.Transaction(func(tx *gorm.DB) error {
		var link struct{ ID, RecordID, SiteID int64 }
		// The click comes first: the session must start within 30 minutes after it (2 minutes clock skew).
		if err := tx.Raw(`SELECT l.id, l.record_id, r.site_id FROM go_service_rustdesk_session l JOIN go_service_record r ON r.id=l.record_id
 WHERE l.session_id IS NULL AND l.rustdesk_id=? AND l.user_id=? AND l.started_at BETWEEN ? AND ? AND r.kind='tickets' AND r.merged_into_id IS NULL
 AND NOT EXISTS(SELECT 1 FROM go_service_rustdesk_session x WHERE x.session_id=?)
 ORDER BY l.started_at DESC LIMIT 1 FOR UPDATE OF l`, rs.DeviceID, userID, rs.StartedAt.Add(-30*time.Minute), rs.StartedAt.Add(2*time.Minute), rs.ID).Scan(&link).Error; err != nil || link.ID == 0 {
			return err
		}
		user, err := serviceAssignable(tx, userID, link.SiteID)
		var denied *fiber.Error
		if errors.As(err, &denied) {
			return nil // lost access to the site: no booking, the link expires
		}
		if err != nil {
			return err
		}
		start, end := rs.StartedAt.In(zone), rs.EndedAt.In(zone)
		summary := fmt.Sprintf("RustDesk-Sitzung %s–%s (%d Min.)", start.Format("15:04"), end.Format("15:04"), minutes)
		body := summary
		if ref := rustDeskRecordingURL(cfg, rs.Recording); ref != "" {
			body += "\nAufzeichnung: " + ref
		}
		entry := serviceTimeEntry{RecordID: link.RecordID, WorkDate: start.Format("2006-01-02"), Minutes: minutes, Description: summary, Author: user.Username}
		if err := tx.Create(&entry).Error; err != nil {
			return err
		}
		if err := tx.Table("go_service_comment").Create(&serviceComment{RecordID: link.RecordID, Body: body, Author: "system:rustdesk", Source: "system", CreatedAt: now}).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE go_service_record SET version=version+1, updated_at=? WHERE id=?", now, link.RecordID).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE go_service_rustdesk_session SET session_id=?, minutes=?, booked_at=? WHERE id=?", rs.ID, minutes, now, link.ID).Error; err != nil {
			return err
		}
		if err := serviceWatchEvent(tx, link.RecordID, user.Username, summary); err != nil {
			return err
		}
		booked = true
		return audit.Write(tx, audit.Entry{Username: user.Username, ObjectType: "service_desk", Action: "add", Message: "Ticket time entry added from RustDesk session", AfterValue: entry.auditValue()})
	})
	return booked, err
}
