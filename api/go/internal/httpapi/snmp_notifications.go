package httpapi

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

type snmpAlertOrigin struct {
	DeviceID     *int64
	SiteID       int64
	Device       map[string]any `gorm:"-"`
	Site, Client map[string]any `gorm:"-"`
}

// A nil origin means a regular alert. A present origin with a nil Device is
// deliberately invalid: deleting/moving a device never makes its alert global.
func loadSNMPAlertOrigin(tx *gorm.DB, alertID int64) (*snmpAlertOrigin, error) {
	available, err := snmpAlertContextAvailable(tx)
	if err != nil || !available {
		return nil, err
	}

	var rows []snmpAlertOrigin
	if err := tx.Table("qdt_snmp_alert_context").Select("device_id,site_id").Where("alert_id=?", alertID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	origin := &rows[0]
	if origin.DeviceID == nil {
		return origin, nil
	}
	device, err := readRow(tx, "qdt_snmp_snmpdevice", *origin.DeviceID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return origin, nil
	}
	if err != nil {
		return nil, err
	}
	if int64(checkResultInt(device["site_id"])) != origin.SiteID {
		return origin, nil
	}
	site, err := readRow(tx, "clients_site", origin.SiteID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return origin, nil
	}
	if err != nil {
		return nil, err
	}
	client, err := readRow(tx, "clients_client", int64(checkResultInt(site["client_id"])), false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return origin, nil
	}
	if err != nil {
		return nil, err
	}
	origin.Device, origin.Site, origin.Client = device, site, client
	return origin, nil
}

func snmpOriginAgent(tx *gorm.DB, alert map[string]any, origin *snmpAlertOrigin) (map[string]any, error) {
	id := int64(checkResultInt(alert["agent_id"]))
	if id == 0 {
		return nil, nil
	}
	agent, err := readRow(tx, "agents_agent", id, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if int64(checkResultInt(agent["site_id"])) != origin.SiteID {
		return nil, nil
	}
	return agent, nil
}

// Called in the ingest transaction after both the alert and origin exist.
func (s *Server) enqueueSNMPNotifications(tx *gorm.DB, alertID int64, recovery bool) error {
	if !s.EmailDeliveriesEnabled && !s.MatrixDeliveriesEnabled && (!s.PushDeliveriesEnabled || s.PushSender == nil) {
		return nil
	}

	// Do not adopt legacy Python alerts or their delivery backlog.
	origin, err := loadSNMPAlertOrigin(tx, alertID)
	if err != nil {
		return err
	}
	if origin == nil || origin.Device == nil {
		return nil
	}

	if err := s.enqueueMatrixAlert(tx, alertID, recovery); err != nil {
		return err
	}
	if recovery {
		return nil
	}
	if err := s.enqueueEmailAlert(tx, alertID, false); err != nil {
		return err
	}
	return s.enqueuePushAlert(tx, alertID)
}

type matrixAlertContext struct {
	agent    map[string]any
	channels []matrixDeliveryChannel
	where    string
	valid    bool
}

func loadMatrixAlertContext(tx *gorm.DB, alert map[string]any) (matrixAlertContext, error) {
	var result matrixAlertContext
	var backupContext bool
	if err := tx.Raw("SELECT to_regclass('qdt_backup_alert_context') IS NOT NULL").Scan(&backupContext).Error; err != nil {
		return result, err
	}
	if backupContext {
		valid, err := backupMatrixContextValid(tx, int64(checkResultInt(alert["id"])))
		if err != nil || !valid {
			return result, err
		}
	}
	origin, err := loadSNMPAlertOrigin(tx, int64(checkResultInt(alert["id"])))
	if err != nil {
		return result, err
	}
	if origin != nil {
		if origin.Device == nil {
			return result, nil
		}
		result.agent, err = snmpOriginAgent(tx, alert, origin)
		if err != nil {
			return result, err
		}
		result.where = "SNMP"
		if result.agent != nil {
			result.where = fmt.Sprintf("%s / %s / %s", checkResultText(origin.Client["name"]), checkResultText(origin.Site["name"]), checkResultText(result.agent["hostname"]))
		}
		err = tx.Table("alerts_matrixchannel m").Joins("JOIN qdt_snmp_snmpdevice_matrix_channels x ON x.matrixchannel_id=m.id").Where("x.snmpdevice_id=? AND m.enabled", *origin.DeviceID).Select("m.*").Order("m.id").Find(&result.channels).Error
		result.valid = err == nil
		return result, err
	}
	id := int64(checkResultInt(alert["agent_id"]))
	if id == 0 {
		return result, nil
	}
	result.agent, err = readRow(tx, "agents_agent", id, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	template, err := effectiveCheckAlertTemplate(tx, result.agent)
	if err != nil {
		return result, err
	}
	err = tx.Table("alerts_matrixchannel m").Select("m.*").Where(`m.enabled AND (EXISTS(SELECT 1 FROM agents_agent_matrix_channels x WHERE x.agent_id=? AND x.matrixchannel_id=m.id) OR EXISTS(SELECT 1 FROM alerts_alerttemplate_matrix_channels x WHERE x.alerttemplate_id=? AND x.matrixchannel_id=m.id))`, id, checkResultInt(template["id"])).Order("m.id").Find(&result.channels).Error
	result.where = checkResultText(result.agent["hostname"])
	result.valid = err == nil
	return result, err
}
