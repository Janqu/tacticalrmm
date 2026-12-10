package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const snmpUnreachableMetric = "__unreachable__"

var snmpDefaultThresholds = map[string]string{
	"printer": `{"supply.":{"warning":20,"error":10,"direction":"below"}}`,
	"ups":     `{"battery.charge_percent":{"warning":50,"error":20,"direction":"below"},"battery.minutes_remaining":{"warning":15,"error":5,"direction":"below"},"output.load_percent":{"warning":80,"error":95,"direction":"above"}}`,
	"server":  `{"health.":{"warning":3,"error":4,"direction":"above"},"idrac.":{"warning":4,"error":5,"direction":"above"}}`,
}

// Preserve the stored JSONB key order when two prefixes overlap, as Python does.
func snmpThresholdSpec(source, metric string) (json.RawMessage, bool, error) {
	if source == "" || source == "null" {
		return nil, false, nil
	}
	decoder := json.NewDecoder(strings.NewReader(source))
	token, err := decoder.Token()
	if err != nil {
		return nil, false, err
	}
	if token != json.Delim('{') {
		return nil, false, fmt.Errorf("invalid SNMP thresholds")
	}
	var prefix json.RawMessage
	var matched bool
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, false, err
		}
		var spec json.RawMessage
		if err := decoder.Decode(&spec); err != nil {
			return nil, false, err
		}
		name := key.(string)
		if name == metric {
			return spec, true, nil
		}
		if !matched && strings.HasSuffix(name, ".") && strings.HasPrefix(metric, name) {
			prefix = spec
			matched = true
		}
	}
	if _, err := decoder.Token(); err != nil && err != io.EOF {
		return nil, false, err
	}
	return prefix, matched, nil
}

// manualFeedTray: the multi-purpose/bypass tray is filled per job and is
// usually empty, so it is shown but never alerts — unless a threshold names
// exactly this metric.
func manualFeedTray(metric string) bool {
	name, ok := strings.CutPrefix(strings.ToLower(metric), "tray.")
	if !ok {
		return false
	}
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '-' || r == '.' || r == ' ' }) {
		switch word {
		case "mp", "mpt", "bypass", "manual", "multipurpose", "handeinzug", "mehrzweck", "mehrzweckeinzug", "mehrzweckzufuhr", "universalzufuhr", "stapeleinzug":
			return true
		}
	}
	return strings.Contains(name, "multi_purpose") || strings.Contains(name, "multi-purpose")
}

func exactSNMPThreshold(source, metric string) bool {
	var thresholds map[string]json.RawMessage
	if json.Unmarshal([]byte(source), &thresholds) != nil {
		return false
	}
	_, ok := thresholds[metric]
	return ok
}

func snmpSeverity(device snmpPollDevice, metric string, value float64) (string, bool, error) {
	// Evaluated with no severity, so an alert raised before this rule closes.
	if manualFeedTray(metric) && !exactSNMPThreshold(device.Thresholds, metric) {
		return "", true, nil
	}
	var raw json.RawMessage
	for _, source := range []string{device.Thresholds, snmpDefaultThresholds[device.DeviceType]} {
		spec, found, err := snmpThresholdSpec(source, metric)
		if err != nil {
			return "", false, err
		}
		if found {
			raw = spec
			break
		}
	}
	if raw == nil || string(raw) == "null" {
		return "", false, nil
	}
	var spec map[string]json.RawMessage
	if err := json.Unmarshal(raw, &spec); err != nil {
		return "", false, err
	}
	if len(spec) == 0 {
		return "", false, nil
	}
	direction := "below"
	if raw, ok := spec["direction"]; ok {
		if err := json.Unmarshal(raw, &direction); err != nil {
			return "", false, err
		}
	}
	for _, severity := range []string{"error", "warning"} {
		raw, found := spec[severity]
		if !found || string(raw) == "null" {
			continue
		}
		var limit float64
		if err := json.Unmarshal(raw, &limit); err != nil {
			return "", false, err
		}
		if (direction == "below" && value <= limit) || (direction != "below" && value >= limit) {
			return severity, true, nil
		}
	}
	return "", true, nil
}

func snmpFloat(value float64) string {
	scientific := strconv.FormatFloat(value, 'e', -1, 64)
	_, exponent, found := strings.Cut(scientific, "e")
	if !found {
		return scientific
	}
	n, _ := strconv.Atoi(exponent)
	if n < -4 || n >= 16 {
		return scientific
	}
	result := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.Contains(result, ".") {
		result += ".0"
	}
	return result
}

