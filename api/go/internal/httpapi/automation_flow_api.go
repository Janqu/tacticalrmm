package httpapi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type automationFlow struct {
	ID            int64           `json:"id"`
	OwnerID       int64           `json:"-"`
	Name          string          `json:"name"`
	Purpose       string          `json:"purpose"`
	Goal          string          `json:"goal"`
	Graph         json.RawMessage `json:"graph" gorm:"type:jsonb"`
	Layout        json.RawMessage `json:"layout" gorm:"type:jsonb"`
	AgentIDs      json.RawMessage `json:"agent_ids" gorm:"type:jsonb"`
	DraftRevision int64           `json:"draft_revision"`
	Version       int             `json:"version"`
	Enabled       bool            `json:"enabled"`
	WebhookHash   []byte          `json:"-"`
}

func (automationFlow) TableName() string { return "go_automation_flow" }

type flowVersion struct {
	FlowID      int64
	Version     int
	Purpose     string
	Goal        string
	Graph       json.RawMessage `gorm:"type:jsonb"`
	AgentIDs    json.RawMessage `gorm:"type:jsonb"`
	PublisherID int64
}

func (flowVersion) TableName() string { return "go_automation_flow_version" }

func (s *Server) registerAutomationFlows(app *fiber.App) {
	base := "/automation/flows/"
	pk := base + ":pk<regex(^[0-9]+$)>/"
	run := "/automation/flow-runs/:pk<regex(^[0-9]+$)>/"
	read := require("can_list_autotasks")
	manage := require("can_manage_autotasks")
	execute := require("can_run_autotasks")
	staff := func(c fiber.Ctx) error {
		p := principal(c)
		if p.User.AgentID != nil || p.User.IsInstallerUser {
			return errForbidden()
		}
		return c.Next()
	}
	app.Get(base, s.authenticate, staff, read, s.flowList)
	app.Post(base, s.authenticate, staff, manage, s.flowSave)
	app.Post(base+"import-task/", s.authenticate, staff, manage, require("can_list_autotasks"), s.flowImportTask)
	app.Post(base+"validate/", s.authenticate, staff, manage, s.flowValidate)
	app.Get(pk, s.authenticate, staff, read, s.flowDetail)
	app.Put(pk, s.authenticate, staff, manage, s.flowSave)
	app.Delete(pk, s.authenticate, staff, manage, s.flowDeleteDraft)
	app.Post(pk+"validate/", s.authenticate, staff, manage, s.flowValidate)
	app.Post(pk+"publish/", s.authenticate, staff, manage, s.flowPublish)
	app.Post(pk+"enable/", s.authenticate, staff, manage, s.flowEnable)
	app.Post(pk+"run/", s.authenticate, staff, execute, s.flowManual)
	app.Post(pk+"schedule-approval/", s.authenticate, staff, execute, s.scheduleMCPFlow)
	app.Get(pk+"runs/", s.authenticate, staff, read, s.flowHistory)
	app.Get(run, s.authenticate, staff, read, s.flowRunDetail)
	app.Post(run+"pause/", s.authenticate, staff, execute, s.flowPause)
	app.Post(run+"continue/", s.authenticate, staff, execute, s.flowContinue)
	app.Post(run+"confirm/", s.authenticate, staff, execute, s.flowConfirmTask)
	app.Post(run+"abort/", s.authenticate, staff, execute, s.flowAbort)
	rate := limiter.New(limiter.Config{Max: 60, Expiration: time.Minute, KeyGenerator: loginIP})
	app.Post(pk+"webhook/", rate, s.flowWebhook)
}

func flowDecode(raw []byte, dest any) error {
	if len(raw) > 256*1024 {
		return fiber.NewError(413, "Der Flow ist zu groß.")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return fiber.NewError(400, "Ungültige Flow-Daten.")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fiber.NewError(400, "Ungültige Flow-Daten.")
	}
	return nil
}

