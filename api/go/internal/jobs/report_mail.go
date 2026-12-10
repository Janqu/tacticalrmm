package jobs

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ReportMail is a report rendered as e-mail: inline HTML body, short
// plain-text alternative and a subject carrying the headline.
type ReportMail struct {
	Subject, HTML, Text string
}

// ReportLogoPNG is the QDT logo, sent as an inline (cid:) part because mail
// clients block remote images and most ignore SVG and data: URIs.
//
//go:embed assets/qdt-logo.png
var ReportLogoPNG []byte

const ReportLogoCID = "qdt-logo@qdt-rmm"

// PreviewHTML swaps the cid: logo for a data: URI so a browser can show it.
func (m ReportMail) PreviewHTML() string {
	return strings.ReplaceAll(m.HTML, "cid:"+ReportLogoCID, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(ReportLogoPNG))
}

type mailMetric struct {
	Label string
	Value any
}

// Email-client-safe styles: tables and inline CSS only, no external resources.
const (
	mailFont  = "font-family:'Segoe UI',Arial,Helvetica,sans-serif;"
	mailMuted = "#5b6878"
	mailLine  = "#dde3ea"
)

var mailSummaryTiles = map[string][][2]string{
	"health":  {{"total_agents", "Geräte"}, {"online", "Online"}, {"offline", "Offline"}, {"open_alerts", "Offene Alarme"}},
	"issues":  {{"total_agents", "Geräte"}, {"offline", "Offline"}, {"checks_failing", "Fehlgeschlagene Checks"}, {"open_alerts", "Offene Alarme"}},
	"patches": {{"patches_pending", "Freigegeben offen"}, {"patches_missing", "Weitere fehlend"}, {"patches_installed_recently", "Installiert"}, {"needs_reboot", "Neustart nötig"}},
}

