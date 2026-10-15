package httpapi

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// usbEventPageSize bounds the history a single read returns.
	usbEventPageSize = 200
	// usbEventsPerReport bounds one agent report; a monitor tick only sends
	// what changed.
	usbEventsPerReport = 100
	// usbEventRetention is pruned on write. Move this to a scheduled job if
	// the table ever grows enough for the delete to matter.
	usbEventRetention = 90 * 24 * time.Hour
	usbEventFieldMax  = 255
	// usbSnapshotMax bounds one reported device list and each policy rule list.
	usbSnapshotMax = 200
)

func (s *Server) registerAgentUSBEvents(app *fiber.App) {
	app.Post("/api/v3/usbevents/", s.authenticateAgentCallback, s.usbEventsCallback)
}

type usbEventRow struct {
	ID           int64      `gorm:"column:id"`
	Action       string     `gorm:"column:action"`
	InstanceID   string     `gorm:"column:instance_id"`
	Name         string     `gorm:"column:name"`
	VendorID     string     `gorm:"column:vendor_id"`
	ProductID    string     `gorm:"column:product_id"`
	Serial       string     `gorm:"column:serial"`
	PortKey      string     `gorm:"column:port_key"`
	Class        string     `gorm:"column:class"`
	Manufacturer string     `gorm:"column:manufacturer"`
	Storage      bool       `gorm:"column:storage"`
	Allowed      bool       `gorm:"column:allowed"`
	ErrorMsg     string     `gorm:"column:error_msg"`
	CreatedAt    *time.Time `gorm:"column:created_at"`
}

// listAgentUSBEvents answers the agent's USB history, newest first.
func (s *Server) listAgentUSBEvents(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	rows := []usbEventRow{}
	err = s.DB.WithContext(c.Context()).Table("go_usb_event").
		Select("id, action, instance_id, name, vendor_id, product_id, serial, port_key, class, manufacturer, storage, allowed, error_msg, created_at").
		Where("agent_id = ?", pk).Order("created_at DESC, id DESC").Limit(usbEventPageSize).Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(usbEventEntries(rows))
}

func usbEventEntries(rows []usbEventRow) []fiber.Map {
	out := make([]fiber.Map, len(rows))
	for i, row := range rows {
		out[i] = fiber.Map{
			"id": row.ID, "action": row.Action, "instance_id": row.InstanceID, "name": row.Name,
			"vendor_id": row.VendorID, "product_id": row.ProductID, "serial": row.Serial,
			"port_key": row.PortKey, "class": row.Class, "manufacturer": row.Manufacturer,
			"storage": row.Storage, "allowed": row.Allowed, "errormsg": row.ErrorMsg,
			"created_at": datetime(row.CreatedAt),
		}
	}
	return out
}

// usbEventsCallback stores the connect/remove/block events the agent monitor
// reports and keeps the agent's USB snapshot for the offline view. Agent input
// is untrusted: unknown actions are dropped and every field is truncated.
func (s *Server) usbEventsCallback(c fiber.Ctx) error {
	pk, err := callbackAgentPK(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	// A monitor tick may report only the snapshot, only events, or both.
	var events []usbEventInput
	if raw, ok := input["events"]; ok {
		var reported []map[string]json.RawMessage
		if json.Unmarshal(raw, &reported) != nil {
			return validationError{"events": {"Must be a list of objects."}}
		}
		events = normalizeUSBEvents(reported)
	}
	now := time.Now().UTC()
	snapshot, err := normalizeUSBSnapshot(input, now)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if snapshot != nil {
			if err := tx.Exec("UPDATE agents_agent SET usb_snapshot = ?::jsonb WHERE id = ?", string(snapshot), pk).Error; err != nil {
				return err
			}
		}
		if len(events) == 0 {
			return nil
		}
		var hostname string
		if err := tx.Raw("SELECT hostname FROM agents_agent WHERE id = ?", pk).Scan(&hostname).Error; err != nil {
			return err
		}
		for _, event := range events {
			if err := s.storeUSBEvent(tx, pk, hostname, event, now); err != nil {
				return err
			}
		}
		return tx.Exec("DELETE FROM go_usb_event WHERE agent_id = ? AND created_at < ?", pk, now.Add(-usbEventRetention)).Error
	})
	if err != nil {
		return err
	}
	return c.JSON("ok")
}

// storeUSBEvent writes one event and keeps the device's alarm in sync: at most
// one open 'usb' alarm per agent and instance_id, resolved when the device goes.
func (s *Server) storeUSBEvent(tx *gorm.DB, pk int64, hostname string, event usbEventInput, now time.Time) error {
	var open int64
	if err := tx.Raw(`SELECT a.id FROM alerts_alert a JOIN go_usb_event e ON e.alert_id=a.id
 WHERE a.alert_type='usb' AND NOT a.resolved AND e.agent_id=? AND e.instance_id=? ORDER BY a.id DESC LIMIT 1`,
		pk, event.InstanceID).Scan(&open).Error; err != nil {
		return err
	}
	create, resolve := usbAlertDecision(event.Action, open)
	alertID := open
	if create {
		row := map[string]any{"agent_id": pk, "alert_type": "usb", "severity": "warning",
			"message": usbAlertMessage(hostname, event), "alert_time": now,
			"hidden": false, "resolved": false, "snoozed": false}
		if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
			return err
		}
		alertID = int64(checkResultInt(row["id"]))
	}
	var link *int64
	if alertID != 0 && (event.Action == "blocked" || resolve) {
		link = &alertID
	}
	err := tx.Exec(
		"INSERT INTO go_usb_event (agent_id,action,instance_id,name,vendor_id,product_id,serial,port_key,class,manufacturer,storage,allowed,error_msg,alert_id) "+
			"VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		pk, event.Action, event.InstanceID, event.Name, event.VendorID, event.ProductID,
		event.Serial, event.PortKey, event.Class, event.Manufacturer, event.Storage,
		event.Allowed, event.ErrorMsg, link).Error
	if err != nil {
		return err
	}
	if create {
		return s.enqueueMatrixAlert(tx, alertID, false)
	}
	if resolve {
		result := tx.Exec("UPDATE alerts_alert SET resolved=true, resolved_on=?, message=COALESCE(message,'')||? WHERE id=? AND NOT resolved",
			now, "\nGerät wurde entfernt.", alertID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			return s.enqueueMatrixAlert(tx, alertID, true)
		}
	}
	return nil
}

