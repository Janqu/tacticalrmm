package httpapi

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const mcpFlowReviewWindow = 15 * time.Minute

type mcpFlowApproval struct {
	ID, FlowID, OwnerID int64
	Version             int
	GrantID, AgentID    string
	DueAt, ExpiresAt    time.Time
	Decision            *string
	RunID               *int64
}

func (mcpFlowApproval) TableName() string { return "go_mcp_flow_approval" }

func mcpCanScheduleFlow(p *accounts.Principal) bool {
	return mcpRoleAllows(p, false) && mcpWriteUserAllowed(p.User.ID) && mcpPhoneOwnerAllowed(p.User.ID) &&
		p.Can("can_run_autotasks") && p.Can("can_manage_schedules")
}

func validateMCPFlowGraph(graph FlowGraph) error {
	if graph.Start().Config["trigger"] != "manual" {
		return fiber.NewError(409, "Für die MCP-Freigabe ist ein veröffentlichter Flow mit manuellem Start erforderlich.")
	}
	checks := 0
	for _, node := range graph.Nodes {
		switch node.Type {
		case "start", "condition":
		case "recheck":
			checks++
		case "ticket":
			for _, edge := range graph.Edges {
				if edge.Target != node.ID {
					continue
				}
				condition, _ := graph.Node(edge.Source)
				check, _ := graph.Node(flowText(condition.Config, "source"))
				if edge.Port != "true" || condition.Type != "condition" || check.Type != "recheck" ||
					condition.Config["field"] != "confirmed_problem" || condition.Config["operator"] != "eq" || condition.Config["value"] != true {
					return fiber.NewError(409, "Ein Ticket braucht den True-Ausgang einer bestätigten Störung.")
				}
			}
		default:
			return fiber.NewError(409, "MCP-Flow-Freigaben unterstützen Dienstprüfungen, Bedingungen und interne Tickets.")
		}
	}
	if checks == 0 {
		return fiber.NewError(409, "Der Flow benötigt mindestens eine Dienstprüfung.")
	}
	return nil
}

func validateScheduledFlow(tx *gorm.DB, p *accounts.Principal, v flowVersion, agent string) (FlowGraph, error) {
	graph, err := parseFlowGraph(v.Graph)
	if err != nil {
		return graph, err
	}
	if err := validateMCPFlowGraph(graph); err != nil {
		return graph, err
	}
	ids, err := flowTargetIDs(v.AgentIDs)
	if err != nil {
		return graph, err
	}
	if !slices.Contains(ids, agent) {
		return graph, errForbidden()
	}
	if err := flowAuthorizeTargets(tx, p, []string{agent}, v.Graph); err != nil {
		return graph, err
	}
	// A published revision also pins its checks. Reject changes before enqueuing.
	var saved struct{ CheckSnapshots json.RawMessage }
	if err := tx.Table("go_automation_flow_version").Select("check_snapshots").Where("flow_id=? AND version=?", v.FlowID, v.Version).Scan(&saved).Error; err != nil {
		return graph, err
	}
	var pinned map[string]map[string]flowCheckSpec
	if err := json.Unmarshal(saved.CheckSnapshots, &pinned); err != nil {
		return graph, err
	}
	actual, err := flowCheckSnapshots(tx, []string{agent}, graph)
	if err != nil {
		return graph, err
	}
	for _, node := range graph.Nodes {
		if node.Type == "recheck" {
			spec := actual[agent][node.ID]
			if spec.CheckType != "winsvc" || spec != pinned[agent][node.ID] {
				return graph, fiber.NewError(409, "Nur unveränderte, veröffentlichte Windows-Dienstprüfungen sind für diesen Flow freigegeben.")
			}
		}
	}
	return graph, nil
}