// RenderReportMail renders the same snapshot as RenderReport for an e-mail
// body. Every value is escaped with reportText.
func RenderReportMail(name string, config ReportRenderConfig, snapshot json.RawMessage, zone *time.Location) (ReportMail, error) {
	var report reportDocument
	decoder := json.NewDecoder(bytes.NewReader(snapshot))
	decoder.UseNumber()
	if err := decoder.Decode(&report); err != nil {
		return ReportMail{}, fmt.Errorf("decode report: %w", err)
	}
	if zone == nil {
		zone = time.UTC
	}
	topic := report.Topic
	agentHeaders, agentRows := reportAgentTable(config, report)
	headline := reportHeadline(config.Template, report, len(agentRows))
	subject := name
	if headline != "" {
		subject += ": " + headline
	}

	printers := config.Template == "printers" && slices.ContainsFunc(report.Devices, func(p mailPrinter) bool { return p.State != "" })
	metrics := []mailMetric{}
	if printers {
		metrics = printerTiles(report.Devices)
	} else if topic != nil {
		for _, m := range topic.Metrics {
			metrics = append(metrics, mailMetric{m.Label, m.Value})
		}
	} else {
		tiles, ok := mailSummaryTiles[config.Template]
		if !ok {
			tiles = mailSummaryTiles["health"]
		}
		for _, tile := range tiles {
			metrics = append(metrics, mailMetric{tile[1], report.Summary[tile[0]]})
		}
	}

	var out strings.Builder
	write := func(parts ...string) {
		for _, part := range parts {
			out.WriteString(part)
		}
	}
	heading := func(title string) {
		write(`<tr><td style="padding:20px 24px 8px;"><h2 style="margin:0;font-size:16px;line-height:22px;color:#0f2a44;">`, reportText(title), `</h2></td></tr>`)
	}
	paragraph := func(text string) {
		write(`<tr><td style="padding:4px 24px;font-size:13px;line-height:19px;color:`, mailMuted, `;">`, reportText(text), `</td></tr>`)
	}
	table := func(headers []string, rows [][]any, empty string) {
		if len(rows) == 0 {
			if empty == "" {
				empty = "Keine Einträge."
			}
			paragraph(empty)
			return
		}
		write(`<tr><td style="padding:4px 24px 8px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border-collapse:collapse;border:1px solid `, mailLine, `;font-size:13px;line-height:18px;"><tr>`)
		for _, header := range headers {
			write(`<th align="left" style="background:#eef2f6;padding:7px 10px;border-bottom:1px solid `, mailLine, `;font-weight:600;color:#33404f;">`, reportText(header), `</th>`)
		}
		write(`</tr>`)
		for i, row := range rows {
			background := "#ffffff"
			if i%2 == 1 {
				background = "#f7f9fb"
			}
			write(`<tr>`)
			for column, cell := range row {
				write(`<td valign="top" style="background:`, background, `;padding:7px 10px;border-bottom:1px solid `, mailLine, `;word-break:break-word;">`)
				if column < len(headers) && (headers[column] == "Status" || headers[column] == "Schweregrad") {
					write(mailPill(cell))
				} else {
					write(reportText(cell))
				}
				write(`</td>`)
			}
			write(`</tr>`)
		}
		write(`</table></td></tr>`)
	}

	sites := make([]string, 0, len(report.SiteScope))
	for _, site := range report.SiteScope {
		sites = append(sites, site.Name)
	}
	scope := report.Client.Name
	if len(sites) > 3 {
		scope += fmt.Sprintf(" · %d Standorte", len(sites))
	} else if len(sites) > 0 {
		scope += " · " + strings.Join(sites, ", ")
	}
	generated := report.GeneratedAt.In(zone).Format("02.01.2006, 15:04") + " Uhr"

	write(`<!DOCTYPE html><html lang="de"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="x-apple-disable-message-reformatting"><title>`, reportText(name), `</title></head>`,
		`<body style="margin:0;padding:0;background:#f3f5f8;">`,
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:#f3f5f8;"><tr><td align="center" style="padding:24px 12px;">`,
		`<!--[if mso]><table role="presentation" width="680" cellpadding="0" cellspacing="0" border="0"><tr><td><![endif]-->`,
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:680px;background:#ffffff;border:1px solid `, mailLine, `;`, mailFont, `color:#18212b;">`,
		`<tr><td style="background:#ffffff;padding:18px 24px 14px;border-bottom:3px solid #94153e;"><img src="cid:`+ReportLogoCID+`" width="144" height="40" alt="QDT" style="display:block;border:0;outline:none;text-decoration:none;height:40px;width:144px;"></td></tr>`,
		`<tr><td style="padding:24px 24px 4px;"><h1 style="margin:0;font-size:22px;line-height:28px;color:#18212b;">`, reportText(name), `</h1>`,
		`<p style="margin:6px 0 0;font-size:13px;line-height:18px;color:`, mailMuted, `;">`, reportText(scope), ` · Stand: `, reportText(generated), `</p></td></tr>`)

	if len(metrics) > 0 {
		write(`<tr><td style="padding:12px 18px 4px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0">`)
		perRow := 4
		if len(metrics) == 5 {
			perRow = 5
		}
		width := fmt.Sprintf("%d%%", 100/perRow)
		for start := 0; start < len(metrics); start += perRow {
			chunk := metrics[start:min(start+perRow, len(metrics))]
			write(`<tr>`)
			for _, metric := range chunk {
				write(`<td valign="top" width="`, width, `" style="padding:6px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:#f3f6fa;border:1px solid `, mailLine, `;">`,
					`<tr><td style="padding:12px 12px 2px;font-size:24px;line-height:28px;font-weight:bold;color:#0f2a44;">`, reportText(metric.Value), `</td></tr>`,
					`<tr><td style="padding:0 12px 12px;font-size:12px;line-height:16px;color:`, mailMuted, `;">`, reportText(metric.Label), `</td></tr></table></td>`)
			}
			for range perRow - len(chunk) {
				write(`<td width="`, width, `" style="padding:6px;"></td>`)
			}
			write(`</tr>`)
		}
		write(`</table></td></tr>`)
	}
	if printers {
		if len(topic.Actions) > 0 {
			heading("Handlungsbedarf")
			rows := [][]any{}
			for _, action := range topic.Actions {
				rows = append(rows, []any{printerActionTitle(action.Title), action.Text})
			}
			table([]string{"Maßnahme", "Details"}, rows, "")
		}
		heading("Drucker")
		if len(report.Devices) == 0 {
			paragraph(topic.EmptyMessage)
		}
		for _, printer := range sortedPrinters(report.Devices) {
			write(printerCard(printer, zone))
		}
	}
	if topic != nil && !printers {
		for _, note := range topic.Notes {
			paragraph(note)
		}
	}
	if slices.Contains(config.Sections, "summary") && topic == nil {
		heading("Übersicht")
		rows := [][]any{}
		for _, label := range [][2]string{{"total_agents", "Geräte"}, {"online", "Online"}, {"offline", "Offline"}, {"overdue", "Überfällig"}, {"patches_pending", "Freigegebene Patches offen"}, {"patches_missing", "Weitere fehlende Patches"}, {"patches_installed_recently", "Installierte Patches im Zeitfenster"}, {"checks_failing", "Fehlgeschlagene Checks"}, {"open_alerts", "Offene Alarme"}, {"needs_reboot", "Neustarts erforderlich"}} {
			rows = append(rows, []any{label[1], report.Summary[label[0]]})
		}
		table([]string{"Kennzahl", "Anzahl"}, rows, "")
	}
	if slices.Contains(config.Sections, "recommendations") && !printers {
		rows := [][]any{}
		if topic != nil {
			for _, action := range topic.Actions {
				rows = append(rows, []any{action.Title, action.Text})
			}
		} else {
			for _, action := range [][2]string{{"overdue", "Überfällige Geräte: Verbindung und Agent-Dienst prüfen."}, {"offline", "Offline-Geräte: geplante Abschaltungen abgleichen."}, {"checks_failing", "Fehlgeschlagene Checks untersuchen."}, {"open_alerts", "Offene Alarme bewerten und bearbeiten."}, {"patches_pending", "Freigegebene Patches im Wartungsfenster installieren."}, {"patches_missing", "Fehlende Patches und Freigaben bewerten."}, {"needs_reboot", "Neustarts mit Anwendern abstimmen."}} {
				if count, _ := report.Summary[action[0]].Float64(); count != 0 {
					rows = append(rows, []any{action[1], report.Summary[action[0]]})
				}
			}
		}
		heading("Handlungsbedarf")
		table([]string{"Maßnahme", "Details"}, rows, "Kein Handlungsbedarf.")
	}
	if slices.Contains(config.Sections, "agents") && !printers {
		if topic != nil {
			heading(topic.TableTitle)
			if len(topic.DeviceGroups) == 0 {
				table(topic.Headers, topic.Rows, topic.EmptyMessage)
			} else if len(topic.Rows) == 0 {
				paragraph(topic.EmptyMessage)
			}
			for _, device := range topic.DeviceGroups {
				if device.RowStart < 0 || device.RowCount < 0 || device.RowStart > len(topic.Rows) || device.RowCount > len(topic.Rows)-device.RowStart {
					return ReportMail{}, fmt.Errorf("invalid inventory row range")
				}
				write(`<tr><td style="padding:16px 24px 2px;font-size:15px;font-weight:bold;color:#18212b;">`, reportText(device.Name), ` <span style="font-weight:normal;font-size:13px;color:`, mailMuted, `;">`, reportText(device.Site), `</span></td></tr>`)
				sections := []string{}
				groups := map[string][][]any{}
				for _, row := range topic.Rows[device.RowStart : device.RowStart+device.RowCount] {
					if len(row) < 3 {
						return ReportMail{}, fmt.Errorf("invalid inventory row")
					}
					section, ok := row[2].(string)
					if !ok {
						return ReportMail{}, fmt.Errorf("invalid inventory section")
					}
					if _, exists := groups[section]; !exists {
						sections = append(sections, section)
					}
					groups[section] = append(groups[section], row[3:])
				}
				for _, section := range sections {
					write(`<tr><td style="padding:8px 24px 2px;font-size:13px;font-weight:600;color:#33404f;">`, reportText(section), `</td></tr>`)
					table([]string{"Merkmal", "Wert"}, groups[section], "")
				}
			}
		} else {
			heading("Geräte")
			table(agentHeaders, agentRows, "")
		}
	}
	if slices.Contains(config.Sections, "alerts") {
		heading("Offene Alarme")
		rows := [][]any{}
		for _, alert := range report.Alerts {
			rows = append(rows, []any{alert.Hostname, alert.Severity, alert.Message, alert.AlertTime})
		}
		table([]string{"Gerät", "Schweregrad", "Meldung", "Zeit"}, rows, "Keine offenen Alarme.")
		if report.AlertsTruncated {
			paragraph("Nur die neuesten 500 Alarme sind aufgeführt.")
		}
	}
	write(`<tr><td style="padding:24px;border-top:1px solid `, mailLine, `;font-size:12px;line-height:16px;color:`, mailMuted, `;">Automatisch erstellt von QDT RMM</td></tr>`,
		`</table><!--[if mso]></td></tr></table><![endif]--></td></tr></table></body></html>`)

	var text strings.Builder
	text.WriteString(name + "\n")
	if headline != "" {
		text.WriteString(headline + "\n")
	}
	text.WriteString(scope + " · Stand: " + generated + "\n\n")
	for _, metric := range metrics {
		text.WriteString(fmt.Sprintf("%s: %v\n", metric.Label, metric.Value))
	}
	text.WriteString("\nDen vollständigen Bericht zeigt die HTML-Ansicht dieser E-Mail.\n\n-- \nAutomatisch erstellt von QDT RMM\n")
	return ReportMail{Subject: subject, HTML: out.String(), Text: text.String()}, nil
}

