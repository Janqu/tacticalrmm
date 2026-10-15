package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"gorm.io/gorm"
)

type LegacyReportStats struct{ Due, Claimed, Sent, Generated, Blocked, Failed int }

func (s *Server) RunLegacyReports(ctx context.Context, now time.Time, dryRun bool) (LegacyReportStats, error) {
	return s.runLegacyReports(ctx, now, dryRun, mailer.Send)
}
func (s *Server) runLegacyReports(ctx context.Context, now time.Time, dryRun bool, send func(context.Context, mailer.Settings, mailer.Message) error) (LegacyReportStats, error) {
	stats := LegacyReportStats{}
	if now.IsZero() {
		return stats, errors.New("report execution needs a current clock")
	}
	var ids []int64
	if err := s.DB.WithContext(ctx).Table("reporting_reportschedule").Where("enabled=true").Order("id").Pluck("id", &ids).Error; err != nil {
		return stats, err
	}
	for _, id := range ids {
		var report legacyReport
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error { var err error; report, err = loadLegacyReport(tx, id); return err }, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if errors.Is(err, errUnsupportedLegacyReport) {
			stats.Blocked++
			continue
		}
		if err != nil {
			return stats, err
		}
		if !legacyReportDue(report, now) {
			continue
		}
		stats.Due++
		if dryRun {
			continue
		}
		state, err := s.processLegacyReport(ctx, report, now, send)
		if err != nil {
			return stats, err
		}
		if state == "" {
			continue
		}
		stats.Claimed++
		switch state {
		case "sent":
			stats.Sent++
		case "generated":
			stats.Generated++
		default:
			stats.Failed++
		}
	}
	return stats, nil
}

func legacyReportDue(report legacyReport, now time.Time) bool {
	zone, err := time.LoadLocation(report.Timezone)
	if err != nil {
		return false
	}
	clock, err := time.Parse("15:04:05", report.RunTime)
	if err != nil {
		clock, err = time.Parse("15:04", report.RunTime)
	}
	if err != nil {
		return false
	}
	local := now.In(zone)
	return local.Day() == 1 && local.Hour() == clock.Hour() && local.Minute() == clock.Minute()
}

func (s *Server) processLegacyReport(ctx context.Context, report legacyReport, now time.Time, send func(context.Context, mailer.Settings, mailer.Message) error) (string, error) {
	if !legacyReportDue(report, now) {
		return "", nil
	}
	occurrence := now.UTC().Truncate(time.Minute)
	claimed := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current struct {
			Enabled           bool
			LastRun, LockedAt *time.Time
		}
		if err := tx.Raw("SELECT enabled,last_run,locked_at FROM reporting_reportschedule WHERE id=? FOR UPDATE", report.ID).Take(&current).Error; err != nil {
			return err
		}
		if !current.Enabled || (current.LastRun != nil && !current.LastRun.Before(occurrence)) || (current.LockedAt != nil && current.LockedAt.After(now.Add(-55*time.Second))) {
			return nil
		}
		result := tx.Exec("INSERT INTO qdt_legacy_report_delivery(schedule_id,occurrence,state) VALUES(?,?,'claimed') ON CONFLICT DO NOTHING", report.ID, occurrence)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if err := tx.Table("reporting_reportschedule").Where("id=?", report.ID).Update("locked_at", now).Error; err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return "", err
	}
	pdf, html, renderErr := renderLegacyReport(report)
	state, problem := "generated", ""
	if renderErr != nil {
		state, problem = "failed", "Native report rendering failed."
	}
	var settings mailer.Settings
	var message mailer.Message
	if renderErr == nil && report.SendReportEmail {
		core, err := readCore(s.DB.WithContext(ctx), false)
		if err != nil {
			state, problem = "failed", "Report SMTP settings could not be loaded."
		} else {
			settings = coreMailSettings(core)
			message, err = legacyReportMail(report, pdf)
			if err != nil || !settings.Configured() {
				state, problem = "failed", "Report email settings are invalid."
			} else {
				state = "sending"
			}
		}
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var historyID int64
		var historyError any
		if problem != "" {
			historyError = problem
		}
		if err := tx.Raw(`INSERT INTO reporting_reporthistory(report_template_id,run_by,report_data,error_data,date_created) VALUES(?,'system',?,?,?) RETURNING id`, report.ReportTemplateID, html, historyError, now).Scan(&historyID).Error; err != nil {
			return err
		}
		if err := tx.Table("reporting_reportschedule").Where("id=?", report.ID).Update("last_run", now).Error; err != nil {
			return err
		}
		if renderErr == nil {
			siteIDs := []int64{}
			seen := map[int64]bool{}
			for _, agent := range report.Agents {
				if !seen[agent.SiteID] {
					siteIDs = append(siteIDs, agent.SiteID)
					seen[agent.SiteID] = true
				}
			}
			encoded, _ := json.Marshal(siteIDs)
			if err := tx.Exec("INSERT INTO qdt_legacy_report_artifact(history_id,client_id,site_ids,pdf) VALUES(?,?,?::jsonb,?)", historyID, report.ClientID, string(encoded), pdf).Error; err != nil {
				return err
			}
		}
		values := map[string]any{"state": state, "history_id": historyID, "last_error": problem}
		if state != "sending" {
			values["completed_at"] = now
		}
		return tx.Table("qdt_legacy_report_delivery").Where("schedule_id=? AND occurrence=? AND state='claimed'", report.ID, occurrence).Updates(values).Error
	})
	if err != nil {
		return "", err
	}
	if state != "sending" {
		return state, nil
	}
	attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	state = "sent"
	if err := send(attempt, settings, message); err != nil {
		state, problem = "failed", "SMTP outcome may be ambiguous; no automatic retry."
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	err = s.DB.WithContext(finishCtx).Table("qdt_legacy_report_delivery").Where("schedule_id=? AND occurrence=? AND state='sending'", report.ID, occurrence).Updates(map[string]any{"state": state, "last_error": problem, "completed_at": time.Now().UTC()}).Error
	return state, err
}
