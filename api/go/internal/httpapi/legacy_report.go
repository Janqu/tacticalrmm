package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"time"

	"github.com/go-pdf/fpdf"
	"github.com/amidaware/tacticalrmm/api/go/internal/jobs"
	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"gorm.io/gorm"
)

var errUnsupportedLegacyReport = errors.New("legacy report differs from the reviewed native adapter")

type legacyReport struct {
	ID, ReportTemplateID, ScheduleID                       int64
	Name, Format, Timezone, TemplateName, TemplateType     string
	TemplateMD, TemplateCSS, TemplateVariables, ParentHTML string
	Dependencies, Recipients, EmailSettings, Months, Days  json.RawMessage
	SendReportEmail, Enabled                               bool
	ScheduleType, MonthlyType, RunTime                     string
	LastRun, LockedAt                                      *time.Time
	ClientID                                               int64               `gorm:"-"`
	ClientName                                             string              `gorm:"-"`
	Agents                                                 []legacyReportAgent `gorm:"-"`
}
type legacyReportAgent struct {
	Hostname, OperatingSystem, Site string
	SiteID                          int64
	LastSeen                        *time.Time
}
type LegacyReportPreview struct {
	ScheduleID int64     `json:"schedule_id"`
	ClientID   int64     `json:"client_id"`
	Agents     int       `json:"agents"`
	Recipients int       `json:"recipient_count"`
	NextRun    time.Time `json:"next_run"`
	PDF        []byte    `json:"-"`
	HTML       string    `json:"-"`
}

func legacyFingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
func validateLegacyReport(report *legacyReport) error {
	hashes := []struct{ value, want string }{
		{report.TemplateMD, "d9bc503fec677721a9b90015f0fb5712fd0afcc48eb0ac6c8f7cff5113dae1ab"},
		{report.TemplateCSS, "8c8b1434c33c7bdc02b4e946e66aacbb6881270ee52eedd050a24f46566fe02b"},
		{report.TemplateVariables, "cd0a5e1879fb9503fc0fd2ac00817f3e41fa1e9aef9653a352886cae40ae1071"},
		{report.ParentHTML, "810384cec33a52bdf565318901e83a41c68f43ea821503736ff368e540948b6d"},
	}
	for _, item := range hashes {
		if legacyFingerprint(item.value) != item.want {
			return errUnsupportedLegacyReport
		}
	}
	if report.Format != "pdf" || report.TemplateType != "markdown" || report.ScheduleType != "monthly" || report.MonthlyType != "days" {
		return errUnsupportedLegacyReport
	}
	var deps map[string]json.RawMessage
	if json.Unmarshal(report.Dependencies, &deps) != nil || len(deps) != 1 || json.Unmarshal(deps["client"], &report.ClientID) != nil || report.ClientID <= 0 {
		return errUnsupportedLegacyReport
	}
	var months, days []int
	if json.Unmarshal(report.Months, &months) != nil || json.Unmarshal(report.Days, &days) != nil || len(days) != 1 || days[0] != 1 || len(months) != 12 {
		return errUnsupportedLegacyReport
	}
	seen := map[int]bool{}
	for _, month := range months {
		seen[month] = true
	}
	for month := 1; month <= 12; month++ {
		if !seen[month] {
			return errUnsupportedLegacyReport
		}
	}
	if _, err := jobs.NextReportOccurrence(report.calendar(), time.Now()); err != nil {
		return errUnsupportedLegacyReport
	}
	return nil
}
func (r legacyReport) calendar() jobs.ReportSchedule {
	return jobs.ReportSchedule{Frequency: "monthly", RunTime: r.RunTime, Timezone: r.Timezone, MonthDay: 1}
}

