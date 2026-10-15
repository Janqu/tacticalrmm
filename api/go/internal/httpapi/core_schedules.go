package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// core.Schedule (BaseAuditModel) behind core.views.GetAddSchedule and
// UpdateDeleteSchedule. Responses use ScheduleSerializer, audits the
// unfiltered ScheduleAuditSerializer.

const scheduleTable = "core_schedule"

var scheduleArrays = []string{"run_time_weekdays", "monthly_months_of_year", "monthly_days_of_month", "monthly_weeks_of_month"}

var scheduleColumns = append([]string{"name", "run_time", "schedule_type", "monthly_type"}, scheduleArrays...)

var scheduleParsers = map[string]parser{
	"name": charSpec(255, false, false), "run_time": timeSpec,
	"run_time_weekdays":      intListSpec(7, 32767),
	"monthly_months_of_year": intListSpec(12, 32767),
	"monthly_days_of_month":  intListSpec(32, 2147483647),
	"monthly_weeks_of_month": intListSpec(6, 32767),
	"schedule_type":          choiceSpec("daily", "weekly", "monthly"),
	"monthly_type":           choiceSpec("weeks", "days"),
	"created_by":             charSpec(255, true, true), "modified_by": charSpec(255, true, true),
}

func (s *Server) registerCoreSchedules(app *fiber.App) {
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/core/schedules/", s.authenticate, requireRead("can_view_schedules", "can_manage_schedules"), s.listSchedules)
	app.Post("/core/schedules/", s.authenticate, require("can_manage_schedules"), s.createSchedule)
	app.Put("/core/schedules/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_schedules"), s.updateSchedule)
	app.Delete("/core/schedules/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_schedules"), s.deleteSchedule)
}

const invalidTime = "Time has wrong format. Use one of these formats instead: hh:mm[:ss[.uuuuuu]]."

// django.utils.dateparse.time_re; Python's $ also matches before a final newline.
var djangoTimeRE = regexp.MustCompile(`^(\d{1,2}):(\d{1,2})(?::(\d{1,2})(?:[.,](\d{1,6})\d{0,6})?)?\n?$`)
var isoBasicTimeRE = regexp.MustCompile(`^(\d{2})(?:(\d{2})(\d{2})?)?$`)

// timeSpec is DRF TimeField over Django's parse_time.
// ponytail: time.fromisoformat's timezone-suffixed and fractional basic forms are
// rejected instead of accepted-and-stripped; add them if a client ever sends them.
func timeSpec(raw json.RawMessage) (any, any) {
	if jsonType(raw) == "NoneType" {
		return nil, []string{"This field may not be null."}
	}
	var text string
	if jsonType(raw) != "str" || json.Unmarshal(raw, &text) != nil {
		return nil, []string{invalidTime}
	}
	parts := djangoTimeRE.FindStringSubmatch(text)
	if parts == nil {
		if basic := isoBasicTimeRE.FindStringSubmatch(text); basic != nil {
			parts = []string{text, basic[1], basic[2], basic[3], ""}
			if parts[2] == "" {
				parts[2] = "0"
			}
		}
	}
	if parts == nil {
		return nil, []string{invalidTime}
	}
	field := func(text string) int { n, _ := strconv.Atoi(text); return n }
	hour, minute, second := field(parts[1]), field(parts[2]), field(parts[3])
	if hour > 23 || minute > 59 || second > 59 {
		return nil, []string{invalidTime}
	}
	value := fmt.Sprintf("%02d:%02d:%02d", hour, minute, second)
	if micro := parts[4]; micro != "" && strings.Trim(micro, "0") != "" {
		value += "." + micro + strings.Repeat("0", 6-len(micro))
	}
	return value, nil
}

// intListSpec is DRF ListField(IntegerField(0..max), allow_null) plus
// ArrayField(size)'s ArrayMaxLengthValidator.
func intListSpec(size int, max int64) parser {
	return func(raw json.RawMessage) (any, any) {
		kind := jsonType(raw)
		if kind == "NoneType" {
			return nil, nil
		}
		var items []json.RawMessage
		if kind != "list" || json.Unmarshal(raw, &items) != nil {
			return nil, []string{fmt.Sprintf("Expected a list of items but got type \"%s\".", kind)}
		}
		values, problems := make([]any, 0, len(items)), map[string][]string{}
		for i, item := range items {
			n, messages := positiveIntegerField(item)
			if len(messages) == 1 && strings.HasPrefix(messages[0], "Ensure this value is less than") || len(messages) == 0 && n > max {
				messages = []string{fmt.Sprintf("Ensure this value is less than or equal to %d.", max)}
			}
			if len(messages) > 0 {
				problems[strconv.Itoa(i)] = messages
			}
			values = append(values, n)
		}
		if len(problems) > 0 {
			return nil, problems
		}
		if len(values) > size {
			return nil, []string{fmt.Sprintf("List contains %d items, it should contain no more than %d.", len(values), size)}
		}
		return values, nil
	}
}

// readSchedule returns ScheduleAuditSerializer data (DRF time formatting).
func readSchedule(tx *gorm.DB, id int64, lock bool) (map[string]any, error) {
	row, err := readRow(tx, scheduleTable, id, lock)
	if err != nil {
		return nil, lookupError(err, "Schedule")
	}
	normalizeScheduleTime(row)
	return row, nil
}

// PostgreSQL trims fractional zeros ("10:00:00.5"); time.isoformat() keeps six digits.
func normalizeScheduleTime(row map[string]any) {
	if text, ok := row["run_time"].(string); ok {
		if dot := strings.IndexByte(text, '.'); dot >= 0 {
			row["run_time"] = text + strings.Repeat("0", 6-(len(text)-dot-1))
		}
	}
}

