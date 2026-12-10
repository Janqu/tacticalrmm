package jobs

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestReportMailPowerAndEscaping(t *testing.T) {
	snapshot := `{"client":{"name":"IPG <GmbH>"},"generated_at":"2026-12-10T05:50:00Z","site_scope":[{"name":"Büro"}],"summary":{},
"topic":{"table_title":"Ein-/Ausschaltzeiten","headers":["Gerät","Standort","Eingeschaltet","Ausgeschaltet","Status"],
"rows":[["<script>alert(1)</script>","Büro","06:41","–","Online"],["PC-2","Büro","–","22:03","Offline"]],
"metrics":[{"key":"power_online","label":"Eingeschaltet","value":28},{"key":"power_offline","label":"Ausgeschaltet","value":1},{"key":"total_agents","label":"Gesamt","value":29}],
"notes":["Hinweis & mehr"],"actions":[],"empty_message":"Keine Geräte."}}`
	zone, _ := time.LoadLocation("Europe/Berlin")
	mail, err := RenderReportMail(`IPG Morgenbericht`, ReportRenderConfig{Template: "power", Sections: []string{"summary", "agents"}}, json.RawMessage(snapshot), zone)
	if err != nil {
		t.Fatal(err)
	}
	if mail.Subject != "IPG Morgenbericht: 28 von 29 eingeschaltet" {
		t.Fatal(mail.Subject)
	}
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;", "IPG &lt;GmbH&gt;", "Hinweis &amp; mehr", "10.12.2026, 06:50 Uhr", "#e3f4e8;color:#1a7f37", "#fde8e8;color:#b42318", "Automatisch erstellt von QDT RMM", "max-width:680px"} {
		if !strings.Contains(mail.HTML, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(mail.HTML, "<script>") || strings.Contains(mail.HTML, "<GmbH>") {
		t.Fatal("unescaped report value")
	}
	if !strings.Contains(mail.Text, "28 von 29 eingeschaltet") || !strings.Contains(mail.Text, "Gesamt: 29") {
		t.Fatal(mail.Text)
	}
}

func TestReportMailHeadlines(t *testing.T) {
	agents := `[{"hostname":"a","status":"online","checks":{"failing":1}},{"hostname":"b","status":"online"},{"hostname":"c","status":"overdue"}]`
	for _, v := range []struct{ template, summary, want string }{
		{"health", `{"total_agents":12,"offline":2,"overdue":1}`, "Bericht: 3 von 12 offline"},
		{"health", `{"total_agents":12,"offline":0,"overdue":0}`, "Bericht: alle 12 Geräte online"},
		{"issues", `{}`, "Bericht: 2 Geräte mit Problemen"},
		{"patches", `{"patches_pending":1}`, "Bericht: 1 Patch offen"},
		{"reboots", `{"needs_reboot":4}`, "Bericht: 4 Neustarts ausstehend"},
		{"printers", `{}`, "Bericht"},
	} {
		raw := `{"generated_at":"2026-12-10T05:50:00Z","summary":` + v.summary + `,"agents":` + agents + `}`
		mail, err := RenderReportMail("Bericht", ReportRenderConfig{Template: v.template, Sections: []string{"summary", "recommendations", "agents", "alerts"}}, json.RawMessage(raw), nil)
		if err != nil || mail.Subject != v.want {
			t.Fatalf("%s: %q %v", v.template, mail.Subject, err)
		}
	}
}

func TestReportMailPrinters(t *testing.T) {
	snapshot := `{"client":{"name":"IPG"},"generated_at":"2026-12-10T05:50:00Z","site_scope":[{"name":"Büro"}],"summary":{},"agents":[],
"devices":[
 {"device_id":1,"name":"Alles gut","site":"Büro","ip":"10.0.0.5","model":"","status":"online","state":"ok","stale":false,"measured_at":"2026-12-10T05:40:00Z","pages_total":12345,
  "supplies":[{"name":"black_toner","level":80,"severity":""}],"trays":[{"name":"tray_1","level":60,"state":"ok"}]},
 {"device_id":2,"name":"<b>Farbe</b>","site":"Büro","ip":"10.0.0.6","model":"MFP & Co","status":"online","state":"error","stale":false,"measured_at":"2026-12-10T05:41:00Z","pages_total":null,
  "supplies":[{"name":"cyan_toner","level":55,"severity":""},{"name":"magenta_toner","level":8,"severity":"error"},{"name":"waste","level":null,"severity":""}],
  "trays":[{"name":"kassette_2","level":0,"state":"empty"},{"name":"bypass","level":null,"state":"unknown"}]},
 {"device_id":3,"name":"Alt","site":"Lager","ip":"10.0.0.7","model":"","status":"online","state":"warning","stale":true,"measured_at":"2026-12-08T10:00:00Z","pages_total":null,"supplies":[],"trays":[]},
 {"device_id":4,"name":"Weg","site":"Lager","ip":"10.0.0.8","model":"","status":"offline","state":"offline","stale":false,"measured_at":null,"pages_total":null,"supplies":[],"trays":[]}],
"topic":{"table_title":"Drucker","headers":[],"rows":[["generic row marker"]],"metrics":[{"key":"total_printers","label":"SNMP-Drucker","value":4}],"notes":["lange Notiz"],
 "actions":[{"title":"<b>Farbe</b>: supply.magenta_toner","text":"Wert 8"}],"empty_message":"Keine Drucker."}}`
	zone, _ := time.LoadLocation("Europe/Berlin")
	mail, err := RenderReportMail("Drucker Büro", ReportRenderConfig{Template: "printers", Sections: []string{"summary", "agents", "recommendations"}}, json.RawMessage(snapshot), zone)
	if err != nil {
		t.Fatal(err)
	}
	if mail.Subject != "Drucker Büro: 3 Drucker mit Handlungsbedarf" {
		t.Fatal(mail.Subject)
	}
	html := mail.HTML
	if strings.Contains(html, "<b>") || !strings.Contains(html, "&lt;b&gt;Farbe&lt;/b&gt;") || !strings.Contains(html, "MFP &amp; Co") {
		t.Fatal("unescaped printer value")
	}
	// Worst first: Kritisch, nicht erreichbar, Warnung, OK.
	order := []string{"&lt;b&gt;Farbe&lt;/b&gt;</td>", ">Weg</td>", ">Alt</td>", ">Alles gut</td>"}
	last := -1
	for _, name := range order {
		i := strings.Index(html, name)
		if i < last {
			t.Fatalf("order: %s at %d before %d", name, i, last)
		}
		last = i
	}
	for _, want := range []string{
		"Handlungsbedarf", ">Drucker gesamt<", ">Toner niedrig<", ">Papier leer<", ">Nicht erreichbar<",
		`width="80%" style="background:#1f2328`, // black bar at 80 %
		`width="55%" style="background:#0093d0`, // cyan colorant
		`width="8%" style="background:#d92d20`,  // magenta below threshold: red
		">unbekannt<", ">leer<", "nicht gemeldet", "(veraltet)", "keine Messwerte", "Seitenzähler: 12345",
		">Kritisch<", ">nicht erreichbar<", ">Warnung<", ">OK<", "10.12.2026, 06:40 Uhr",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "generic row marker") || strings.Contains(html, "lange Notiz") {
		t.Fatal("generic printer table rendered in mail")
	}
	all := `{"generated_at":"2026-12-10T05:50:00Z","summary":{},"devices":[{"name":"A","state":"ok"},{"name":"B","state":"ok"}],"topic":{"metrics":[],"actions":[]}}`
	if mail, err := RenderReportMail("D", ReportRenderConfig{Template: "printers", Sections: []string{"agents"}}, json.RawMessage(all), nil); err != nil || mail.Subject != "D: Alle 2 Drucker in Ordnung" {
		t.Fatal(mail.Subject, err)
	}
	// Archived snapshots without structured data keep the generic layout.
	old := `{"generated_at":"2026-12-10T05:50:00Z","summary":{},"devices":[{"device_id":1,"name":"A","site_id":1}],"topic":{"headers":["Drucker"],"rows":[["A"]],"metrics":[],"actions":[]}}`
	if mail, err := RenderReportMail("D", ReportRenderConfig{Template: "printers", Sections: []string{"agents"}}, json.RawMessage(old), nil); err != nil || mail.Subject != "D" || !strings.Contains(mail.HTML, ">A<") {
		t.Fatal(mail.Subject, err)
	}
}

func TestPrinterLabel(t *testing.T) {
	for in, want := range map[string]string{
		"supply.magenta_toner": "Magenta", "black_toner": "Schwarz", "cyan toner": "Cyan", "waste": "Resttonerbehälter",
		"drum_yellow": "Trommel Gelb", "tray_2": "Fach 2", "kassette_2": "Fach 2", "bypass": "Mehrzweckeinzug",
		"Fach 3 A4": "Fach 3 A4", "custom.metric": "custom metric",
	} {
		if got := printerLabel(in); got != want {
			t.Errorf("printerLabel(%q) = %q, want %q", in, got, want)
		}
	}
	if got := printerActionTitle("Farbe: supply.magenta_toner"); got != "Farbe: Magenta" {
		t.Errorf("printerActionTitle = %q", got)
	}
}

func TestReportMailLogo(t *testing.T) {
	mail, err := RenderReportMail("B", ReportRenderConfig{Template: "health", Sections: []string{"summary"}}, json.RawMessage(`{"client":{"name":"C"},"generated_at":"2026-12-10T05:50:00Z","summary":{}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mail.HTML, `src="cid:`+ReportLogoCID+`"`) || len(ReportLogoPNG) < 100 {
		t.Fatal("logo reference missing")
	}
	if preview := mail.PreviewHTML(); strings.Contains(preview, "cid:") || !strings.Contains(preview, "data:image/png;base64,iVBOR") {
		t.Fatal("preview keeps cid")
	}
}

func TestReportMailManualFeedTray(t *testing.T) {
	snapshot := `{"client":{"name":"C"},"generated_at":"2026-12-10T05:50:00Z","summary":{},"agents":[],"devices":[
 {"device_id":1,"name":"P","site":"S","ip":"10.0.0.5","status":"online","state":"ok","stale":false,"measured_at":"2026-12-10T05:40:00Z","pages_total":null,
  "supplies":[],"trays":[{"name":"mp_tray","level":0,"state":"manual_empty","manual_feed":true},{"name":"tray_2","level":70,"state":"ok"}]}],
"topic":{"table_title":"Drucker","headers":[],"rows":[],"metrics":[],"notes":[],"actions":[],"empty_message":""}}`
	mail, err := RenderReportMail("D", ReportRenderConfig{Template: "printers", Sections: []string{"summary", "agents"}}, json.RawMessage(snapshot), nil)
	if err != nil {
		t.Fatal(err)
	}
	if mail.Subject != "D: Drucker in Ordnung" || !strings.Contains(mail.HTML, "Mehrzweckeinzug") || !strings.Contains(mail.HTML, "leer (normal)") {
		t.Fatalf("%s", mail.Subject)
	}
}
