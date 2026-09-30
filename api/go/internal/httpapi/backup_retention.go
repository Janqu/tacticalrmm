package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
)

type BackupRetentionStats struct {
	Profiles int64 `json:"profiles"`
	Eligible int64 `json:"eligible"`
	Deleted  int64 `json:"deleted"`
	DryRun   bool  `json:"dry_run"`
}

func backupRetentionCutoff(now time.Time, days int) (time.Time, error) {
	if days < 1 || days > 3650 {
		return time.Time{}, errors.New("backup retention must be between 1 and 3650 days")
	}
	cutoff := now.UTC().AddDate(0, 0, -days)
	if cutoff.Year() < 1 {
		return time.Time{}, errors.New("backup retention cutoff is out of range")
	}
	return cutoff, nil
}

func (s *Server) PruneBackupRetention(ctx context.Context, now time.Time, dryRun bool) (BackupRetentionStats, error) {
	stats := BackupRetentionStats{DryRun: dryRun}
	var profiles []struct {
		ID                int64
		RetentionMode     string
		RetentionVersions int
		RetentionDays     int
	}
	if err := s.DB.WithContext(ctx).Table("qdt_backup_profile").Select("id, retention_days,retention_mode,retention_versions").Where("archived_at IS NULL").Order("id").Find(&profiles).Error; err != nil {
		return stats, err
	}
	stats.Profiles = int64(len(profiles))
	for _, profile := range profiles {
		cutoff, err := backupRetentionCutoff(now, profile.RetentionDays)
		if err != nil {
			return stats, err
		}
		query := s.DB.WithContext(ctx).Table("qdt_backup_run").Where("profile_id=? AND status NOT IN ?", profile.ID, backupRunActiveStatuses()).
			Where("NOT EXISTS (SELECT 1 FROM qdt_backup_replica cp WHERE cp.run_id=qdt_backup_run.id AND cp.status <> 'success')").
			Where("NOT EXISTS (SELECT 1 FROM qdt_backup_restore rs WHERE rs.run_id=qdt_backup_run.id AND rs.status IN ('queued','running'))")
		if profile.RetentionMode == "versions" {
			query = query.Where("(status='success' AND id NOT IN (SELECT keep.id FROM qdt_backup_run keep WHERE keep.profile_id=? AND keep.status='success' ORDER BY keep.created_at DESC,keep.id DESC LIMIT ?)) OR (status<>'success' AND created_at<?)", profile.ID, profile.RetentionVersions, now.AddDate(0, 0, -30))
		} else {
			query = query.Where("created_at<? AND id<>COALESCE((SELECT latest.id FROM qdt_backup_run latest WHERE latest.profile_id=? AND latest.status='success' ORDER BY latest.created_at DESC,latest.id DESC LIMIT 1),0)", cutoff, profile.ID)
		}

		if dryRun {
			var count int64
			if err := query.Count(&count).Error; err != nil {
				return stats, err
			}
			stats.Eligible += count
			continue
		}
		result := query.Delete(map[string]any{})
		if result.Error != nil {
			return stats, result.Error
		}
		stats.Eligible += result.RowsAffected
		stats.Deleted += result.RowsAffected
	}
	return stats, nil
}

func (s *Server) backupRetentionPrune(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	dryRun := false
	if raw, ok := input["dry_run"]; ok {
		parsed, errs := booleanField(raw)
		if len(errs) > 0 {
			return validationError{"dry_run": errs}
		}
		dryRun = parsed
	}
	ctx, cancel := context.WithTimeout(c.Context(), 30*time.Second)
	defer cancel()
	stats, err := s.PruneBackupRetention(ctx, time.Now().UTC(), dryRun)
	if err != nil {
		return fiber.NewError(400, err.Error())
	}
	return c.JSON(stats)
}
