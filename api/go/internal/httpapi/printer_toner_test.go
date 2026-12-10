package httpapi

import (
	"bytes"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestPrinterUsage(t *testing.T) {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var u printerUsage
	feed := func(metric string, hours int, value float64) {
		u.add(printerReading{Metric: metric, Value: &value, Timestamp: base.Add(time.Duration(hours) * time.Hour)})
	}
	// black: 80 -> 70 -> 72 (noise, takes back 2) -> 60 -> change to 100 -> 95
	for _, step := range []struct {
		hours int
		value float64
	}{{0, 80}, {1, 70}, {2, 72}, {26, 60}, {27, 100}, {50, 95}} {
		feed("supply.black", step.hours, step.value)
	}
	u.add(printerReading{Metric: "supply.black", Timestamp: base.Add(51 * time.Hour)}) // nil value: skipped
	feed("supply.black", 52, 150)                                                      // out of range: skipped
	feed("supply.black", 53, 90)                                                       // compared with 95
	feed("pages.total", 0, 1000)
	feed("pages.total", 10, 1100)
	feed("pages.total", 20, 5) // reset: step skipped
	feed("pages.total", 30, 55)
	feed("tray.tray_1", 0, 50) // neither supply nor counter

	black := u.Supplies["supply.black"]
	if black == nil || math.Abs(black.Consumption-(10-2+12+5+5)) > 1e-9 || black.Changes != 1 {
		t.Fatalf("black usage: %+v", black)
	}
	want := []tonerDay{{"2026-12-01", 72}, {"2026-12-02", 100}, {"2026-12-03", 90}}
	if !reflect.DeepEqual(black.Daily, want) {
		t.Fatalf("daily: %+v", black.Daily)
	}
	if u.Pages == nil || *u.Pages != 150 {
		t.Fatalf("pages: %v", u.Pages)
	}
	if len(u.Supplies) != 1 {
		t.Fatalf("supplies: %v", u.Supplies)
	}
	var single printerUsage
	one := 10.0
	single.add(printerReading{Metric: "pages.total", Value: &one, Timestamp: base})
	if single.Pages != nil {
		t.Fatal("one counter reading must not report pages")
	}
}

func TestTonerWeekStart(t *testing.T) {
	for _, c := range []struct{ now, want string }{
		{"2026-12-07T06:00:00Z", "2026-12-07T06:00:00Z"}, // Monday 07:00 CET
		{"2026-12-07T05:59:59Z", "2026-11-30T06:00:00Z"},
		{"2026-12-10T12:00:00Z", "2026-12-07T06:00:00Z"},
		{"2026-12-13T23:30:00Z", "2026-12-07T06:00:00Z"}, // Monday 00:30 local, before 07:00
		{"2026-06-08T05:00:00Z", "2026-06-08T05:00:00Z"}, // CEST
	} {
		now, _ := time.Parse(time.RFC3339, c.now)
		if got := tonerWeekStart(now).UTC().Format(time.RFC3339); got != c.want {
			t.Errorf("%s: %s, want %s", c.now, got, c.want)
		}
	}
}

func TestRenderTonerReport(t *testing.T) {
	pages := 120.0
	printers := []tonerPrinter{
		{ID: 1, Name: "Empfang", SiteName: "Zentrale", Pages: &pages, Supplies: []tonerSupplyView{{printerSupply: printerSupply{Name: "black", Percent: 55}, HasLevel: true, Consumption: 12.5}}},
		{ID: 2, Name: "Büro", SiteName: "Zentrale", Supplies: []tonerSupplyView{{printerSupply: printerSupply{Name: "cyan", Percent: 5, Severity: "error"}, HasLevel: true}}},
		{ID: 3, Name: "Leer", SiteName: "Lager", Supplies: []tonerSupplyView{}},
	}
	pdf, err := renderTonerReport("Kunde GmbH", time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC), printers, printers)
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("pdf: %v %q", err, pdf[:min(len(pdf), 8)])
	}
	if printers[0].worst() != 2 || printers[1].worst() != 0 || printers[2].worst() != 2 {
		t.Fatal("severity ranking")
	}
}
