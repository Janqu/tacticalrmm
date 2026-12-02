package httpapi

import (
	"bytes"
	"encoding/csv"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Ticket reports. Every query starts from serviceReportScope: visible sites only
// (same rule as the ticket list), merged stubs excluded. Ranges are UTC days.
// Per-technician time and CSAT follow /service_desk/csat/: ticket read, own scope.
func (s *Server) registerServiceReports(app *fiber.App) {
	app.Get("/service_desk/reports/", s.authenticate, ticketReadPermission, s.serviceReport)
	app.Get("/service_desk/reports/export.csv", s.authenticate, ticketReadPermission, s.serviceReportExport)
}

const serviceReportMaxDays = 731

type serviceReportCount struct {
	Dim   string `json:"-"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

type serviceReportMinutes struct {
	Technician bool   `json:"-"`
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Minutes    int64  `json:"minutes"`
	Entries    int64  `json:"entries"`
}

type serviceReportSummary struct {
	Open             int64    `json:"open"`
	Created          int64    `json:"created"`
	Closed           int64    `json:"closed"`
	ResponseTotal    int64    `json:"response_total"`
	ResponseMet      int64    `json:"response_met"`
	ResolutionTotal  int64    `json:"resolution_total"`
	ResolutionMet    int64    `json:"resolution_met"`
	ResponseMedian   *float64 `json:"response_median_minutes"`
	ResponseAvg      *float64 `json:"response_avg_minutes"`
	ResolutionMedian *float64 `json:"resolution_median_minutes"`
	ResolutionAvg    *float64 `json:"resolution_avg_minutes"`
}

// serviceReportArgs validates the filters and returns the named query arguments;
// "scope" is the visible, unmerged ticket subquery.
func serviceReportArgs(db *gorm.DB, c fiber.Ctx) (map[string]any, error) {
	now := time.Now().UTC()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for key, target := range map[string]*time.Time{"from": &from, "to": &to} {
		if raw := c.Query(key); raw != "" {
			day, err := time.Parse(time.DateOnly, raw)
			if err != nil || day.Year() < 2000 || day.Year() > 2100 {
				return nil, fiber.NewError(400, "Ungültiges Datum (JJJJ-MM-TT).")
			}
			*target = day
		}
	}
	to = to.AddDate(0, 0, 1) // inclusive end day
	if !to.After(from) || to.Sub(from) > serviceReportMaxDays*24*time.Hour {
		return nil, fiber.NewError(400, "Zeitraum muss zwischen einem Tag und zwei Jahren liegen.")
	}
	group := c.Query("group", "week")
	if group != "week" && group != "month" {
		return nil, fiber.NewError(400, "Gruppierung muss week oder month sein.")
	}
	scope, err := serviceScopeRecords(serviceVisible(db, c, "tickets").Where("merged_into_id IS NULL"), db, c)
	if err != nil {
		return nil, err
	}
	choices := scope.Session(&gorm.Session{}).Where("assignee_id IS NOT NULL").Select("assignee_id")
	if raw := c.Query("assignee"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 {
			return nil, fiber.NewError(400, "Ungültiger Bearbeiterfilter.")
		}
		scope = scope.Where("assignee_id=?", id)
	}
	scope = scope.Select("id,site_id,title,status,priority,category,ticket_type,tags,assignee_id,created_at,closed_at,first_response_at,response_due_at,resolution_due_at,sla_paused_at")
	return map[string]any{"scope": scope, "choices": choices, "from": from, "to": to, "from_day": from.Format(time.DateOnly), "to_day": to.Format(time.DateOnly), "group": group, "step": "1 " + group}, nil
}

func (s *Server) serviceReport(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	args, err := serviceReportArgs(db, c)
	if err != nil {
		return err
	}
	var summary serviceReportSummary
	const created, closed = "created_at>=@from AND created_at<@to", "closed_at>=@from AND closed_at<@to"
	const response, resolution = "extract(epoch FROM first_response_at-created_at)/60", "extract(epoch FROM closed_at-created_at)/60"
	if err = db.Raw(`WITH t AS (@scope) SELECT
 count(*) FILTER (WHERE status<>'closed') AS open,
 count(*) FILTER (WHERE `+created+`) AS created,
 count(*) FILTER (WHERE `+closed+`) AS closed,
 count(*) FILTER (WHERE `+created+` AND response_due_at IS NOT NULL AND (first_response_at IS NOT NULL OR response_due_at<COALESCE(closed_at,sla_paused_at,now()))) AS response_total,
 count(*) FILTER (WHERE `+created+` AND first_response_at<=response_due_at) AS response_met,
 count(*) FILTER (WHERE `+closed+` AND resolution_due_at IS NOT NULL) AS resolution_total,
 count(*) FILTER (WHERE `+closed+` AND closed_at<=resolution_due_at) AS resolution_met,
 percentile_cont(0.5) WITHIN GROUP (ORDER BY `+response+`) FILTER (WHERE `+created+` AND first_response_at IS NOT NULL) AS response_median,
 avg(`+response+`) FILTER (WHERE `+created+` AND first_response_at IS NOT NULL) AS response_avg,
 percentile_cont(0.5) WITHIN GROUP (ORDER BY `+resolution+`) FILTER (WHERE `+closed+`) AS resolution_median,
 avg(`+resolution+`) FILTER (WHERE `+closed+`) AS resolution_avg
FROM t`, args).Scan(&summary).Error; err != nil {
		return err
	}

	// Backlog = created before the period end and not closed by then (reopen history is not kept).
	periods := []struct {
		Period  string `json:"period"`
		Created int64  `json:"created"`
		Closed  int64  `json:"closed"`
		Backlog int64  `json:"backlog"`
	}{}
	if err = db.Raw(`WITH t AS (@scope), p AS (
 SELECT g AS start, GREATEST(g,@from_day ::timestamp) AT TIME ZONE 'UTC' AS low, LEAST(g+@step ::interval,@to_day ::timestamp) AT TIME ZONE 'UTC' AS high
 FROM generate_series(date_trunc(@group,@from_day ::timestamp),@to_day ::timestamp-interval '1 second',@step ::interval) g)
SELECT to_char(p.start,'YYYY-MM-DD') AS period,
 count(t.id) FILTER (WHERE t.created_at>=p.low) AS created,
 count(t.id) FILTER (WHERE t.closed_at>=p.low AND t.closed_at<p.high) AS closed,
 count(t.id) FILTER (WHERE t.closed_at IS NULL OR t.closed_at>=p.high) AS backlog
FROM p LEFT JOIN t ON t.created_at<p.high GROUP BY p.start ORDER BY p.start`, args).Scan(&periods).Error; err != nil {
		return err
	}

	// Booked time = comment minutes + time entries. Channel replies copy their minutes
	// into a comment (serviceInsertChannelReply), so go_service_channel_reply is not summed.
	timeRows := []serviceReportMinutes{}
	if err = db.Raw(`WITH t AS (@scope), w AS (
 SELECT record_id,author,minutes FROM go_service_comment WHERE record_id IN (SELECT id FROM t) AND minutes>0 AND created_at>=@from AND created_at<@to
 UNION ALL
 SELECT record_id,author,minutes FROM go_service_time_entry WHERE record_id IN (SELECT id FROM t) AND work_date>=@from_day ::date AND work_date<@to_day ::date)
SELECT grouping(k.id)=1 AS technician,COALESCE(k.id,0) AS id,COALESCE(k.name,w.author) AS name,sum(w.minutes) AS minutes,count(*) AS entries
FROM w JOIN t ON t.id=w.record_id JOIN clients_site s ON s.id=t.site_id JOIN clients_client k ON k.id=s.client_id
GROUP BY GROUPING SETS ((k.id,k.name),(w.author)) ORDER BY 4 DESC,3`, args).Scan(&timeRows).Error; err != nil {
		return err
	}
	clients, technicians := []serviceReportMinutes{}, []serviceReportMinutes{}
	for _, row := range timeRows {
		if row.Technician {
			technicians = append(technicians, row)
		} else {
			clients = append(clients, row)
		}
	}

	csatRows := []struct {
		Period  string
		Rating  int
		Average float64
		Count   int64
	}{}
	if err = db.Raw(`WITH t AS (@scope), q AS (
 SELECT date_trunc(@group,rated_at AT TIME ZONE 'UTC') AS p,rating FROM go_service_csat
 WHERE record_id IN (SELECT id FROM t) AND rating IS NOT NULL AND rated_at>=@from AND rated_at<@to)
SELECT CASE WHEN grouping(rating)=1 THEN to_char(p,'YYYY-MM-DD') ELSE '' END AS period,COALESCE(rating,0) AS rating,
 round(avg(rating),2) AS average,count(*) AS count
FROM q GROUP BY GROUPING SETS ((p),(rating)) ORDER BY 1,2`, args).Scan(&csatRows).Error; err != nil {
		return err
	}
	enabled, err := serviceCSATEnabled(db)
	if err != nil {
		return err
	}
	csatPeriods := []fiber.Map{}
	distribution := make([]int64, 5)
	var ratings, ratingSum int64
	for _, row := range csatRows {
		if row.Rating >= 1 && row.Rating <= 5 {
			distribution[row.Rating-1] = row.Count
			ratings += row.Count
			ratingSum += row.Count * int64(row.Rating)
		} else {
			csatPeriods = append(csatPeriods, fiber.Map{"period": row.Period, "average": row.Average, "count": row.Count})
		}
	}
	var average *float64
	if ratings > 0 {
		v := math.Round(float64(ratingSum)*100/float64(ratings)) / 100
		average = &v
	}

	topRows := []serviceReportCount{}
	if err = db.Raw(`WITH t AS (SELECT * FROM (@scope) x WHERE created_at>=@from AND created_at<@to), d AS (
 SELECT 'category' AS dim,category AS name,count(*) AS count FROM t WHERE category<>'' GROUP BY category
 UNION ALL SELECT 'type',ticket_type,count(*) FROM t GROUP BY ticket_type
 UNION ALL SELECT 'tag',tag,count(*) FROM t,jsonb_array_elements_text(t.tags) tag GROUP BY tag)
SELECT dim,name,count FROM (SELECT d.*,row_number() OVER (PARTITION BY dim ORDER BY count DESC,name) AS n FROM d) x
WHERE n<=10 ORDER BY dim,count DESC,name`, args).Scan(&topRows).Error; err != nil {
		return err
	}
	top := map[string][]serviceReportCount{"category": {}, "type": {}, "tag": {}}
	for _, row := range topRows {
		top[row.Dim] = append(top[row.Dim], row)
	}

	assignees := []struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}{}
	if err = db.Raw("SELECT id,username FROM accounts_user WHERE id IN (@choices) ORDER BY username", args).Scan(&assignees).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"assignees": assignees,
		"range":     fiber.Map{"from": args["from_day"], "to": args["to"].(time.Time).AddDate(0, 0, -1).Format(time.DateOnly), "group": args["group"]},
		"summary":   summary,
		"sla": fiber.Map{
			"response_percent": serviceReportPercent(summary.ResponseMet, summary.ResponseTotal), "response_breached": summary.ResponseTotal - summary.ResponseMet,
			"resolution_percent": serviceReportPercent(summary.ResolutionMet, summary.ResolutionTotal), "resolution_breached": summary.ResolutionTotal - summary.ResolutionMet,
		},
		"periods": periods,
		"time":    fiber.Map{"clients": clients, "technicians": technicians},
		"csat":    fiber.Map{"enabled": enabled, "average": average, "count": ratings, "distribution": distribution, "periods": csatPeriods},
		"top":     top,
	})
}

// serviceReportPercent rounds to one decimal; nil when nothing was measurable.
func serviceReportPercent(met, total int64) *float64 {
	if total == 0 {
		return nil
	}
	v := math.Round(float64(met)*1000/float64(total)) / 10
	return &v
}

const serviceReportExportLimit = 100000

func (s *Server) serviceReportExport(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	args, err := serviceReportArgs(db, c)
	if err != nil {
		return err
	}
	const ts = "COALESCE(to_char(%s AT TIME ZONE 'UTC','YYYY-MM-DD HH24:MI'),'')"
	at := func(column string) string { return strings.Replace(ts, "%s", column, 1) }
	met := func(done, due string) string {
		return "CASE WHEN " + due + " IS NULL THEN '' WHEN " + done + "<=" + due + " THEN 'ja' WHEN " + done + " IS NOT NULL OR " + due + "<COALESCE(t.closed_at,t.sla_paused_at,now()) THEN 'nein' WHEN t.closed_at IS NULL THEN 'offen' ELSE '' END"
	}
	const join = " JOIN clients_site s ON s.id=t.site_id JOIN clients_client k ON k.id=s.client_id"
	var header []string
	var query string
	switch c.Query("table") {
	case "tickets":
		header = []string{"Ticket", "Titel", "Kunde", "Standort", "Status", "Priorität", "Typ", "Kategorie", "Bearbeiter", "Erstellt (UTC)", "Erste Antwort (UTC)", "Geschlossen (UTC)"}
		query = `WITH t AS (@scope) SELECT t.id::text,t.title,k.name,s.name,t.status,t.priority,t.ticket_type,t.category,COALESCE(u.username,''),` +
			at("t.created_at") + "," + at("t.first_response_at") + "," + at("t.closed_at") + ` FROM t` + join +
			` LEFT JOIN accounts_user u ON u.id=t.assignee_id WHERE t.created_at>=@from AND t.created_at<@to ORDER BY t.id`
	case "sla":
		header = []string{"Ticket", "Titel", "Kunde", "Standort", "Erstellt (UTC)", "Antwort fällig (UTC)", "Erste Antwort (UTC)", "Antwort eingehalten", "Lösung fällig (UTC)", "Geschlossen (UTC)", "Lösung eingehalten"}
		query = `WITH t AS (@scope) SELECT t.id::text,t.title,k.name,s.name,` + at("t.created_at") + "," + at("t.response_due_at") + "," + at("t.first_response_at") + "," +
			met("t.first_response_at", "t.response_due_at") + "," + at("t.resolution_due_at") + "," + at("t.closed_at") + "," + met("t.closed_at", "t.resolution_due_at") +
			` FROM t` + join + ` WHERE (t.created_at>=@from AND t.created_at<@to OR t.closed_at>=@from AND t.closed_at<@to)
 AND (t.response_due_at IS NOT NULL OR t.resolution_due_at IS NOT NULL) ORDER BY t.id`
	case "time":
		header = []string{"Datum", "Ticket", "Titel", "Kunde", "Standort", "Techniker", "Minuten", "Quelle"}
		query = `WITH t AS (@scope), w AS (
 SELECT (created_at AT TIME ZONE 'UTC')::date AS day,record_id,author,minutes,'Kommentar' AS source FROM go_service_comment
 WHERE record_id IN (SELECT id FROM t) AND minutes>0 AND created_at>=@from AND created_at<@to
 UNION ALL
 SELECT work_date,record_id,author,minutes,'Zeitbuchung' FROM go_service_time_entry
 WHERE record_id IN (SELECT id FROM t) AND work_date>=@from_day ::date AND work_date<@to_day ::date)
SELECT w.day::text,t.id::text,t.title,k.name,s.name,w.author,w.minutes::text,w.source FROM w JOIN t ON t.id=w.record_id` + join + ` ORDER BY w.day,t.id`
	default:
		return fiber.NewError(400, "Tabelle muss time, tickets oder sla sein.")
	}
	rows, err := db.Raw(query+" LIMIT "+strconv.Itoa(serviceReportExportLimit+1), args).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var out bytes.Buffer
	out.WriteString("\ufeff") // Excel needs the BOM for UTF-8
	w := csv.NewWriter(&out)
	w.Comma = ';'
	w.UseCRLF = true
	_ = w.Write(header)
	cells := make([]string, len(header))
	dest := make([]any, len(cells))
	for i := range cells {
		dest[i] = &cells[i]
	}
	for count := 0; rows.Next(); count++ {
		if count == serviceReportExportLimit {
			return fiber.NewError(400, "Zu viele Zeilen für den Export. Bitte Zeitraum oder Filter eingrenzen.")
		}
		if err = rows.Scan(dest...); err != nil {
			return err
		}
		for i := range cells {
			cells[i] = serviceCSVCell(cells[i])
		}
		_ = w.Write(cells)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	w.Flush()
	if err = w.Error(); err != nil {
		return err
	}
	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", `attachment; filename="tickets-`+c.Query("table")+`-`+args["from_day"].(string)+`.csv"`)
	return c.Send(out.Bytes())
}

// serviceCSVCell stops spreadsheets from evaluating ticket text as a formula.
func serviceCSVCell(cell string) string {
	trimmed := strings.TrimLeftFunc(cell, func(r rune) bool { return r <= 0x20 || unicode.IsSpace(r) })
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) || strings.HasPrefix(cell, "\t") || strings.HasPrefix(cell, "\r") {
		return "'" + cell
	}
	return cell
}
