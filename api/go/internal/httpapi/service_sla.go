package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Deadlines, pause and first response are maintained by the go_service_sla
// triggers (migration 083), so every ticket source is covered.
const serviceSLAColumns = "first_response_at,response_due_at,resolution_due_at,sla_paused_at,sla_paused_seconds"

// Both placeholders take the current time; a paused ticket is judged at its pause start.
const serviceSLABreached = "status<>'closed' AND ((first_response_at IS NULL AND response_due_at<COALESCE(sla_paused_at,?)) OR resolution_due_at<COALESCE(sla_paused_at,?))"

type serviceSLA struct {
	State  string     `json:"state"`
	Target string     `json:"target"`
	DueAt  *time.Time `json:"due_at"`
}

type serviceSLAPolicy struct {
	ClientID          *int64 `json:"client_id"`
	Priority          string `json:"priority"`
	ResponseMinutes   *int   `json:"response_minutes"`
	ResolutionMinutes *int   `json:"resolution_minutes"`
	EscalationUserID  *int64 `json:"escalation_user_id"`
}

// serviceSLATarget is "" without a deadline, else ok, risk (<20% left) or breached.
func serviceSLATarget(created time.Time, due *time.Time, pausedSeconds int, now time.Time) string {
	if due == nil {
		return ""
	}
	if !now.Before(*due) {
		return "breached"
	}
	if due.Sub(now)*5 < due.Sub(created)-time.Duration(pausedSeconds)*time.Second {
		return "risk"
	}
	return "ok"
}

type serviceSLADeadline struct {
	Name string
	Due  *time.Time
}

func serviceSLATargets(r serviceRecord) []serviceSLADeadline {
	targets := []serviceSLADeadline{{"resolution", r.ResolutionDueAt}}
	if r.FirstResponseAt == nil {
		targets = append(targets, serviceSLADeadline{"response", r.ResponseDueAt})
	}
	return targets
}

// serviceSLAFor returns the most urgent open target, or nil.
func serviceSLAFor(r serviceRecord, now time.Time) *serviceSLA {
	if r.Kind != "tickets" || r.Status == "closed" {
		return nil
	}
	if r.SLAPausedAt != nil {
		now = *r.SLAPausedAt
	}
	rank := map[string]int{"ok": 0, "risk": 1, "breached": 2}
	var best *serviceSLA
	for _, t := range serviceSLATargets(r) {
		state := serviceSLATarget(r.CreatedAt, t.Due, r.SLAPausedSeconds, now)
		if state == "" {
			continue
		}
		if best == nil || rank[state] > rank[best.State] || rank[state] == rank[best.State] && t.Due.Before(*best.DueAt) {
			best = &serviceSLA{State: state, Target: t.Name, DueAt: t.Due}
		}
	}
	if best != nil && r.SLAPausedAt != nil && best.State != "breached" {
		best.State = "paused"
	}
	return best
}

// serviceSLAStages lists escalation stages (e.g. response_risk) not yet in sent.
func serviceSLAStages(r serviceRecord, sent []string, now time.Time) []string {
	stages := []string{}
	if r.Kind != "tickets" || r.Status == "closed" || r.Status == "waiting" {
		return stages
	}
	for _, t := range serviceSLATargets(r) {
		state := serviceSLATarget(r.CreatedAt, t.Due, r.SLAPausedSeconds, now)
		if stage := t.Name + "_" + state; (state == "risk" || state == "breached") && !slices.Contains(sent, stage) {
			stages = append(stages, stage)
		}
	}
	return stages
}

