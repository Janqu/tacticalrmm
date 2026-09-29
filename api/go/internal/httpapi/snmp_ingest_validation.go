package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

type snmpIngestMetric struct {
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
}
type snmpIngestRow struct {
	ID             int64              `json:"id"`
	Reachable      bool               `json:"reachable"`
	ModelName      *string            `json:"model_name"`
	Serial         *string            `json:"serial"`
	Error          *string            `json:"error"`
	Metrics        []snmpIngestMetric `json:"metrics"`
	SwitchSnapshot json.RawMessage    `json:"switch_snapshot"`
}

// Validate the whole poll before the handler checks duplicates, scope or writes.
func parseSNMPIngest(body []byte) ([]snmpIngestRow, any) {
	if !json.Valid(body) {
		return nil, map[string]any{"detail": "JSON parse error - Invalid JSON."}
	}
	if jsonType(body) == "NoneType" {
		return nil, map[string]any{"non_field_errors": []string{"No data provided"}}
	}
	if jsonType(body) != "list" {
		return nil, map[string]any{"non_field_errors": []string{"Expected a list of items but got type \"" + jsonType(body) + "\"."}}
	}
	var input []json.RawMessage
	json.Unmarshal(body, &input)
	if len(input) > 1000 {
		return nil, map[string]any{"non_field_errors": []string{"Ensure this field has no more than 1000 elements."}}
	}
	rows := make([]snmpIngestRow, len(input))
	problems := make([]any, len(input))
	invalid := false
	for i, raw := range input {
		problem := map[string]any{}
		problems[i] = problem
		if jsonType(raw) != "dict" {
			message := "Invalid data. Expected a dictionary, but got " + jsonType(raw) + "."
			if jsonType(raw) == "NoneType" {
				problems[i] = []string{"This field may not be null."}
				invalid = true
				continue
			}
			problem["non_field_errors"] = []string{message}
			invalid = true
			continue
		}
		var fields map[string]json.RawMessage
		json.Unmarshal(raw, &fields)
		row := snmpIngestRow{Metrics: []snmpIngestMetric{}}
		if value, ok := fields["id"]; !ok {
			problem["id"] = []string{"This field is required."}
		} else {
			id, err := snmpIngestInteger(value)
			if err != "" {
				problem["id"] = []string{err}
			} else {
				row.ID = id
			}
		}
		if value, ok := fields["reachable"]; !ok {
			problem["reachable"] = []string{"This field is required."}
		} else {
			value, errs := booleanField(value)
			if len(errs) > 0 {
				problem["reachable"] = errs
			} else {
				row.Reachable = value
			}
		}
		for _, field := range []struct {
			name   string
			limit  int
			target **string
		}{{"model_name", 255, &row.ModelName}, {"serial", 255, &row.Serial}, {"error", 2000, &row.Error}} {
			if value, ok := fields[field.name]; ok {
				text, errs := charField(value, field.limit, true, true)
				if len(errs) > 0 {
					problem[field.name] = errs
				} else {
					*field.target = text
				}
			}
		}
		if value, ok := fields["metrics"]; ok {
			metrics, errs := parseSNMPMetrics(value)
			if errs != nil {
				problem["metrics"] = errs
			} else {
				row.Metrics = metrics
			}
		}
		if value, ok := fields["switch_snapshot"]; ok {
			if jsonType(value) == "NoneType" {
				problem["switch_snapshot"] = []string{"This field may not be null."}
			} else if !validSNMPSwitchSnapshot(value) {
				problem["switch_snapshot"] = []string{"Invalid switch snapshot (maximum 256 entries per table)."}
			} else {
				row.SwitchSnapshot = value
			}
		}
		rows[i] = row
		if len(problem) > 0 {
			invalid = true
		}
	}
	if invalid {
		return nil, problems
	}
	return rows, nil
}

func snmpIngestInteger(raw json.RawMessage) (int64, string) {
	kind := jsonType(raw)
	if kind == "NoneType" {
		return 0, "This field may not be null."
	}
	value := string(raw)
	if kind == "str" {
		json.Unmarshal(raw, &value)
	} else if kind == "float" {
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || math.Trunc(number) != number {
			return 0, "A valid integer is required."
		}
		value = strconv.FormatFloat(number, 'f', -1, 64)
	} else if kind != "int" {
		return 0, "A valid integer is required."
	}
	if utf8.RuneCountInString(value) > 1000 {
		return 0, "String value too large."
	}
	value = strings.TrimSpace(value)
	if dot := strings.LastIndex(value, "."); dot >= 0 && strings.Trim(value[dot+1:], "0") == "" {
		value = value[:dot]
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, "A valid integer is required."
	}
	return id, ""
}

