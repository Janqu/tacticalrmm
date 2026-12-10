package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/database"
	"gorm.io/gorm"
)

type HousekeepingReport struct {
	Job      string `json:"job"`
	Eligible int64  `json:"eligible"`
	Updated  int64  `json:"updated"`
	DryRun   bool   `json:"dry_run"`
}

// Housekeeping executes one atomic database operation. Retention is explicit;
// no scheduler or retention policy is installed by starting the API.
func Housekeeping(ctx context.Context, db *gorm.DB, job string, now time.Time, days int, dryRun bool) (HousekeepingReport, error) {
	report := HousekeepingReport{Job: job, DryRun: dryRun}
	now = now.UTC()
	if now.IsZero() || now.Year() < 1 || now.Year() > 9999 {
		return report, errors.New("job time is out of range")
	}
	table, predicate := "alerts_alert", "snoozed=true AND snooze_until<=?"
	cutoff := now
	switch job {
	case "unsnooze-alerts":
	case "prune-presence-events":
		// Fixed retention: the power report only looks at the current day.
		table, predicate, cutoff = "qdt_agent_presence_event", "at<?", now.AddDate(0, 0, -90)
	case "prune-snmp-readings":
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cutoff := now.Truncate(time.Hour).AddDate(0, 0, -7)
		if dryRun {
			err := db.WithContext(ctx).Table("qdt_snmp_snmpreading").Where("timestamp<?", cutoff).Count(&report.Eligible).Error
			return report, err
		}
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout='2s'").Error; err != nil {
				return err
			}
			return tx.Raw("SELECT go_snmp_retention(?)", now).Scan(&report.Updated).Error
		})
		if err != nil {
			report.Updated = 0
		}
		report.Eligible = report.Updated
		return report, err
	case "prune-agent-history", "prune-resolved-alerts":
		if days < 0 || days > 3652058 {
			return report, errors.New("--older-than-days must be a non-negative retention within the supported date range")
		}
		cutoff = now.AddDate(0, 0, -days)
		if cutoff.Year() < 1 {
			return report, errors.New("retention cutoff is out of range")
		}
		table, predicate = "agents_agenthistory", "time<?"
		if job == "prune-resolved-alerts" {
			table, predicate = "alerts_alert", "resolved=true AND alert_time<?"
		}
	default:
		return report, errors.New("unknown housekeeping job")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	query := db.WithContext(ctx).Table(table).Where(predicate, cutoff)
	if dryRun {
		err := query.Count(&report.Eligible).Error
		return report, err
	}
	if job == "prune-resolved-alerts" {
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for {
				var ids []int64
				// Bound SQL parameters and memory; locked rows remain eligible next run.
				if err := tx.Raw("SELECT id FROM alerts_alert WHERE resolved=true AND alert_time<? ORDER BY id LIMIT 1000 FOR UPDATE SKIP LOCKED", cutoff).Scan(&ids).Error; err != nil {
					return err
				}
				if len(ids) == 0 {
					return nil
				}
				deleted, err := database.DeleteAlerts(tx, ids)
				if err != nil {
					return err
				}
				report.Updated += deleted
			}
		})
		if err != nil {
			report.Updated = 0
		}
		report.Eligible = report.Updated
		return report, err
	}
	var result *gorm.DB
	if job == "unsnooze-alerts" {
		result = query.Updates(map[string]any{"snoozed": false, "snooze_until": nil})
	} else {
		result = query.Delete(map[string]any{})
	}
	if result.Error != nil {
		return report, result.Error
	}
	report.Eligible, report.Updated = result.RowsAffected, result.RowsAffected
	return report, nil
}
