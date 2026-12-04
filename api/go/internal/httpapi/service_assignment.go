package httpapi

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const serviceAssignTable = "go_service_assignment_rule"

// Incoming channels a rule can match; each ticket creation path passes its own.
var serviceAssignChannels = []string{"", "staff", "email", "portal", "whatsapp", "telegram", "rmm", "flow", "recurring"}

type serviceAssignRule struct {
	ID         int64    `json:"id"`
	Position   int      `json:"-"`
	Name       string   `json:"name"`
	Enabled    bool     `json:"enabled"`
	ClientID   *int64   `json:"client_id"`
	SiteID     *int64   `json:"site_id"`
	TicketType string   `json:"ticket_type"`
	Priority   string   `json:"priority"`
	Channel    string   `json:"channel"`
	Keywords   []string `json:"keywords" gorm:"serializer:json"`
	Team       string   `json:"team"`
	AssigneeID *int64   `json:"assignee_id"`
	RoundRobin []int64  `json:"round_robin" gorm:"serializer:json"`
	LastUserID *int64   `json:"-"`
}

type serviceAssignTicket struct {
	SiteID, ClientID                        int64
	Title, Body, TicketType, Priority, Team string
	AssigneeID                              *int64
}

func (r serviceAssignRule) matches(t serviceAssignTicket, channel string) bool {
	if r.ClientID != nil && *r.ClientID != t.ClientID || r.SiteID != nil && *r.SiteID != t.SiteID ||
		r.TicketType != "" && r.TicketType != t.TicketType || r.Priority != "" && r.Priority != t.Priority || r.Channel != "" && r.Channel != channel {
		return false
	}
	if len(r.Keywords) == 0 {
		return true
	}
	text := strings.ToLower(t.Title + "\n" + t.Body)
	return slices.ContainsFunc(r.Keywords, func(k string) bool { return strings.Contains(text, k) })
}

// serviceAssignPick returns the first matching rule and the user it assigns; the user is nil
// when the rule only sets a team or nobody listed may work at the ticket's site.
// commit locks the rule row and advances its round-robin cursor.
func serviceAssignPick(tx *gorm.DB, t serviceAssignTicket, channel string, commit bool) (*serviceAssignRule, *accounts.User, error) {
	var rules []serviceAssignRule
	if err := tx.Table(serviceAssignTable).Where("enabled").Order("position,id").Find(&rules).Error; err != nil {
		return nil, nil, err
	}
	for _, rule := range rules {
		if !rule.matches(t, channel) {
			continue
		}
		candidates := rule.RoundRobin
		if rule.AssigneeID != nil {
			candidates = []int64{*rule.AssigneeID}
		} else if len(candidates) > 0 {
			if commit {
				// The row lock serializes concurrent ticket creations on this rule.
				if err := tx.Table(serviceAssignTable).Select("last_user_id").Where("id=?", rule.ID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&rule).Error; err != nil {
					return nil, nil, err
				}
			}
			start := 0
			if rule.LastUserID != nil {
				start = slices.Index(candidates, *rule.LastUserID) + 1
			}
			candidates = slices.Concat(candidates[start:], candidates[:start])
		}
		for _, id := range candidates {
			user, err := serviceAssignable(tx, id, t.SiteID)
			if serviceUnavailable(err) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			if commit && rule.AssigneeID == nil {
				if err := tx.Table(serviceAssignTable).Where("id=?", rule.ID).Update("last_user_id", id).Error; err != nil {
					return nil, nil, err
				}
			}
			return &rule, &user, nil
		}
		return &rule, nil, nil
	}
	return nil, nil, nil
}