type snmpAlertLink struct {
	ID       int64
	AlertID  *int64
	Severity string
}

func readSNMPAlertLink(tx *gorm.DB, deviceID int64, metric string) (snmpAlertLink, error) {
	var link snmpAlertLink
	err := tx.Table("qdt_snmp_snmpalert").Where("device_id=? AND metric=?", deviceID, metric).Take(&link).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	return link, err
}

func (s *Server) closeSNMPAlert(tx *gorm.DB, link snmpAlertLink, now time.Time) error {
	if link.AlertID != nil {
		result := tx.Table("alerts_alert").Where("id=? AND NOT resolved", *link.AlertID).Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			if err := s.enqueueSNMPNotifications(tx, *link.AlertID, true); err != nil {
				return err
			}
		}
	}
	return tx.Exec("DELETE FROM qdt_snmp_snmpalert WHERE id=?", link.ID).Error
}

func (s *Server) openSNMPAlert(tx *gorm.DB, device snmpPollDevice, metric, severity, message string, link snmpAlertLink, now time.Time) error {
	if link.ID != 0 && link.Severity == severity {
		return nil
	}
	if link.ID != 0 {
		if err := s.closeSNMPAlert(tx, link, now); err != nil {
			return err
		}
	}
	var agentID *int64
	if err := tx.Raw(`SELECT id FROM agents_agent WHERE site_id=? AND monitoring_type IS NOT NULL ORDER BY id LIMIT 1`, device.SiteID).Scan(&agentID).Error; err != nil {
		return err
	}
	alert := map[string]any{"agent_id": agentID, "alert_type": "custom", "severity": severity, "message": message, "alert_time": now, "hidden": false, "resolved": false, "snoozed": false}
	if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(alert).Error; err != nil {
		return err
	}
	alertID := int64(checkResultInt(alert["id"]))
	if err := tx.Exec(`INSERT INTO qdt_snmp_snmpalert(device_id,metric,severity,alert_id,created_time) VALUES(?,?,?,?,?)`, device.ID, metric, severity, alertID, now).Error; err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO qdt_snmp_alert_context(alert_id,device_id,site_id) VALUES(?,?,?)`, alertID, device.ID, device.SiteID).Error; err != nil {
		return err
	}
	return s.enqueueSNMPNotifications(tx, alertID, false)
}

func (s *Server) evaluateSNMPPoll(tx *gorm.DB, device snmpPollDevice, metrics []snmpIngestMetric, reachable bool, now time.Time) ([]string, error) {
	raised := []string{}
	unreachable, err := readSNMPAlertLink(tx, device.ID, snmpUnreachableMetric)
	if err != nil {
		return nil, err
	}
	where := device.ClientName + " / " + device.SiteName
	if !reachable {
		message := fmt.Sprintf("%s (%s) at %s is not answering SNMP.", device.Name, device.IP, where)
		if unreachable.ID == 0 {
			raised = append(raised, message)
		}
		return raised, s.openSNMPAlert(tx, device, snmpUnreachableMetric, "error", message, unreachable, now)
	}
	if unreachable.ID != 0 {
		if err := s.closeSNMPAlert(tx, unreachable, now); err != nil {
			return nil, err
		}
	}
	for _, metric := range metrics {
		if metric.Value == nil {
			continue
		}
		severity, evaluate, err := snmpSeverity(device, metric.Name, *metric.Value)
		if err != nil {
			return nil, err
		}
		if !evaluate {
			continue
		}
		link, err := readSNMPAlertLink(tx, device.ID, metric.Name)
		if err != nil {
			return nil, err
		}
		if severity == "" {
			if link.ID != 0 {
				if err := s.closeSNMPAlert(tx, link, now); err != nil {
					return nil, err
				}
			}
			continue
		}
		message := fmt.Sprintf("%s at %s: %s is %s (%s).", device.Name, where, metric.Name, snmpFloat(*metric.Value), severity)
		if link.ID == 0 || link.Severity != severity {
			raised = append(raised, message)
		}
		if err := s.openSNMPAlert(tx, device, metric.Name, severity, message, link, now); err != nil {
			return nil, err
		}
	}
	return raised, nil
}