func loadLegacyReport(tx *gorm.DB, id int64) (legacyReport, error) {
	var report legacyReport
	err := tx.Raw(`SELECT r.id,r.report_template_id,r.schedule_id,r.name,r.format,r.enabled,r.send_report_email,r.last_run,r.locked_at,
 COALESCE(NULLIF(r.timezone,''),(SELECT default_time_zone FROM core_coresettings ORDER BY id LIMIT 1)) AS timezone,
 r.dependencies,to_jsonb(r.email_recipients) AS recipients,r.email_settings,
 t.name AS template_name,t.type AS template_type,t.template_md,t.template_css,t.template_variables,h.html AS parent_html,
 c.schedule_type,c.monthly_type,c.run_time::text AS run_time,to_jsonb(c.monthly_months_of_year) AS months,to_jsonb(c.monthly_days_of_month) AS days
 FROM reporting_reportschedule r JOIN reporting_reporttemplate t ON t.id=r.report_template_id
 JOIN reporting_reporthtmltemplate h ON h.id=t.template_html_id JOIN core_schedule c ON c.id=r.schedule_id WHERE r.id=?`, id).Take(&report).Error
	if err != nil {
		return report, err
	}
	if err := validateLegacyReport(&report); err != nil {
		return report, err
	}
	var client struct{ Name string }
	if err := tx.Table("clients_client").Select("name").Where("id=?", report.ClientID).Take(&client).Error; err != nil {
		return report, err
	}
	report.ClientName = client.Name
	err = tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Select("a.hostname,a.operating_system,a.last_seen,s.name AS site,s.id AS site_id").Where("s.client_id=?", report.ClientID).Order("a.hostname,a.id").Find(&report.Agents).Error
	return report, err
}

func legacyLastSeen(value *time.Time) string {
	if value == nil {
		return "None"
	}
	return value.UTC().Format("2006-01-02 15:04:05.999999-07:00")
}

func renderLegacyReport(report legacyReport) ([]byte, string, error) {
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	pdf.AddUTF8FontFromBytes("Go", "B", gobold.TTF)
	pdf.SetMargins(12, 12, 12)
	pdf.SetAutoPageBreak(false, 14)
	pdf.SetTitle(report.TemplateName, true)
	pdf.SetAuthor("QDT RMM", true)
	widths := []float64{58, 96, 64, 55}
	headers := []string{"Hostname", "Operating system", "Last seen (UTC)", "Site"}
	pdf.SetFooterFunc(func() {
		pdf.SetY(-11)
		pdf.SetFont("Go", "", 8)
		pdf.SetTextColor(105, 105, 105)
		pdf.CellFormat(273, 5, fmt.Sprintf("QDT RMM · %d", pdf.PageNo()), "", 0, "R", false, 0, "")
	})
	bodyTop := 0.0
	page := func() {
		pdf.AddPage()
		pdf.SetTextColor(32, 38, 46)
		pdf.SetFont("Go", "B", 18)
		pdf.MultiCell(273, 8, report.TemplateName, "", "L", false)
		pdf.SetFont("Go", "", 11)
		pdf.MultiCell(273, 6, report.ClientName, "", "L", false)
		pdf.Ln(5)
		pdf.SetFillColor(235, 238, 242)
		pdf.SetFont("Go", "B", 9)
		for i, heading := range headers {
			pdf.CellFormat(widths[i], 9, heading, "", 0, "L", true, 0, "")
		}
		pdf.Ln(11)
		pdf.SetFont("Go", "", 9)
		bodyTop = pdf.GetY()
	}
	page()
	for _, agent := range report.Agents {
		values := []string{agent.Hostname, agent.OperatingSystem, legacyLastSeen(agent.LastSeen), agent.Site}
		lines := make([][]string, 4)
		maxLines := 1
		for i, value := range values {
			lines[i] = pdf.SplitText(value, widths[i]-4)
			if len(lines[i]) > maxLines {
				maxLines = len(lines[i])
			}
		}
		rowHeight := float64(maxLines)*5 + 6
		if pdf.GetY()+rowHeight > 192 && rowHeight <= 192-bodyTop {
			page()
		}
		// Split unusually long database cells across pages without losing text.
		for offset := 0; offset < maxLines; {
			available := int((192 - pdf.GetY()) / 5)
			if available < 1 {
				page()
				continue
			}
			take := maxLines - offset
			if take > available {
				take = available
			}
			y := pdf.GetY()
			x := 12.0
			for i := range values {
				for line := 0; line < take; line++ {
					if offset+line < len(lines[i]) {
						pdf.SetXY(x+2, y+float64(line)*5)
						pdf.CellFormat(widths[i]-4, 5, lines[i][offset+line], "", 0, "L", false, 0, "")
					}
				}
				x += widths[i]
			}
			pdf.SetXY(12, y+float64(take)*5+3)
			pdf.SetDrawColor(220, 224, 228)
			pdf.Line(12, pdf.GetY(), 285, pdf.GetY())
			pdf.Ln(3)
			offset += take
		}
	}
	if len(report.Agents) == 0 {
		pdf.CellFormat(273, 8, "No agents in this client.", "", 0, "L", false, 0, "")
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, "", err
	}
	view := template.Must(template.New("report").Funcs(template.FuncMap{"seen": legacyLastSeen}).Parse(`<!doctype html><html><head><meta charset="utf-8"><title>{{.TemplateName}}</title><style>body{font-family:sans-serif}table{border-collapse:collapse;width:100%}th,td{padding:8px;border-bottom:1px solid #ddd;text-align:left}</style></head><body><h1>{{.TemplateName}}</h1><h2>{{.ClientName}}</h2><table><thead><tr><th>Hostname</th><th>Operating system</th><th>Last seen (UTC)</th><th>Site</th></tr></thead><tbody>{{range .Agents}}<tr><td>{{.Hostname}}</td><td>{{.OperatingSystem}}</td><td>{{seen .LastSeen}}</td><td>{{.Site}}</td></tr>{{end}}</tbody></table></body></html>`))
	var html bytes.Buffer
	if err := view.Execute(&html, report); err != nil {
		return nil, "", err
	}
	return out.Bytes(), html.String(), nil
}

