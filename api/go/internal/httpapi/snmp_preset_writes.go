package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) registerSNMPPresetWrites(app *fiber.App) {
	app.Post("/qdt_snmp/presets/", s.authenticate, require("can_manage_sites"), require("can_edit_core_settings"), s.createSNMPPreset)
	app.Delete("/qdt_snmp/presets/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_sites"), require("can_edit_core_settings"), s.deleteSNMPPreset)
}

func parseSNMPPreset(input map[string]json.RawMessage) (snmpPresetRow, error) {
	row := snmpPresetRow{MetricMap: json.RawMessage(`{}`), Thresholds: json.RawMessage(`{}`)}
	bad := validationError{}
	if raw, ok := input["name"]; !ok {
		bad["name"] = []string{"This field is required."}
	} else {
		if jsonType(raw) == "float" {
			var value float64
			if json.Unmarshal(raw, &value) == nil {
				raw, _ = json.Marshal(snmpFloat(value))
			}
		}
		value, messages := charField(raw, 120, false, false)
		if len(messages) > 0 {
			bad["name"] = messages
		} else {
			row.Name = *value
		}
	}
	if raw, ok := input["device_type"]; !ok {
		bad["device_type"] = []string{"This field is required."}
	} else {
		value, messages := choiceField(raw, "printer", "ups", "switch", "firewall", "nas", "server", "other")
		if len(messages) > 0 {
			if jsonType(raw) != "NoneType" {
				messages = []string{fmt.Sprintf("\"%s\" is not a valid choice.", snmpPresetPythonValue(raw, false))}
			}
			bad["device_type"] = messages
		} else {
			row.DeviceType = value
		}
	}
	for _, field := range []string{"metric_map", "thresholds"} {
		if raw, ok := input[field]; ok {
			if message := validateSNMPPresetMetrics(raw, field); message != "" {
				bad[field] = []string{message}
			} else if field == "metric_map" {
				row.MetricMap = raw
			} else {
				row.Thresholds = raw
			}
		}
	}
	if len(bad) > 0 {
		return row, bad
	}
	return row, nil
}

// Decode names in request order: Python reports the first invalid metric, not a
// random map entry. Duplicate JSON keys keep their first position and last value.
func snmpPresetObject(raw json.RawMessage) ([]string, map[string]json.RawMessage) {
	if jsonType(raw) != "dict" {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil, nil
	}
	keys := []string{}
	values := map[string]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, nil
		}
		key := token.(string)
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, nil
		}
		if _, ok := values[key]; !ok {
			keys = append(keys, key)
		}
		values[key] = value
	}
	return keys, values
}

var snmpPresetOID = regexp.MustCompile(`^\p{Nd}+(\.\p{Nd}+)+$`)

