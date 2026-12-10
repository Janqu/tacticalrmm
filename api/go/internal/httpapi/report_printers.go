package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type printerReading struct {
	ID, DeviceID int64
	Metric       string
	Value        *float64
	Timestamp    time.Time
}
type printerSeries struct {
	First, Last           printerReading
	Count, Invalid, Rises int
	Min, Max              float64
	Previous              *float64
	Reset                 bool
}

func (s *printerSeries) add(reading printerReading, supply bool) {
	valid := reading.Value != nil && !math.IsNaN(*reading.Value) && !math.IsInf(*reading.Value, 0) && *reading.Value >= 0
	if supply {
		valid = valid && *reading.Value <= 100
	}
	if !supply {
		if s.Count == 0 {
			s.First = reading
		}
		s.Last = reading
		s.Count++
	}
	if !valid {
		s.Invalid++
		if supply {
			s.Previous = nil
		}
		return
	}
	value := *reading.Value
	if supply {
		if s.Count == 0 {
			s.First = reading
			s.Min = value
			s.Max = value
		}
		s.Last = reading
		s.Min = min(s.Min, value)
		s.Max = max(s.Max, value)
		s.Count++
		if s.Previous != nil && value > *s.Previous {
			s.Rises++
		}
	} else if s.Previous != nil && value < *s.Previous {
		s.Reset = true
	}
	s.Previous = reading.Value
}

// retiredSNMPMetric: go_snmp_latest keeps a metric's last row after the device
// stops reporting it (renamed metric, or a tray level that turned into the SNMP
// code -3 "paper present", which the probe drops). A row older than the
// device's newest reading by more than its offline interval (at least an hour)
// is no longer current and would show a stale "leer".
func retiredSNMPMetric(newest, stamp time.Time, offlineMinutes int64) bool {
	window := time.Duration(max(offlineMinutes, 60)) * time.Minute
	return newest.Sub(stamp) > window
}

func printerSeverity(raw []byte, metric string, value float64) string {
	thresholds, err := decodeRow(raw)
	if err != nil {
		return ""
	}
	var spec any
	spec, found := thresholds[metric]
	if !found {
		for _, key := range reportJSONKeys(thresholds) {
			if strings.HasSuffix(key, ".") && strings.HasPrefix(metric, key) {
				spec = thresholds[key]
				found = true
				break
			}
		}
	}
	if !found && strings.HasPrefix(metric, "supply.") {
		spec = map[string]any{"warning": float64(20), "error": float64(10), "direction": "below"}
	}
	settings, _ := spec.(map[string]any)
	below := settings["direction"] == nil || settings["direction"] == "below"
	for _, level := range []string{"error", "warning"} {
		if limit, ok := reportNumber(settings[level]); ok && ((below && value <= limit) || (!below && value >= limit)) {
			return level
		}
	}
	return ""
}

