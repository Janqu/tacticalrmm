package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/jobs"
	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ReportDeliveryStats struct {
	Due     int `json:"due"`
	Claimed int `json:"claimed"`
	Sent    int `json:"sent"`
	Failed  int `json:"failed"`
	Blocked int `json:"blocked"`
	Skipped int `json:"skipped"`
	// TonerReports is omitted on dry runs; the weekly toner mails ride on this job.
	TonerReports *TonerReportStats `json:"toner_reports,omitempty"`
}

// SendDueReports is explicitly invoked by the scheduled-jobs command. API
// startup never adopts existing Python delivery schedules automatically.
func (s *Server) SendDueReports(ctx context.Context, now time.Time, dryRun bool) (ReportDeliveryStats, error) {
	stats, err := s.sendDueReports(ctx, now, dryRun, mailer.Send, s.notifyReportChannels)
	if err != nil || dryRun {
		return stats, err
	}
	toner, err := s.sendTonerReports(ctx, now, mailer.Send)
	stats.TonerReports = &toner
	return stats, err
}

func (s *Server) sendDueReports(ctx context.Context, now time.Time, dryRun bool, send func(context.Context, mailer.Settings, mailer.Message) error, notify func(context.Context, reportDeliveryRow, string, string)) (ReportDeliveryStats, error) {
	now = now.UTC().Truncate(time.Microsecond)
	stats := ReportDeliveryStats{}
	var ids []int64
	if err := s.DB.WithContext(ctx).Table(reportDeliveryTable).Where("enabled AND next_run_at<=?", now).Order("name,id").Pluck("id", &ids).Error; err != nil {
		return stats, err
	}
	stats.Due = len(ids)
	if dryRun {
		return stats, nil
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		var row reportDeliveryRow
		claimed := false
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			err := tx.Table(reportDeliveryTable).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Where("id=? AND enabled AND next_run_at<=?", id, now).Take(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			next, err := jobs.NextReportOccurrence(row.schedule(), now)
			if err != nil {
				return err
			}
			if err := tx.Table(reportDeliveryTable).Where("id=?", id).Updates(map[string]any{"next_run_at": next, "last_attempt_at": now, "last_status": "sending", "last_error": ""}).Error; err != nil {
				return err
			}
			claimed = true
			return nil
		})
		if err != nil {
			return stats, err
		}
		if !claimed {
			stats.Skipped++
			continue
		}
		stats.Claimed++
		// Claim and next occurrence commit before network I/O. A crash or ambiguous
		// SMTP result loses this occurrence; it is never automatically resent.
		attemptCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		status, problem := s.sendReport(attemptCtx, row, now, send)
		cancel()
		finishCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		updates := map[string]any{"last_status": status, "last_error": problem}
		if status == "sent" {
			updates["last_sent_at"] = time.Now().UTC()
		}
		result := s.DB.WithContext(finishCtx).Table(reportDeliveryTable).Where("id=? AND last_attempt_at=?", id, now).Updates(updates)
		stop()
		if result.Error != nil {
			return stats, result.Error
		}
		switch status {
		case "sent":
			stats.Sent++
		case "blocked":
			stats.Blocked++
		default:
			stats.Failed++
		}
		if status != "blocked" && result.RowsAffected > 0 {
			notify(ctx, row, status, problem)
		}
	}
	return stats, nil
}

