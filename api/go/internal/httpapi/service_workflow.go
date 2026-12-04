package httpapi

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

var serviceTagPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_-]{0,39}$`)

const serviceAssigneeName = "COALESCE((SELECT username FROM accounts_user WHERE id=go_service_record.assignee_id),'') AS assignee_name," +
	"COALESCE((SELECT " + staffDisplaySQL + " FROM accounts_user u WHERE u.id=go_service_record.assignee_id),'') AS assignee_display_name"

func validateServiceWorkflow(r *serviceRecord) error {
	r.Team = strings.TrimSpace(r.Team)
	if utf8.RuneCountInString(r.Team) > 80 || strings.ContainsAny(r.Team, "\x00\r\n") {
		return fiber.NewError(400, "Team darf höchstens 80 Zeichen enthalten.")
	}
	if r.AssigneeID != nil && *r.AssigneeID < 1 {
		return fiber.NewError(400, "Ungültiger Bearbeiter.")
	}
	if r.TicketType == "" {
		r.TicketType = "question"
	}
	switch r.TicketType {
	case "question", "incident", "problem", "task":
	default:
		return fiber.NewError(400, "Ungültige Ticketart.")
	}
	tags := []string{}
	if len(r.Tags) > 0 && string(r.Tags) != "null" {
		if json.Unmarshal(r.Tags, &tags) != nil || len(tags) > 20 {
			return fiber.NewError(400, "Höchstens 20 Schlagwörter angeben.")
		}
	}
	clean := []string{}
	seen := map[string]bool{}
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if !serviceTagPattern.MatchString(tag) {
			return fiber.NewError(400, "Schlagwörter benötigen 1–40 Buchstaben, Ziffern, Bindestriche oder Unterstriche.")
		}
		if !seen[tag] {
			clean = append(clean, tag)
			seen[tag] = true
		}
	}
	r.Tags, _ = json.Marshal(clean)
	if r.DueAt != nil {
		if r.DueAt.Year() < 1970 || r.DueAt.Year() > 2100 {
			return fiber.NewError(400, "Ungültige Fälligkeit.")
		}
		utc := r.DueAt.UTC()
		r.DueAt = &utc
	}
	if r.Kind != "tickets" {
		r.AssigneeID = nil
		r.Team = ""
		r.TicketType = "question"
		if r.Kind != "articles" {
			r.Tags = json.RawMessage(`[]`)
		}
		r.DueAt = nil
	}
	return nil
}

// Assignment uses the same customer/site scope as the assignee's own API access.
func serviceAssignable(db *gorm.DB, id, siteID int64) (accounts.User, error) {
	var user accounts.User
	err := db.Select("id,username,first_name,last_name,email,role_id,is_superuser,is_active").Where("id=? AND is_active AND NOT is_installer_user AND agent_id IS NULL", id).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return user, fiber.NewError(400, "Bearbeiter ist nicht verfügbar.")
	}
	if err != nil {
		return user, err
	}
	p := &accounts.Principal{User: user}
	if user.RoleID != nil {
		var role accounts.Role
		if err := db.First(&role, *user.RoleID).Error; err != nil {
			return user, err
		}
		p.Role = &role
	}
	if !p.Can("can_manage_sites") && !p.Can("can_manage_tickets") {
		return user, fiber.NewError(400, "Bearbeiter benötigt Zugriff auf diesen Standort und die Ticketbearbeitung.")
	}
	var count int64
	if err := clientSiteScopeForPrincipal(db.Table("clients_site x"), p, false, false).Where("x.id=?", siteID).Count(&count).Error; err != nil {
		return user, err
	}
	if count != 1 {
		return user, fiber.NewError(400, "Bearbeiter hat keinen Zugriff auf diesen Standort.")
	}
	return user, nil
}
func (s *Server) serviceAssignees(c fiber.Ctx) error {
	site, err := strconv.ParseInt(c.Query("site"), 10, 64)
	if err != nil || site < 1 {
		return fiber.NewError(400, "Standort auswählen.")
	}
	db := s.DB.WithContext(c.Context())
	var count int64
	if err := clientSiteScope(db.Table("clients_site x"), c, false, false).Where("x.id=?", site).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return fiber.NewError(404, "Standort nicht gefunden.")
	}
	staff, err := serviceSiteStaff(db, site)
	if err != nil {
		return err
	}
	choices := []fiber.Map{}
	for _, user := range staff {
		choices = append(choices, fiber.Map{"id": user.ID, "username": user.Username, "display_name": staffDisplayName(user.FirstName, user.LastName, user.Username)})
	}
	return c.JSON(choices)
}

type serviceViewCounts struct {
	Total      int64 `json:"all"`
	Active     int64 `json:"active"`
	Mine       int64 `json:"mine"`
	Unassigned int64 `json:"unassigned"`
	Overdue    int64 `json:"overdue"`
	SLA        int64 `json:"sla_breached"`
	Closed     int64 `json:"closed"`
}

func serviceWorkflowQuery(q *gorm.DB, c fiber.Ctx) (*gorm.DB, error) {
	if priority := c.Query("priority"); priority != "" {
		switch priority {
		case "low", "normal", "high", "urgent":
			q = q.Where("priority=?", priority)
		default:
			return q, fiber.NewError(400, "Ungültige Priorität.")
		}
	}
	if team := strings.TrimSpace(c.Query("team")); team != "" {
		if utf8.RuneCountInString(team) > 80 || strings.ContainsRune(team, 0) {
			return q, fiber.NewError(400, "Ungültiges Team.")
		}
		q = q.Where("team=?", team)
	}
	if tag := strings.ToLower(strings.TrimSpace(c.Query("tag"))); tag != "" {
		if !serviceTagPattern.MatchString(tag) {
			return q, fiber.NewError(400, "Ungültiges Schlagwort.")
		}
		encoded, _ := json.Marshal([]string{tag})
		q = q.Where("tags @> ?::jsonb", string(encoded))
	}
	return q, nil
}
func serviceViewQuery(q *gorm.DB, c fiber.Ctx) (*gorm.DB, error) {
	switch c.Query("view", "all") {
	case "all":
	case "active":
		q = q.Where("status<>'closed'")
	case "mine":
		q = q.Where("status<>'closed' AND assignee_id=?", principal(c).User.ID)
	case "unassigned":
		q = q.Where("status<>'closed' AND assignee_id IS NULL")
	case "overdue":
		q = q.Where("status<>'closed' AND due_at<?", time.Now().UTC())
	case "sla_breached":
		now := time.Now().UTC()
		q = q.Where(serviceSLABreached, now, now)
	case "closed":
		q = q.Where("status='closed'")
	default:
		return q, fiber.NewError(400, "Ungültige Ticketansicht.")
	}
	switch c.Query("sort", "updated") {
	case "updated":
		q = q.Order("updated_at DESC,id DESC")
	case "priority":
		q = q.Order("CASE priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,updated_at DESC,id DESC")
	case "due":
		q = q.Order("due_at ASC NULLS LAST,id DESC")
	default:
		return q, fiber.NewError(400, "Ungültige Sortierung.")
	}
	return q, nil
}
