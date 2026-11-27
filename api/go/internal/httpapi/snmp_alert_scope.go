package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func snmpAlertContextAvailable(db *gorm.DB) (bool, error) {
	var exists bool
	err := db.Raw("SELECT to_regclass('qdt_snmp_alert_context') IS NOT NULL").Scan(&exists).Error
	return exists, err
}

// An alert's original site remains authoritative after recovery, device deletion
// or a move of its fallback agent. Migration 011 is required before SNMP ingest;
// older databases without native SNMP alerts keep their existing authorization.
func restrictSNMPAlertOrigins(db, query *gorm.DB, alertID string, sites *gorm.DB) (*gorm.DB, error) {
	var backupContext bool
	if err := db.Raw("SELECT to_regclass('qdt_backup_alert_context') IS NOT NULL").Scan(&backupContext).Error; err != nil {
		return nil, err
	}
	if backupContext {
		query = query.Where("(NOT EXISTS (SELECT 1 FROM qdt_backup_alert_context origin WHERE origin.alert_id="+alertID+") OR EXISTS (SELECT 1 FROM qdt_backup_alert_context origin WHERE origin.alert_id="+alertID+" AND origin.site_id IN (?)))", sites)
		query = query.Where("(NOT EXISTS (SELECT 1 FROM alerts_alert backup_alert WHERE backup_alert.id="+alertID+" AND backup_alert.alert_type='backup') OR EXISTS (SELECT 1 FROM qdt_backup_alert_context origin WHERE origin.alert_id="+alertID+" AND origin.site_id IN (?)))", sites)
	}
	exists, err := snmpAlertContextAvailable(db)
	if err != nil || !exists {
		return query, err
	}
	// alert_id is a non-null primary key; exclude forbidden origins once instead
	// of evaluating two correlated existence checks for every historical alert.
	return query.Where(alertID+" NOT IN (SELECT origin.alert_id FROM qdt_snmp_alert_context origin WHERE NOT EXISTS (SELECT 1 FROM (?) allowed_site WHERE allowed_site.id = origin.site_id))", sites), nil
}

func snmpAlertOriginPermission(db *gorm.DB, c fiber.Ctx, id int64) error {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	query, err := restrictSNMPAlertOrigins(db, db.Table("alerts_alert al").Where("al.id=?", id), "al.id", sites)
	if err != nil {
		return err
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return errForbidden()
	}
	return nil
}