func flowScopedAgents(tx *gorm.DB, p *accounts.Principal) *gorm.DB {
	return agentScopeFor(tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id"), p).Select("a.agent_id")
}

// A shared flow is visible only when every assigned device is visible. Include the
// published scope too: an edited draft can target different customers.
func flowVisible(tx *gorm.DB, p *accounts.Principal) *gorm.DB {
	q := tx.Model(&automationFlow{})
	if p.User.IsSuperuser || p.Role != nil && p.Role.IsSuperuser {
		return q
	}
	return q.Where("(owner_id=? OR jsonb_array_length(agent_ids)>0)", p.User.ID).
		Where(`NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(agent_ids) target WHERE target NOT IN (?))`, flowScopedAgents(tx, p)).
		Where(`NOT EXISTS (SELECT 1 FROM go_automation_flow_version v CROSS JOIN LATERAL jsonb_array_elements_text(v.agent_ids) target
    WHERE v.flow_id=go_automation_flow.id AND v.version=go_automation_flow.version AND target NOT IN (?))`, flowScopedAgents(tx, p))
}

func flowLoad(tx *gorm.DB, c fiber.Ctx, lock bool) (automationFlow, error) {
	var f automationFlow
	id, err := identifier(c)
	if err != nil {
		return f, err
	}
	q := flowVisible(tx, principal(c)).Where("id=?", id)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err = q.Take(&f).Error
	return f, err
}

func flowActor(tx *gorm.DB, id int64) (*accounts.Principal, error) {
	var p accounts.Principal
	if err := tx.Where("id=? AND is_active AND NOT is_installer_user AND agent_id IS NULL", id).Take(&p.User).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errForbidden()
		}
		return nil, err
	}
	if p.User.RoleID != nil {
		var role accounts.Role
		if err := tx.First(&role, *p.User.RoleID).Error; err != nil {
			return nil, err
		}
		p.Role = &role
	}
	return &p, nil
}

func flowTargetIDs(raw json.RawMessage) ([]string, error) {
	var ids []string
	if json.Unmarshal(raw, &ids) != nil || ids == nil || len(ids) > 100 {
		return nil, fiber.NewError(400, "Bis zu 100 Geräte sind zulässig.")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || len(id) > 200 || strings.TrimSpace(id) != id || seen[id] {
			return nil, fiber.NewError(400, "Ungültige oder doppelte Geräteauswahl.")
		}
		seen[id] = true
	}
	return ids, nil
}

func flowCheckScope(tx *gorm.DB, p *accounts.Principal, ids []string) error {
	if p.User.IsInstallerUser || p.User.AgentID != nil || !p.User.IsActive {
		return errForbidden()
	}
	if len(ids) == 0 {
		return nil
	}
	var count int64
	if err := flowScopedAgents(tx, p).Where("a.agent_id IN ?", ids).Count(&count).Error; err != nil {
		return err
	}
	if int(count) != len(ids) {
		return errForbidden()
	}
	return nil
}

func flowAuthorizeTargets(tx *gorm.DB, p *accounts.Principal, ids []string, graphJSON json.RawMessage) error {
	if len(ids) == 0 || !p.Can("can_run_autotasks") || len(ids) > 1 && !p.Can("can_run_bulk") {
		return errForbidden()
	}
	var graph FlowGraph
	if err := flowDecode(graphJSON, &graph); err != nil {
		return err
	}
	for _, n := range graph.Nodes {
		permission := ""
		switch n.Type {
		case "ticket":
			permission = "can_manage_sites"
		case "recheck":
			permission = "can_run_checks"
		case "notify":
			permission = "can_manage_alerttemplates"
		case "service":
			permission = "can_manage_winsvcs"
		case "sensors":
			permission = "can_list_agents"
		case "start":
			if n.Config["trigger"] == "alarm" {
				permission = "can_list_checks"
			}
			if n.Config["trigger"] == "schedule" {
				permission = "can_manage_schedules"
			}
			if n.Config["trigger"] == "sensor" {
				permission = "can_list_agents"
			}
		}
		if permission != "" && !p.Can(permission) {
			return errForbidden()
		}
	}
	return flowCheckScope(tx, p, ids)
}

func (s *Server) flowList(c fiber.Ctx) error {
	rows := []automationFlow{}
	err := flowVisible(s.DB.WithContext(c.Context()), principal(c)).Order("name,id").Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) flowDetail(c fiber.Ctx) error {
	tx := s.DB.WithContext(c.Context())
	f, err := flowLoad(tx, c, false)
	if err != nil {
		return err
	}
	var v flowVersion
	if f.Version > 0 {
		v, err = flowPublished(tx, f)
		if err != nil {
			return err
		}
	}
	return c.JSON(struct {
		automationFlow
		PublishedGraph    json.RawMessage `json:"published_graph,omitempty"`
		PublishedAgentIDs json.RawMessage `json:"published_agent_ids,omitempty"`
		PublishedPurpose  string          `json:"published_purpose,omitempty"`
		PublishedGoal     string          `json:"published_goal,omitempty"`
	}{f, v.Graph, v.AgentIDs, v.Purpose, v.Goal})
}

