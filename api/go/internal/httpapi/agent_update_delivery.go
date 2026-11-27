package httpapi

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"gorm.io/gorm"
)

const agentUpdateRetryDelay = 30 * time.Minute

var windowsUpdateBuild = regexp.MustCompile(`(?i)\bbuild\s+(\d+)`)

func agentUpdateOSCompatible(platform, operatingSystem string) bool {
	if platform != "windows" {
		return true
	}
	// Published QDT Windows executables require PE subsystem version 10.0.
	match := windowsUpdateBuild.FindStringSubmatch(operatingSystem)
	if len(match) != 2 {
		return false
	}
	build, err := strconv.Atoi(match[1])
	return err == nil && build >= 10240
}

type agentUpdateRequester interface {
	Request(context.Context, string, map[string]any, time.Duration) (any, error)
}

type acknowledgedAgentUpdate struct{ bus agentUpdateRequester }

func (p acknowledgedAgentUpdate) Publish(ctx context.Context, id string, payload map[string]any, timeout time.Duration) error {
	reply, err := p.bus.Request(ctx, id, payload, timeout)
	if err != nil {
		return &agentbus.PublishError{Err: err, Ambiguous: true}
	}
	if reply != "ok" && reply != "updaterunning" && reply != "already-current" {
		return errors.New("agent did not accept the update")
	}
	return nil
}

// Callers hold the agent row lock, shared by manual and scheduled update claims.
func pendingAgentUpdateDue(tx *gorm.DB, agentID int64, now time.Time) (int64, bool, error) {
	var pending struct {
		ID          int64
		EntryTime   time.Time
		LastAttempt string
	}
	result := tx.Raw(`SELECT id,entry_time,COALESCE(details->>'last_attempt_at','') AS last_attempt
 FROM logs_pendingaction WHERE agent_id=? AND action_type='agentupdate' AND status='pending'
 ORDER BY id DESC LIMIT 1`, agentID).Scan(&pending)
	if result.Error != nil {
		return 0, false, result.Error
	}
	if result.RowsAffected == 0 {
		return 0, true, nil
	}
	last := pending.EntryTime
	if pending.LastAttempt != "" {
		var err error
		last, err = time.Parse(time.RFC3339Nano, pending.LastAttempt)
		if err != nil {
			return 0, false, errors.New("invalid agent update retry timestamp")
		}
	}
	return pending.ID, !now.Before(last.Add(agentUpdateRetryDelay)), nil
}

func claimAgentUpdate(tx *gorm.DB, agentID, pendingID int64, details []byte, now time.Time) (bool, error) {
	attempt := now.UTC().Format(time.RFC3339Nano)
	var result *gorm.DB
	if pendingID != 0 {
		result = tx.Exec(`UPDATE logs_pendingaction SET details=?::jsonb || jsonb_build_object('last_attempt_at',?::text)
 WHERE id=? AND agent_id=? AND action_type='agentupdate' AND status='pending'`, string(details), attempt, pendingID, agentID)
	} else {
		result = tx.Exec(`INSERT INTO logs_pendingaction(agent_id,entry_time,action_type,status,details)
 VALUES(?,?,'agentupdate','pending',?::jsonb || jsonb_build_object('last_attempt_at',?::text))`, agentID, now, string(details), attempt)
	}
	return result.RowsAffected == 1, result.Error
}
