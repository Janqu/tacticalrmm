package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
)

type hardwareCheckConfig struct {
	Kind            string  `json:"kind"`
	Warning         float64 `json:"warning"`
	Critical        float64 `json:"critical"`
	Hysteresis      float64 `json:"hysteresis"`
	RecoverySamples int     `json:"recovery_samples"`
}

var hardwareKinds = map[string]string{
	"smart": "SMART / NVMe", "temperature": "Temperatur", "memory": "Arbeitsspeicher",
	"filesystem": "Dateisystem-Belegung", "inodes": "Inode-Belegung", "zfs": "ZFS-Pools",
	"raid": "Linux Software-RAID", "ecc": "ECC-Speicherfehler",
}

func hardwareNumeric(kind string) bool {
	return kind == "temperature" || kind == "memory" || kind == "filesystem" || kind == "inodes"
}

func parseHardwareConfig(raw json.RawMessage) (any, any) {
	if string(bytes.TrimSpace(raw)) == "{}" {
		return map[string]any{}, nil
	}
	var cfg hardwareCheckConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || hardwareKinds[cfg.Kind] == "" {
		return nil, []string{"Eine gültige Hardware-Prüfung ist erforderlich."}
	}
	if cfg.RecoverySamples < 1 || cfg.RecoverySamples > 5 {
		return nil, []string{"Entwarnung benötigt 1 bis 5 gesunde Messungen."}
	}
	if hardwareNumeric(cfg.Kind) {
		maximum := 100.0
		if cfg.Kind == "temperature" {
			maximum = 150
		}
		if math.IsNaN(cfg.Warning) || math.IsNaN(cfg.Critical) || cfg.Warning <= 0 || cfg.Critical <= cfg.Warning || cfg.Critical > maximum || cfg.Hysteresis < 0 || cfg.Hysteresis >= cfg.Warning {
			return nil, []string{"Grenzwerte müssen 0 < Warnung < Fehler einhalten; Hysterese muss kleiner als die Warnschwelle sein."}
		}
	} else if cfg.Warning != 0 || cfg.Critical != 0 || cfg.Hysteresis != 0 {
		return nil, []string{"Diese Prüfung verwendet den gemeldeten Hardwarezustand, keine Prozentgrenzen."}
	}
	return cfg, nil
}

func hardwareConfigFrom(value any) (hardwareCheckConfig, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return hardwareCheckConfig{}, err
	}
	cfg, problem := parseHardwareConfig(raw)
	if problem != nil {
		return hardwareCheckConfig{}, validationError{"hardware_config": {"Ungültige Hardware-Konfiguration."}}
	}
	parsed, ok := cfg.(hardwareCheckConfig)
	if !ok {
		return hardwareCheckConfig{}, validationError{"hardware_config": {"Eine Hardware-Prüfung auswählen."}}
	}
	return parsed, nil
}

func validateHardwareCheck(check map[string]any) error {
	if check["check_type"] != "hardware" {
		return nil
	}
	if _, err := hardwareConfigFrom(check["hardware_config"]); err != nil {
		return err
	}
	if n := checkResultInt(check["fails_b4_alert"]); n < 1 || n > 10 {
		return validationError{"fails_b4_alert": {"1 bis 10 Messungen sind erforderlich."}}
	}
	if n := checkResultInt(check["run_interval"]); n < 60 || n > 86400 {
		return validationError{"run_interval": {"Hardware-Prüfungen benötigen ein Intervall von 60 bis 86400 Sekunden."}}
	}
	return nil
}

func resetHardwareEvidence(tx *gorm.DB, id int64, before, after map[string]any) error {
	if after["check_type"] != "hardware" {
		return nil
	}
	previous, err := hardwareConfigFrom(before["hardware_config"])
	if err != nil {
		return err
	}
	next, err := hardwareConfigFrom(after["hardware_config"])
	if err != nil {
		return err
	}
	if previous.Kind != next.Kind {
		return validationError{"hardware_config": {"Prüfart kann nicht geändert werden; eine neue Prüfung anlegen."}}
	}
	if previous != next {
		return tx.Exec("UPDATE checks_checkresult SET extra_details=COALESCE(extra_details,'{}'::jsonb)-'hardware' WHERE assigned_check_id=?", id).Error
	}
	return nil
}

type hardwareReading struct {
	Name   string   `json:"name"`
	State  string   `json:"state"`
	Value  *float64 `json:"value,omitempty"`
	Detail string   `json:"detail"`
}
type hardwareSample struct {
	Kind        string            `json:"kind"`
	CollectedAt time.Time         `json:"collected_at"`
	Readings    []hardwareReading `json:"readings"`
}
type hardwareResultDetails struct {
	Sample      hardwareSample `json:"sample"`
	State       string         `json:"state"`
	GoodSamples int            `json:"good_samples"`
}