func validateSNMPPresetMetrics(raw json.RawMessage, field string) string {
	if jsonType(raw) == "NoneType" {
		return "This field may not be null."
	}
	names, metrics := snmpPresetObject(raw)
	if metrics == nil {
		return field + " must be an object"
	}
	if len(metrics) > 64 {
		return "At most 64 metrics are supported."
	}
	number := func(raw json.RawMessage) (float64, bool) {
		var n float64
		err := json.Unmarshal(raw, &n)
		return n, err == nil && (jsonType(raw) == "int" || jsonType(raw) == "float") && !math.IsInf(n, 0) && !math.IsNaN(n)
	}
	for _, name := range names {
		if name == "" || utf8.RuneCountInString(name) > 100 {
			return "Metric names must contain 1–100 characters."
		}
		keys, spec := snmpPresetObject(metrics[name])
		if spec == nil {
			return name + ": entry must be an object"
		}
		allowed := []string{"max_oid", "oid", "scale"}
		if field == "thresholds" {
			allowed = []string{"direction", "error", "warning"}
		}
		unknown := []string{}
		for _, key := range keys {
			found := false
			for _, a := range allowed {
				if key == a {
					found = true
				}
			}
			if !found {
				unknown = append(unknown, key)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			u, _ := json.Marshal(unknown)
			a, _ := json.Marshal(allowed)
			return fmt.Sprintf("%s: unknown keys %s, allowed are %s", name, snmpPresetPythonValue(u, true), snmpPresetPythonValue(a, true))
		}
		if field == "metric_map" {
			for _, key := range []string{"oid", "max_oid"} {
				if raw, ok := spec[key]; ok {
					var oid string
					if json.Unmarshal(raw, &oid) != nil || !snmpPresetOID.MatchString(oid) {
						return name + ": " + key + " is not a dotted OID"
					}
				}
			}
			if _, ok := spec["oid"]; !ok {
				return name + ": oid is required"
			}
			if raw, ok := spec["scale"]; ok {
				if _, valid := number(raw); !valid {
					return name + ": scale must be a finite number"
				}
			}
		} else {
			warning, hasWarning := spec["warning"]
			failure, hasError := spec["error"]
			if !hasWarning && !hasError {
				return name + ": needs a warning or an error level"
			}
			for _, key := range []string{"warning", "error"} {
				if raw, ok := spec[key]; ok {
					if _, valid := number(raw); !valid {
						return name + ": " + key + " must be a finite number"
					}
				}
			}
			direction := "below"
			if raw, ok := spec["direction"]; ok {
				if jsonType(raw) != "str" || json.Unmarshal(raw, &direction) != nil || (direction != "below" && direction != "above") {
					return name + ": direction must be below or above"
				}
			}
			if hasWarning && hasError {
				w, _ := number(warning)
				e, _ := number(failure)
				if (direction == "below" && e > w) || (direction == "above" && e < w) {
					return name + ": error must be beyond the warning threshold."
				}
			}
		}
	}
	return ""
}

func snmpPresetPythonValue(raw json.RawMessage, repr bool) string {
	return snmpPresetPythonValueDepth(raw, repr, 0)
}

func snmpPresetPythonValueDepth(raw json.RawMessage, repr bool, depth int) string {
	if depth >= 64 {
		return "<value too deeply nested>"
	}

	switch jsonType(raw) {
	case "NoneType":
		return "None"
	case "bool":
		if string(raw) == "true" {
			return "True"
		}
		return "False"
	case "str":
		var value string
		_ = json.Unmarshal(raw, &value)
		if !repr {
			return value
		}
		quote := "'"
		if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
			quote = `"`
		}
		escaped := strconv.Quote(value)
		escaped = escaped[1 : len(escaped)-1]
		if quote == "'" {
			escaped = strings.ReplaceAll(escaped, `\"`, `"`)
			escaped = strings.ReplaceAll(escaped, "'", `\'`)
		}
		return quote + escaped + quote
	case "list":
		var values []json.RawMessage
		_ = json.Unmarshal(raw, &values)
		out := []string{}
		for _, v := range values {
			out = append(out, snmpPresetPythonValueDepth(v, true, depth+1))
		}
		return "[" + strings.Join(out, ", ") + "]"
	case "dict":
		keys, values := snmpPresetObject(raw)
		out := []string{}
		for _, key := range keys {
			encoded, _ := json.Marshal(key)
			out = append(out, snmpPresetPythonValueDepth(encoded, true, depth+1)+": "+snmpPresetPythonValueDepth(values[key], true, depth+1))
		}
		return "{" + strings.Join(out, ", ") + "}"
	case "float":
		var n float64
		if json.Unmarshal(raw, &n) == nil {
			return snmpFloat(n)
		}
	}
	return string(raw)
}

func (s *Server) createSNMPPreset(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return coreError(c, err)
	}
	row, err := parseSNMPPreset(input)
	if err != nil {
		return coreError(c, err)
	}
	row.CreatedTime = time.Now().UTC().Truncate(time.Microsecond)
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		return tx.Raw(`INSERT INTO qdt_snmp_snmpdevicepreset(name,device_type,metric_map,thresholds,created_time) VALUES(?,?,?::jsonb,?::jsonb,?) RETURNING id`, row.Name, row.DeviceType, string(row.MetricMap), string(row.Thresholds), row.CreatedTime).Scan(&row.ID).Error
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(row)
}

func (s *Server) deleteSNMPPreset(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	result := s.DB.WithContext(c.Context()).Exec("DELETE FROM qdt_snmp_snmpdevicepreset WHERE id=?", id)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return lookupError(gorm.ErrRecordNotFound, "SnmpDevicePreset")
	}
	return c.JSON("Preset was removed")
}