func (s *Server) flowSave(c fiber.Ctx) error {
	var input struct {
		Name     string          `json:"name"`
		Purpose  *string         `json:"purpose"`
		Goal     *string         `json:"goal"`
		Graph    json.RawMessage `json:"graph"`
		Layout   json.RawMessage `json:"layout"`
		AgentIDs json.RawMessage `json:"agent_ids"`
		Revision int64           `json:"draft_revision"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Purpose != nil {
		*input.Purpose = strings.TrimSpace(*input.Purpose)
	}
	if input.Goal != nil {
		*input.Goal = strings.TrimSpace(*input.Goal)
	}
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 160 {
		return fiber.NewError(400, "Ein Name mit maximal 160 Zeichen ist erforderlich.")
	}
	if input.Purpose != nil && utf8.RuneCountInString(*input.Purpose) > 2000 || input.Goal != nil && utf8.RuneCountInString(*input.Goal) > 2000 {
		return fiber.NewError(400, "Sinn und Ziel dürfen jeweils höchstens 2000 Zeichen haben.")
	}
	var draft FlowGraph
	if err := flowDecode(input.Graph, &draft); err != nil {
		return err
	}
	if draft.SchemaVersion != 1 || len(draft.Nodes) > 100 || len(draft.Edges) > 200 {
		return fiber.NewError(400, "Ungültiges Flow-Format.")
	}
	var layout map[string]json.RawMessage
	if json.Unmarshal(input.Layout, &layout) != nil || layout == nil {
		return fiber.NewError(400, "Ungültiges Layout.")
	}
	ids, err := flowTargetIDs(input.AgentIDs)
	if err != nil {
		return err
	}
	var f automationFlow
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := flowCheckScope(tx, principal(c), ids); err != nil {
			return err
		}
		if c.Method() == fiber.MethodPut {
			var err error
			f, err = flowLoad(tx, c, true)
			if err != nil {
				return err
			}
			if err = flowMatchRevision(f, input.Revision); err != nil {
				return err
			}
			f.DraftRevision++
		} else {
			f = automationFlow{OwnerID: principal(c).User.ID, DraftRevision: 1}
		}
		f.Name = input.Name
		if input.Purpose != nil {
			f.Purpose = *input.Purpose
		}
		if input.Goal != nil {
			f.Goal = *input.Goal
		}
		f.Graph = input.Graph
		f.Layout = input.Layout
		f.AgentIDs = input.AgentIDs
		return tx.Save(&f).Error
	})
	if err != nil {
		return err
	}
	if c.Method() == fiber.MethodPost {
		c.Status(201)
	}
	return c.JSON(f)
}

func flowMatchRevision(f automationFlow, want int64) error {
	if want != f.DraftRevision {
		return fiber.NewError(409, "Der Flow wurde geändert. Bitte neu laden.")
	}
	return nil
}

func (s *Server) flowDeleteDraft(c fiber.Ctx) error {
	var input struct {
		Revision int64 `json:"draft_revision"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		f, err := flowLoad(tx, c, true)
		if err != nil {
			return err
		}
		if err = flowMatchRevision(f, input.Revision); err != nil {
			return err
		}
		if f.Version != 0 {
			return fiber.NewError(409, "Veröffentlichte Flows können deaktiviert werden.")
		}
		return tx.Delete(&f).Error
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}

func parseFlowGraph(raw json.RawMessage) (FlowGraph, error) {
	var g FlowGraph
	if err := flowDecode(raw, &g); err != nil {
		return g, err
	}
	if err := ValidateFlowGraph(g); err != nil {
		return g, fiber.NewError(400, err.Error())
	}
	return g, nil
}

func (s *Server) flowValidate(c fiber.Ctx) error {
	var input struct {
		Graph json.RawMessage `json:"graph"`
	}
	if c.Params("pk") != "" {
		f, err := flowLoad(s.DB.WithContext(c.Context()), c, false)
		if err != nil {
			return err
		}
		input.Graph = f.Graph
	} else if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	if _, err := parseFlowGraph(input.Graph); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"valid": true})
}

