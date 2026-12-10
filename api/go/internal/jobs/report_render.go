package jobs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type ReportRenderConfig struct {
	Template  string   `json:"template"`
	PatchDays int      `json:"patch_days"`
	Sections  []string `json:"sections"`
}

type reportDocument struct {
	Client      struct{ Name string }   `json:"client"`
	GeneratedAt time.Time               `json:"generated_at"`
	SiteScope   []struct{ Name string } `json:"site_scope"`
	Summary     map[string]json.Number  `json:"summary"`
	Agents      []struct {
		Hostname, Site, Status string
		OperatingSystem        any    `json:"operating_system"`
		MonitoringType         string `json:"monitoring_type"`
		Patches                struct {
			Pending, Missing  int64
			InstalledRecently int64 `json:"installed_recently"`
		}
		Checks      struct{ Failing int64 }
		OpenAlerts  int64 `json:"open_alerts"`
		NeedsReboot bool  `json:"needs_reboot"`
	} `json:"agents"`
	Alerts []struct {
		Hostname, Severity string
		Message            any
		AlertTime          any `json:"alert_time"`
	} `json:"alerts"`
	AlertsTruncated bool `json:"alerts_truncated"`
	// Devices carries structured printer data (printers template, mail only).
	Devices []mailPrinter `json:"devices"`
	Topic   *struct {
		Notes   []string
		Metrics []struct {
			Key, Label string
			Value      any
		}
		Actions      []struct{ Title, Text string }
		TableTitle   string `json:"table_title"`
		Headers      []string
		Rows         [][]any
		EmptyMessage string `json:"empty_message"`
		DeviceGroups []struct {
			Name, Site string
			RowStart   int `json:"row_start"`
			RowCount   int `json:"row_count"`
		} `json:"device_groups"`
	} `json:"topic"`
}

// Match Python html.escape, including its quote entity spellings. All report
// values are text: stored names, alert messages and inventory never become HTML.
var reportEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")

func reportText(value any) string {
	switch value {
	case nil:
		return "None"
	case true:
		return "True"
	case false:
		return "False"
	}
	return reportEscaper.Replace(fmt.Sprint(value))
}