func buildPrinterReport(db *gorm.DB, client reportSiteOption, sites []reportSiteOption, filters fiber.Map, now time.Time) (fiber.Map, error) {
	since := now.AddDate(0, 0, -int(filters["patch_days"].(int64)))
	siteIDs := []int64{}
	for _, site := range sites {
		siteIDs = append(siteIDs, site.ID)
	}
	devices := []snmpDeviceRow{}
	if err := db.Table("qdt_snmp_snmpdevice d").Joins("JOIN clients_site s ON s.id=d.site_id").Where("d.site_id IN ? AND d.device_type='printer'", siteIDs).
		Select("d.id,d.site_id,s.name AS site_name,d.name,d.ip,d.enabled,d.description,d.offline_minutes,d.metric_map,d.thresholds,d.model_name,d.serial,d.last_seen,d.last_error").Order("d.name,d.id").Find(&devices).Error; err != nil {
		return nil, err
	}
	ids := []int64{}
	deviceSites := map[int64]int64{}
	for _, device := range devices {
		ids = append(ids, device.ID)
		deviceSites[device.ID] = device.Site
	}
	assets, err := reportAssetDetails(db, "snmp_device_id", deviceSites, client.ID)
	if err != nil {
		return nil, err
	}
	latest := map[int64]map[string]printerReading{}
	series := map[int64]map[string]*printerSeries{}
	usage := map[int64]*printerUsage{}
	if len(ids) > 0 {
		var readings []printerReading
		if err := db.Table("qdt_snmp_snmpreading").Where("device_id IN ? AND timestamp<=?", ids, now).
			Select("DISTINCT ON(device_id,metric) id,device_id,metric,value,timestamp").Order("device_id,metric,timestamp DESC,id DESC").Find(&readings).Error; err != nil {
			return nil, err
		}
		for _, reading := range readings {
			if latest[reading.DeviceID] == nil {
				latest[reading.DeviceID] = map[string]printerReading{}
			}
			latest[reading.DeviceID][reading.Metric] = reading
		}
		rows, err := db.Table("qdt_snmp_snmpreading").Where("device_id IN ? AND timestamp>=? AND timestamp<=? AND (metric LIKE 'pages.%' OR metric LIKE 'supply.%')", ids, since, now).
			Select("id,device_id,metric,value,timestamp").Order("timestamp,id").Rows()
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var reading printerReading
			if err := db.ScanRows(rows, &reading); err != nil {
				return nil, err
			}
			if series[reading.DeviceID] == nil {
				series[reading.DeviceID] = map[string]*printerSeries{}
			}
			state := series[reading.DeviceID][reading.Metric]
			if state == nil {
				state = &printerSeries{}
				series[reading.DeviceID][reading.Metric] = state
			}
			state.add(reading, strings.HasPrefix(reading.Metric, "supply."))
			if usage[reading.DeviceID] == nil {
				usage[reading.DeviceID] = &printerUsage{}
			}
			usage[reading.DeviceID].add(reading)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	data := [][]any{}
	actions := []fiber.Map{}
	deviceRows := []fiber.Map{}
	volume := float64(0)
	measured, missing, online := 0, 0, 0
	attention, staleDevices := map[int64]bool{}, map[int64]bool{}
	general := func(value float64) string { return strconv.FormatFloat(value, 'g', 6, 64) }
	for _, device := range devices {
		device.prepareResponse(now)
		if device.Status == "online" {
			online++
		}
		add := func(section, label string, value any, stamp *time.Time) {
			timestamp := "–"
			if stamp != nil {
				timestamp = reportISO(*stamp)
			}
			data = append(data, []any{device.Name, device.SiteName, device.IP, section, label, reportInventoryValue(value), timestamp})
		}
		// Structured per-printer data for the mail layout (additive to the
		// generic topic rows that archives and the web viewer use).
		supplies, trays := []fiber.Map{}, []fiber.Map{}
		var pagesTotal *float64
		var measuredAt *time.Time
		for _, field := range assets[device.ID] {
			add("Geräteakte", field[0].(string), field[1], nil)
		}
		text := func(value *string) any {
			if value == nil {
				return nil
			}
			return *value
		}
		enabled := "Nein"
		if device.Enabled {
			enabled = "Ja"
		}
		for _, field := range [][2]any{{"Modell", text(device.ModelName)}, {"Seriennummer", text(device.Serial)}, {"Beschreibung", text(device.Description)}, {"Status", map[string]string{"online": "Online", "offline": "Offline", "pending": "Noch nicht abgefragt"}[device.Status]}, {"Abfrage aktiviert", enabled}} {
			add("Drucker", field[0].(string), field[1], device.LastSeen)
		}
		samples := latest[device.ID]
		configured, _ := decodeRow(device.MetricMap)
		metricSet := map[string]bool{"pages.total": true}
		for key := range samples {
			metricSet[key] = true
		}
		for key := range configured {
			metricSet[key] = true
		}
		metrics := make([]string, 0, len(metricSet))
		hasSupply := false
		for key := range metricSet {
			metrics = append(metrics, key)
			hasSupply = hasSupply || strings.HasPrefix(key, "supply.")
		}
		sort.Strings(metrics)
		if !hasSupply {
			add("Füllstände / Verschleiß", "Verbrauchsmaterial und Verschleißteile", "Keine Messwerte gemeldet", nil)
		}
		if len(samples) == 0 {
			missing++
		}
		var newest time.Time
		for _, sample := range samples {
			if sample.Timestamp.After(newest) {
				newest = sample.Timestamp
			}
		}
		for _, metric := range metrics {
			reading, exists := samples[metric]
			if exists && configured[metric] == nil && retiredSNMPMetric(newest, reading.Timestamp, device.OfflineMinutes) {
				continue
			}
			var stamp *time.Time
			if exists {
				stamp = &reading.Timestamp
			}
			value := reading.Value
			mapping, _ := configured[metric].(map[string]any)
			percent := strings.HasPrefix(metric, "supply.") || strings.HasPrefix(metric, "tray.") || strings.HasSuffix(metric, ".percent") || pyTruthy(mapping["max_oid"])
			counter := strings.HasPrefix(metric, "pages.")
			if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0) || (percent && (*value < 0 || *value > 100)) || (counter && *value < 0)) {
				value = nil
			}
			section := "Weitere SNMP-Werte"
			if percent {
				section = "Füllstände / Verschleiß"
			} else if counter {
				section = "Zählerstände"
			}
			var display any
			if value != nil {
				display = *value
				if percent {
					display = general(*value) + " %"
				}
			}
			add(section, metric, display, stamp)
			if stamp != nil && (measuredAt == nil || stamp.After(*measuredAt)) {
				measuredAt = stamp
			}
			switch {
			case strings.HasPrefix(metric, "supply."):
				severity := ""
				if value != nil {
					severity = printerSeverity(device.Thresholds, metric, *value)
				}
				supplies = append(supplies, fiber.Map{"name": strings.TrimPrefix(metric, "supply."), "level": value, "severity": severity})
			case strings.HasPrefix(metric, "tray."):
				// Trays reporting only "present" or "unknown" have no stored level.
				state := "unknown"
				manual := manualFeedTray(metric) && !exactSNMPThreshold(string(device.Thresholds), metric)
				if value != nil {
					state = "ok"
					if *value <= 0 {
						state = "empty"
					} else if printerSeverity(device.Thresholds, metric, *value) != "" || *value < 15 {
						state = "low"
					}
					// Shown, but neither a warning nor counted as "Papier leer".
					if manual && state != "ok" {
						state = "manual_" + state
					}
				}
				trays = append(trays, fiber.Map{"name": strings.TrimPrefix(metric, "tray."), "level": value, "state": state, "manual_feed": manual})
			case metric == "pages.total" && value != nil:
				pagesTotal = value
			}
			if stamp != nil && now.Sub(*stamp).Seconds() > float64(device.OfflineMinutes)*60 {
				staleDevices[device.ID] = true
				add("Datenqualität", metric, "Veraltet: Messwert älter als das konfigurierte Offline-Intervall", stamp)
			}
			state := series[device.ID][metric]
			if strings.HasPrefix(metric, "supply.") && state != nil {
				add("Füllstandsverlauf", metric+": gültige / ungültige Messungen", fmt.Sprintf("%d / %d", state.Count, state.Invalid), nil)
				if state.Count > 0 {
					add("Füllstandsverlauf", metric+": Minimum / Maximum", general(state.Min)+" % / "+general(state.Max)+" %", nil)
				}
				if state.Count >= 2 && state.Last.Timestamp.After(state.First.Timestamp) {
					add("Füllstandsverlauf", metric+": Messintervall", reportISO(state.First.Timestamp)+" bis "+reportISO(state.Last.Timestamp), nil)
					add("Füllstandsverlauf", metric+": Nettoänderung (Prozentpunkte)", *state.Last.Value-*state.First.Value, nil)
					add("Füllstandsverlauf", metric+": beobachtete Anstiege", strconv.Itoa(state.Rises), nil)
				}
				if consumed := usage[device.ID].Supplies[metric]; consumed != nil && len(consumed.Daily) > 0 && state.Count >= 2 {
					add("Füllstandsverlauf", metric+": Verbrauch (Prozentpunkte)", math.Round(consumed.Consumption*10)/10, nil)
					add("Füllstandsverlauf", metric+fmt.Sprintf(": Wechsel/Nachfüllungen (Anstieg ab %d Punkten)", tonerRiseThreshold), strconv.Itoa(consumed.Changes), nil)
				}
			}
			if value != nil && !(manualFeedTray(metric) && !exactSNMPThreshold(string(device.Thresholds), metric)) {
				if severity := printerSeverity(device.Thresholds, metric, *value); severity != "" {
					attention[device.ID] = true
					if severity == "error" {
						severity = "negative"
					}
					actions = append(actions, fiber.Map{"count": 1, "severity": severity, "title": device.Name + ": " + metric, "text": fmt.Sprintf("Gemeldeter Wert %s; Gerätegrenzwert erreicht. Messzeitpunkt: %s. Material bzw. Wartung prüfen.", general(*value), reportISO(*stamp))})
				}
			}
			if !counter {
				continue
			}
			var delta *float64
			detail := "Nicht berechenbar: mindestens zwei gültige Zählerstände im Zeitraum erforderlich."
			if state != nil {
				switch {
				case state.Reset:
					detail = "Nicht berechenbar: Zählerrücksetzung im Messintervall."
				case state.Invalid > 0:
					detail = "Nicht berechenbar: ungültige oder fehlende Zählerwerte im Messintervall."
				case state.Count >= 2 && state.Last.Timestamp.After(state.First.Timestamp):
					difference := *state.Last.Value - *state.First.Value
					delta = &difference
					detail = general(difference) + " (Zählerdifferenz)"
					days := state.Last.Timestamp.Sub(state.First.Timestamp).Seconds() / 86400
					rate, _ := strconv.ParseFloat(strconv.FormatFloat(difference/days, 'f', 2, 64), 64)
					add("Druckleistung", metric+": Zählereinheiten je gemessenem Tag", rate, nil)
				}
				add("Druckvolumen", metric+": Messintervall", reportISO(state.First.Timestamp)+" bis "+reportISO(state.Last.Timestamp), nil)
			}
			add("Druckvolumen", metric, detail, nil)
			if metric == "pages.total" && delta != nil {
				volume += *delta
				measured++
			}
		}
		state := "ok"
		for _, supply := range supplies {
			if supply["severity"] == "error" {
				state = "error"
			} else if supply["severity"] == "warning" && state == "ok" {
				state = "warning"
			}
		}
		for _, tray := range trays {
			if tray["state"] == "empty" {
				state = "error"
			} else if tray["state"] == "low" && state == "ok" {
				state = "warning"
			}
		}
		if staleDevices[device.ID] && state == "ok" {
			state = "warning"
		}
		if device.Status != "online" {
			state = "offline"
		}
		model := ""
		if device.ModelName != nil {
			model = *device.ModelName
		}
		deviceRows = append(deviceRows, fiber.Map{"device_id": device.ID, "name": device.Name, "site_id": device.Site,
			"site": device.SiteName, "ip": device.IP, "model": model, "status": device.Status, "state": state, "stale": staleDevices[device.ID],
			"measured_at": datetime(measuredAt), "pages_total": pagesTotal, "supplies": supplies, "trays": trays})
	}
	var alertCount int64
	alertRows := []fiber.Map{}
	if len(ids) > 0 {
		query := db.Table("qdt_snmp_snmpalert a").Joins("JOIN qdt_snmp_snmpdevice d ON d.id=a.device_id").Where("a.device_id IN ?", ids)
		siteIDs := make([]int64, 0, len(sites))
		for _, site := range sites {
			siteIDs = append(siteIDs, site.ID)
		}
		query, err := restrictSNMPAlertOrigins(db, query, "a.alert_id", db.Table("clients_site").Select("id").Where("id IN ?", siteIDs))
		if err != nil {
			return nil, err
		}
		if err := query.Count(&alertCount).Error; err != nil {
			return nil, err
		}
		var alerts []struct {
			ID, DeviceID           int64
			Name, Metric, Severity string
			CreatedTime            time.Time
		}
		if err := query.Select("a.id,a.device_id,d.name,a.metric,a.severity,a.created_time").Order("a.created_time DESC,a.id").Limit(500).Find(&alerts).Error; err != nil {
			return nil, err
		}
		for _, alert := range alerts {
			alertRows = append(alertRows, fiber.Map{"id": alert.ID, "agent_id": fmt.Sprintf("snmp:%d", alert.DeviceID), "hostname": alert.Name, "severity": alert.Severity, "message": alert.Name + ": " + alert.Metric, "alert_time": datetime(&alert.CreatedTime)})
		}
	}
	metrics := []fiber.Map{}
	summary := fiber.Map{"open_alerts": alertCount}
	var volumeValue any = 0
	if measured > 0 {
		volumeValue = json.Number(scriptFloat(volume))
	}
	for _, m := range []struct {
		Key, Label string
		Value      any
	}{{"total_printers", "SNMP-Drucker", len(devices)}, {"printers_online", "Online", online}, {"printers_attention", "Drucker mit Grenzwertverletzung", len(attention)}, {"printers_without_readings", "Drucker ohne Messwerte", missing}, {"printers_stale_readings", "Drucker mit veralteten Messwerten", len(staleDevices)}, {"printed_pages_measured", "Druckvolumen aus auswertbaren Gesamtzählern", volumeValue}, {"printers_with_volume", "Drucker mit berechenbarem Druckvolumen", measured}, {"printers_without_volume", "Drucker ohne berechenbares Druckvolumen", len(devices) - measured}} {
		metrics = append(metrics, fiber.Map{"key": m.Key, "label": m.Label, "value": m.Value})
		summary[m.Key] = m.Value
	}
	return fiber.Map{"client": client, "generated_at": datetime(&now), "site_scope": sites, "filters": filters, "patch_since": datetime(&since), "patch_lookback_days": filters["patch_days"], "summary": summary, "agents": []any{}, "devices": deviceRows, "alerts": alertRows, "alerts_truncated": alertCount > 500, "topic": fiber.Map{"table_title": "Drucker – Füllstände, Druckvolumen und Verschleiß", "headers": []string{"Drucker", "Standort", "IP", "Bereich", "Merkmal", "Wert", "Messzeitpunkt"}, "rows": data, "actions": actions, "metrics": metrics, "notes": []string{
		fmt.Sprintf("Auswertungszeitraum: %s bis %s (%d Tage). Kunden- und Standortfilter gelten für SNMP-Drucker; der Rechner-Gerätetypfilter gilt hier nicht.", reportISO(since), reportISO(now), filters["patch_days"]),
		"Druckvolumen ist die Differenz zwischen erstem und letztem Zählerstand im angezeigten Messintervall innerhalb des Zeitraums. Nicht abgedeckte Randzeiten werden nicht hochgerechnet. Rücksetzungen oder ungültige Werte verhindern die Berechnung.",
		"Gesamtdruckvolumen summiert ausschließlich berechenbare pages.total-Zähler; Detailzähler werden nicht zusätzlich addiert. Fehlende Werte sind kein Nullverbrauch. Zählereinheiten hängen von der SNMP-Konfiguration des Druckers ab.",
		"Füllstände und Verschleiß sind zuletzt gemeldete SNMP-Werte mit Messzeitpunkt, kein Live-Scan. Trommel, Fixierer, Transferband und Wartungskit erscheinen, soweit als Metrik erfasst. Prozentwerte sind gemeldete Pegel; Restlebensdauer oder Behälterfüllung hängt vom Bauteil ab.",
		fmt.Sprintf("Toner-/Tintenverbrauch ist die Summe aller Rückgänge zwischen aufeinanderfolgenden gültigen Füllständen in Prozentpunkten; kleine Anstiege gelten als Messschwankung und werden verrechnet, Anstiege ab %d Punkten zählen als Wechsel oder Nachfüllung. Eine Restreichweite wird nicht geschätzt. Grenzwerte entsprechen der Gerätekonfiguration.", tonerRiseThreshold),
		"Füllstandsverläufe zeigen Minimum, Maximum, Nettoänderung und Anstiege zwischen aufeinanderfolgenden gültigen Messwerten. Anstiege können Wechsel, Nachfüllung oder Messschwankung bedeuten. Ungültige Messungen werden gezählt und unterbrechen die Anstiegserkennung. Druckleistung je Tag bezieht sich ausschließlich auf das tatsächliche Messintervall, nicht auf eine Prognose.",
	}, "empty_message": "Keine SNMP-Drucker im ausgewählten Kunden/Standort vorhanden."}}, nil
}
