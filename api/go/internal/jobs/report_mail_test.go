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
