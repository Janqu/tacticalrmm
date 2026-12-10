package httpapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/jobs"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const reportDeliveryTable = "qdt_reports_reportdelivery"

type reportDeliveryRow struct {
	ID, OwnerID                                               int64
	Name, Frequency, RunTime, Timezone, LastStatus, LastError string
	Configuration, Recipients, SiteIDs                        json.RawMessage
	// RunTimes ("HH:MM", empty = RunTime only) and Weekdays (0 = Monday,
	// empty = every day) come from migration 125.
	RunTimes, Weekdays        json.RawMessage
	Enabled, AttachHTML       bool
	Weekday, MonthDay         int
	NextRunAt                 time.Time
	LastAttemptAt, LastSentAt *time.Time
}

func (s *Server) registerReportDeliveries(app *fiber.App) {
	const path = "/qdt_reports/deliveries/"
	const detail = path + ":pk<regex(^[0-9]+$)>/"
	app.Post(path+"preview/", s.authenticate, requireReportWrite, s.previewReportDelivery)
	app.Post(detail+"test/", s.authenticate, requireReportWrite, s.testReportDelivery)
	for _, route := range []string{path, detail} {
		app.Add([]string{fiber.MethodGet, fiber.MethodHead}, route, s.authenticate, requireReportRead, s.readReportDeliveries)
	}
	app.Post(path, s.authenticate, requireReportWrite, s.saveReportDelivery)
	app.Add([]string{fiber.MethodPut, fiber.MethodPatch}, detail, s.authenticate, requireReportWrite, s.saveReportDelivery)
	app.Delete(detail, s.authenticate, requireReportWrite, s.deleteReportDelivery)
}

// runTimes returns the send times as "HH:MM"; rows from before migration 125
// only have run_time.
func (row reportDeliveryRow) runTimes() []string {
	var times []string
	if json.Unmarshal(row.RunTimes, &times) == nil && len(times) > 0 {
		return times
	}
	if len(row.RunTime) >= 5 {
		return []string{row.RunTime[:5]}
	}
	return []string{}
}

func (row reportDeliveryRow) weekdays() []int {
	days := []int{}
	if json.Unmarshal(row.Weekdays, &days) != nil || days == nil {
		return []int{}
	}
	return days
}

func (row reportDeliveryRow) schedule() jobs.ReportSchedule {
	return jobs.ReportSchedule{Frequency: row.Frequency, RunTime: row.RunTime, Timezone: row.Timezone, Weekday: row.Weekday, MonthDay: row.MonthDay, RunTimes: row.runTimes(), Weekdays: row.weekdays()}
}

const runTimeFormat = "Time has wrong format. Use one of these formats instead: hh:mm[:ss[.uuuuuu]]."

// parseRunTime accepts hh:mm or hh:mm:00 and returns "HH:MM".
func parseRunTime(raw json.RawMessage) (string, string) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", runTimeFormat
	}
	clock, err := time.Parse("15:04:05", value)
	if err != nil {
		clock, err = time.Parse("15:04", value)
	}
	if err != nil {
		return "", runTimeFormat
	}
	if clock.Second() != 0 || clock.Nanosecond() != 0 {
		return "", "Use hour and minute only."
	}
	return clock.Format("15:04"), ""
}

const weekdaysFormat = "Expected a list of weekdays 0 (Monday) to 6 (Sunday)."

// applyDeliverySchedule reads run_times (or the older single run_time),
// weekdays and attach_html. run_times wins when both are sent.
func applyDeliverySchedule(input map[string]json.RawMessage, row *reportDeliveryRow, problems validationError) {
	var times []string
	if raw, ok := input["run_times"]; ok {
		var items []json.RawMessage
		if jsonType(raw) != "list" || json.Unmarshal(raw, &items) != nil {
			problems["run_times"] = []string{"Expected a list of items."}
		} else if len(items) == 0 || len(items) > 6 {
			problems["run_times"] = []string{"Use 1 to 6 times."}
		} else {
			for _, item := range items {
				value, msg := parseRunTime(item)
				if msg == "" && slices.Contains(times, value) {
					msg = "Times must be unique."
				}
				if msg != "" {
					problems["run_times"] = []string{msg}
					times = nil
					break
				}
				times = append(times, value)
			}
			slices.Sort(times)
		}
	} else if raw, ok := input["run_time"]; ok {
		value, msg := parseRunTime(raw)
		if msg != "" {
			problems["run_time"] = []string{msg}
		} else {
			times = []string{value}
		}
	}
	if len(times) > 0 {
		row.RunTime = times[0] + ":00"
		row.RunTimes, _ = json.Marshal(times)
	}
	if raw, ok := input["weekdays"]; ok {
		var days []int
		unique := []int{}
		if jsonType(raw) != "list" || json.Unmarshal(raw, &days) != nil {
			problems["weekdays"] = []string{weekdaysFormat}
		}
		for _, day := range days {
			if day < 0 || day > 6 {
				problems["weekdays"] = []string{weekdaysFormat}
			} else if !slices.Contains(unique, day) {
				unique = append(unique, day)
			}
		}
		slices.Sort(unique)
		row.Weekdays, _ = json.Marshal(unique)
	}
	if raw, ok := input["attach_html"]; ok {
		value, msgs := booleanField(raw)
		if len(msgs) > 0 {
			problems["attach_html"] = msgs
		} else {
			row.AttachHTML = value
		}
	}
}