func (s *Server) flowPublish(c fiber.Ctx) error {
	var input struct {
		Revision int64 `json:"draft_revision"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	var f automationFlow
	var token string
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		f, err = flowLoad(tx, c, true)
		if err != nil {
			return err
		}
		if err = flowMatchRevision(f, input.Revision); err != nil {
			return err
		}
		g, err := parseFlowGraph(f.Graph)
		if err != nil {
			return err
		}
		ids, err := flowTargetIDs(f.AgentIDs)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return fiber.NewError(400, "Bitte Geräte für die Freigabe auswählen.")
		}
		if err = flowAuthorizeTargets(tx, principal(c), ids, f.Graph); err != nil {
			return err
		}
		checks, err := flowCheckSnapshots(tx, ids, g)
		if err != nil {
			return err
		}
		snapshot, err := json.Marshal(checks)
		if err != nil {
			return err
		}
		f.Version++
		f.DraftRevision++
		f.Enabled = false
		f.WebhookHash = nil
		if g.Start().Config["trigger"] == "webhook" {
			raw := make([]byte, 32)
			if _, err = rand.Read(raw); err != nil {
				return err
			}
			token = base64.RawURLEncoding.EncodeToString(raw)
			digest := sha256.Sum256([]byte(token))
			f.WebhookHash = digest[:]
		}
		if err = tx.Exec(`INSERT INTO go_automation_flow_version(flow_id,version,purpose,goal,graph,agent_ids,publisher_id,check_snapshots)
  VALUES (?,?,?,?,?::jsonb,?::jsonb,?,?::jsonb)`, f.ID, f.Version, f.Purpose, f.Goal, string(f.Graph), string(f.AgentIDs), principal(c).User.ID, string(snapshot)).Error; err != nil {
			return err
		}
		if err = tx.Save(&f).Error; err != nil {
			return err
		}
		return coreAudit(tx, c, "AutomationFlowPublish", "modify", "flow", f.Name, &f.ID, nil, map[string]any{"version": f.Version, "enabled": false}, nil)
	})
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(struct {
		automationFlow
		Token string `json:"webhook_token,omitempty"`
	}{f, token})
}

func flowPublished(tx *gorm.DB, f automationFlow) (flowVersion, error) {
	var v flowVersion
	if f.Version == 0 {
		return v, fiber.NewError(409, "Eine veröffentlichte Version ist erforderlich.")
	}
	err := tx.Where("flow_id=? AND version=?", f.ID, f.Version).Take(&v).Error
	return v, err
}

func (s *Server) flowEnable(c fiber.Ctx) error {
	var input struct {
		Enabled  *bool `json:"enabled"`
		Revision int64 `json:"draft_revision"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	if input.Enabled == nil {
		return fiber.NewError(400, "enabled fehlt.")
	}
	var f automationFlow
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		f, err = flowLoad(tx, c, true)
		if err != nil {
			return err
		}
		if err = flowMatchRevision(f, input.Revision); err != nil {
			return err
		}
		if *input.Enabled {
			v, err := flowPublished(tx, f)
			if err != nil {
				return err
			}
			ids, err := flowTargetIDs(v.AgentIDs)
			if err != nil {
				return err
			}
			publisher, err := flowActor(tx, v.PublisherID)
			if err != nil {
				return err
			}
			if !publisher.Can("can_manage_autotasks") {
				return errForbidden()
			}
			for _, p := range []*accounts.Principal{principal(c), publisher} {
				if err = flowAuthorizeTargets(tx, p, ids, v.Graph); err != nil {
					return err
				}
			}
		}
		if *input.Enabled == f.Enabled {
			return nil
		}
		f.Enabled = *input.Enabled
		f.DraftRevision++
		if err = tx.Model(&f).Updates(map[string]any{"enabled": f.Enabled, "draft_revision": f.DraftRevision, "activated_at": time.Now().UTC(), "next_schedule_at": nil}).Error; err != nil {
			return err
		}
		return coreAudit(tx, c, "AutomationFlowEnable", "modify", "flow", f.Name, &f.ID, nil, map[string]any{"enabled": f.Enabled, "version": f.Version}, nil)
	})
	if err != nil {
		return err
	}
	return c.JSON(f)
}

func flowLockAgents(ids []string) []string {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	return sorted
}
