package httpapi

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type patchTransactionTarget struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Architecture string `json:"architecture"`
	From         string `json:"from"`
	Version      string `json:"version"`
	Revision     int32  `json:"revision"`
	License      string `json:"license,omitempty"`
}
type patchTransactionChange struct {
	Name         string `json:"name"`
	Architecture string `json:"architecture"`
	From         string `json:"from"`
	Version      string `json:"version"`
	Action       string `json:"action"`
}
type patchTransactionPlan struct {
	ID          string                   `json:"id"`
	AgentID     string                   `json:"agent_id"`
	Manager     string                   `json:"manager"`
	CreatedAt   time.Time                `json:"created_at"`
	ExpiresAt   time.Time                `json:"expires_at"`
	Fingerprint string                   `json:"fingerprint"`
	Targets     []patchTransactionTarget `json:"targets"`
	Changes     []patchTransactionChange `json:"changes"`
	Blocked     string                   `json:"blocked"`
}
type patchTransactionReport struct {
	Plan    patchTransactionPlan `json:"plan"`
	State   string               `json:"state"`
	Stage   string               `json:"stage"`
	Log     string               `json:"log"`
	Error   string               `json:"error"`
	Results []struct {
		Name     string `json:"name"`
		Expected string `json:"expected"`
		Actual   string `json:"actual"`
		Success  bool   `json:"success"`
	} `json:"results"`
	NeedsReboot *bool `json:"needs_reboot"`
	Sequence    int64 `json:"sequence"`
}
type patchTransactionRow struct {
	ID              string          `json:"id"`
	AgentID         int64           `json:"-"`
	State           string          `json:"state"`
	Fingerprint     string          `json:"fingerprint"`
	Plan            json.RawMessage `json:"plan" gorm:"type:jsonb"`
	Report          json.RawMessage `json:"report" gorm:"type:jsonb"`
	AgentSequence   int64           `json:"agent_sequence"`
	CreatedAt       time.Time       `json:"created_at"`
	ExpiresAt       time.Time       `json:"expires_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	ApprovedAt      *time.Time      `json:"approved_at"`
	ApprovedBy      string          `json:"approved_by"`
	LicenseAccepted bool            `json:"license_accepted"`
	ContactError    string          `json:"contact_error"`
}

func (patchTransactionRow) TableName() string { return "qdt_patch_run" }

var patchTransactionID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var patchTransactionHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

func patchTransactionActive(state string) bool {
	return state == "dispatching" || state == "running" || state == "uncertain"
}
func (s *Server) registerPatchTransactions(app *fiber.App) {
	base := "/agents/:agent_id/patch-runs"
	guard := require("can_manage_winupdates")
	app.Get(base+"/", s.authenticate, guard, s.listPatchTransactions)
	app.Post(base+"/", s.authenticate, guard, s.previewPatchTransaction)
	app.Get(base+"/:run_id/", s.authenticate, guard, s.readPatchTransaction)
	app.Post(base+"/:run_id/approve/", s.authenticate, guard, s.approvePatchTransaction)
	app.Post(base+"/:run_id/reconcile/", s.authenticate, guard, s.reconcilePatchTransaction)
}
func (s *Server) patchTransactionAgent(c fiber.Ctx) (string, int64, error) {
	id, err := agentID(c)
	if err != nil {
		return "", 0, err
	}
	if err = s.hasPermOnAgent(c, id); err != nil {
		return "", 0, err
	}
	pk, err := s.agentPK(c, id)
	return id, pk, err
}
func decodePatchTransaction(agentID string, reply any, requestErr error) (*patchTransactionReport, error) {
	if requestErr != nil {
		return nil, fiber.NewError(503, "Agent response unavailable; an installation will never be automatically replayed.")
	}
	object, ok := reply.(map[string]any)
	if !ok {
		return nil, fiber.NewError(502, "Invalid patch transaction response.")
	}
	if message, ok := object["error"].(string); ok && object["plan"] == nil {
		return nil, fiber.NewError(409, message)
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	var report patchTransactionReport
	if json.Unmarshal(raw, &report) != nil || report.Plan.AgentID != agentID || !patchTransactionID.MatchString(report.Plan.ID) || !patchTransactionHash.MatchString(report.Plan.Fingerprint) || report.Sequence < 1 {
		return nil, fiber.NewError(502, "Invalid patch transaction identity.")
	}
	if report.Plan.Manager != "apt" && report.Plan.Manager != "dnf" && report.Plan.Manager != "yum" && report.Plan.Manager != "wua" {
		return nil, fiber.NewError(502, "Unsupported transaction manager.")
	}
	switch report.State {
	case "previewed", "running", "succeeded", "failed", "drifted", "uncertain":
	default:
		return nil, fiber.NewError(502, "Invalid patch transaction state.")
	}
	if len(report.Plan.Targets) == 0 || len(report.Plan.Targets) > 100 || len(report.Plan.Changes) == 0 || len(report.Plan.Changes) > 500 || len(report.Log) > 131072 {
		return nil, fiber.NewError(502, "Invalid patch transaction size.")
	}
	if report.Plan.CreatedAt.IsZero() || !report.Plan.ExpiresAt.After(report.Plan.CreatedAt) || report.Plan.ExpiresAt.Sub(report.Plan.CreatedAt) > 16*time.Minute || len(raw) > 1000000 {
		return nil, fiber.NewError(502, "Invalid patch plan lifetime or size.")
	}
	seen := map[string]bool{}
	for _, target := range report.Plan.Targets {
		if target.ID == "" || target.Name == "" || target.Version == "" || seen[target.ID] {
			return nil, fiber.NewError(502, "Invalid patch plan targets.")
		}
		seen[target.ID] = true
	}
	expectedResults := map[string]int{}
	seen = map[string]bool{}
	for _, change := range report.Plan.Changes {
		key := change.Name + ":" + change.Architecture
		if change.Name == "" || change.Architecture == "" || change.Version == "" || seen[key] || (change.Action != "install" && change.Action != "upgrade") {
			return nil, fiber.NewError(502, "Invalid or destructive patch plan change.")
		}
		seen[key] = true
		expectedResults[key+"\x00"+change.Version]++
	}
	if report.Plan.Manager == "wua" {
		expectedResults = map[string]int{}
		for _, target := range report.Plan.Targets {
			expectedResults[target.Name+"\x00"+target.Version]++
		}
	}
	if report.State == "succeeded" {
		expected := len(report.Plan.Changes)
		if report.Plan.Manager == "wua" {
			expected = len(report.Plan.Targets)
		}
		if len(report.Results) != expected {
			return nil, fiber.NewError(502, "Patch success has no verification results.")
		}
		for _, result := range report.Results {
			key := result.Name + "\x00" + result.Expected
			if !result.Success || expectedResults[key] == 0 || strings.TrimPrefix(result.Actual, "0:") != strings.TrimPrefix(result.Expected, "0:") {
				return nil, fiber.NewError(502, "Patch success includes unverified results.")
			}
			expectedResults[key]--
		}
	}
	return &report, nil
}
func patchTransactionAudit(tx *gorm.DB, username, agentID, id, action, state string) error {
	return audit.Write(tx, audit.Entry{Username: username, AgentID: &agentID, Action: action, ObjectType: "patch_run", Message: "Patch transaction " + id + ": " + state, BeforeValue: map[string]any{}, AfterValue: map[string]any{"run_id": id, "state": state}, DebugInfo: map[string]any{}})
}
func (s *Server) previewPatchTransaction(c fiber.Ctx) error {
	agent, pk, err := s.patchTransactionAgent(c)
	if err != nil {
		return err
	}
	var input struct {
		PackageIDs []string `json:"package_ids"`
	}
	if err = c.Bind().JSON(&input); err != nil {
		return fiber.NewError(400, "Invalid package selection.")
	}
	if len(input.PackageIDs) == 0 || len(input.PackageIDs) > 100 {
		return fiber.NewError(400, "Select between 1 and 100 updates.")
	}
	seen := map[string]bool{}
	for _, id := range input.PackageIDs {
		if len(id) == 0 || len(id) > 512 || seen[id] {
			return fiber.NewError(400, "Invalid or duplicate package selection.")
		}
		seen[id] = true
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	ids, _ := json.Marshal(input.PackageIDs)
	reply, requestErr := s.NATS.Request(c.Context(), agent, map[string]any{"func": "patchrun_preview", "payload": map[string]string{"ids": string(ids)}}, 180*time.Second)
	report, err := decodePatchTransaction(agent, reply, requestErr)
	if err != nil {
		return err
	}
	if report.State != "previewed" || !report.Plan.ExpiresAt.After(time.Now()) || report.Plan.ExpiresAt.After(time.Now().Add(16*time.Minute)) {
		return fiber.NewError(502, "Agent preview is not valid for approval.")
	}
	plan, _ := json.Marshal(report.Plan)
	raw, _ := json.Marshal(report)
	row := patchTransactionRow{ID: report.Plan.ID, AgentID: pk, State: "previewed", Fingerprint: report.Plan.Fingerprint, Plan: plan, Report: raw, AgentSequence: report.Sequence, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), ExpiresAt: report.Plan.ExpiresAt}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return patchTransactionAudit(tx, principal(c).User.Username, agent, row.ID, "add", "previewed")
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(row)
}
func (s *Server) loadPatchTransaction(c fiber.Ctx, pk int64) (*patchTransactionRow, error) {
	id := c.Params("run_id")
	if !patchTransactionID.MatchString(id) {
		return nil, fiber.ErrNotFound
	}
	var row patchTransactionRow
	err := s.DB.WithContext(c.Context()).Where("id=? AND agent_id=?", id, pk).Take(&row).Error
	if err != nil {
		return nil, lookupError(err, "PatchRun")
	}
	return &row, nil
}
func (s *Server) listPatchTransactions(c fiber.Ctx) error {
	_, pk, err := s.patchTransactionAgent(c)
	if err != nil {
		return err
	}
	var rows []map[string]any
	err = s.DB.WithContext(c.Context()).Table("qdt_patch_run").Select("id,state,created_at,expires_at,approved_by,updated_at,contact_error,report->>'stage' AS stage,report->>'error' AS error").Where("agent_id=?", pk).Order("created_at DESC").Limit(20).Find(&rows).Error
	if err != nil {
		return err
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	return c.JSON(rows)
}
func claimPatchTransaction(tx *gorm.DB, pk int64, id, hash, username string, acceptLicense bool, now time.Time) (*patchTransactionRow, error) {
	if err := lockCallbackAgent(tx, pk); err != nil {
		return nil, err
	}
	var row patchTransactionRow
	if err := tx.Where("id=? AND agent_id=?", id, pk).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
		return nil, lookupError(err, "PatchRun")
	}
	if row.State != "previewed" {
		return nil, fiber.NewError(409, "This transaction was already submitted; refresh its status.")
	}
	if !now.Before(row.ExpiresAt) {
		return nil, fiber.NewError(410, "Preview expired; create a new transaction.")
	}
	if row.Fingerprint != hash || !patchTransactionHash.MatchString(hash) {
		return nil, fiber.NewError(409, "Preview changed; approval does not match.")
	}
	var plan patchTransactionPlan
	if json.Unmarshal(row.Plan, &plan) != nil {
		return nil, errors.New("stored patch plan is invalid")
	}
	if plan.Blocked != "" {
		return nil, fiber.NewError(409, plan.Blocked)
	}
	for _, target := range plan.Targets {
		if target.License != "" && !acceptLicense {
			return nil, fiber.NewError(400, "Explicit update license approval is required.")
		}
	}
	var active int64
	if err := tx.Model(&patchTransactionRow{}).Where("agent_id=? AND state IN ?", pk, []string{"dispatching", "running", "uncertain"}).Count(&active).Error; err != nil {
		return nil, err
	}
	if active != 0 {
		return nil, fiber.NewError(409, "Another patch transaction is running or requires reconciliation.")
	}
	row.State = "dispatching"
	row.ApprovedBy = username
	row.ApprovedAt = &now
	row.LicenseAccepted = acceptLicense
	row.UpdatedAt = now
	if err := tx.Save(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}
func (s *Server) approvePatchTransaction(c fiber.Ctx) error {
	agent, pk, err := s.patchTransactionAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if !patchTransactionID.MatchString(c.Params("run_id")) {
		return fiber.ErrNotFound
	}
	var input struct {
		Fingerprint   string `json:"fingerprint"`
		AcceptLicense bool   `json:"accept_license"`
	}
	if c.Bind().JSON(&input) != nil {
		return fiber.ErrBadRequest
	}
	var row *patchTransactionRow
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		row, err = claimPatchTransaction(tx, pk, c.Params("run_id"), input.Fingerprint, principal(c).User.Username, input.AcceptLicense, time.Now().UTC())
		if err != nil {
			return err
		}
		return patchTransactionAudit(tx, principal(c).User.Username, agent, row.ID, "modify", "approved")
	})
	if err != nil {
		return err
	}
	reply, requestErr := s.NATS.Request(c.Context(), agent, map[string]any{"func": "patchrun_start", "payload": map[string]string{"id": row.ID, "fingerprint": row.Fingerprint, "accept_license": strconv.FormatBool(row.LicenseAccepted)}}, 10*time.Second)
	report, decodeErr := decodePatchTransaction(agent, reply, requestErr)
	// The durable server claim prevents re-publication even when acknowledgement is lost.
	if decodeErr != nil {
		state := "uncertain"
		if requestErr == nil {
			if object, ok := reply.(map[string]any); ok && object["plan"] == nil && object["error"] != nil {
				state = "failed"
			}
		}
		if err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			finish := tx.Model(&patchTransactionRow{}).Where("id=? AND state='dispatching'", row.ID).Updates(map[string]any{"state": state, "contact_error": decodeErr.Error(), "updated_at": time.Now().UTC()})
			if finish.Error != nil {
				return finish.Error
			}
			if finish.RowsAffected != 0 && state == "failed" {
				return patchTransactionAudit(tx, "agent", agent, row.ID, "modify", state)
			}
			return nil
		}); err != nil {
			return err
		}
	} else if err = s.persistPatchTransaction(c, agent, row, report); err != nil {
		return err
	}
	loaded, err := s.loadPatchTransaction(c, pk)
	if err != nil {
		return err
	}
	return c.Status(202).JSON(loaded)
}
func (s *Server) persistPatchTransaction(c fiber.Ctx, agent string, row *patchTransactionRow, report *patchTransactionReport) error {
	if report.Plan.ID != row.ID || report.Plan.Fingerprint != row.Fingerprint {
		return fiber.NewError(502, "Agent returned a different transaction.")
	}
	if report.State == "previewed" {
		// Reconciliation can atomically revoke this preview before a delayed start arrives.
		return s.DB.WithContext(c.Context()).Model(&patchTransactionRow{}).
			Where("id=? AND agent_sequence<=? AND state IN ?", row.ID, report.Sequence, []string{"dispatching", "uncertain"}).
			Updates(map[string]any{"state": "uncertain", "contact_error": "Agent has not confirmed execution. Reconcile to verify or revoke the unstarted approval.", "updated_at": time.Now().UTC()}).Error
	}
	raw, _ := json.Marshal(report)
	return s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var current patchTransactionRow
		if err := tx.Where("id=?", row.ID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current).Error; err != nil {
			return err
		}
		if report.Sequence <= current.AgentSequence {
			return nil
		}
		previous := current.State
		if !patchTransactionActive(previous) && previous != "previewed" && report.State != previous {
			return nil
		}
		if err := tx.Model(&current).Updates(map[string]any{"state": report.State, "report": json.RawMessage(raw), "agent_sequence": report.Sequence, "contact_error": "", "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		if !patchTransactionActive(report.State) && previous != report.State {
			return patchTransactionAudit(tx, "agent", agent, row.ID, "modify", report.State)
		}
		return nil
	})
}
func (s *Server) refreshPatchTransaction(c fiber.Ctx, reconcile bool) error {
	agent, pk, err := s.patchTransactionAgent(c)
	if err != nil {
		return err
	}
	row, err := s.loadPatchTransaction(c, pk)
	if err != nil {
		return err
	}
	if reconcile && row.State != "uncertain" {
		return fiber.NewError(409, "Only uncertain runs need reconciliation.")
	}
	if patchTransactionActive(row.State) || reconcile {
		if s.NATS == nil {
			return fiber.NewError(501, "Agent messaging is not configured.")
		}
		command := "patchrun_status"
		timeout := 10 * time.Second
		if reconcile {
			command = "patchrun_reconcile"
			timeout = 120 * time.Second
		}
		reply, requestErr := s.NATS.Request(c.Context(), agent, map[string]any{"func": command, "payload": map[string]string{"id": row.ID}}, timeout)
		report, decodeErr := decodePatchTransaction(agent, reply, requestErr)
		if decodeErr != nil {
			if err = s.DB.WithContext(c.Context()).Model(row).Update("contact_error", decodeErr.Error()).Error; err != nil {
				return err
			}
		} else if err = s.persistPatchTransaction(c, agent, row, report); err != nil {
			return err
		}
		row, err = s.loadPatchTransaction(c, pk)
		if err != nil {
			return err
		}
	}
	return c.JSON(row)
}
func (s *Server) readPatchTransaction(c fiber.Ctx) error { return s.refreshPatchTransaction(c, false) }
func (s *Server) reconcilePatchTransaction(c fiber.Ctx) error {
	return s.refreshPatchTransaction(c, true)
}