// scheduleView is ScheduleSerializer.to_representation.
func scheduleView(audit map[string]any) map[string]any {
	row := make(map[string]any, len(audit))
	for key, value := range audit {
		row[key] = value
	}
	clear := func(fields ...string) {
		for _, field := range fields {
			row[field] = []any{}
		}
	}
	switch row["schedule_type"] {
	case "daily":
		clear(scheduleArrays...)
	case "weekly":
		clear(scheduleArrays[1:]...)
	case "monthly":
		switch row["monthly_type"] {
		case "days":
			clear("monthly_weeks_of_month", "run_time_weekdays")
		case "weeks":
			clear("monthly_days_of_month")
		}
	}
	return row
}

func (s *Server) listSchedules(c fiber.Ctx) error {
	rows, err := listRows(s.DB.WithContext(c.Context()), scheduleTable)
	if err != nil {
		return err
	}
	for i, row := range rows {
		normalizeScheduleTime(row)
		rows[i] = scheduleView(row)
	}
	return c.JSON(rows)
}

func scheduleColumnValues(values map[string]any) (map[string]any, error) {
	columns := map[string]any{}
	for _, column := range scheduleColumns {
		value, ok := values[column]
		if !ok {
			continue
		}
		if list, isList := value.([]any); isList {
			encoded, err := json.Marshal(list)
			if err != nil {
				return nil, err
			}
			value = gorm.Expr("ARRAY(SELECT jsonb_array_elements_text(?::jsonb))::integer[]", string(encoded))
		}
		columns[column] = value
	}
	return columns, nil
}

func (s *Server) createSchedule(c fiber.Ctx) error {
	var created map[string]any
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		values, err := parseFields(input, scheduleParsers)
		if err != nil {
			return err
		}
		if _, ok := values["run_time"]; !ok {
			// The partial serializer lets Django reach the NOT NULL column (500,
			// orphaned audit row); reject it up front instead.
			return validationError{"run_time": {"This field is required."}}
		}
		instance := map[string]any{"id": nil, "created_time": nil, "modified_time": nil, "created_by": nil, "modified_by": nil,
			"name": "", "schedule_type": "weekly", "monthly_type": "days"}
		for _, field := range scheduleArrays {
			instance[field] = []any{}
		}
		for key, value := range values {
			instance[key] = value
		}
		name, _ := instance["name"].(string)
		if err := coreAudit(tx, c, "GetAddSchedule", "add", "schedule", name, nil, nil, instance, nil); err != nil {
			return err
		}
		actor, now := principal(c).User.Username, time.Now().UTC()
		columns, err := scheduleColumnValues(instance)
		if err != nil {
			return err
		}
		if text, _ := instance["created_by"].(string); text == "" {
			columns["created_by"] = actor
		} else {
			columns["created_by"] = text
		}
		columns["modified_by"], columns["created_time"], columns["modified_time"] = actor, now, now
		names, marks, args := []string{}, []string{}, []any{}
		for column, value := range columns {
			names, marks, args = append(names, `"`+column+`"`), append(marks, "?"), append(args, value)
		}
		var id int64
		if err := tx.Raw("INSERT INTO "+scheduleTable+" ("+strings.Join(names, ",")+") VALUES ("+strings.Join(marks, ",")+") RETURNING id", args...).Scan(&id).Error; err != nil {
			return err
		}
		created, err = readSchedule(tx, id, false)
		return err
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(scheduleView(created))
}

func (s *Server) updateSchedule(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var updated map[string]any
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readSchedule(tx, id, true)
		if err != nil {
			return err
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		values, err := parseFields(input, scheduleParsers)
		if err != nil {
			return err
		}
		after := map[string]any{}
		for key, value := range before {
			after[key] = value
		}
		for key, value := range values {
			after[key] = value
		}
		if !sameJSON(before, after) {
			name, _ := after["name"].(string)
			if err := coreAudit(tx, c, "UpdateDeleteSchedule", "modify", "schedule", name, &id, before, after, nil); err != nil {
				return err
			}
		}
		columns, err := scheduleColumnValues(values)
		if err != nil {
			return err
		}
		actor := principal(c).User.Username
		createdBy := after["created_by"]
		if text, _ := createdBy.(string); text == "" {
			createdBy = actor
		}
		columns["created_by"], columns["modified_by"], columns["modified_time"] = createdBy, actor, time.Now().UTC()
		if err := tx.Table(scheduleTable).Where("id = ?", id).Updates(columns).Error; err != nil {
			return err
		}
		updated, err = readSchedule(tx, id, false)
		return err
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(scheduleView(updated))
}

func (s *Server) deleteSchedule(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readSchedule(tx, id, true)
		if err != nil {
			return err
		}
		// Referencing FKs (reporting schedules, DO_NOTHING) are deferred, so a
		// violation surfaces at COMMIT and also rolls back the audit row.
		if err := tx.Exec("DELETE FROM "+scheduleTable+" WHERE id = ?", id).Error; err != nil {
			return err
		}
		name, _ := before["name"].(string)
		before["id"] = nil
		return coreAudit(tx, c, "UpdateDeleteSchedule", "delete", "schedule", name, &id, before, nil, nil)
	})
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) && pgError.Code == "23503" {
		return c.Status(400).JSON("This schedule is currently in use.")
	}
	if err != nil {
		return err
	}
	return c.JSON(id)
}
