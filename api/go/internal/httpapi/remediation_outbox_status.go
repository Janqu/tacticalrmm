package httpapi

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type remediationOutboxSummary struct {
	DispatchID    int64      `json:"dispatch_id"`
	TaskID        int64      `json:"task_id"`
	Phase         string     `json:"phase"`
	Revision      int64      `json:"revision"`
	Attempts      *int64     `json:"attempts"`
	LastAttemptAt *time.Time `json:"last_attempt_at"`
	LastError     string     `json:"last_error"`
	RetryKind     string     `json:"retry_kind"`
}
type remediationOutboxSnapshot struct {
	AgentID   string                     `json:"agent_id"`
	Entries   []remediationOutboxSummary `json:"entries"`
	Truncated bool                       `json:"truncated"`
}

func (s *Server) registerRemediationOutbox(app *fiber.App) {
	app.Get("/operations/remediation-outbox/", s.authenticate, requireRead("can_list_autotasks", "can_manage_autotasks"), s.listRemediationOutbox)
	base := "/agents/:agent_id/remediation-outbox/:pk<regex(^[0-9]+$)>"
	app.Post(base+"/refresh/", s.authenticate, requireRead("can_list_autotasks", "can_manage_autotasks"), s.refreshRemediationOutbox)
	app.Post(base+"/retry/", s.authenticate, require("can_manage_autotasks"), s.retryRemediationOutbox)
	app.Patch("/api/v3/:agentid/remediation-outbox/", s.authenticateAgentCallback, s.receiveRemediationOutbox)
}

func validateRemediationOutbox(snapshot *remediationOutboxSnapshot, agent string) error {
	invalid := fiber.NewError(502, "Invalid remediation outbox metadata.")
	if snapshot.AgentID != agent || len(snapshot.Entries) > 200 {
		return invalid
	}
	seen := map[int64]bool{}
	for _, e := range snapshot.Entries {
		if e.DispatchID <= 0 || e.DispatchID > 9007199254740991 || e.TaskID < 0 || e.TaskID > 2147483647 || e.Revision < 0 || e.Revision > 9007199254740991 || seen[e.DispatchID] || len(e.LastError) > 512 || strings.ContainsRune(e.LastError, 0) || (e.Attempts != nil && (*e.Attempts < 0 || *e.Attempts > 9007199254740991)) {
			return invalid
		}
		seen[e.DispatchID] = true
		switch e.Phase {
		case "claimed", "result", "check", "checking", "check_result", "blocked", "done", "busy", "invalid", "absent":
		default:
			return invalid
		}
		if e.RetryKind != "" && e.RetryKind != "completion" && e.RetryKind != "verification" {
			return invalid
		}
		if e.RetryKind != "" && (e.TaskID == 0 || e.Phase == "done" || e.Phase == "claimed" || e.Phase == "checking" || e.Phase == "busy" || e.Phase == "invalid" || e.Phase == "absent") {
			return invalid
		}
	}
	return nil
}