func (s *Server) sendReport(ctx context.Context, row reportDeliveryRow, now time.Time, send func(context.Context, mailer.Settings, mailer.Message) error) (string, string) {
	var settings mailer.Settings
	var message mailer.Message
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p := &accounts.Principal{}
		if err := tx.First(&p.User, row.OwnerID).Error; err != nil {
			return err
		}
		if p.User.RoleID != nil {
			p.Role = &accounts.Role{}
			if err := tx.First(p.Role, *p.User.RoleID).Error; err != nil {
				return err
			}
		}
		if !p.User.IsActive || p.User.IsInstallerUser || p.User.AgentID != nil || !p.Can("can_manage_reports") {
			return errForbidden()
		}
		var required []int64
		if err := json.Unmarshal(row.SiteIDs, &required); err != nil {
			return err
		}
		var allowed []int64
		if err := clientSiteScopeForPrincipal(tx.Table("clients_site x"), p, false, false).Where("x.id IN ?", required).Pluck("x.id", &allowed).Error; err != nil {
			return err
		}
		seen := map[int64]bool{}
		for _, id := range allowed {
			seen[id] = true
		}
		for _, id := range required {
			if !seen[id] {
				return errForbidden()
			}
		}
		config, err := validateReportConfiguration(row.Configuration)
		if err != nil {
			return err
		}
		clientID, ok := config["client_id"].(int64)
		if !ok {
			return errForbidden()
		}
		config["timezone"] = row.Timezone
		report, err := buildHealthSnapshotForPrincipal(tx, p, clientID, fiber.Map(config), now)
		if err != nil {
			return err
		}
		mail, html, err := renderReportDelivery(row.Name, row.Timezone, row.Configuration, report)
		if err != nil {
			return err
		}
		core, err := readCore(tx, false)
		if err != nil {
			return err
		}
		settings = coreMailSettings(core)
		message = mailer.Message{Subject: mail.Subject, Body: mail.HTML, HTML: true, Text: mail.Text,
			Inline: []mailer.InlineImage{{ContentID: jobs.ReportLogoCID, Type: "image/png", Name: "qdt-logo.png", Data: jobs.ReportLogoPNG}}}
		if row.AttachHTML {
			message.Attachment, message.AttachmentName, message.AttachmentType = []byte(html+"\n"), fmt.Sprintf("qdt-report-%d", row.ID), "html"
		}
		return json.Unmarshal(row.Recipients, &message.Recipients)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		var httpError *fiber.Error
		var validation validationError
		if (errors.As(err, &httpError) && httpError.Code != 404) || errors.As(err, &validation) {
			return "blocked", "Bericht oder erforderliche Berechtigung nicht mehr verfügbar."
		}
		return "failed", "Bericht konnte nicht versendet werden. Serverprotokoll prüfen."
	}
	if err := send(ctx, settings, message); err != nil {
		return "failed", "SMTP-Versand fehlgeschlagen. Serverprotokoll prüfen."
	}
	return "sent", ""
}