// mailPill shows a status value as a coloured label.
func mailPill(value any) string {
	label := fmt.Sprint(value)
	if value == nil {
		label = "–"
	}
	if display, ok := map[string]string{"online": "Online", "offline": "Offline", "overdue": "Überfällig"}[label]; ok {
		label = display
	}
	background, color := "#eceff3", "#4a5563"
	switch strings.ToLower(label) {
	case "online", "eingeschaltet", "ok", "erfolgreich", "success", "passing", "info":
		background, color = "#e3f4e8", "#1a7f37"
	case "offline", "überfällig", "fehlgeschlagen", "failed", "failing", "error", "critical", "fehler":
		background, color = "#fde8e8", "#b42318"
	case "warning", "warnung":
		background, color = "#fff4dc", "#9a6700"
	}
	return `<span style="display:inline-block;padding:2px 10px;border-radius:10px;background:` + background + `;color:` + color + `;font-size:12px;font-weight:bold;white-space:nowrap;">` + reportText(label) + `</span>`
}

// reportHeadline is the short, template-specific part of the mail subject.
// An empty result leaves the subject at the delivery name.
func reportHeadline(template string, report reportDocument, issueRows int) string {
	value := func(key string) (int64, bool) {
		if report.Topic != nil {
			for _, metric := range report.Topic.Metrics {
				if metric.Key == key {
					n, err := strconv.ParseInt(fmt.Sprint(metric.Value), 10, 64)
					return n, err == nil
				}
			}
		}
		raw, ok := report.Summary[key]
		if !ok {
			return 0, false
		}
		n, err := raw.Int64()
		return n, err == nil
	}
	count := func(key, one, many string) string {
		n, ok := value(key)
		if !ok {
			return ""
		}
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	switch template {
	case "power":
		on, ok1 := value("power_online")
		total, ok2 := value("total_agents")
		if ok1 && ok2 {
			return fmt.Sprintf("%d von %d eingeschaltet", on, total)
		}
	case "health":
		total, ok1 := value("total_agents")
		offline, ok2 := value("offline")
		overdue, _ := value("overdue")
		if ok1 && ok2 {
			if offline+overdue > 0 {
				return fmt.Sprintf("%d von %d offline", offline+overdue, total)
			}
			return fmt.Sprintf("alle %d Geräte online", total)
		}
	case "issues":
		switch issueRows {
		case 0:
			return "keine Probleme"
		case 1:
			return "1 Gerät mit Problemen"
		}
		return fmt.Sprintf("%d Geräte mit Problemen", issueRows)
	case "patches":
		return count("patches_pending", "Patch offen", "Patches offen")
	case "inventory":
		return count("total_agents", "Gerät", "Geräte")
	case "software":
		return count("software_installations", "Installation", "Installationen")
	case "low_ram":
		return count("low_ram", "Gerät mit wenig RAM", "Geräte mit wenig RAM")
	case "low_disk":
		return count("low_disk_volumes", "Laufwerk knapp", "Laufwerke knapp")
	case "reboots":
		return count("needs_reboot", "Neustart ausstehend", "Neustarts ausstehend")
	case "offline":
		return count("unreachable_devices", "Gerät nicht erreichbar", "Geräte nicht erreichbar")
	case "backup":
		return count("backup_rpo_violations", "RPO-Verstoß", "RPO-Verstöße")
	case "printers":
		if !slices.ContainsFunc(report.Devices, func(p mailPrinter) bool { return p.State != "" }) {
			return ""
		}
		attention := 0
		for _, printer := range report.Devices {
			if printer.State != "ok" {
				attention++
			}
		}
		switch {
		case len(report.Devices) == 0:
			return "keine Drucker"
		case attention == 1:
			return "1 Drucker mit Handlungsbedarf"
		case attention > 1:
			return fmt.Sprintf("%d Drucker mit Handlungsbedarf", attention)
		case len(report.Devices) == 1:
			return "Drucker in Ordnung"
		}
		return fmt.Sprintf("Alle %d Drucker in Ordnung", len(report.Devices))
	}
	return ""
}

// mailPrinter is the structured printer data of the printers snapshot.
type mailPrinter struct {
	Name, Site, IP, Model, Status string
	// State: ok, warning, error or offline.
	State      string
	Stale      bool
	MeasuredAt *time.Time `json:"measured_at"`
	PagesTotal *float64   `json:"pages_total"`
	Supplies   []struct {
		Name     string
		Level    *float64
		Severity string
	}
	Trays []struct {
		Name  string
		Level *float64
		State string
	}
}

var printerStateOrder = map[string]int{"error": 0, "offline": 1, "warning": 2, "ok": 3}

func sortedPrinters(printers []mailPrinter) []mailPrinter {
	out := slices.Clone(printers)
	slices.SortStableFunc(out, func(a, b mailPrinter) int {
		if d := printerStateOrder[a.State] - printerStateOrder[b.State]; d != 0 {
			return d
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

func printerTiles(printers []mailPrinter) []mailMetric {
	warning, toner, paper, offline := 0, 0, 0, 0
	for _, p := range printers {
		if p.State != "ok" {
			warning++
		}
		if p.State == "offline" {
			offline++
		}
		for _, supply := range p.Supplies {
			if supply.Severity != "" {
				toner++
				break
			}
		}
		for _, tray := range p.Trays {
			if tray.State == "empty" {
				paper++
				break
			}
		}
	}
	return []mailMetric{{"Drucker gesamt", len(printers)}, {"Mit Warnung", warning}, {"Toner niedrig", toner}, {"Papier leer", paper}, {"Nicht erreichbar", offline}}
}

// colorantColor guesses the bar colour from the supply name.
func colorantColor(name string) string {
	lower := strings.ToLower(name)
	for _, c := range []struct {
		words []string
		color string
	}{
		{[]string{"cyan"}, "#0093d0"},
		{[]string{"magenta"}, "#d0007e"},
		{[]string{"yellow", "gelb"}, "#e8b800"},
		{[]string{"black", "schwarz", "noir"}, "#1f2328"},
	} {
		for _, word := range c.words {
			if strings.Contains(lower, word) {
				return c.color
			}
		}
	}
	return "#8a94a3"
}

// printerLabel turns metric names like "supply.magenta_toner" or "tray_2"
// into German labels; unknown names keep their words.
func printerLabel(name string) string {
	key := strings.ToLower(name)
	for _, prefix := range []string{"supply.", "tray."} {
		key = strings.TrimPrefix(key, prefix)
	}
	words := strings.FieldsFunc(key, func(r rune) bool { return r == '_' || r == ' ' || r == '.' || r == '-' })
	colour := map[string]string{"black": "Schwarz", "schwarz": "Schwarz", "cyan": "Cyan", "magenta": "Magenta", "yellow": "Gelb", "gelb": "Gelb"}
	kind := map[string]string{"toner": "Toner", "drum": "Trommel", "waste": "Resttonerbehälter", "fuser": "Fixiereinheit", "bypass": "Mehrzweckeinzug", "manual": "Mehrzweckeinzug", "mp": "Mehrzweckeinzug", "mpt": "Mehrzweckeinzug", "multipurpose": "Mehrzweckeinzug", "multi": "Mehrzweckeinzug", "purpose": "Mehrzweckeinzug"}
	var c, k, number string
	for _, word := range words {
		if v, ok := colour[word]; ok {
			c = v
		} else if v, ok := kind[word]; ok {
			k = v
		} else if word == "tray" || word == "kassette" || word == "cassette" || word == "fach" {
			if k == "" {
				k = "Fach"
			}
		} else if _, err := strconv.Atoi(word); err == nil {
			number = word
		} else {
			return strings.Join(strings.Fields(strings.NewReplacer("_", " ", ".", " ").Replace(name)), " ")
		}
	}
	label := strings.TrimSpace(strings.Join([]string{k, c, number}, " "))
	if k == "Toner" && c != "" {
		label = c
		if number != "" {
			label += " " + number
		}
	}
	if label == "" {
		return name
	}
	return strings.Join(strings.Fields(label), " ")
}

// printerActionTitle replaces the raw metric after "Name: " with its label.
func printerActionTitle(title string) string {
	if i := strings.LastIndex(title, ": "); i >= 0 {
		return title[:i+2] + printerLabel(title[i+2:])
	}
	return title
}

// levelBar is a table-based bar; Outlook ignores div widths.
func levelBar(level *float64, color string) string {
	bar := `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:#e9edf2;"><tr>`
	if level != nil {
		percent := int(*level + 0.5)
		if percent > 0 {
			bar += fmt.Sprintf(`<td width="%d%%" style="background:%s;height:10px;font-size:0;line-height:0;">&nbsp;</td>`, percent, color)
		}
		if percent < 100 {
			bar += `<td style="height:10px;font-size:0;line-height:0;">&nbsp;</td>`
		}
	} else {
		bar += `<td style="height:10px;font-size:0;line-height:0;">&nbsp;</td>`
	}
	return bar + `</tr></table>`
}

func formatLevel(level *float64) string {
	if level == nil {
		return "unbekannt"
	}
	return strconv.FormatFloat(*level, 'f', -1, 64) + " %"
}

func printerCard(p mailPrinter, zone *time.Location) string {
	var out strings.Builder
	write := func(parts ...string) {
		for _, part := range parts {
			out.WriteString(part)
		}
	}
	label := map[string]string{"ok": "OK", "warning": "Warnung", "error": "Kritisch", "offline": "nicht erreichbar"}[p.State]
	pillColors := map[string][2]string{"ok": {"#e3f4e8", "#1a7f37"}, "warning": {"#fff4dc", "#9a6700"}, "error": {"#fde8e8", "#b42318"}, "offline": {"#eceff3", "#4a5563"}}[p.State]
	if label == "" {
		label, pillColors = p.State, [2]string{"#eceff3", "#4a5563"}
	}
	details := []string{}
	for _, value := range []string{p.Site, p.IP, p.Model} {
		if value != "" {
			details = append(details, value)
		}
	}
	measured := "keine Messwerte"
	if p.MeasuredAt != nil {
		measured = "Messung: " + p.MeasuredAt.In(zone).Format("02.01.2006, 15:04") + " Uhr"
		if p.Stale {
			measured += " (veraltet)"
		}
	}
	cell := `padding:5px 0;font-size:13px;line-height:18px;`
	write(`<tr><td style="padding:6px 24px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="border:1px solid `, mailLine, `;">`,
		`<tr><td style="padding:12px 14px 4px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"><tr>`,
		`<td style="font-size:15px;font-weight:bold;color:#18212b;">`, reportText(p.Name), `</td>`,
		`<td align="right"><span style="display:inline-block;padding:2px 10px;border-radius:10px;background:`, pillColors[0], `;color:`, pillColors[1], `;font-size:12px;font-weight:bold;white-space:nowrap;">`, reportText(label), `</span></td>`,
		`</tr></table></td></tr>`,
		`<tr><td style="padding:0 14px 8px;font-size:12px;line-height:16px;color:`, mailMuted, `;">`, reportText(strings.Join(details, " · ")), `<br>`, reportText(measured), `</td></tr>`,
		`<tr><td style="padding:0 14px 12px;"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0">`)
	section := func(title string) {
		write(`<tr><td colspan="3" style="padding:8px 0 2px;font-size:12px;font-weight:600;color:#33404f;text-transform:uppercase;letter-spacing:.5px;">`, title, `</td></tr>`)
	}
	if len(p.Supplies) > 0 {
		section("Toner")
		for _, supply := range p.Supplies {
			color := colorantColor(supply.Name)
			switch supply.Severity {
			case "error":
				color = "#d92d20"
			case "warning":
				color = "#f79009"
			}
			write(`<tr><td width="38%" style="`, cell, `padding-right:10px;">`, reportText(printerLabel(supply.Name)), `</td><td style="`, cell, `">`, levelBar(supply.Level, color), `</td>`,
				`<td width="100" align="right" style="`, cell, `padding-left:10px;white-space:nowrap;">`, reportText(formatLevel(supply.Level)), `</td></tr>`)
		}
	}
	if len(p.Trays) > 0 {
		section("Papier")
		for _, tray := range p.Trays {
			state, color := "ok", "#1a7f37"
			switch tray.State {
			case "empty":
				state, color = "leer", "#d92d20"
			case "low":
				state, color = "niedrig", "#f79009"
			case "manual_empty":
				state, color = "leer (normal)", "#8a94a3"
			case "manual_low":
				state, color = "niedrig (normal)", "#8a94a3"
			case "unknown":
				state, color = "nicht gemeldet", "#8a94a3"
			}
			write(`<tr><td width="38%" style="`, cell, `padding-right:10px;">`, reportText(printerLabel(tray.Name)), `</td><td style="`, cell, `">`, levelBar(tray.Level, color), `</td>`,
				`<td width="100" align="right" style="`, cell, `padding-left:10px;white-space:nowrap;color:`, color, `;">`, reportText(state), `</td></tr>`)
		}
	}
	if len(p.Supplies) == 0 && len(p.Trays) == 0 {
		write(`<tr><td colspan="3" style="`, cell, `color:`, mailMuted, `;">Keine Füllstände gemeldet.</td></tr>`)
	}
	if p.PagesTotal != nil {
		write(`<tr><td colspan="3" style="padding:8px 0 0;font-size:12px;color:`, mailMuted, `;">Seitenzähler: `, reportText(strconv.FormatFloat(*p.PagesTotal, 'f', -1, 64)), `</td></tr>`)
	}
	write(`</table></td></tr></table></td></tr>`)
	return out.String()
}