func evaluateHardwareCheck(cfg hardwareCheckConfig, prior checkEvaluationState, raw json.RawMessage, now time.Time) (checkEvaluation, error) {
	bad := func() (checkEvaluation, error) {
		return checkEvaluation{}, validationError{"hardware": {"Ungültige Hardware-Messung."}}
	}
	var sample hardwareSample
	if len(raw) > 256*1024 || json.Unmarshal(raw, &sample) != nil || sample.Kind != cfg.Kind || sample.CollectedAt.IsZero() || len(sample.Readings) > 256 {
		return bad()
	}
	// A repeated delivery is not a second healthy observation.
	if !prior.Hardware.Sample.CollectedAt.IsZero() && !sample.CollectedAt.After(prior.Hardware.Sample.CollectedAt) {
		return bad()
	}
	state, severity := "ok", "warning"
	details := []string{}
	unknown := false
	seen := map[string]bool{}
	for _, r := range sample.Readings {
		if seen[r.Name] {
			return bad()
		}
		seen[r.Name] = true
	}
	for _, r := range prior.Hardware.Sample.Readings {
		if !seen[r.Name] && (r.State != "unknown" || r.Detail == "Zuvor gemeldeter Sensor fehlt") {
			unknown = true
			if len(sample.Readings) < 256 {
				sample.Readings = append(sample.Readings, hardwareReading{Name: r.Name, State: "unknown", Detail: "Zuvor gemeldeter Sensor fehlt"})
			}
		}
	}
	stale := now.Sub(sample.CollectedAt) > 10*time.Minute || sample.CollectedAt.After(now.Add(5*time.Minute))
	for _, reading := range sample.Readings {
		if reading.Name == "" || len(reading.Name) > 256 || len(reading.Detail) > 2048 {
			return bad()
		}
		current := reading.State
		switch current {
		case "ok", "warning", "error", "unknown":
		default:
			return bad()
		}
		if reading.Value != nil {
			value := *reading.Value
			if math.IsNaN(value) || math.IsInf(value, 0) || value < -100 || value > 1e15 {
				return bad()
			}
			if hardwareNumeric(cfg.Kind) {
				upper := 100.0
				lower := 0.0
				if cfg.Kind == "temperature" {
					upper = 150
					lower = -40
				}
				if value < lower || value > upper {
					return bad()
				}
			}
		}
		if hardwareNumeric(cfg.Kind) && current != "unknown" {
			if reading.Value == nil {
				return bad()
			}
			switch value := *reading.Value; {
			case value >= cfg.Critical:
				current = "error"
			case value >= cfg.Warning:
				current = "warning"
			case prior.FailCount > 0 && value >= cfg.Warning-cfg.Hysteresis:
				current = "warning"
			}
		}
		switch current {
		case "error":
			state, severity = "error", "error"
		case "warning":
			if state != "error" {
				state = "warning"
			}
		case "unknown":
			unknown = true
		}
		line := reading.Name + ": " + current
		if reading.Value != nil {
			line += fmt.Sprintf(" (%.1f)", *reading.Value)
		}
		if reading.Detail != "" {
			line += " – " + reading.Detail
		}
		details = append(details, line)
	}
	if stale {
		state = "unknown"
		details = []string{"Messung ist veraltet oder die Gerätezeit liegt in der Zukunft."}
		unknown = true
	}
	if len(sample.Readings) == 0 {
		unknown = true
		details = append(details, "Keine Messwerte verfügbar.")
	}
	if unknown && state == "ok" {
		state = "unknown"
	}
	status := "failing"
	failures := prior.FailCount + 1
	good := 0
	if state == "ok" {
		good = prior.Hardware.GoodSamples + 1
		if prior.FailCount == 0 || good >= cfg.RecoverySamples {
			status = "passing"
			failures = 0
			good = cfg.RecoverySamples
		} else {
			state = "recovering"
			severity = prior.Severity
			failures = prior.FailCount
			details = append(details, fmt.Sprintf("Entwarnung ausstehend: %d/%d gesunde Messungen", good, cfg.RecoverySamples))
		}
	} else if unknown && prior.Severity == "error" {
		severity = "error"
	}
	message := hardwareKinds[cfg.Kind] + ": " + state + "\n" + strings.Join(details, "\n")
	if len(message) > 12000 {
		message = string([]rune(message)[:min(3000, len([]rune(message)))])
	}
	result := hardwareResultDetails{Sample: sample, State: state, GoodSamples: good}
	value := 0.0
	if status == "failing" {
		value = 1
	}
	return checkEvaluation{Updates: map[string]any{"status": status, "alert_severity": severity, "fail_count": failures, "more_info": message, "extra_details": map[string]any{"hardware": result}}, HistoryValue: &value, HistoryDetails: map[string]any{"state": state, "summary": message}}, nil
}