func (s *Server) PreviewLegacyReport(ctx context.Context, id int64, now time.Time) (LegacyReportPreview, error) {
	var preview LegacyReportPreview
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		report, err := loadLegacyReport(tx, id)
		if err != nil {
			return err
		}
		preview.ScheduleID, preview.ClientID, preview.Agents = report.ID, report.ClientID, len(report.Agents)
		var recipients []string
		if err := json.Unmarshal(report.Recipients, &recipients); err != nil {
			return err
		}
		preview.Recipients = len(recipients)
		preview.NextRun, err = jobs.NextReportOccurrence(report.calendar(), now)
		if err != nil {
			return err
		}
		preview.PDF, preview.HTML, err = renderLegacyReport(report)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return preview, err
}

func legacyReportMail(report legacyReport, pdf []byte) (mailer.Message, error) {
	var recipients []string
	var options map[string]json.RawMessage
	if json.Unmarshal(report.Recipients, &recipients) != nil || json.Unmarshal(report.EmailSettings, &options) != nil {
		return mailer.Message{}, errors.New("invalid report email settings")
	}
	message := mailer.Message{Subject: "Scheduled Report: " + report.TemplateName, Body: "Your report is attached.", Recipients: recipients, Attachment: pdf, AttachmentName: report.TemplateName, AttachmentType: "pdf"}
	for key, target := range map[string]*string{"subject": &message.Subject, "body": &message.Body, "attachment_name": &message.AttachmentName, "attachment_extension": &message.AttachmentExtension} {
		if raw := options[key]; len(raw) > 0 && string(raw) != "null" {
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return message, errors.New("invalid report email settings")
			}
			if value != "" {
				*target = value
			}
		}
	}
	return message, nil
}