// renderReportDelivery renders the mail (inline HTML body, text part, subject)
// and the standalone HTML report used as optional attachment.
func renderReportDelivery(name, timezone string, configuration json.RawMessage, report fiber.Map) (jobs.ReportMail, string, error) {
	// Python's live renderer receives datetime objects here, whose str()
	// spelling differs from the ISO strings used by archived JSON snapshots.
	if alerts, ok := report["alerts"].([]fiber.Map); ok {
		for _, alert := range alerts {
			if raw, ok := alert["alert_time"].(*string); ok && raw != nil {
				stamp, err := time.Parse(time.RFC3339Nano, *raw)
				if err != nil {
					return jobs.ReportMail{}, "", err
				}
				alert["alert_time"] = strings.Replace(reportISO(stamp), "T", " ", 1)
			}
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return jobs.ReportMail{}, "", err
	}
	var renderConfig jobs.ReportRenderConfig
	if err := json.Unmarshal(configuration, &renderConfig); err != nil {
		return jobs.ReportMail{}, "", err
	}
	html, err := jobs.RenderReport(name, renderConfig, raw)
	if err != nil {
		return jobs.ReportMail{}, "", err
	}
	zone, err := time.LoadLocation(timezone)
	if timezone == "" || timezone == "Local" || err != nil {
		zone, _ = time.LoadLocation("Europe/Berlin")
	}
	mail, err := jobs.RenderReportMail(name, renderConfig, raw, zone)
	return mail, html, err
}

// previewReportDelivery renders {name, configuration[, timezone]} now without
// sending, under the same permission and scope checks as saving.
func (s *Server) previewReportDelivery(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	name, timezone := "Bericht", "Europe/Berlin"
	problems := validationError{}
	for _, field := range []struct {
		name   string
		target *string
		max    int
	}{{"name", &name, 120}, {"timezone", &timezone, 64}} {
		if raw, ok := input[field.name]; ok {
			value, msgs := charField(raw, field.max, false, false)
			if len(msgs) > 0 {
				problems[field.name] = msgs
			} else {
				*field.target = *value
			}
		}
	}
	if strings.ContainsAny(name, "\r\n") {
		problems["name"] = []string{"Name must be a single line."}
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" {
		problems["timezone"] = []string{"Unknown IANA timezone."}
	}
	if len(problems) > 0 {
		return problems
	}
	var mail jobs.ReportMail
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		config, err := validateReportConfiguration(input["configuration"])
		if err != nil {
			return err
		}
		clientID, ok := config["client_id"].(int64)
		if !ok {
			return validationError{"configuration": {"A client is required."}}
		}
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		config["timezone"] = timezone
		report, err := buildHealthSnapshot(tx, c, clientID, fiber.Map(config))
		if err != nil {
			return err
		}
		mail, _, err = renderReportDelivery(name, timezone, encoded, report)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(fiber.Map{"subject": mail.Subject, "html": mail.PreviewHTML()})
}

// testReportDelivery sends a saved delivery now to its recipients. The
// schedule (next_run_at) and the last_* status fields stay unchanged.
func (s *Server) testReportDelivery(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var row reportDeliveryRow
	if err := s.DB.WithContext(c.Context()).Table(reportDeliveryTable).Where("id=? AND owner_id=?", id, principal(c).User.ID).Take(&row).Error; err != nil {
		return lookupError(err, "ReportDelivery")
	}
	ctx, cancel := context.WithTimeout(c.Context(), 2*time.Minute)
	defer cancel()
	status, problem := s.sendReport(ctx, row, time.Now().UTC().Truncate(time.Microsecond), mailer.Send)
	switch status {
	case "sent":
		return c.JSON(fiber.Map{"status": status})
	case "blocked":
		c.Status(403)
	default:
		c.Status(502)
	}
	return c.JSON(fiber.Map{"status": status, "detail": problem})
}

func reportMatrixNotice(row reportDeliveryRow, status, problem string) string {
	if status == "sent" {
		return fmt.Sprintf("QDT Reports: „%s“ wurde per E-Mail versendet.", row.Name)
	}
	return strings.TrimSpace(fmt.Sprintf("QDT Reports: „%s“ konnte nicht versendet werden. %s", row.Name, problem))
}

func (s *Server) notifyReportChannels(ctx context.Context, row reportDeliveryRow, status, problem string) {
	s.notifyReportChannelsWithClient(ctx, row, status, problem, http.DefaultClient)
}

func (s *Server) notifyReportChannelsWithClient(ctx context.Context, row reportDeliveryRow, status, problem string, client *http.Client) {
	var channels []matrixDeliveryChannel
	db := s.DB.WithContext(ctx)
	if err := db.Table("alerts_matrixchannel m").Joins("JOIN qdt_reports_reportdelivery_matrix_channels d ON d.matrixchannel_id=m.id").Where("d.reportdelivery_id=? AND m.enabled", row.ID).Select("m.*").Order("m.id").Find(&channels).Error; err != nil {
		if s.Logger != nil {
			s.Logger.Warn("report Matrix channel lookup failed", "delivery_id", row.ID)
		}
		return
	}
	for _, channel := range channels {
		var tokens []string
		err := db.Table("core_globalkvstore").Where("name=?", channel.TokenKey).Limit(2).Pluck("value", &tokens).Error
		if err == nil && len(tokens) == 1 && strings.TrimSpace(tokens[0]) != "" {
			sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			err = sendMatrixMessage(sendCtx, client, channel.Homeserver, channel.RoomID, strings.TrimSpace(tokens[0]), reportMatrixNotice(row, status, problem), uuid.NewString())
			cancel()
		} else {
			err = errors.New("missing or ambiguous Matrix token")
		}
		if err != nil && s.Logger != nil {
			s.Logger.Warn("report Matrix notification failed", "delivery_id", row.ID, "channel_id", channel.ID)
		}
	}
}
