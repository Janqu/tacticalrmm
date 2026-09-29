package database

import "gorm.io/gorm"

// DeleteAlerts mirrors Django's collector. Call within a transaction after
// locking the selected alerts. Native delivery queues cascade in PostgreSQL.
func DeleteAlerts(tx *gorm.DB, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if err := tx.Exec("DELETE FROM alerts_matrixdelivery WHERE alert_id IN ?", ids).Error; err != nil {
		return 0, err
	}
	if err := tx.Exec("UPDATE qdt_snmp_snmpalert SET alert_id = NULL WHERE alert_id IN ?", ids).Error; err != nil {
		return 0, err
	}
	result := tx.Exec("DELETE FROM alerts_alert WHERE id IN ?", ids)
	return result.RowsAffected, result.Error
}
