package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const remediationHeader = "X-QDT-Remediation-ID"

type remediationExecution struct {
	ID, AgentID, TaskID, CheckID                 int64
	State                                        string
	ExecutionProtocol                            int
	ExpiresAt                                    time.Time
	StartedAt, TaskFinishedAt, ExecutionDeadline *time.Time
	TaskRetcode                                  *int64
	ResultHash, VerificationHash                 string
	VerificationStartedAt                        *time.Time
	VerifiedAt                                   *time.Time
	VerificationResultHash                       string
}

// Callers hold the agent lock before taking the dispatch lock.
func loadRemediation(tx *gorm.DB, agent int64, raw string) (*remediationExecution, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return nil, fiber.ErrNotFound
	}
	var row remediationExecution
	if err := tx.Table("qdt_task_dispatch").Where("id=? AND agent_id=? AND execution_protocol=1", id, agent).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error; err != nil {
		return nil, lookupError(err, "Remediation")
	}
	return &row, nil
}

func (s *Server) startRemediation(c fiber.Ctx) error {
	agentPK, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	var payload fiber.Map
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		agent, err := readRow(tx, "agents_agent", agentPK, true)
		if err != nil {
			return err
		}
		row, err := loadRemediation(tx, agentPK, c.Params("pk"))
		if err != nil {
			return err
		}
		if !s.TaskDispatchEnabled || agent["maintenance_mode"] == true || row.StartedAt != nil || !slices.Contains([]string{"claimed", "published", "uncertain"}, row.State) || !time.Now().Before(row.ExpiresAt) {
			return fiber.NewError(409, "Remediation start is no longer authorized; never replay actions.")
		}
		if s.AutomationFlowsEnabled {
			var busy bool
			err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM go_automation_flow_run r
			 JOIN go_automation_flow_version v USING(flow_id,version),
			 LATERAL jsonb_each(v.check_snapshots->r.agent_id) n
			 WHERE r.agent_id=? AND r.status IN ('queued','running','waiting','paused','aborting')
			 AND n.value->>'ID'=?)`, c.Params("agentid"), strconv.FormatInt(row.CheckID, 10)).Scan(&busy).Error
			if err != nil {
				return err
			}
			if busy {
				return fiber.NewError(409, "Für diese Prüfung läuft bereits ein Flow.")
			}
		}
		task, err := effectiveAgentTask(tx, agentPK, row.TaskID, c.Params("agentid"), true)
		if err != nil {
			return err
		}
		limits := remediationLimits(task)
		if task["enabled"] != true || int64(checkResultInt(task["assigned_check_id"])) != row.CheckID || !remediationWindow(time.Now(), limits.Start, limits.End) {
			return fiber.NewError(409, "Remediation task or window changed.")
		}
		checks, err := effectiveRunnableChecks(tx, agentPK, c.Params("agentid"))
		if err != nil {
			return err
		}
		var failing, active int64
		if err := tx.Table("checks_checkresult").Where("agent_id=? AND assigned_check_id=? AND status='failing'", agentPK, row.CheckID).Count(&failing).Error; err != nil {
			return err
		}
		if !slices.Contains(checks, row.CheckID) || failing != 1 {
			return fiber.NewError(409, "Check no longer requires remediation.")
		}
		if err := tx.Table("qdt_task_dispatch").Where("agent_id=? AND task_id=? AND id<>? AND started_at IS NOT NULL AND state IN ('executing','verifying','uncertain')", agentPK, row.TaskID, row.ID).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 {
			return fiber.NewError(409, "Previous remediation is still active or uncertain.")
		}
		actions, err := s.taskRunnerActions(tx, agentPK, task["actions"])
		if err != nil {
			return err
		}
		seconds := 0
		for _, action := range actions {
			seconds += checkResultInt(action["timeout"])
		}
		if seconds > 86400 {
			return fiber.NewError(409, "Remediation actions exceed the 24-hour execution limit.")
		}
		now := time.Now().UTC()
		if err := tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"state": "executing", "started_at": now, "execution_deadline": now.Add(time.Duration(seconds)*time.Second + 5*time.Minute), "finished_at": nil, "last_error": "Agent claimed execution; completion pending."}).Error; err != nil {
			return err
		}
		payload = fiber.Map{"id": row.TaskID, "enabled": true, "continue_on_error": task["continue_on_error"], "task_actions": actions}
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(payload)
}

func remediationDigest(value any) string {
	raw, _ := json.Marshal(value)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

// Result and legacy task history commit in the same transaction. Retries cannot add history twice.
func completeRemediationTask(tx *gorm.DB, agent, task int64, raw string, output taskRunnerOutput) (bool, error) {
	row, err := loadRemediation(tx, agent, raw)
	if err != nil {
		return false, err
	}
	if row.TaskID != task {
		return false, fiber.ErrNotFound
	}
	hash := remediationDigest(output)
	if row.TaskFinishedAt != nil {
		if row.ResultHash != hash {
			return false, fiber.NewError(409, "Conflicting remediation completion.")
		}
		return true, nil
	}
	// An immutable buffered completion may arrive after a restart and observation timeout.
	if row.StartedAt == nil || !slices.Contains([]string{"executing", "uncertain"}, row.State) || row.ExecutionDeadline == nil {
		return false, fiber.NewError(409, "Remediation has no active execution claim.")
	}
	now := time.Now().UTC()
	err = tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"state": "verifying", "task_finished_at": now, "task_retcode": output.Retcode, "result_hash": hash, "execution_deadline": now.Add(10 * time.Minute), "last_error": "Agent confirmed completion; targeted check pending."}).Error
	return false, err
}

func remediationCheckPayload(tx *gorm.DB, agent, check int64) (map[string]any, error) {
	var record struct{ Payload json.RawMessage }
	if err := tx.Table("checks_check").Select("to_jsonb(checks_check) AS payload").Where("id=?", check).Take(&record).Error; err != nil {
		return nil, err
	}
	payload, err := runnerCheckPayload(tx, agent, record.Payload)
	if err != nil {
		return nil, err
	}
	// The verification observes service state; it must not start another repair.
	payload["restart_if_stopped"] = false
	return payload, nil
}

func (s *Server) remediationCheck(c fiber.Ctx) error {
	agentPK, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	var payload map[string]any
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if _, err := readRow(tx, "agents_agent", agentPK, true); err != nil {
			return err
		}
		row, err := loadRemediation(tx, agentPK, c.Params("pk"))
		if err != nil {
			return err
		}
		// A deferred completion can still request its first fresh check; never restart a claimed check.
		if row.TaskFinishedAt != nil && row.VerificationStartedAt == nil && row.ExecutionDeadline != nil &&
			(row.State == "uncertain" || (row.State == "verifying" && !time.Now().Before(*row.ExecutionDeadline))) {
			deadline := time.Now().UTC().Add(10 * time.Minute)
			if err := tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"state": "verifying", "execution_deadline": deadline, "finished_at": nil}).Error; err != nil {
				return err
			}
			row.State, row.ExecutionDeadline = "verifying", &deadline
		}
		if row.State != "verifying" || row.TaskFinishedAt == nil || row.ExecutionDeadline == nil || !time.Now().Before(*row.ExecutionDeadline) {
			return fiber.NewError(409, "Remediation is not awaiting verification.")
		}
		checks, err := effectiveRunnableChecks(tx, agentPK, c.Params("agentid"))
		if err != nil {
			return err
		}
		if !slices.Contains(checks, row.CheckID) {
			return fiber.ErrNotFound
		}
		payload, err = remediationCheckPayload(tx, agentPK, row.CheckID)
		if err != nil {
			return err
		}
		hash := remediationDigest(payload)
		if row.VerificationStartedAt != nil && row.VerificationHash != hash {
			return fiber.NewError(409, "Verification check changed.")
		}
		if row.VerificationStartedAt == nil {
			now := time.Now().UTC()
			seconds := max(checkResultInt(payload["timeout"]), 60)
			if seconds > 86400 {
				return fiber.NewError(409, "Verification check timeout exceeds 24 hours.")
			}
			if err := tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"verification_started_at": now, "verification_hash": hash, "execution_deadline": now.Add(time.Duration(seconds)*time.Second + 2*time.Minute)}).Error; err != nil {
				return err
			}
		}
		payload["nushell_enable_config"] = s.NushellEnableConfig
		payload["deno_default_permissions"] = s.DenoDefaultPermissions
		return nil
	})
	if err != nil {
		return err
	}
	return c.JSON(payload)
}

func replayedRemediationCheck(tx *gorm.DB, agent, check int64, raw, hash string) (bool, error) {
	row, err := loadRemediation(tx, agent, raw)
	if err != nil {
		return false, err
	}
	if row.CheckID != check {
		return false, fiber.ErrNotFound
	}
	if row.VerifiedAt == nil {
		return false, nil
	}
	if row.VerificationResultHash == "" || row.VerificationResultHash != hash {
		return false, fiber.NewError(409, "Conflicting remediation verification.")
	}
	return true, nil
}

func finishRemediationCheck(tx *gorm.DB, agent, check int64, raw, status, resultHash string, now time.Time) error {
	row, err := loadRemediation(tx, agent, raw)
	if err != nil {
		return err
	}
	if row.CheckID != check {
		return fiber.ErrNotFound
	}
	if row.State != "verifying" || row.TaskFinishedAt == nil || row.VerificationStartedAt == nil || row.ExecutionDeadline == nil || !now.Before(*row.ExecutionDeadline) {
		return fiber.NewError(409, "No targeted verification is active.")
	}
	payload, err := remediationCheckPayload(tx, agent, check)
	if err != nil {
		return err
	}
	if remediationDigest(payload) != row.VerificationHash {
		return fiber.NewError(409, "Verification check changed; result cannot confirm remediation.")
	}
	state, message := "not_recovered", "Targeted check did not pass after confirmed task completion."
	if status == "passing" {
		state, message = "succeeded", "Agent completion and targeted passing check confirmed."
	}
	if row.TaskRetcode == nil || *row.TaskRetcode != 0 {
		state, message = "failed", "Agent reported task failure; targeted check result retained separately."
	}
	return tx.Table("qdt_task_dispatch").Where("id=?", row.ID).Updates(map[string]any{"state": state, "verified_at": now, "verification_status": status, "verification_result_hash": resultHash, "finished_at": now, "last_error": message}).Error
}