// RenderReport renders the snapshot format shared by live reports and archives.
// Topic data is supplied by report generation, never inferred by the renderer.
func RenderReport(name string, config ReportRenderConfig, snapshot json.RawMessage) (string, error) {
	var report reportDocument
	decoder := json.NewDecoder(bytes.NewReader(snapshot))
	decoder.UseNumber()
	if err := decoder.Decode(&report); err != nil {
		return "", fmt.Errorf("decode report: %w", err)
	}
	var out strings.Builder
	write := func(parts ...string) {
		for _, part := range parts {
			out.WriteString(part)
		}
	}
	table := func(headers []string, rows [][]any) {
		write("<table><thead><tr>")
		for _, header := range headers {
			write("<th>", reportText(header), "</th>")
		}
		write("</tr></thead><tbody>")
		for _, row := range rows {
			write("<tr>")
			for _, cell := range row {
				write("<td>", reportText(cell), "</td>")
			}
			write("</tr>")
		}
		write("</tbody></table>")
	}
	stamp := report.GeneratedAt.Format("2006-01-02T15:04:05")
	if report.GeneratedAt.Nanosecond() != 0 {
		stamp += report.GeneratedAt.Format(".000000")
	}
	stamp += report.GeneratedAt.Format("-07:00")
	sites := make([]string, 0, len(report.SiteScope))
	for _, site := range report.SiteScope {
		sites = append(sites, site.Name)
	}
	write(`<!doctype html><html lang="de"><meta charset="utf-8">`, "<title>", reportText(name), "</title>",
		"<style>body{font:14px Arial;margin:32px;color:#18212b}table{border-collapse:collapse;width:100%;margin-bottom:24px}"+
			"th,td{text-align:left;padding:8px;border-bottom:1px solid #ccc}td{overflow-wrap:anywhere}h2{margin-top:28px}.inventory-device{border-top:2px solid #18212b;margin-top:32px;padding-top:12px}"+
			".inventory-device h3{margin-bottom:4px}.inventory-device h4{margin:20px 0 8px}.inventory-device td:first-child{width:38%;font-weight:600}tr{break-inside:avoid}h3,h4{break-after:avoid}"+
			"@media print{.inventory-device{break-before:page}} </style><body>",
		"<h1>", reportText(name), "</h1><p>", reportText(report.Client.Name), " · ", reportText(stamp), "</p><p>Standorte: ", reportText(strings.Join(sites, ", ")), "</p>")
	topic := report.Topic
	if topic != nil {
		for _, note := range topic.Notes {
			write("<p>", reportText(note), "</p>")
		}
	} else {
		write(fmt.Sprintf("<p>Patchinstallationen: letzte %d Tage. Status, Checks und Alarme zeigen den aktuellen Stand.</p>", config.PatchDays))
	}
	if slices.Contains(config.Sections, "summary") {
		write("<h2>Übersicht</h2>")
		rows := [][]any{}
		if topic != nil {
			for _, metric := range topic.Metrics {
				rows = append(rows, []any{metric.Label, metric.Value})
			}
		} else {
			for _, label := range [][2]string{{"total_agents", "Geräte"}, {"online", "Online"}, {"offline", "Offline"}, {"overdue", "Überfällig"}, {"patches_pending", "Freigegebene Patches offen"}, {"patches_missing", "Weitere fehlende Patches"}, {"patches_installed_recently", "Installierte Patches im Zeitfenster"}, {"checks_failing", "Fehlgeschlagene Checks"}, {"open_alerts", "Offene Alarme"}, {"needs_reboot", "Neustarts erforderlich"}} {
				rows = append(rows, []any{label[1], report.Summary[label[0]]})
			}
		}
		table([]string{"Kennzahl", "Anzahl"}, rows)
	}
	if slices.Contains(config.Sections, "recommendations") {
		write("<h2>Handlungsbedarf</h2><ul>")
		if topic != nil {
			for _, action := range topic.Actions {
				write("<li>", reportText(action.Title), ": ", reportText(action.Text), "</li>")
			}
		} else {
			for _, action := range [][2]string{{"overdue", "Überfällige Geräte: Verbindung und Agent-Dienst prüfen."}, {"offline", "Offline-Geräte: geplante Abschaltungen abgleichen."}, {"checks_failing", "Fehlgeschlagene Checks untersuchen."}, {"open_alerts", "Offene Alarme bewerten und bearbeiten."}, {"patches_pending", "Freigegebene Patches im Wartungsfenster installieren."}, {"patches_missing", "Fehlende Patches und Freigaben bewerten."}, {"needs_reboot", "Neustarts mit Anwendern abstimmen."}} {
				if count, _ := report.Summary[action[0]].Float64(); count != 0 {
					write("<li>", reportText(action[1]), " (", reportText(report.Summary[action[0]]), ")</li>")
				}
			}
		}
		write("</ul>")
	}
	if slices.Contains(config.Sections, "agents") {
		if topic != nil {
			write("<h2>", reportText(topic.TableTitle), "</h2>")
			if len(topic.DeviceGroups) == 0 {
				table(topic.Headers, topic.Rows)
			}
			for _, device := range topic.DeviceGroups {
				if device.RowStart < 0 || device.RowCount < 0 || device.RowStart > len(topic.Rows) || device.RowCount > len(topic.Rows)-device.RowStart {
					return "", fmt.Errorf("invalid inventory row range")
				}
				write(`<article class="inventory-device"><h3>`, reportText(device.Name), "</h3><p>Standort: ", reportText(device.Site), "</p>")
				sections := []string{}
				groups := map[string][][]any{}
				for _, row := range topic.Rows[device.RowStart : device.RowStart+device.RowCount] {
					if len(row) < 3 {
						return "", fmt.Errorf("invalid inventory row")
					}
					section, ok := row[2].(string)
					if !ok {
						return "", fmt.Errorf("invalid inventory section")
					}
					if _, exists := groups[section]; !exists {
						sections = append(sections, section)
					}
					groups[section] = append(groups[section], row[3:])
				}
				for _, section := range sections {
					write("<h4>", reportText(section), "</h4>")
					table([]string{"Merkmal", "Wert"}, groups[section])
				}
				write("</article>")
			}
			if len(topic.Rows) == 0 {
				write("<p>", reportText(topic.EmptyMessage), "</p>")
			}
		} else {
			headers, rows := reportAgentTable(config, report)
			write("<h2>Geräte</h2>")
			table(headers, rows)
		}
	}
	if slices.Contains(config.Sections, "alerts") {
		write("<h2>Offene Alarme</h2>")
		rows := [][]any{}
		for _, alert := range report.Alerts {
			rows = append(rows, []any{alert.Hostname, alert.Severity, alert.Message, alert.AlertTime})
		}
		table([]string{"Gerät", "Schweregrad", "Meldung", "Zeit"}, rows)
		if report.AlertsTruncated {
			write("<p>Nur die neuesten 500 Alarme sind aufgeführt.</p>")
		}
	}
	write("</body></html>")
	return out.String(), nil
}

// reportAgentTable is the device table of reports without topic data.
func reportAgentTable(config ReportRenderConfig, report reportDocument) ([]string, [][]any) {
	headers := []string{"Gerät", "Standort", "Status"}
	if config.Template == "inventory" {
		headers = append(headers, "Betriebssystem", "Gerätetyp")
	} else {
		headers = append(headers, "Patches offen", "Weitere fehlend", "Installiert", "Checks fehlgeschlagen", "Alarme", "Neustart")
	}
	rows := [][]any{}
	for _, agent := range report.Agents {
		if config.Template == "issues" && agent.Status != "offline" && agent.Status != "overdue" && agent.Checks.Failing == 0 && agent.OpenAlerts == 0 {
			continue
		}
		row := []any{agent.Hostname, agent.Site, agent.Status}
		if config.Template == "inventory" {
			row = append(row, agent.OperatingSystem, agent.MonitoringType)
		} else {
			reboot := "Nein"
			if agent.NeedsReboot {
				reboot = "Ja"
			}
			row = append(row, agent.Patches.Pending, agent.Patches.Missing, agent.Patches.InstalledRecently, agent.Checks.Failing, agent.OpenAlerts, reboot)
		}
		rows = append(rows, row)
	}
	return headers, rows
}