// usbAlertDecision: a blocked device opens one alarm and later blocks of the
// same device only attach to it; removing the device resolves it.
func usbAlertDecision(action string, open int64) (create, resolve bool) {
	switch action {
	case "blocked":
		return open == 0, false
	case "removed":
		return false, open != 0
	}
	return false, false
}

func usbAlertMessage(hostname string, event usbEventInput) string {
	name := event.Name
	if name == "" {
		name = event.InstanceID
	}
	return "USB-Gerät blockiert auf " + hostname + ": " + name + " (" + event.InstanceID + ")"
}

// normalizeUSBSnapshot keeps the agent's last usb_list reply for the offline
// view: known fields only, bounded lists, strings cleaned like event fields.
func normalizeUSBSnapshot(input map[string]json.RawMessage, now time.Time) (json.RawMessage, error) {
	raw, ok := input["devices"]
	if !ok {
		return nil, nil
	}
	var reported []map[string]json.RawMessage
	if json.Unmarshal(raw, &reported) != nil {
		return nil, validationError{"devices": {"Must be a list of objects."}}
	}
	if len(reported) > usbSnapshotMax {
		reported = reported[:usbSnapshotMax]
	}
	devices := make([]map[string]any, 0, len(reported))
	for _, item := range reported {
		if usbEventText(item, "instance_id") == "" {
			continue
		}
		device := map[string]any{}
		for _, key := range []string{"name", "instance_id", "location", "port_key", "status",
			"manufacturer", "description", "class", "service", "vendor_id", "product_id", "serial"} {
			device[key] = usbEventText(item, key)
		}
		for _, key := range []string{"storage", "enabled", "policy_allowed", "policy_blocked"} {
			device[key] = usbEventBool(item, key)
		}
		devices = append(devices, device)
	}
	out := map[string]any{
		"reported_at":       now.UTC().Format(time.RFC3339),
		"devices":           devices,
		"storage_blocked":   usbEventBool(input, "storage_blocked"),
		"write_protect":     usbEventBool(input, "write_protect"),
		"write_protectable": usbEventBool(input, "write_protectable"),
	}
	if raw, ok := input["policy"]; ok {
		var policy map[string]json.RawMessage
		if json.Unmarshal(raw, &policy) != nil {
			return nil, validationError{"policy": {"Must be an object."}}
		}
		out["policy"] = map[string]any{
			"default_allowed": usbEventBool(policy, "default_allowed"),
			"allowed_devices": usbSnapshotRules(policy, "allowed_devices"),
			"allowed_ports":   usbSnapshotRules(policy, "allowed_ports"),
			"blocked_devices": usbSnapshotRules(policy, "blocked_devices"),
			"write_protect":   usbEventBool(policy, "write_protect"),
		}
	}
	return json.Marshal(out)
}

func usbSnapshotRules(policy map[string]json.RawMessage, key string) []string {
	var values []string
	if json.Unmarshal(policy[key], &values) != nil {
		return []string{}
	}
	if len(values) > usbSnapshotMax {
		values = values[:usbSnapshotMax]
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if cleaned := usbEventClean(value); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

type usbEventInput struct {
	Action, InstanceID, Name, VendorID, ProductID string
	Serial, PortKey, Class, Manufacturer          string
	ErrorMsg                                      string
	Storage, Allowed                              bool
}

// normalizeUSBEvents keeps only well-formed events with a known action.
func normalizeUSBEvents(reported []map[string]json.RawMessage) []usbEventInput {
	if len(reported) > usbEventsPerReport {
		reported = reported[:usbEventsPerReport]
	}
	out := make([]usbEventInput, 0, len(reported))
	for _, item := range reported {
		event := usbEventInput{
			Action:       usbEventText(item, "action"),
			InstanceID:   usbEventText(item, "instance_id"),
			Name:         usbEventText(item, "name"),
			VendorID:     usbEventText(item, "vendor_id"),
			ProductID:    usbEventText(item, "product_id"),
			Serial:       usbEventText(item, "serial"),
			PortKey:      usbEventText(item, "port_key"),
			Class:        usbEventText(item, "class"),
			Manufacturer: usbEventText(item, "manufacturer"),
			ErrorMsg:     usbEventText(item, "errormsg"),
			Storage:      usbEventBool(item, "storage"),
			Allowed:      usbEventBool(item, "allowed"),
		}
		switch event.Action {
		case "connected", "removed", "blocked":
		default:
			continue
		}
		if event.InstanceID == "" {
			continue
		}
		out = append(out, event)
	}
	return out
}

func usbEventText(item map[string]json.RawMessage, key string) string {
	raw, ok := item[key]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return usbEventClean(value)
}

func usbEventClean(value string) string {
	value = strings.ToValidUTF8(strings.TrimSpace(value), "")
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, value)
	if len(value) > usbEventFieldMax {
		value = value[:usbEventFieldMax]
	}
	return value
}

func usbEventBool(item map[string]json.RawMessage, key string) bool {
	raw, ok := item[key]
	if !ok {
		return false
	}
	var value bool
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	return value
}