func parseSNMPMetrics(raw json.RawMessage) ([]snmpIngestMetric, any) {
	if jsonType(raw) == "NoneType" {
		return nil, []string{"This field may not be null."}
	}
	if jsonType(raw) != "dict" {
		return nil, []string{"Expected a dictionary of items but got type \"" + jsonType(raw) + "\"."}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.Token()
	values := map[string]json.RawMessage{}
	names := []string{}
	for decoder.More() {
		key, _ := decoder.Token()
		name := key.(string)
		var value json.RawMessage
		decoder.Decode(&value)
		if _, exists := values[name]; !exists {
			names = append(names, name)
		}
		values[name] = value
	}
	metrics := make([]snmpIngestMetric, 0, len(names))
	problems := map[string]any{}
	for _, name := range names {
		value := values[name]
		var reading *float64
		if jsonType(value) != "NoneType" {
			number, err := snmpIngestFloat(value)
			if err != "" {
				problems[name] = []string{err}
				continue
			}
			reading = &number
		}
		metrics = append(metrics, snmpIngestMetric{Name: name, Value: reading})
	}
	if len(problems) > 0 {
		return nil, problems
	}
	if len(metrics) > 64 {
		return nil, []string{"too many metrics, max 64"}
	}
	for _, metric := range metrics {
		if utf8.RuneCountInString(metric.Name) > 100 {
			return nil, []string{"metric name longer than 100 chars"}
		}
		if strings.ContainsRune(metric.Name, 0) {
			return nil, []string{"Metric names must not contain null characters."}
		}
		if metric.Value != nil && (math.IsNaN(*metric.Value) || math.IsInf(*metric.Value, 0)) {
			return nil, []string{metric.Name + ": value must be finite"}
		}
	}
	return metrics, nil
}

func snmpIngestFloat(raw json.RawMessage) (float64, string) {
	value := string(raw)
	switch jsonType(raw) {
	case "str":
		json.Unmarshal(raw, &value)
	case "bool":
		if value == "true" {
			return 1, ""
		}
		return 0, ""
	case "int", "float":
	default:
		return 0, "A valid number is required."
	}
	if utf8.RuneCountInString(value) > 1000 {
		return 0, "String value too large."
	}
	value = strings.TrimSpace(value)
	for i, r := range value {
		if r == '_' && (i == 0 || i+1 == len(value) || value[i-1] < '0' || value[i-1] > '9' || value[i+1] < '0' || value[i+1] > '9') {
			return 0, "A valid number is required."
		}
	}
	value = strings.ReplaceAll(value, "_", "")
	switch strings.ToLower(value) {
	case "inf", "+inf", "infinity", "+infinity":
		return math.Inf(1), ""
	case "-inf", "-infinity":
		return math.Inf(-1), ""
	case "nan", "+nan", "-nan":
		return math.NaN(), ""
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil && !math.IsInf(number, 0) {
		return 0, "A valid number is required."
	}
	return number, ""
}

func validSNMPSwitchSnapshot(raw json.RawMessage) bool {
	var snapshot map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&snapshot) != nil || len(snapshot) != 4 {
		return false
	}
	if _, ok := snapshot["incomplete"].(bool); !ok {
		return false
	}
	integer := func(value any, min, max uint64) bool {
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		parsed, err := strconv.ParseUint(string(number), 10, 64)
		return err == nil && parsed >= min && parsed <= max
	}
	for _, table := range []string{"ports", "poe_ports", "poe_power"} {
		rows, ok := snapshot[table].([]any)
		if !ok || len(rows) > 256 {
			return false
		}
		seen := map[string]bool{}
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok {
				return false
			}
			key := ""
			if table == "ports" {
				if !integer(row["index"], 1, 2147483647) {
					return false
				}
				if _, ok := row["name"].(string); !ok {
					return false
				}
				key = fmt.Sprint(row["index"])
				for field, value := range row {
					switch field {
					case "name", "alias":
						text, ok := value.(string)
						if !ok || utf8.RuneCountInString(text) > 255 || strings.ContainsRune(text, 0) {
							return false
						}
					case "in_octets", "out_octets":
						text, ok := value.(string)
						if !ok || len(text) < 1 || len(text) > 20 || strings.Trim(text, "0123456789") != "" {
							return false
						}
						if _, err := strconv.ParseUint(text, 10, 64); err != nil {
							return false
						}
					case "admin_status":
						if !integer(value, 1, 3) {
							return false
						}
					case "oper_status":
						if !integer(value, 1, 7) {
							return false
						}
					case "index", "if_type", "speed_mbps", "in_errors", "out_errors", "in_discards", "out_discards":
						if !integer(value, 0, 4294967295) {
							return false
						}
					default:
						return false
					}
				}
			} else {
				if !integer(row["group"], 1, 2147483647) {
					return false
				}
				key = fmt.Sprint(row["group"])
				if table == "poe_ports" {
					if len(row) != 3 || !integer(row["port"], 1, 2147483647) || !integer(row["status"], 1, 6) {
						return false
					}
					key += "/" + fmt.Sprint(row["port"])
				} else if len(row) != 2 || !integer(row["watts"], 0, 4294967295) {
					return false
				}
			}
			if seen[key] {
				return false
			}
			seen[key] = true
		}
	}
	return true
}
