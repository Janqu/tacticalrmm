package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

// Weekly toner report: customer admins who opted in receive a PDF every Monday
// from 07:00 Europe/Berlin. It runs inside the send-due-reports job.

type TonerReportStats struct {
	Due    int `json:"due"`
	Sent   int `json:"sent"`
	Failed int `json:"failed"`
}

// tonerWeekStart is the latest Monday 07:00 Europe/Berlin at or before now.
func tonerWeekStart(now time.Time) time.Time {
	local := now.In(tonerZone)
	start := time.Date(local.Year(), local.Month(), local.Day()-(int(local.Weekday())+6)%7, 7, 0, 0, 0, tonerZone)
	if start.After(now) {
		start = start.AddDate(0, 0, -7)
	}
	return start
}

const tonerReportEligible = "toner_report AND enabled AND customer_admin AND email<>''"

func (s *Server) sendTonerReports(ctx context.Context, now time.Time, send func(context.Context, mailer.Settings, mailer.Message) error) (TonerReportStats, error) {
	stats := TonerReportStats{}
	now = now.UTC().Truncate(time.Microsecond)
	week := tonerWeekStart(now)
	db := s.DB.WithContext(ctx)
	var due []struct {
		ID, ClientID      int64
		Email, ClientName string
		Previous          *time.Time
	}
	if err := db.Table("go_service_contact p").Joins("JOIN clients_client k ON k.id=p.client_id").
		Where("p.toner_report AND p.enabled AND p.customer_admin AND p.email<>'' AND (p.toner_report_sent_at IS NULL OR p.toner_report_sent_at<?)", week).
		Select("p.id,p.client_id,p.email,k.name AS client_name,p.toner_report_sent_at AS previous").Order("p.client_id,p.id").Find(&due).Error; err != nil {
		return stats, err
	}
	stats.Due = len(due)
	if len(due) == 0 {
		return stats, nil
	}
	core, err := readCore(db, false)
	if err != nil {
		return stats, err
	}
	settings := coreMailSettings(core)
	if !settings.Configured() {
		return stats, nil // nothing claimed: the next run after configuration sends
	}
	pdfs := map[int64][]byte{}
	for _, contact := range due {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		// The claim commits before SMTP: another worker or a rerun in the same week
		// finds the slot taken. A failed or ambiguous send is not repeated that week.
		claim := db.Exec("UPDATE go_service_contact SET toner_report_sent_at=? WHERE id=? AND "+tonerReportEligible+" AND toner_report_sent_at IS NOT DISTINCT FROM ?", now, contact.ID, contact.Previous)
		if claim.Error != nil {
			return stats, claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		pdf, ok := pdfs[contact.ClientID]
		if !ok {
			printers, err := clientTonerPrinters(db, contact.ClientID, now.AddDate(0, 0, -90), now)
			if err == nil {
				recent, err2 := clientTonerPrinters(db, contact.ClientID, now.AddDate(0, 0, -7), now)
				err = err2
				if err == nil {
					pdf, err = renderTonerReport(contact.ClientName, now, recent, printers)
				}
			}
			if err != nil {
				return stats, err
			}
			pdfs[contact.ClientID] = pdf
		}
		message := mailer.Message{Subject: "Wöchentlicher Toner-Report: " + contact.ClientName, Recipients: []string{contact.Email},
			Body:       "Guten Tag,\n\nanbei der wöchentliche Toner-Report Ihrer Drucker als PDF.\nDen Report können Sie im Kundenportal auf der Seite „Toner“ abbestellen.\n\nIhr QDT-Team",
			Attachment: pdf, AttachmentName: "toner-report-" + now.In(tonerZone).Format("2006-01-02"), AttachmentType: "pdf", MessageID: fmt.Sprintf("toner-%d-%d", contact.ID, week.Unix())}
		if err := send(ctx, settings, message); err != nil {
			stats.Failed++
			if s.Logger != nil {
				s.Logger.Warn("toner report mail failed", "contact_id", contact.ID)
			}
			continue
		}
		stats.Sent++
	}
	return stats, nil
}

func tonerPercent(value float64) string {
	return strconv.FormatFloat(value, 'f', 0, 64) + " %"
}

func tonerPages(value *float64) string {
	if value == nil {
		return "–"
	}
	return strconv.FormatFloat(*value, 'f', 0, 64)
}

// renderTonerReport: printers with warnings first, each with one row per supply.
// recent and trend list the same printers, measured over 7 and 90 days.
func renderTonerReport(client string, now time.Time, recent, trend []tonerPrinter) ([]byte, error) {
	week := map[int64]tonerPrinter{}
	for _, p := range recent {
		week[p.ID] = p
	}
	printers := slices.Clone(trend)
	slices.SortStableFunc(printers, func(a, b tonerPrinter) int { return a.worst() - b.worst() })

	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	pdf.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 15)
	pdf.SetTitle("Toner-Report "+client, true)
	pdf.SetAuthor("QDT", true)
	pdf.SetFooterFunc(func() {
		pdf.SetY(-11)
		pdf.SetFont("Go", "", 8)
		pdf.SetTextColor(105, 105, 105)
		pdf.CellFormat(180, 5, fmt.Sprintf("QDT · Seite %d", pdf.PageNo()), "", 0, "R", false, 0, "")
	})
	pdf.AddPage()
	pdf.SetTextColor(32, 38, 46)
	pdf.SetFont("Go", "B", 18)
	pdf.MultiCell(180, 9, "Wöchentlicher Toner-Report", "", "L", false)
	pdf.SetFont("Go", "", 11)
	pdf.MultiCell(180, 6, client, "", "L", false)
	day := func(t time.Time) string { return t.In(tonerZone).Format("02.01.2006") }
	pdf.SetFont("Go", "", 9)
	pdf.MultiCell(180, 5, fmt.Sprintf("Zeitraum: %s bis %s (7 Tage), Trend über 90 Tage seit %s. Verbrauch in Prozentpunkten, Anstiege um mindestens %d Punkte zählen als Wechsel oder Nachfüllung.",
		day(now.AddDate(0, 0, -7)), day(now), day(now.AddDate(0, 0, -90)), tonerRiseThreshold), "", "L", false)
	pdf.Ln(3)

	warnings := 0
	for _, p := range printers {
		for _, s := range p.Supplies {
			if s.HasLevel && s.Severity != "" {
				warnings++
			}
		}
	}
	pdf.SetFont("Go", "B", 10)
	if warnings == 0 {
		pdf.MultiCell(180, 6, fmt.Sprintf("%d Drucker, kein Füllstand unter dem Warnwert.", len(printers)), "", "L", false)
	} else {
		pdf.SetTextColor(160, 30, 30)
		pdf.MultiCell(180, 6, fmt.Sprintf("%d Drucker, %d Füllstände mit Handlungsbedarf (oben aufgeführt).", len(printers), warnings), "", "L", false)
		pdf.SetTextColor(32, 38, 46)
	}
	if len(printers) == 0 {
		pdf.SetFont("Go", "", 10)
		pdf.MultiCell(180, 6, "Für Ihre Standorte sind keine Drucker mit SNMP-Überwachung eingerichtet.", "", "L", false)
	}
	widths := []float64{56, 22, 26, 26, 22, 28}
	headers := []string{"Material", "Aktuell", "Verbrauch 7 T", "Verbrauch 90 T", "Wechsel 90 T", "Status"}
	for _, p := range printers {
		if pdf.GetY() > 250 {
			pdf.AddPage()
		}
		pdf.Ln(4)
		pdf.SetFont("Go", "B", 11)
		pdf.MultiCell(180, 6, p.Name+" · "+p.SiteName, "", "L", false)
		pdf.SetFont("Go", "", 9)
		info := "Gedruckte Seiten: " + tonerPages(week[p.ID].Pages) + " (7 Tage), " + tonerPages(p.Pages) + " (90 Tage)"
		if p.Model != "" {
			info = p.Model + " · " + info
		}
		pdf.MultiCell(180, 5, info, "", "L", false)
		pdf.SetFillColor(235, 238, 242)
		pdf.SetFont("Go", "B", 8)
		for i, h := range headers {
			pdf.CellFormat(widths[i], 6, h, "", 0, "L", true, 0, "")
		}
		pdf.Ln(-1)
		pdf.SetFont("Go", "", 9)
		if len(p.Supplies) == 0 {
			pdf.CellFormat(180, 6, "Keine Füllstände gemeldet.", "", 1, "L", false, 0, "")
		}
		recentSupplies := map[string]tonerSupplyView{}
		for _, s := range week[p.ID].Supplies {
			recentSupplies[s.Name] = s
		}
		for _, s := range p.Supplies {
			current, status := "–", "keine Messung"
			if s.HasLevel {
				current, status = tonerPercent(s.Percent), map[string]string{"": "ok", "warning": "bald leer", "error": "leer / tauschen"}[s.Severity]
			}
			cells := []string{s.Name, current, tonerPercent(recentSupplies[s.Name].Consumption), tonerPercent(s.Consumption), strconv.Itoa(s.Changes), status}
			for i, text := range cells {
				switch {
				case i == 5 && s.Severity == "error":
					pdf.SetTextColor(170, 20, 20)
				case i == 5 && s.Severity == "warning":
					pdf.SetTextColor(170, 100, 0)
				}
				pdf.CellFormat(widths[i], 6, text, "B", 0, "L", false, 0, "")
				pdf.SetTextColor(32, 38, 46)
			}
			pdf.Ln(-1)
		}
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