func (s *Server) serviceSLAPolicies(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	if c.Method() == fiber.MethodPut {
		var input struct {
			Policies []serviceSLAPolicy `json:"policies"`
		}
		if len(c.Body()) > 65536 || json.Unmarshal(c.Body(), &input) != nil || len(input.Policies) > 400 {
			return fiber.NewError(400, "Ungültige SLA-Regeln.")
		}
		seen := map[string]bool{}
		for _, p := range input.Policies {
			key := p.Priority
			if p.ClientID != nil {
				key += fmt.Sprint(*p.ClientID)
			}
			if !slices.Contains([]string{"low", "normal", "high", "urgent"}, p.Priority) || seen[key] || p.ClientID != nil && *p.ClientID < 1 {
				return fiber.NewError(400, "Je Kunde und Priorität ist genau eine SLA-Regel erlaubt.")
			}
			seen[key] = true
			for _, m := range []*int{p.ResponseMinutes, p.ResolutionMinutes} {
				if m != nil && (*m < 1 || *m > 525600) {
					return fiber.NewError(400, "SLA-Zeiten müssen zwischen 1 Minute und 365 Tagen liegen.")
				}
			}
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("DELETE FROM go_service_sla_policy").Error; err != nil {
				return err
			}
			for _, p := range input.Policies {
				if p.EscalationUserID != nil {
					var count int64
					if err := tx.Table("accounts_user").Where("id=? AND is_active AND NOT is_installer_user AND agent_id IS NULL", *p.EscalationUserID).Count(&count).Error; err != nil {
						return err
					}
					if count != 1 {
						return fiber.NewError(400, "Eskalationsbenutzer ist nicht verfügbar.")
					}
				}
				if err := tx.Exec("INSERT INTO go_service_sla_policy(client_id,priority,response_minutes,resolution_minutes,escalation_user_id) VALUES(?,?,?,?,?)", p.ClientID, p.Priority, p.ResponseMinutes, p.ResolutionMinutes, p.EscalationUserID).Error; err != nil {
					if strings.Contains(err.Error(), "foreign key") {
						return fiber.NewError(400, "Kunde nicht gefunden.")
					}
					return err
				}
			}
			return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Service desk SLA policies saved", AfterValue: input.Policies})
		})
		if err != nil {
			return err
		}
	}
	policies := []serviceSLAPolicy{}
	if err := db.Table("go_service_sla_policy").Select("client_id,priority,response_minutes,resolution_minutes,escalation_user_id").Order("client_id NULLS FIRST,priority").Find(&policies).Error; err != nil {
		return err
	}
	clients := []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}{}
	if err := db.Table("clients_client").Select("id,name").Order("name,id").Find(&clients).Error; err != nil {
		return err
	}
	users := []struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}{}
	if err := db.Table("accounts_user").Select("id,username").Where("is_active AND NOT is_installer_user AND agent_id IS NULL").Order("username,id").Find(&users).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"policies": policies, "clients": clients, "users": users})
}

type serviceSLARow struct {
	Record serviceRecord `gorm:"embedded"`
	Sent   string
}