func storeRemediationOutbox(db *gorm.DB, agent int64, snapshot remediationOutboxSnapshot) error {
	return db.Transaction(func(tx *gorm.DB) error {
		for _, entry := range snapshot.Entries {
			raw, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			if err := tx.Exec(`INSERT INTO go_remediation_outbox_status(agent_id,dispatch_id,revision,summary,truncated,seen_at) VALUES(?,?,?,?::jsonb,?,now()) ON CONFLICT(agent_id,dispatch_id) DO UPDATE SET revision=GREATEST(go_remediation_outbox_status.revision,EXCLUDED.revision),summary=EXCLUDED.summary,truncated=EXCLUDED.truncated,seen_at=EXCLUDED.seen_at WHERE go_remediation_outbox_status.revision<=EXCLUDED.revision OR (EXCLUDED.summary->>'phase' IN ('busy','invalid','absent') AND go_remediation_outbox_status.summary->>'phase'<>'done')`, agent, entry.DispatchID, entry.Revision, string(raw), snapshot.Truncated).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Server) receiveRemediationOutbox(c fiber.Ctx) error {
	pk, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	var snapshot remediationOutboxSnapshot
	if len(c.Body()) > 256<<10 || c.Bind().JSON(&snapshot) != nil {
		return fiber.ErrBadRequest
	}
	if err := validateRemediationOutbox(&snapshot, c.Params("agentid")); err != nil {
		return err
	}
	if err := storeRemediationOutbox(s.DB.WithContext(c.Context()), pk, snapshot); err != nil {
		return err
	}
	return c.JSON("ok")
}

func (s *Server) outboxOperator(c fiber.Ctx, manage bool) error {
	if !operationAllowed(principal(c), "remediation") || (manage && !principal(c).Can("can_manage_autotasks")) {
		return errForbidden()
	}
	return nil
}

func (s *Server) listRemediationOutbox(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if err := s.outboxOperator(c, false); err != nil {
		return err
	}
	phase := c.Query("phase", "pending")
	if phase != "pending" && phase != "blocked" && phase != "all" {
		return fiber.ErrBadRequest
	}
	var rows []struct {
		AgentID, Hostname, TaskName string
		DispatchID                  int64
		Summary                     json.RawMessage
		SeenAt                      time.Time
		JobExists, Truncated        bool
	}
	q := agentScope(s.DB.WithContext(c.Context()).Table("go_remediation_outbox_status o").Joins("JOIN agents_agent a ON a.id=o.agent_id JOIN clients_site s ON s.id=a.site_id").Joins("LEFT JOIN qdt_task_dispatch d ON d.agent_id=o.agent_id AND d.id=o.dispatch_id AND (d.task_id=(o.summary->>'task_id')::bigint OR o.summary->>'task_id'='0')").Joins("LEFT JOIN autotasks_automatedtask t ON t.id=d.task_id"), c)
	if phase == "blocked" {
		q = q.Where("o.summary->>'phase' IN ('blocked','invalid')")
	}
	if phase == "pending" {
		q = q.Where("o.summary->>'phase' NOT IN ('done','absent')")
	}
	if id := c.Query("agent_id"); id != "" {
		q = q.Where("a.agent_id=?", id)
	}
	if search := strings.TrimSpace(c.Query("q")); search != "" {
		if len(search) > 255 || strings.ContainsRune(search, 0) {
			return fiber.ErrBadRequest
		}
		q = q.Where("(a.hostname ILIKE ? OR a.agent_id ILIKE ? OR o.dispatch_id::text=?)", "%"+search+"%", "%"+search+"%", strings.TrimPrefix(search, "remediation-"))
	}
	if err := q.Select("a.agent_id,a.hostname,COALESCE(t.name,'') AS task_name,o.dispatch_id,o.summary,o.seen_at,o.truncated,d.id IS NOT NULL AS job_exists").Order("o.seen_at DESC,o.dispatch_id DESC").Limit(201).Find(&rows).Error; err != nil {
		return err
	}
	more := len(rows) > 200
	if more {
		rows = rows[:200]
	}
	entries := make([]fiber.Map, 0, len(rows))
	partial := false
	for _, r := range rows {
		var meta remediationOutboxSummary
		if json.Unmarshal(r.Summary, &meta) != nil {
			return fiber.NewError(500, "Stored outbox metadata is invalid.")
		}
		stale := time.Since(r.SeenAt) > 2*time.Minute
		partial = partial || r.Truncated
		entries = append(entries, fiber.Map{"agent_id": r.AgentID, "hostname": r.Hostname, "task_name": r.TaskName, "dispatch_id": r.DispatchID, "metadata": meta, "seen_at": r.SeenAt, "stale": stale, "job_exists": r.JobExists, "can_retry": !stale && r.JobExists && meta.RetryKind != "" && principal(c).Can("can_manage_autotasks")})
	}
	return c.JSON(fiber.Map{"entries": entries, "possibly_more": more, "agent_truncated": partial, "limit": 200})
}

func (s *Server) outboxCommand(c fiber.Ctx, manage bool) (string, int64, int64, error) {
	if err := s.outboxOperator(c, manage); err != nil {
		return "", 0, 0, err
	}
	id, err := agentID(c)
	if err != nil {
		return "", 0, 0, err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return "", 0, 0, err
	}
	agent, err := s.agentPK(c, id)
	if err != nil {
		return "", 0, 0, err
	}
	pk, err := identifier(c)
	if err != nil {
		return "", 0, 0, err
	}
	var known bool
	if err := s.DB.WithContext(c.Context()).Raw(`SELECT EXISTS(SELECT 1 FROM qdt_task_dispatch WHERE agent_id=? AND id=?) OR EXISTS(SELECT 1 FROM go_remediation_outbox_status WHERE agent_id=? AND dispatch_id=?)`, agent, pk, agent, pk).Scan(&known).Error; err != nil {
		return "", 0, 0, err
	}
	if !known {
		return "", 0, 0, fiber.ErrNotFound
	}
	return id, agent, pk, nil
}

func (s *Server) outboxRPC(c fiber.Ctx, agent string, payload map[string]any) (*remediationOutboxSnapshot, int, error) {
	if s.NATS == nil {
		return nil, 501, fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), agent, payload, 20*time.Second)
	if err != nil {
		return nil, 503, fiber.NewError(503, "Agent response unavailable; refresh status before retrying.")
	}
	raw, err := json.Marshal(reply)
	if err != nil || len(raw) > 256<<10 {
		return nil, 502, fiber.NewError(502, "Invalid outbox response.")
	}
	var result struct {
		Snapshot remediationOutboxSnapshot `json:"snapshot"`
		Status   int                       `json:"status"`
	}
	if json.Unmarshal(raw, &result) != nil || validateRemediationOutbox(&result.Snapshot, agent) != nil || len(result.Snapshot.Entries) != 1 {
		return nil, 502, fiber.NewError(502, "Invalid outbox response.")
	}
	if result.Status != 200 && result.Status != 409 && result.Status != 502 {
		return nil, 502, fiber.NewError(502, "Invalid outbox response status.")
	}
	return &result.Snapshot, result.Status, nil
}

func (s *Server) refreshRemediationOutbox(c fiber.Ctx) error {
	id, agent, pk, err := s.outboxCommand(c, false)
	if err != nil {
		return err
	}
	snapshot, status, err := s.outboxRPC(c, id, map[string]any{"func": "remediation_outbox_status", "payload": map[string]string{"dispatch_id": strconv.FormatInt(pk, 10)}})
	if err != nil {
		return err
	}
	if snapshot.Entries[0].DispatchID != pk {
		return fiber.NewError(502, "Agent returned another outbox entry.")
	}
	if err := storeRemediationOutbox(s.DB.WithContext(c.Context()), agent, *snapshot); err != nil {
		return err
	}
	return c.Status(status).JSON(fiber.Map{"detail": "Outbox status received.", "truncated": snapshot.Truncated})
}

func (s *Server) retryRemediationOutbox(c fiber.Ctx) error {
	id, agent, pk, err := s.outboxCommand(c, true)
	if err != nil {
		return err
	}
	var input struct {
		Revision *int64 `json:"revision"`
	}
	if c.Bind().JSON(&input) != nil || input.Revision == nil || *input.Revision < 0 || *input.Revision > 9007199254740991 {
		return fiber.ErrBadRequest
	}
	var cached struct {
		Revision int64
		Summary  json.RawMessage
		SeenAt   time.Time
		TaskID   int64
	}
	if err := s.DB.WithContext(c.Context()).Table("go_remediation_outbox_status o").Select("o.revision,o.summary,o.seen_at,d.task_id").Joins("JOIN qdt_task_dispatch d ON d.id=o.dispatch_id AND d.agent_id=o.agent_id AND d.task_id=(o.summary->>'task_id')::bigint").Where("o.agent_id=? AND o.dispatch_id=?", agent, pk).Take(&cached).Error; err != nil {
		return lookupError(err, "Outbox")
	}
	var meta remediationOutboxSummary
	if json.Unmarshal(cached.Summary, &meta) != nil || meta.RetryKind == "" || cached.Revision != *input.Revision || time.Since(cached.SeenAt) > 2*time.Minute {
		return fiber.NewError(409, "Refresh the agent outbox status before retrying.")
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if err := audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: principal(c).User.Username, AgentID: &id, Action: "modify", ObjectType: "remediation_outbox", Message: fmt.Sprintf("Requested stored %s report retry for dispatch %d; no repair start.", meta.RetryKind, pk), BeforeValue: map[string]any{}, AfterValue: map[string]any{"dispatch_id": pk, "revision": *input.Revision, "kind": meta.RetryKind}, DebugInfo: map[string]any{}}); err != nil {
		return err
	}
	snapshot, status, err := s.outboxRPC(c, id, map[string]any{"func": "remediation_outbox_retry", "taskpk": cached.TaskID, "payload": map[string]string{"dispatch_id": strconv.FormatInt(pk, 10), "revision": strconv.FormatInt(*input.Revision, 10)}})
	if err != nil {
		return err
	}
	if snapshot.Entries[0].DispatchID != pk {
		return fiber.NewError(502, "Agent returned another outbox entry.")
	}
	if err := storeRemediationOutbox(s.DB.WithContext(c.Context()), agent, *snapshot); err != nil {
		return err
	}
	return c.Status(status).JSON(fiber.Map{"detail": map[bool]string{true: "Stored report acknowledged; no repair started.", false: "Report delivery not confirmed. Refresh status before another attempt."}[status == 200]})
}
