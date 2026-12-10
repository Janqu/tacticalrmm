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
	"unicode"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/text/cases"
	"gorm.io/gorm"
)

type reportTopicMetric struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value int64  `json:"value"`
}
type reportTopic struct {
	DeviceGroups *[]fiber.Map        `json:"device_groups,omitempty"`
	TableTitle   string              `json:"table_title"`
	Headers      []string            `json:"headers"`
	Rows         [][]any             `json:"rows"`
	Metrics      []reportTopicMetric `json:"metrics"`
	Notes        []string            `json:"notes"`
	Actions      []fiber.Map         `json:"actions"`
	EmptyMessage string              `json:"empty_message"`
}

var reportDecimal = regexp.MustCompile(`^[+-]?(?:[0-9](?:_?[0-9])*(?:\.(?:[0-9](?:_?[0-9])*)?)?|\.[0-9](?:_?[0-9])*)(?:[eE][+-]?[0-9](?:_?[0-9])*)?$`)

func reportNumber(value any) (float64, bool) {
	var raw string
	switch value := value.(type) {
	case json.Number:
		raw = string(value)
	case float64:
		return value, !math.IsNaN(value) && !math.IsInf(value, 0)
	case string:
		raw = strings.TrimSpace(value)
	default:
		return 0, false
	}
	// Python float accepts Unicode decimal digits and underscores between digits.
	raw = strings.Map(func(r rune) rune {
		if r <= 127 {
			return r
		}
		for _, span := range unicode.Digit.R16 {
			if uint32(r) >= uint32(span.Lo) && uint32(r) <= uint32(span.Hi) && (uint32(r)-uint32(span.Lo))%uint32(span.Stride) == 0 {
				return '0' + rune((uint32(r)-uint32(span.Lo))/uint32(span.Stride)%10)
			}
		}
		for _, span := range unicode.Digit.R32 {
			if uint32(r) >= span.Lo && uint32(r) <= span.Hi && (uint32(r)-span.Lo)%span.Stride == 0 {
				return '0' + rune((uint32(r)-span.Lo)/span.Stride%10)
			}
		}
		return r
	}, raw)
	if !reportDecimal.MatchString(raw) {
		return 0, false
	}
	n, err := strconv.ParseFloat(strings.ReplaceAll(raw, "_", ""), 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func reportTopicText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case bool:
		if value {
			return "True"
		}
		return "False"
	case json.Number:
		if strings.ContainsAny(string(value), ".eE") {
			if n, err := value.Float64(); err == nil {
				return scriptFloat(n)
			}
		}
		return string(value)
	case float64:
		return scriptFloat(value)
	default:
		return "–"
	}
}

func reportDiskRows(raw json.RawMessage) []any {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil || (token != json.Delim('[') && token != json.Delim('{')) {
		return nil
	}
	rows := []any{}
	for decoder.More() {
		if token == json.Delim('{') {
			if _, err := decoder.Token(); err != nil {
				return nil
			}
		}
		var row any
		if decoder.Decode(&row) != nil {
			return nil
		}
		rows = append(rows, row)
	}
	return rows
}

func buildReportTopic(db *gorm.DB, clientID int64, agents []healthReportAgent, config fiber.Map, now time.Time) (*reportTopic, error) {
	template, _ := config["template"].(string)
	if template == "inventory" {
		return buildInventoryReportTopic(db, clientID, agents, config, now)
	}
	if template == "backup" {
		return buildBackupReportTopic(db, clientID, agents, config, now)
	}
	if template == "power" {
		return buildPowerReportTopic(db, agents, config, now)
	}
	switch template {
	case "software", "low_ram", "low_disk", "reboots", "offline":
	default:
		return nil, nil
	}
	inventories := map[int64][]json.RawMessage{}
	if template == "software" && len(agents) > 0 {
		ids := make([]int64, 0, len(agents))
		for _, agent := range agents {
			ids = append(ids, agent.ID)
		}
		var rows []struct {
			AgentID  int64
			Software json.RawMessage
		}
		if err := db.Table("software_installedsoftware").Where("agent_id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			inventories[row.AgentID] = append(inventories[row.AgentID], row.Software)
		}
	}
	return assembleReportTopic(agents, inventories, config, now), nil
}