func (s *Server) scheduleMCPFlow(c fiber.Ctx) error {
	credential, ok := c.RequestCtx().UserValue(mcpInternalCredentialKey{}).(string)
	page := os.Getenv("QDT_MCP_PHONE_URL")
	if !ok || page == "" || os.Getenv("QDT_MCP_PHONE_USER_ID") == "" || !mcpCanScheduleFlow(principal(c)) || s.Login.Redis == nil {
		return errForbidden()
	}
	owner, grant, err := s.mcpOAuthToolIdentity(c.Context(), credential)
	if err != nil || !mcpCanScheduleFlow(owner) {
		return errForbidden()
	}
	var input struct {
		AgentID string    `json:"agent_id"`
		RunAt   time.Time `json:"run_at"`
	}
	if err := flowDecode(c.Body(), &input); err != nil {
		return err
	}
	now := time.Now().UTC()
	if input.RunAt.Before(now) || input.RunAt.After(now.Add(30*24*time.Hour)) {
		return fiber.NewError(400, "Der Termin muss in den nächsten 30 Tagen liegen (RFC 3339 mit Zeitzone).")
	}
	row := mcpFlowApproval{OwnerID: owner.User.ID, GrantID: grant.ID, AgentID: input.AgentID,
		DueAt: input.RunAt.UTC(), ExpiresAt: input.RunAt.UTC().Add(mcpFlowReviewWindow)}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		flow, err := flowLoad(tx, c, false)
		if err != nil {
			return err
		}
		v, err := flowPublished(tx, flow)
		if err != nil {
			return err
		}
		if _, err := validateScheduledFlow(tx, owner, v, input.AgentID); err != nil {
			return err
		}
		row.FlowID, row.Version = v.FlowID, v.Version
		identity := "flow_id=? AND version=? AND agent_id=? AND owner_id=? AND grant_id=? AND due_at=?"
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", "mcp-flow-owner:"+strconv.FormatInt(row.OwnerID, 10)).Error; err != nil {
			return err
		}
		var count int64
		pending := tx.Model(&mcpFlowApproval{}).Where("owner_id=? AND decision IS NULL AND expires_at>now()", row.OwnerID)
		if err := pending.Count(&count).Error; err != nil {
			return err
		}
		if count >= 16 {
			return fiber.NewError(429, "Zu viele offene Flow-Freigaben.")
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		if row.ID == 0 {
			return tx.Where(identity, row.FlowID, row.Version, row.AgentID, row.OwnerID, row.GrantID, row.DueAt).Take(&row).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.Status(202).JSON(fiber.Map{"approval_id": row.ID, "flow_id": row.FlowID, "version": row.Version,
		"agent_id": row.AgentID, "run_at": row.DueAt, "approval_until": row.ExpiresAt, "approval_page": page})
}

func (g *mcpPhoneGate) requireFlowPhone(c fiber.Ctx) (string, error) {
	hash, err := g.server.Login.Redis.Get(c.Context(), g.prefix()+"device").Result()
	if err != nil || hash != mcpOAuthHash(c.Cookies(mcpPhoneCookie)) || !mcpCanScheduleFlow(principal(c)) {
		return "", errForbidden()
	}
	key, err := g.signingKey(c)
	if err == nil && g.requireSignatures && key == "" {
		return "", errForbidden()
	}
	return key, err
}

func (g *mcpPhoneGate) flowApprovals(c fiber.Ctx) error {
	key, err := g.requireFlowPhone(c)
	if err != nil {
		return err
	}
	db := g.server.DB.WithContext(c.Context())
	var result struct{ Payload json.RawMessage }
	err = db.Raw(`SELECT COALESCE(jsonb_agg(to_jsonb(q) ORDER BY q.due_at DESC,q.id DESC),'[]') AS payload FROM (
 SELECT a.id,a.flow_id,a.version,a.agent_id,f.name AS flow_name,ag.hostname,a.due_at,a.expires_at,a.run_id,
 COALESCE(r.status,a.decision,CASE WHEN a.expires_at<=now() THEN 'expired' WHEN a.due_at>now() THEN 'scheduled' ELSE 'awaiting_approval' END) AS status,
 r.message, v.check_snapshots->a.agent_id AS checks,
 COALESCE((SELECT jsonb_agg(jsonb_build_object('node_id',s.node_id,'output',s.output,'message',s.message) ORDER BY s.started_at)
  FROM go_automation_flow_step s WHERE s.run_id=a.run_id AND s.output<>'{}'), '[]') AS results
 FROM go_mcp_flow_approval a JOIN go_automation_flow f ON f.id=a.flow_id
 JOIN go_automation_flow_version v ON v.flow_id=a.flow_id AND v.version=a.version
 JOIN agents_agent ag ON ag.agent_id=a.agent_id LEFT JOIN go_automation_flow_run r ON r.id=a.run_id
 WHERE a.owner_id=? AND a.agent_id IN (?) ORDER BY a.due_at DESC,a.id DESC LIMIT 20) q`, g.owner, flowScopedAgents(db, principal(c))).Scan(&result).Error
	if err != nil {
		return err
	}
	if key != "" {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(result.Payload, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			if string(row["status"]) == `"awaiting_approval"` {
				nonce := mcpScheduledChallenge(c.Cookies(mcpPhoneCookie), string(row["id"]))
				row["nonce"] = json.RawMessage(strconv.Quote(nonce))
			}
		}
		return c.JSON(rows)
	}
	return c.JSON(result.Payload)
}

func (g *mcpPhoneGate) decideFlow(c fiber.Ctx) error {
	key, err := g.requireFlowPhone(c)
	if err != nil {
		return err
	}
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil || id < 1 {
		return fiber.ErrNotFound
	}
	var input mcpPhoneDecision
	if flowDecode(c.Body(), &input) != nil || input.Allow == nil {
		return fiber.ErrBadRequest
	}
	canonicalID := strconv.FormatInt(id, 10)
	if !g.allowDecision(key, "flow", canonicalID, input) ||
		(key != "" && input.Nonce != mcpScheduledChallenge(c.Cookies(mcpPhoneCookie), canonicalID)) {
		return errForbidden()
	}
	var run int64
	err = g.server.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var row mcpFlowApproval
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_id=?", id, g.owner).Take(&row).Error; err != nil {
			return lookupError(err, "Flow-Freigabe")
		}
		now := time.Now().UTC()
		if row.Decision != nil || now.Before(row.DueAt) || !now.Before(row.ExpiresAt) {
			return fiber.NewError(409, "Die Freigabe ist noch nicht fällig, abgelaufen oder bereits entschieden.")
		}
		decision := map[string]any{"decision": "denied", "decided_at": now}
		if *input.Allow {
			var live int64
			if err := tx.Model(&mcpOAuthGrant{}).Where("id=? AND user_id=? AND approved AND NOT revoked AND expires_at>now()", row.GrantID, g.owner).Count(&live).Error; err != nil {
				return err
			}
			if live != 1 {
				return fiber.NewError(409, "Die MCP-Verbindung wurde widerrufen oder ist abgelaufen.")
			}
			var flow automationFlow
			if err := flowVisible(tx, principal(c)).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND version=?", row.FlowID, row.Version).Take(&flow).Error; err != nil {
				return lookupError(err, "Veröffentlichte Flow-Version")
			}
			v, err := flowPublished(tx, flow)
			if err != nil {
				return err
			}
			graph, err := validateScheduledFlow(tx, principal(c), v, row.AgentID)
			if err != nil {
				return err
			}
			payload, _ := json.Marshal(map[string]any{"input": map[string]any{}, "mcp_approval_id": row.ID, "mcp_approval_until": row.ExpiresAt})
			run, err = flowEnqueue(tx, flow.ID, v.Version, g.owner, "manual", "mcp-approval:"+strconv.FormatInt(id, 10), row.AgentID, graph.Start().ID, payload)
			if err != nil {
				return err
			}
			decision["decision"], decision["run_id"] = "approved", run
		}
		return tx.Model(&row).Updates(decision).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"run_id": run})
}