// serviceAutoAssign applies the rules to a just-created ticket. A ticket that already has an
// assignee is never changed, and a team set at creation is kept.
func serviceAutoAssign(tx *gorm.DB, id int64, channel string) error {
	var t serviceAssignTicket
	err := tx.Table("go_service_record r").Joins("JOIN clients_site s ON s.id=r.site_id").
		Select("r.site_id,s.client_id,r.title,r.body,r.ticket_type,r.priority,r.team,r.assignee_id").Where("r.id=? AND r.kind='tickets'", id).Take(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && t.AssigneeID != nil {
		return nil
	}
	if err != nil {
		return err
	}
	rule, user, err := serviceAssignPick(tx, t, channel, true)
	if err != nil || rule == nil {
		return err
	}
	updates := map[string]any{}
	note := "Automatisch zugewiesen durch Regel „" + rule.Name + "“"
	if user != nil {
		updates["assignee_id"] = user.ID
		note += ": " + user.Username
	}
	if t.Team == "" && rule.Team != "" {
		updates["team"] = rule.Team
		note += " (Team " + rule.Team + ")"
	}
	if len(updates) == 0 {
		return nil
	}
	if err := tx.Table("go_service_record").Where("id=?", id).Updates(updates).Error; err != nil {
		return err
	}
	return tx.Table("go_service_comment").Create(&serviceComment{RecordID: id, Body: note, Author: "system:assignment", Source: "system", CreatedAt: time.Now().UTC()}).Error
}

func (r *serviceAssignRule) normalize() error {
	r.Name, r.Team = strings.TrimSpace(r.Name), strings.TrimSpace(r.Team)
	if n := utf8.RuneCountInString(r.Name); n < 1 || n > 120 || utf8.RuneCountInString(r.Team) > 80 || strings.ContainsAny(r.Name+r.Team, "\x00\r\n") {
		return fiber.NewError(400, "Jede Regel benötigt einen Namen (höchstens 120 Zeichen); Team höchstens 80 Zeichen.")
	}
	if !slices.Contains([]string{"", "question", "incident", "problem", "task"}, r.TicketType) || !slices.Contains([]string{"", "low", "normal", "high", "urgent"}, r.Priority) || !slices.Contains(serviceAssignChannels, r.Channel) {
		return fiber.NewError(400, "Ungültige Ticketart, Priorität oder Eingangskanal.")
	}
	keywords := []string{}
	for _, k := range r.Keywords {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" || slices.Contains(keywords, k) {
			continue
		}
		if utf8.RuneCountInString(k) > 100 || strings.ContainsRune(k, 0) {
			return fiber.NewError(400, "Stichwörter dürfen höchstens 100 Zeichen lang sein.")
		}
		keywords = append(keywords, k)
	}
	r.Keywords = keywords
	users := []int64{}
	for _, id := range r.RoundRobin {
		if !slices.Contains(users, id) {
			users = append(users, id)
		}
	}
	r.RoundRobin = users
	if len(keywords) > 20 || len(users) > 50 {
		return fiber.NewError(400, "Höchstens 20 Stichwörter und 50 Benutzer je Regel.")
	}
	if r.AssigneeID != nil && len(users) > 0 {
		return fiber.NewError(400, "Eine Regel weist entweder einen Bearbeiter oder reihum zu.")
	}
	if r.AssigneeID == nil && len(users) == 0 && r.Team == "" {
		return fiber.NewError(400, "Jede Regel benötigt ein Team, einen Bearbeiter oder eine Rotation.")
	}
	return nil
}

func serviceAssignRules(db *gorm.DB) ([]serviceAssignRule, error) {
	rules := []serviceAssignRule{}
	return rules, db.Table(serviceAssignTable).Order("position,id").Find(&rules).Error
}

func (s *Server) serviceAssignmentRules(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	if c.Method() == fiber.MethodPut {
		var input struct {
			Rules []serviceAssignRule `json:"rules"`
		}
		if len(c.Body()) > 262144 || json.Unmarshal(c.Body(), &input) != nil || len(input.Rules) > 200 {
			return fiber.NewError(400, "Ungültige Zuweisungsregeln.")
		}
		for i := range input.Rules {
			if err := input.Rules[i].normalize(); err != nil {
				return err
			}
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			before, err := serviceAssignRules(tx.Clauses(clause.Locking{Strength: "UPDATE"}))
			if err != nil {
				return err
			}
			for i := range input.Rules {
				r := &input.Rules[i]
				if err := serviceAssignRuleScope(tx, r); err != nil {
					return err
				}
				// Keep the rotation position of an edited rule.
				r.LastUserID = nil
				for _, old := range before {
					if old.ID == r.ID && r.ID != 0 {
						r.LastUserID = old.LastUserID
					}
				}
				r.ID, r.Position = 0, i
			}
			if err := tx.Exec("DELETE FROM " + serviceAssignTable).Error; err != nil {
				return err
			}
			if len(input.Rules) > 0 {
				if err := tx.Table(serviceAssignTable).Create(&input.Rules).Error; err != nil {
					return err
				}
			}
			return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Service desk assignment rules updated", BeforeValue: map[string]any{"rules": before}, AfterValue: map[string]any{"rules": input.Rules}})
		})
		if err != nil {
			return err
		}
	}
	rules, err := serviceAssignRules(db)
	if err != nil {
		return err
	}
	type option struct {
		ID          int64  `json:"id"`
		Name        string `json:"name"`
		ClientID    int64  `json:"client_id,omitempty"`
		DisplayName string `json:"display_name,omitempty"` // users only
	}
	clients, sites, users := []option{}, []option{}, []option{}
	if err := db.Table("clients_client").Select("id,name").Order("name,id").Find(&clients).Error; err != nil {
		return err
	}
	if err := db.Table("clients_site").Select("id,name,client_id").Order("name,id").Find(&sites).Error; err != nil {
		return err
	}
	if err := db.Table("accounts_user u").Select("id,username AS name," + staffDisplaySQL + " AS display_name").Where("is_active AND NOT is_installer_user AND agent_id IS NULL").Order("username,id").Find(&users).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"rules": rules, "clients": clients, "sites": sites, "users": users})
}