func assembleReportTopic(agents []healthReportAgent, inventories map[int64][]json.RawMessage, config fiber.Map, now time.Time) *reportTopic {
	template := config["template"].(string)
	topic := &reportTopic{Headers: []string{"Gerät", "Standort"}, Rows: [][]any{}, Metrics: []reportTopicMetric{{"total_agents", "Geräte im Umfang", int64(len(agents))}}, Notes: []string{}, Actions: []fiber.Map{}, EmptyMessage: "Keine Treffer in den vorliegenden Daten. Fehlende Inventardaten bitte anhand der Kennzahlen prüfen."}
	unknown, affected := map[int64]bool{}, map[int64]bool{}
	fold := cases.Fold()
	query, _ := config["software_query"].(string)
	limit := int64(0)
	for _, agent := range agents {
		base := []any{agent.Hostname, agent.Site}
		osName := "–"
		if agent.OperatingSystem != nil && *agent.OperatingSystem != "" {
			osName = *agent.OperatingSystem
		}
		lastSeen := "–"
		if agent.LastSeen != nil {
			lastSeen = agent.LastSeen.Format("2006-01-02T15:04:05")
			if agent.LastSeen.Nanosecond() != 0 {
				lastSeen += agent.LastSeen.Format(".000000")
			}
			lastSeen += agent.LastSeen.Format("-07:00")
		}
		switch template {
		case "software":
			if len(inventories[agent.ID]) == 0 {
				unknown[agent.ID] = true
			}
			for _, raw := range inventories[agent.ID] {
				value, err := decodeScriptScalar(raw)
				items, ok := value.([]any)
				if err != nil || !ok || len(items) == 0 {
					unknown[agent.ID] = true
					continue
				}
				for _, item := range items {
					fields, ok := item.(map[string]any)
					if !ok {
						unknown[agent.ID] = true
						continue
					}
					name, ok := fields["name"].(string)
					if !ok {
						unknown[agent.ID] = true
						continue
					}
					if !strings.Contains(fold.String(name), fold.String(query)) {
						continue
					}
					affected[agent.ID] = true
					limit++
					// Match the source cap before sorting, while counting every match.
					if len(topic.Rows) < 5000 {
						topic.Rows = append(topic.Rows, append(base[:2:2], name, reportTopicText(fields["version"]), reportTopicText(fields["publisher"]), reportTopicText(fields["install_date"])))
					}
				}
			}
		case "low_ram":
			if agent.TotalRAM == nil || *agent.TotalRAM <= 0 {
				unknown[agent.ID] = true
			} else if *agent.TotalRAM < config["ram_below_gb"].(int64) {
				affected[agent.ID] = true
				topic.Rows = append(topic.Rows, append(base, float64(*agent.TotalRAM), osName))
			}
		case "low_disk":
			disks := reportDiskRows(agent.Disks)
			if len(disks) == 0 {
				unknown[agent.ID] = true
			}
			for _, disk := range disks {
				fields, _ := disk.(map[string]any)
				used, ok := reportNumber(fields["percent"])
				if !ok || used < 0 || used > 100 {
					unknown[agent.ID] = true
					continue
				}
				free := 100 - used
				if free < float64(config["disk_free_below_percent"].(int64)) {
					affected[agent.ID] = true
					rounded, _ := strconv.ParseFloat(strconv.FormatFloat(free, 'f', 2, 64), 64)
					topic.Rows = append(topic.Rows, append(base[:2:2], reportTopicText(fields["device"]), rounded, reportTopicText(fields["free"]), reportTopicText(fields["total"])))
				}
			}
		case "reboots":
			if agent.NeedsReboot {
				affected[agent.ID] = true
				topic.Rows = append(topic.Rows, append(base, osName, lastSeen))
			}
		case "offline":
			status := agentStatus(&agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime, OverdueTime: agent.OverdueTime}, now)
			if status == "offline" || status == "overdue" {
				label := "Offline"
				if status == "overdue" {
					label = "Überfällig"
				}
				affected[agent.ID] = true
				topic.Rows = append(topic.Rows, append(base, label, lastSeen))
			}
		}
	}
	metric := func(key, label string, value int64) {
		topic.Metrics = append(topic.Metrics, reportTopicMetric{key, label, value})
	}
	action := func(title, text string) {
		if len(affected) > 0 {
			topic.Actions = append(topic.Actions, fiber.Map{"count": len(affected), "title": title, "text": text, "severity": "warning"})
		}
	}
	count := int64(len(affected))
	switch template {
	case "software":
		topic.TableTitle = "Installierte Software"
		topic.Headers = append(topic.Headers, "Software", "Version", "Hersteller", "Installationsdatum")
		sort.SliceStable(topic.Rows, func(i, j int) bool {
			for _, col := range []int{2, 3, 0} {
				a, b := fold.String(topic.Rows[i][col].(string)), fold.String(topic.Rows[j][col].(string))
				if a != b {
					return a < b
				}
			}
			return false
		})
		metric("software_installations", "Installationen (Treffer)", limit)
		metric("software_devices", "Geräte mit Treffern", count)
		topic.Notes = append(topic.Notes, "Software aus dem zuletzt gemeldeten Inventar. Eine leere oder fehlende Liste beweist nicht, dass keine Software installiert ist.")
		if query != "" {
			topic.Notes = append(topic.Notes, "Softwarename enthält: "+query)
		}
		if limit > 5000 {
			topic.Notes = append(topic.Notes, fmt.Sprintf("Anzeige, CSV, PDF und E-Mail enthalten nur 5000 von %d Treffern. Bitte Softwarefilter, Standort oder Gerätetyp eingrenzen.", limit))
		}
	case "low_ram":
		topic.TableTitle = "Geräte mit wenig RAM"
		topic.Headers = append(topic.Headers, "Installierter RAM (GB)", "Betriebssystem")
		sort.SliceStable(topic.Rows, func(i, j int) bool {
			a, b := topic.Rows[i], topic.Rows[j]
			if a[2] != b[2] {
				return a[2].(float64) < b[2].(float64)
			}
			return a[0].(string) < b[0].(string)
		})
		metric("low_ram", "Geräte unter RAM-Grenze", count)
		topic.Notes = append(topic.Notes, fmt.Sprintf("Installierter RAM unter %d GB. Dies ist die gemeldete Gesamtkapazität, keine Messung des aktuell freien RAM.", config["ram_below_gb"]))
		action("RAM-Ausstattung prüfen", "Anwendungsbedarf prüfen und bei Bedarf RAM erweitern.")
	case "low_disk":
		topic.TableTitle = "Laufwerke mit wenig freiem Speicher"
		topic.Headers = append(topic.Headers, "Laufwerk", "Frei (%)", "Freier Speicher", "Gesamtgröße")
		sort.SliceStable(topic.Rows, func(i, j int) bool {
			a, b := topic.Rows[i], topic.Rows[j]
			if a[3] != b[3] {
				return a[3].(float64) < b[3].(float64)
			}
			if a[0] != b[0] {
				return a[0].(string) < b[0].(string)
			}
			return a[2].(string) < b[2].(string)
		})
		metric("low_disk_devices", "Betroffene Geräte", count)
		metric("low_disk_volumes", "Laufwerke unter Grenze", int64(len(topic.Rows)))
		topic.Notes = append(topic.Notes, fmt.Sprintf("Weniger als %d %% frei, berechnet aus der gemeldeten Belegung. Größenangaben stammen vom Agenten.", config["disk_free_below_percent"]))
		action("Speicherplatz freigeben", "Große Dateien, Protokolle und Aufbewahrungsfristen prüfen; bei Bedarf Kapazität erweitern.")
	case "reboots":
		topic.TableTitle = "Geräte mit ausstehendem Neustart"
		topic.Headers = append(topic.Headers, "Betriebssystem", "Zuletzt gesehen")
		metric("needs_reboot", "Neustart erforderlich", count)
		action("Neustarts einplanen", "Wartungsfenster mit Anwendern abstimmen und Neustart anschließend prüfen.")
	case "offline":
		topic.TableTitle = "Offline- und überfällige Geräte"
		topic.Headers = append(topic.Headers, "Status", "Zuletzt gesehen")
		metric("unreachable_devices", "Nicht erreichbare Geräte", count)
		topic.Notes = append(topic.Notes, "Aktueller Agent-Status; keine Aussage über Ausfalldauer oder Verfügbarkeit.")
		action("Erreichbarkeit prüfen", "Geplante Abschaltungen abgleichen sowie Netzwerk und Agent-Dienst prüfen.")
	}
	if template == "software" || template == "low_ram" || template == "low_disk" {
		metric("inventory_unknown", "Geräte mit fehlenden/ungültigen Daten", int64(len(unknown)))
		topic.Notes = append(topic.Notes, "Inventardaten können älter als der Bericht sein. Fehlende Werte werden nicht als unauffällig bewertet.")
	}
	// Keep Python's float spelling through snapshots for the HTML renderer,
	// where str(4.0) differs from str(4), despite equal JSON numeric values.
	for _, row := range topic.Rows {
		for column, value := range row {
			if number, ok := value.(float64); ok {
				row[column] = json.Number(scriptFloat(number))
			}
		}
	}
	return topic
}
