package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ponytail: every occurrence runs at 06:00 in the core default timezone; add a column if another hour is needed.
const serviceRecurrenceHour = 6

// serviceRecurrence creates a ticket on a calendar schedule. MonthDay 0 = last day of the month;
// Weekday 0 = Monday. MonthInterval only applies to monthly schedules.
type serviceRecurrence struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	Enabled       bool       `json:"enabled"`
	SiteID        int64      `json:"site_id"`
	AgentID       *int64     `json:"agent_id"`
	Title         string     `json:"title"`
	Body          string     `json:"body"`
	Priority      string     `json:"priority"`
	TicketType    string     `json:"ticket_type"`
	Team          string     `json:"team"`
	AssigneeID    *int64     `json:"assignee_id"`
	Tags          []string   `json:"tags" gorm:"serializer:json"`
	DueDays       *int       `json:"due_days"`
	Frequency     string     `json:"frequency"`
	MonthInterval int        `json:"month_interval"`
	Weekday       int        `json:"weekday"`
	MonthDay      int        `json:"month_day"`
	StartDate     time.Time  `json:"start_date"`
	SkipIfOpen    bool       `json:"skip_if_open"`
	NextRunAt     time.Time  `json:"next_run_at"`
	LastRunAt     *time.Time `json:"last_run_at"`
	LastRecordID  *int64     `json:"last_record_id"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (serviceRecurrence) TableName() string { return "go_service_recurrence" }

func (s *Server) registerServiceRecurrences(app *fiber.App) {
	pk := ":pk<regex(^[0-9]+$)>/"
	base := "/service_desk/recurrences/"
	app.Get(base, s.authenticate, serviceDeskAdminPermission, s.serviceRecurrences)
	app.Post(base, s.authenticate, serviceDeskAdminPermission, s.serviceRecurrenceSave)
	app.Post(base+"preview/", s.authenticate, serviceDeskAdminPermission, s.serviceRecurrencePreview)
	app.Put(base+pk, s.authenticate, serviceDeskAdminPermission, s.serviceRecurrenceSave)
	app.Delete(base+pk, s.authenticate, serviceDeskAdminPermission, s.serviceRecurrenceDelete)
	app.Post(base+pk+"run/", s.authenticate, serviceDeskAdminPermission, s.serviceRecurrenceRun)
}

func serviceRecurrenceZone(db *gorm.DB) *time.Location {
	var name string
	db.Raw("SELECT default_time_zone FROM core_coresettings ORDER BY id LIMIT 1").Scan(&name)
	if zone, err := time.LoadLocation(name); err == nil && name != "Local" {
		return zone
	}
	return time.UTC
}

// next returns the first occurrence strictly after after. Dates are counted on the wall calendar,
// so month lengths and DST changes never shift the local run time.
func (r serviceRecurrence) next(after time.Time, zone *time.Location) time.Time {
	at := func(d time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), serviceRecurrenceHour, 0, 0, 0, zone)
	}
	start := time.Date(r.StartDate.Year(), r.StartDate.Month(), r.StartDate.Day(), 0, 0, 0, 0, time.UTC)
	local := after.In(zone)
	if r.Frequency == "monthly" {
		n := max(r.MonthInterval, 1)
		k := max(0, ((local.Year()-start.Year())*12+int(local.Month())-int(start.Month()))/n-1)
		for ; ; k++ {
			first := time.Date(start.Year(), start.Month()+time.Month(k*n), 1, 0, 0, 0, 0, time.UTC)
			day := r.MonthDay
			if day == 0 {
				day = first.AddDate(0, 1, -1).Day()
			}
			if d := first.AddDate(0, 0, day-1); !d.Before(start) && at(d).After(after) {
				return at(d).UTC()
			}
		}
	}
	d := start
	if today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC); today.After(d) {
		d = today
	}
	for ; ; d = d.AddDate(0, 0, 1) {
		if (r.Frequency != "weekly" || (int(d.Weekday())+6)%7 == r.Weekday) && at(d).After(after) {
			return at(d).UTC()
		}
	}
}

func (r *serviceRecurrence) validSchedule() error {
	if r.Frequency != "monthly" || r.MonthInterval == 0 {
		r.MonthInterval = 1
	}
	if (r.Frequency != "daily" && r.Frequency != "weekly" && r.Frequency != "monthly") || r.MonthInterval < 1 || r.MonthInterval > 24 ||
		r.Weekday < 0 || r.Weekday > 6 || r.MonthDay < 0 || r.MonthDay > 28 || r.StartDate.Year() < 2000 || r.StartDate.Year() > 2100 {
		return fiber.NewError(400, "Zeitplan prüfen: Rhythmus, Wochentag, Monatstag (1–28 oder letzter Tag), Intervall (1–24) und Startdatum.")
	}
	r.StartDate = time.Date(r.StartDate.Year(), r.StartDate.Month(), r.StartDate.Day(), 0, 0, 0, 0, time.UTC)
	return nil
}

// validate checks the template with the manual ticket rules and the site, device and assignee.
func (r *serviceRecurrence) validate(tx *gorm.DB, c fiber.Ctx) error {
	r.Name = strings.TrimSpace(r.Name)
	if n := utf8.RuneCountInString(r.Name); n < 1 || n > 120 || strings.ContainsFunc(r.Name, unicode.IsControl) {
		return fiber.NewError(400, "Name benötigt 1–120 Zeichen.")
	}
	if err := r.validSchedule(); err != nil {
		return err
	}
	if r.DueDays != nil && (*r.DueDays < 0 || *r.DueDays > 365) {
		return fiber.NewError(400, "Fälligkeit: 0–365 Tage nach Erstellung.")
	}
	rec := serviceRecord{Kind: "tickets", SiteID: r.SiteID, AgentID: r.AgentID, Title: r.Title, Body: r.Body, Status: "open", Priority: r.Priority, TicketType: r.TicketType, Team: r.Team, AssigneeID: r.AssigneeID}
	rec.Tags, _ = json.Marshal(r.Tags)
	if err := validateServiceRecord(&rec); err != nil {
		return err
	}
	r.Title, r.Team, r.TicketType, r.Tags = rec.Title, rec.Team, rec.TicketType, nil
	_ = json.Unmarshal(rec.Tags, &r.Tags)
	var count int64
	if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", r.SiteID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return fiber.NewError(404, "Standort nicht gefunden.")
	}
	if r.AgentID != nil {
		if err := tx.Table("agents_agent").Where("id=? AND site_id=?", *r.AgentID, r.SiteID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fiber.NewError(400, "Das Gerät muss zum ausgewählten Standort gehören.")
		}
	}
	if r.AssigneeID != nil {
		if _, err := serviceAssignable(tx, *r.AssigneeID, r.SiteID); err != nil {
			return err
		}
	}
	return nil
}

var serviceMonthNames = [...]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"}

func serviceRecurrenceText(text, client string, period time.Time) string {
	return strings.NewReplacer("{monat}", serviceMonthNames[period.Month()-1], "{jahr}", strconv.Itoa(period.Year()),
		"{datum}", period.Format("02.01.2006"), "{kunde}", client).Replace(text)
}

// serviceRecurrenceTicket mirrors the RMM ticket path: insert (SLA triggers fire), auto-assign, audit.
// period is the local occurrence the placeholders describe. An assignee who lost access is dropped
// and the assignment rules decide instead.
func serviceRecurrenceTicket(tx *gorm.DB, r serviceRecurrence, period, now time.Time) (int64, error) {
	var site struct {
		ClientID   int64
		ClientName string
	}
	if err := tx.Table("clients_site s").Joins("JOIN clients_client c ON c.id=s.client_id").Select("s.client_id,c.name AS client_name").Where("s.id=?", r.SiteID).Take(&site).Error; err != nil {
		return 0, err
	}
	client := strings.Join(strings.FieldsFunc(site.ClientName, unicode.IsControl), " ")
	title := strings.TrimSpace(serviceRMMText(serviceRecurrenceText(r.Title, client, period), 200))
	body := serviceRMMText(serviceRecurrenceText(r.Body, client, period), 100000)
	var agentID, assigneeID *int64
	if r.AgentID != nil {
		var n int64
		if err := tx.Table("agents_agent").Where("id=? AND site_id=?", *r.AgentID, r.SiteID).Count(&n).Error; err != nil {
			return 0, err
		}
		if n == 1 {
			agentID = r.AgentID
		}
	}
	if r.AssigneeID != nil {
		if _, err := serviceAssignable(tx, *r.AssigneeID, r.SiteID); err == nil {
			assigneeID = r.AssigneeID
		} else if !serviceUnavailable(err) {
			return 0, err
		}
	}
	var due *time.Time
	if r.DueDays != nil {
		d := now.AddDate(0, 0, *r.DueDays)
		due = &d
	}
	tags, _ := json.Marshal(append([]string{}, r.Tags...))
	record := map[string]any{"kind": "tickets", "site_id": r.SiteID, "agent_id": agentID, "title": title, "body": body, "body_text": body, "body_format": "markdown", "status": "open", "priority": r.Priority, "ticket_type": r.TicketType, "team": r.Team, "assignee_id": assigneeID, "tags": gorm.Expr("?::jsonb", string(tags)), "due_at": due, "version": 1, "author": "system:recurring", "portal_client_id": site.ClientID, "portal_visible": false, "created_at": now, "updated_at": now}
	if err := tx.Table("go_service_record").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(record).Error; err != nil {
		return 0, err
	}
	id := int64(checkResultInt(record["id"]))
	if err := serviceAutoAssign(tx, id, "recurring"); err != nil {
		return 0, err
	}
	return id, audit.Write(tx, audit.Entry{Username: "system:recurring", ObjectType: "service_desk", Action: "add", Message: "Recurring ticket created", AfterValue: map[string]any{"id": id, "recurrence_id": r.ID, "period": period.Format("2006-01-02")}})
}

// RunServiceRecurrences creates the due tickets. Each row is claimed with SKIP LOCKED and its
// next_run_at advanced in the ticket's transaction, so concurrent workers never duplicate a run.
// After downtime only the latest missed occurrence gets a ticket.
func (s *Server) RunServiceRecurrences(ctx context.Context, now time.Time) error {
	db := s.DB.WithContext(ctx)
	var ids []int64
	if err := db.Model(&serviceRecurrence{}).Where("enabled AND next_run_at<=?", now).Order("next_run_at,id").Limit(100).Pluck("id", &ids).Error; err != nil {
		return err
	}
	zone := serviceRecurrenceZone(db)
	errs := []error{}
	for _, id := range ids {
		errs = append(errs, db.Transaction(func(tx *gorm.DB) error {
			var r serviceRecurrence
			found := tx.Where("id=? AND enabled AND next_run_at<=?", id, now).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Limit(1).Find(&r)
			if found.Error != nil || found.RowsAffected == 0 {
				return found.Error
			}
			period, next := r.NextRunAt, r.next(r.NextRunAt, zone)
			for !next.After(now) {
				period, next = next, r.next(next, zone)
			}
			updates := map[string]any{"next_run_at": next, "last_run_at": now}
			var open int64
			if r.SkipIfOpen && r.LastRecordID != nil {
				if err := tx.Table("go_service_record").Where("id=? AND status<>'closed' AND merged_into_id IS NULL", *r.LastRecordID).Count(&open).Error; err != nil {
					return err
				}
			}
			if open == 0 {
				record, err := serviceRecurrenceTicket(tx, r, period.In(zone), now)
				if err != nil {
					return err
				}
				updates["last_record_id"] = record
			}
			return tx.Model(&serviceRecurrence{}).Where("id=?", r.ID).Updates(updates).Error
		}))
	}
	return errors.Join(errs...)
}

func (s *Server) serviceRecurrences(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	rows := []serviceRecurrence{}
	if err := db.Order("lower(name),id").Limit(1000).Find(&rows).Error; err != nil {
		return err
	}
	sites := []struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		ClientName string `json:"client_name"`
	}{}
	if err := clientSiteScope(db.Table("clients_site x"), c, false, false).Joins("JOIN clients_client cc ON cc.id=x.client_id").Select("x.id,x.name,cc.name AS client_name").Order("cc.name,x.name,x.id").Find(&sites).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "sites": sites, "timezone": serviceRecurrenceZone(db).String()})
}

func (s *Server) serviceRecurrencePreview(c fiber.Ctx) error {
	var r serviceRecurrence
	if len(c.Body()) > 4096 || json.Unmarshal(c.Body(), &r) != nil {
		return fiber.NewError(400, "Zeitplan prüfen.")
	}
	if err := r.validSchedule(); err != nil {
		return err
	}
	zone := serviceRecurrenceZone(s.DB.WithContext(c.Context()))
	runs, at := []time.Time{}, time.Now()
	for range 3 {
		at = r.next(at, zone)
		runs = append(runs, at)
	}
	return c.JSON(fiber.Map{"runs": runs, "timezone": zone.String()})
}

func serviceRecurrenceLock(tx *gorm.DB, c fiber.Ctx) (serviceRecurrence, error) {
	var r serviceRecurrence
	id, err := identifier(c)
	if err != nil {
		return r, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&r, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return r, fiber.NewError(404, "Wiederkehrendes Ticket nicht gefunden.")
		}
		return r, err
	}
	return r, nil
}

func (s *Server) serviceRecurrenceSave(c fiber.Ctx) error {
	var input serviceRecurrence
	if len(c.Body()) > 256*1024 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Wiederkehrendes Ticket prüfen.")
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before map[string]any
		input.ID, input.LastRunAt, input.LastRecordID = 0, nil, nil
		if c.Method() == fiber.MethodPut {
			old, err := serviceRecurrenceLock(tx, c)
			if err != nil {
				return err
			}
			before = map[string]any{"recurrence": old}
			input.ID, input.LastRunAt, input.LastRecordID = old.ID, old.LastRunAt, old.LastRecordID
		}
		if err := input.validate(tx, c); err != nil {
			return err
		}
		input.UpdatedAt = time.Now().UTC()
		input.NextRunAt = input.next(input.UpdatedAt, serviceRecurrenceZone(tx))
		var err error
		if input.ID == 0 {
			err = tx.Create(&input).Error
		} else {
			err = tx.Save(&input).Error
		}
		if err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Recurring ticket saved", BeforeValue: before, AfterValue: map[string]any{"recurrence": input}})
	})
	if err != nil {
		return err
	}
	return c.JSON(input)
}

func (s *Server) serviceRecurrenceDelete(c fiber.Ctx) error {
	return s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceRecurrenceLock(tx, c)
		if err != nil {
			return err
		}
		if err := tx.Delete(&r).Error; err != nil {
			return err
		}
		if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "delete", Message: "Recurring ticket deleted", BeforeValue: map[string]any{"recurrence": r}}); err != nil {
			return err
		}
		return c.SendStatus(204)
	})
}

// serviceRecurrenceRun creates a ticket now; next_run_at stays as scheduled.
func (s *Server) serviceRecurrenceRun(c fiber.Ctx) error {
	var record int64
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceRecurrenceLock(tx, c)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if record, err = serviceRecurrenceTicket(tx, r, now.In(serviceRecurrenceZone(tx)), now); err != nil {
			return err
		}
		if err := tx.Model(&r).Update("last_record_id", record).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "add", Message: "Recurring ticket triggered manually", AfterValue: map[string]any{"recurrence_id": r.ID, "id": record}})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"record_id": record})
}