// serviceAssignRuleScope checks referenced customers, sites and users before the foreign keys do.
func serviceAssignRuleScope(tx *gorm.DB, r *serviceAssignRule) error {
	if r.SiteID != nil {
		var site struct{ ClientID int64 }
		if err := tx.Table("clients_site").Select("client_id").Where("id=?", *r.SiteID).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(400, "Standort der Regel „"+r.Name+"“ ist nicht verfügbar.")
			}
			return err
		}
		if r.ClientID != nil && *r.ClientID != site.ClientID {
			return fiber.NewError(400, "Standort der Regel „"+r.Name+"“ gehört nicht zum gewählten Kunden.")
		}
	}
	if r.ClientID != nil {
		var count int64
		if err := tx.Table("clients_client").Where("id=?", *r.ClientID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fiber.NewError(400, "Kunde der Regel „"+r.Name+"“ ist nicht verfügbar.")
		}
	}
	users := r.RoundRobin
	if r.AssigneeID != nil {
		users = []int64{*r.AssigneeID}
	}
	if len(users) > 0 {
		var count int64
		if err := tx.Table("accounts_user").Where("id IN ? AND is_active AND NOT is_installer_user AND agent_id IS NULL", users).Count(&count).Error; err != nil {
			return err
		}
		if int(count) != len(users) {
			return fiber.NewError(400, "Ein Benutzer der Regel „"+r.Name+"“ ist nicht verfügbar.")
		}
	}
	return nil
}

// serviceAssignmentTest previews the saved rules for a sample ticket without moving the rotation.
func (s *Server) serviceAssignmentTest(c fiber.Ctx) error {
	var input struct {
		SiteID     int64  `json:"site_id"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		TicketType string `json:"ticket_type"`
		Priority   string `json:"priority"`
		Channel    string `json:"channel"`
	}
	if len(c.Body()) > 65536 || json.Unmarshal(c.Body(), &input) != nil || input.SiteID < 1 || !slices.Contains(serviceAssignChannels, input.Channel) {
		return fiber.NewError(400, "Standort und gültigen Eingangskanal angeben.")
	}
	db := s.DB.WithContext(c.Context())
	t := serviceAssignTicket{SiteID: input.SiteID, Title: input.Title, Body: input.Body, TicketType: input.TicketType, Priority: input.Priority}
	if t.TicketType == "" {
		t.TicketType = "question"
	}
	if t.Priority == "" {
		t.Priority = "normal"
	}
	if err := clientSiteScope(db.Table("clients_site x"), c, false, false).Where("x.id=?", input.SiteID).Select("x.client_id").Take(&t.ClientID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "Standort nicht gefunden.")
		}
		return err
	}
	rule, user, err := serviceAssignPick(db, t, input.Channel, false)
	if err != nil {
		return err
	}
	result := fiber.Map{"rule": nil, "assignee": nil, "team": ""}
	if rule != nil {
		result["rule"] = fiber.Map{"id": rule.ID, "name": rule.Name}
		result["team"] = rule.Team
	}
	if user != nil {
		result["assignee"] = fiber.Map{"id": user.ID, "username": user.Username, "display_name": staffDisplayName(user.FirstName, user.LastName, user.Username)}
	}
	return c.JSON(result)
}