func reportDeliveryResponse(tx *gorm.DB, row reportDeliveryRow) (fiber.Map, error) {
	configuration, err := reportConfigurationOptions(row.Configuration)
	if err != nil {
		return nil, err
	}
	channels := []int64{}
	if err := tx.Table("qdt_reports_reportdelivery_matrix_channels").Where("reportdelivery_id=?", row.ID).Order("matrixchannel_id").Pluck("matrixchannel_id", &channels).Error; err != nil {
		return nil, err
	}
	return fiber.Map{"id": row.ID, "name": row.Name, "configuration": configuration, "recipients": row.Recipients, "matrix_channels": channels,
		"enabled": row.Enabled, "frequency": row.Frequency, "run_time": row.RunTime, "run_times": row.runTimes(), "weekdays": row.weekdays(), "attach_html": row.AttachHTML, "timezone": row.Timezone, "weekday": row.Weekday, "month_day": row.MonthDay,
		"next_run_at": datetime(&row.NextRunAt), "last_attempt_at": datetime(row.LastAttemptAt), "last_sent_at": datetime(row.LastSentAt), "last_status": row.LastStatus, "last_error": row.LastError}, nil
}

func (s *Server) readReportDeliveries(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	query := db.Table(reportDeliveryTable).Where("owner_id=?", principal(c).User.ID)
	if c.Params("pk") != "" {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		var row reportDeliveryRow
		if err := query.Where("id=?", id).Take(&row).Error; err != nil {
			return lookupError(err, "ReportDelivery")
		}
		out, err := reportDeliveryResponse(db, row)
		if err != nil {
			return err
		}
		return c.JSON(out)
	}
	rows := []reportDeliveryRow{}
	if err := query.Order("name,id").Find(&rows).Error; err != nil {
		return err
	}
	out := make([]fiber.Map, 0, len(rows))
	for _, row := range rows {
		item, err := reportDeliveryResponse(db, row)
		if err != nil {
			return err
		}
		out = append(out, item)
	}
	return c.JSON(out)
}

