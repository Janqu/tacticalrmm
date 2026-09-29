package httpapi

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type InventoryDigestStats struct {
	Entries        int  `json:"entries"`
	Sent           bool `json:"sent"`
	Failed         bool `json:"failed"`
	Unconfigured   bool `json:"unconfigured"`
	AlreadyRunning bool `json:"already_running"`
}

type inventoryReminder struct {
	AssetID                                           int64
	Kind, InventoryNumber, Name, SiteName, ClientName string
	DueDate                                           time.Time
}

// The Django project uses UTC for timezone.localdate(). A digest announces each
// date once, and changing that date rearms the corresponding reminder.
func inventoryDigestBody(rows []inventoryReminder, today time.Time) string {
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		status := "bald fällig"
		if row.DueDate.Before(today) {
			status = "ÜBERFÄLLIG"
		}
		label := "Garantie bis"
		if row.Kind == "maintenance" {
			label = "Wartung fällig"
		}
		lines = append(lines, fmt.Sprintf("- [%s] %s · %s (%s / %s) — %s: %s", status, row.InventoryNumber, row.Name, row.ClientName, row.SiteName, label, row.DueDate.Format("2006-01-02")))
	}
	sort.Strings(lines)
	return fmt.Sprintf("Inventar-Erinnerung (%d Eintrag/Einträge, Vorlauf 30 Tage):\n\n%s", len(lines), strings.Join(lines, "\n"))
}

func (s *Server) SendInventoryDigest(ctx context.Context, now time.Time, dryRun bool) (InventoryDigestStats, error) {
	return s.sendInventoryDigest(ctx, now, dryRun, mailer.Send)
}

func (s *Server) sendInventoryDigest(ctx context.Context, now time.Time, dryRun bool, send func(context.Context, mailer.Settings, mailer.Message) error) (InventoryDigestStats, error) {
	stats := InventoryDigestStats{}
	now = now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	horizon := today.AddDate(0, 0, 30).Format("2006-01-02")
	batch := uuid.NewString()
	var rows []inventoryReminder
	var settings mailer.Settings
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !dryRun {
			// ponytail: one aggregate digest serializes claims globally; partition if volume requires it.
			var locked bool
			if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", int64(0x514454494E5644)).Scan(&locked).Error; err != nil {
				return err
			}
			if !locked {
				stats.AlreadyRunning = true
				return nil
			}
		}
		query := `SELECT a.id AS asset_id,a.inventory_number,a.name,s.name AS site_name,c.name AS client_name,r.kind,r.due_date
		 FROM qdt_inventory_asset a JOIN clients_site s ON s.id=a.site_id JOIN clients_client c ON c.id=s.client_id
		 CROSS JOIN LATERAL (VALUES ('warranty',a.warranty_until,a.warranty_notified_for),('maintenance',a.maintenance_due,a.maintenance_notified_for)) r(kind,due_date,notified_for)
		 WHERE a.state NOT IN ('retired','disposed') AND r.due_date<=?::date AND r.due_date IS DISTINCT FROM r.notified_for
		 AND NOT EXISTS(SELECT 1 FROM qdt_inventory_digest_claim q WHERE q.asset_id=a.id AND q.kind=r.kind AND q.due_date=r.due_date)`
		if !dryRun {
			query += " FOR UPDATE OF a"
		}
		if err := tx.Raw(query, horizon).Scan(&rows).Error; err != nil {
			return err
		}
		stats.Entries = len(rows)
		if len(rows) == 0 || dryRun {
			return nil
		}
		core, err := readCore(tx, false)
		if err != nil {
			return err
		}
		settings = coreMailSettings(core)
		if !settings.Configured() || len(settings.Recipients) == 0 {
			stats.Unconfigured = true
			return nil
		}
		for _, row := range rows {
			if err := tx.Exec(`INSERT INTO qdt_inventory_digest_claim(asset_id,kind,due_date,batch_id,state,attempted_at) VALUES(?,?,?::date,?::uuid,'sending',?)
			 ON CONFLICT(asset_id,kind) DO UPDATE SET due_date=excluded.due_date,batch_id=excluded.batch_id,state='sending',attempted_at=excluded.attempted_at,completed_at=NULL`, row.AssetID, row.Kind, row.DueDate.Format("2006-01-02"), batch, now).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || dryRun || len(rows) == 0 || stats.Unconfigured || stats.AlreadyRunning {
		return stats, err
	}
	// Claims are committed before SMTP. Never resend an unchanged date after an
	// ambiguous failure or a crash between SMTP acceptance and database completion.
	deliveryErr := send(ctx, settings, mailer.Message{Subject: "QDT Inventar: Garantie-/Wartungstermine", Body: inventoryDigestBody(rows, today)})
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = s.DB.WithContext(finishCtx).Transaction(func(tx *gorm.DB) error {
		state := "sent"
		if deliveryErr != nil {
			state = "failed"
		}
		var completed []inventoryReminder
		if err := tx.Raw("UPDATE qdt_inventory_digest_claim SET state=?,completed_at=? WHERE batch_id=?::uuid AND state='sending' RETURNING asset_id,kind,due_date", state, time.Now().UTC(), batch).Scan(&completed).Error; err != nil {
			return err
		}
		if deliveryErr != nil {
			return nil
		}
		for _, row := range completed {
			field, marker := "warranty_until", "warranty_notified_for"
			if row.Kind == "maintenance" {
				field, marker = "maintenance_due", "maintenance_notified_for"
			}
			// Concurrent date edits must retain their own reminder eligibility.
			if err := tx.Table("qdt_inventory_asset").Where("id=? AND "+field+"=?::date", row.AssetID, row.DueDate.Format("2006-01-02")).Update(marker, row.DueDate.Format("2006-01-02")).Error; err != nil {
				return err
			}
		}
		return nil
	})
	stats.Sent = deliveryErr == nil
	stats.Failed = deliveryErr != nil
	return stats, err
}