func (s *Server) RunServiceDeskSLA(ctx context.Context) error {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		attempt, cancel := context.WithTimeout(ctx, 50*time.Second)
		now := time.Now().UTC()
		err := errors.Join(s.EscalateServiceSLA(attempt, now), s.RunServiceRecurrences(attempt, now), s.SendServiceWatchEvents(attempt), s.SendServiceMentions(attempt), s.prunePresence(attempt, now), s.SyncTeamBookings(attempt))
		cancel()
		if err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.Error("Service desk SLA escalation failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// EscalateServiceSLA records each stage once before notifying, so a crash never repeats a notification.
func (s *Server) EscalateServiceSLA(ctx context.Context, now time.Time) error {
	var rows []serviceSLARow
	db := s.DB.WithContext(ctx)
	if err := db.Table("go_service_record").Select("id,kind,site_id,title,status,priority,assignee_id,created_at," + serviceSLAColumns + ",array_to_string(sla_escalations,' ') AS sent").
		Where("kind='tickets' AND status NOT IN ('closed','waiting') AND (resolution_due_at IS NOT NULL OR first_response_at IS NULL AND response_due_at IS NOT NULL)").
		Where("NOT 'resolution_breached'=ANY(sla_escalations)").Order("id").Limit(1000).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		for _, stage := range serviceSLAStages(row.Record, strings.Fields(row.Sent), now) {
			if err := s.escalateServiceTicket(ctx, row.Record, stage, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) escalateServiceTicket(ctx context.Context, r serviceRecord, stage string, now time.Time) error {
	var recipients []accounts.User
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claim := tx.Exec("UPDATE go_service_record SET sla_escalations=array_append(sla_escalations,?::text) WHERE id=? AND kind='tickets' AND status NOT IN ('closed','waiting') AND NOT ?::text=ANY(sla_escalations)", stage, r.ID, stage)
		if claim.Error != nil || claim.RowsAffected != 1 {
			return claim.Error
		}
		if r.AssigneeID != nil {
			if user, err := serviceAssignable(tx, *r.AssigneeID, r.SiteID); err == nil {
				recipients = append(recipients, user)
			} else if !serviceUnavailable(err) {
				return err
			}
		}
		if len(recipients) == 0 {
			staff, err := serviceSiteStaff(tx, r.SiteID)
			if err != nil {
				return err
			}
			recipients = staff
		}
		values := map[string]any{}
		if strings.HasSuffix(stage, "_breached") {
			var escalation *int64
			if err := tx.Raw("SELECT escalation_user_id FROM go_service_sla_policy WHERE priority=? AND (client_id IS NULL OR client_id=(SELECT client_id FROM clients_site WHERE id=?)) ORDER BY client_id NULLS LAST LIMIT 1", r.Priority, r.SiteID).Scan(&escalation).Error; err != nil {
				return err
			}
			if escalation != nil && (r.AssigneeID == nil || *r.AssigneeID != *escalation) {
				user, err := serviceAssignable(tx, *escalation, r.SiteID)
				if err == nil {
					values = map[string]any{"assignee_id": user.ID, "version": gorm.Expr("version+1"), "updated_at": now}
					recipients = append(recipients, user)
				} else if !serviceUnavailable(err) {
					return err
				}
			}
		}
		if len(values) > 0 {
			if err := tx.Table("go_service_record").Where("id=?", r.ID).Updates(values).Error; err != nil {
				return err
			}
		}
		names := []string{}
		for _, user := range recipients {
			names = append(names, user.Username)
		}
		body := serviceSLAMessage(stage) + " Benachrichtigt: " + strings.Join(names, ", ")
		if values["assignee_id"] != nil {
			body += ". Neu zugewiesen an " + recipients[len(recipients)-1].Username
		}
		if err := tx.Exec("INSERT INTO go_service_comment(record_id,body,author,source,public,created_at) VALUES(?,?,'system:sla','sla',false,?)", r.ID, body+".", now).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: "system:sla", ObjectType: "service_desk", Action: "modify", Message: "Ticket SLA escalation", AfterValue: map[string]any{"id": r.ID, "stage": stage, "recipients": names, "assignee_id": values["assignee_id"]}})
	})
	if err != nil || len(recipients) == 0 || !s.EmailDeliveriesEnabled {
		return err
	}
	core, err := readCore(s.DB.WithContext(ctx), false)
	if err != nil {
		return err
	}
	emails := []string{}
	for _, user := range recipients {
		if user.Email != "" && !slices.Contains(emails, user.Email) {
			emails = append(emails, user.Email)
		}
	}
	if settings := coreMailSettings(core); settings.Configured() && len(emails) > 0 {
		// ponytail: at most once; a failed send is only logged, the stage stays recorded.
		message := mailer.Message{Subject: fmt.Sprintf("QDT RMM · SLA Ticket #%d", r.ID), Body: fmt.Sprintf("%s\n\nTicket #%d: %s", serviceSLAMessage(stage), r.ID, r.Title), Recipients: emails, AutoSubmitted: true}
		if err := mailer.Send(ctx, settings, message); err != nil && s.Logger != nil {
			s.Logger.Error("SLA escalation mail failed", "ticket", r.ID)
		}
	}
	return nil
}

func serviceSLAMessage(stage string) string {
	return map[string]string{
		"response_risk":       "SLA: Die Reaktionszeit läuft bald ab.",
		"response_breached":   "SLA verletzt: Die Reaktionszeit ist überschritten.",
		"resolution_risk":     "SLA: Die Lösungszeit läuft bald ab.",
		"resolution_breached": "SLA verletzt: Die Lösungszeit ist überschritten.",
	}[stage]
}

func serviceUnavailable(err error) bool {
	var invalid *fiber.Error
	return errors.As(err, &invalid) && invalid.Code == 400
}

// serviceSiteStaff lists users who may work tickets at the site.
func serviceSiteStaff(db *gorm.DB, site int64) ([]accounts.User, error) {
	var users []accounts.User
	if err := db.Select("id").Where("is_active AND NOT is_installer_user AND agent_id IS NULL").Order("username,id").Find(&users).Error; err != nil {
		return nil, err
	}
	staff := []accounts.User{}
	for _, candidate := range users {
		user, err := serviceAssignable(db, candidate.ID, site)
		if err != nil {
			if serviceUnavailable(err) {
				continue
			}
			return nil, err
		}
		staff = append(staff, user)
	}
	return staff, nil
}