func (s *Server) saveReportDelivery(c fiber.Ctx) error {
	create := c.Method() == fiber.MethodPost
	var id int64
	var err error
	if !create {
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var out fiber.Map
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		row := reportDeliveryRow{OwnerID: principal(c).User.ID, Enabled: true, Timezone: "Europe/Berlin", MonthDay: 1}
		if !create {
			if err := tx.Table(reportDeliveryTable).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_id=?", id, row.OwnerID).Take(&row).Error; err != nil {
				return lookupError(err, "ReportDelivery")
			}
		}
		if create || c.Method() == fiber.MethodPut {
			row.Weekday, row.MonthDay, row.Weekdays, row.AttachHTML = 0, 1, json.RawMessage("[]"), false
			missing := validationError{}
			for _, field := range []string{"name", "configuration", "recipients", "frequency", "run_time"} {
				if _, ok := input[field]; !ok && (field != "run_time" || input["run_times"] == nil) {
					missing[field] = []string{"This field is required."}
				}
			}
			if len(missing) > 0 {
				return missing
			}
		}
		problems := validationError{}
		for _, field := range []struct {
			name   string
			target *string
			max    int
		}{{"name", &row.Name, 120}, {"timezone", &row.Timezone, 64}} {
			if raw, ok := input[field.name]; ok {
				value, msgs := charField(raw, field.max, false, false)
				if len(msgs) > 0 {
					problems[field.name] = msgs
				} else {
					*field.target = *value
				}
			}
		}
		if strings.ContainsAny(row.Name, "\r\n") {
			problems["name"] = []string{"Name must be a single line."}
		}
		if row.Timezone == "Local" || row.Timezone == "" {
			problems["timezone"] = []string{"Unknown IANA timezone."}
		} else if _, err := time.LoadLocation(row.Timezone); err != nil {
			problems["timezone"] = []string{"Unknown IANA timezone."}
		}
		if raw, ok := input["enabled"]; ok {
			value, msgs := booleanField(raw)
			if len(msgs) > 0 {
				problems["enabled"] = msgs
			} else {
				row.Enabled = value
			}
		}
		if raw, ok := input["frequency"]; ok {
			value, msgs := choiceField(raw, "daily", "weekly", "monthly")
			if len(msgs) > 0 {
				problems["frequency"] = msgs
			} else {
				row.Frequency = value
			}
		}
		for _, field := range []struct {
			name     string
			target   *int
			min, max int
		}{{"weekday", &row.Weekday, 0, 6}, {"month_day", &row.MonthDay, 1, 31}} {
			if raw, ok := input[field.name]; ok {
				value, msgs := positiveIntegerField(raw)
				if len(msgs) == 0 && value < int64(field.min) {
					msgs = []string{fmt.Sprintf("Ensure this value is greater than or equal to %d.", field.min)}
				}
				if len(msgs) == 0 && value > int64(field.max) {
					msgs = []string{fmt.Sprintf("Ensure this value is less than or equal to %d.", field.max)}
				}
				if len(msgs) > 0 {
					problems[field.name] = msgs
				} else {
					*field.target = int(value)
				}
			}
		}
		applyDeliverySchedule(input, &row, problems)
		if len(problems) > 0 {
			return problems
		}
		if raw, ok := input["recipients"]; ok {
			var items []json.RawMessage
			if jsonType(raw) != "list" || json.Unmarshal(raw, &items) != nil {
				return validationError{"recipients": {"Expected a list of items."}}
			}
			if len(items) == 0 {
				return validationError{"recipients": {"This list may not be empty."}}
			}
			if len(items) > 20 {
				return validationError{"recipients": {"Ensure this field has no more than 20 elements."}}
			}
			values, problem := listSpec(true)(raw)
			if problem != nil {
				return nestedValidation{"recipients": problem}
			}
			row.Recipients, err = json.Marshal(values)
			if err != nil {
				return err
			}
		}
		channels, msgs, err := roleRelation(tx, input, "matrix_channels", "alerts_matrixchannel")
		if err != nil {
			return err
		}
		if len(msgs) > 0 {
			return validationError{"matrix_channels": msgs}
		}
		configRaw, ok := input["configuration"]
		if !ok {
			configRaw = row.Configuration
		}
		config, err := validateReportConfiguration(configRaw)
		if err != nil {
			return err
		}
		clientID, ok := config["client_id"].(int64)
		if !ok {
			return validationError{"configuration": {"A client is required."}}
		}
		// Reuse the same current-role/site selection as interactive reports.
		report, err := buildHealthSnapshot(tx, c, clientID, fiber.Map(config))
		if err != nil {
			return err
		}
		sites, ok := report["site_scope"].([]reportSiteOption)
		if !ok {
			return fmt.Errorf("invalid report site scope")
		}
		siteIDs := make([]int64, 0, len(sites))
		for _, site := range sites {
			siteIDs = append(siteIDs, site.ID)
		}
		row.NextRunAt, err = jobs.NextReportOccurrence(row.schedule(), time.Now().UTC())
		if err != nil {
			return err
		}
		row.Configuration, err = json.Marshal(config)
		if err != nil {
			return err
		}
		scope, err := json.Marshal(siteIDs)
		if err != nil {
			return err
		}
		values := map[string]any{"name": row.Name, "configuration": gorm.Expr("?::jsonb", string(row.Configuration)), "recipients": gorm.Expr("?::jsonb", string(row.Recipients)), "site_ids": gorm.Expr("?::jsonb", string(scope)),
			"enabled": row.Enabled, "frequency": row.Frequency, "run_time": row.RunTime, "timezone": row.Timezone, "weekday": row.Weekday, "month_day": row.MonthDay, "next_run_at": row.NextRunAt,
			"run_times": gorm.Expr("?::jsonb", deliveryJSON(row.runTimes())), "weekdays": gorm.Expr("?::jsonb", deliveryJSON(row.weekdays())), "attach_html": row.AttachHTML}
		if create {
			values["owner_id"], values["last_status"], values["last_error"] = row.OwnerID, "", ""
			if err := tx.Table(reportDeliveryTable).Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
				return err
			}
			row.ID = int64(checkResultInt(values["id"]))
		} else if err := tx.Table(reportDeliveryTable).Where("id=?", row.ID).Updates(values).Error; err != nil {
			return err
		}
		if _, present := input["matrix_channels"]; present {
			if err := tx.Exec("DELETE FROM qdt_reports_reportdelivery_matrix_channels WHERE reportdelivery_id=?", row.ID).Error; err != nil {
				return err
			}
			for _, channel := range channels {
				if err := tx.Exec("INSERT INTO qdt_reports_reportdelivery_matrix_channels(reportdelivery_id,matrixchannel_id) VALUES(?,?)", row.ID, channel).Error; err != nil {
					return err
				}
			}
		}
		out, err = reportDeliveryResponse(tx, row)
		return err
	})
	if err != nil {
		return coreError(c, err)
	}
	if create {
		c.Status(201)
	}
	return c.JSON(out)
}

func (s *Server) deleteReportDelivery(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var row reportDeliveryRow
		if err := tx.Table(reportDeliveryTable).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_id=?", id, principal(c).User.ID).Take(&row).Error; err != nil {
			return lookupError(err, "ReportDelivery")
		}
		if err := tx.Exec("DELETE FROM qdt_reports_reportdelivery_matrix_channels WHERE reportdelivery_id=?", id).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM qdt_reports_reportdelivery WHERE id=?", id).Error
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func deliveryJSON(value any) string {
	out, _ := json.Marshal(value)
	return string(out)
}
