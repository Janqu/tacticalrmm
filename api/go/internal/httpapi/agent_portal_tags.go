package httpapi

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Staff decide per tag whether customer admins see it as a device group (go_portal_tag, 124).
// The setting is global per lowercased tag; unknown tags are not visible.

// portalTagVisibleSQL matches a tag t of agent g against the portal switch.
const portalTagVisibleSQL = "EXISTS (SELECT 1 FROM go_portal_tag p WHERE p.tag = lower(t) AND p.visible)"

// registerAgentTags must run before the /agents/:agent_id/ routes: "tags" would
// otherwise reach agentDetail and fail its agent id length check.
func (s *Server) registerAgentTags(app *fiber.App) {
	app.Get("/agents/tags/", s.authenticate, require("can_list_agents"), s.agentTagList)
	app.Put("/agents/tags/portal/", s.authenticate, require("can_edit_agent"), s.setAgentTagPortal)
}

type agentTagRow struct {
	Tag           string `json:"tag"`
	Agents        int64  `json:"agents"`
	PortalVisible bool   `json:"portal_visible"`
}

func scopedAgentTags(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return agentScope(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id").
		Joins("CROSS JOIN LATERAL unnest(a.tags) AS t(tag)"), c)
}

// GET /agents/tags/: tags of the caller's agents in their most common spelling.
func (s *Server) agentTagList(c fiber.Ctx) error {
	out := []agentTagRow{}
	err := scopedAgentTags(s.DB.WithContext(c.Context()), c).Joins("LEFT JOIN go_portal_tag p ON p.tag = lower(t.tag)").
		Select("mode() WITHIN GROUP (ORDER BY t.tag) AS tag, count(DISTINCT a.id) AS agents, COALESCE(bool_or(p.visible), false) AS portal_visible").
		Group("lower(t.tag)").Order("lower(t.tag)").Scan(&out).Error
	if err != nil {
		return err
	}
	return c.JSON(out)
}

// PUT /agents/tags/portal/ {tag, visible}. The tag must be on at least one agent the
// caller can see; the switch then applies to every agent with this tag.
func (s *Server) setAgentTagPortal(c fiber.Ctx) error {
	var input struct {
		Tag     string `json:"tag"`
		Visible *bool  `json:"visible"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || input.Visible == nil {
		return c.Status(400).JSON(fiber.Map{"detail": "tag and visible are required."})
	}
	tag := strings.TrimSpace(input.Tag)
	if tag == "" || strings.ContainsRune(tag, 0) || utf8.RuneCountInString(tag) > 40 {
		return c.Status(400).JSON(fiber.Map{"tag": []string{"A tag has 1 to 40 characters and no NUL characters."}})
	}
	db := s.DB.WithContext(c.Context())
	var known int64
	if err := scopedAgentTags(db, c).Where("lower(t.tag) = lower(?)", tag).Count(&known).Error; err != nil {
		return err
	}
	if known == 0 {
		return fiber.NewError(404, "No agent carries this tag.")
	}
	actor := principal(c).User.Username
	err := db.Transaction(func(tx *gorm.DB) error {
		var before []bool
		if err := tx.Raw("SELECT visible FROM go_portal_tag WHERE tag = lower(?) FOR UPDATE", tag).Scan(&before).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO go_portal_tag (tag, visible, updated_by, updated_at) VALUES (lower(?), ?, ?, now())
			ON CONFLICT (tag) DO UPDATE SET visible = EXCLUDED.visible, updated_by = EXCLUDED.updated_by, updated_at = now()`, tag, *input.Visible, actor).Error; err != nil {
			return err
		}
		was := len(before) > 0 && before[0]
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "agent", Action: "modify",
			BeforeValue: map[string]any{"tag": tag, "portal_visible": was}, AfterValue: map[string]any{"tag": tag, "portal_visible": *input.Visible},
			Message:   actor + " set portal visibility of tag " + tag + " to " + map[bool]string{true: "visible", false: "hidden"}[*input.Visible],
			DebugInfo: debugInfo(c, "AgentTagPortal", map[string]any{})})
	})
	if err != nil {
		return err
	}
	return c.JSON(agentTagRow{Tag: tag, Agents: known, PortalVisible: *input.Visible})
}
