package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"gorm.io/gorm"
)

var errSNMPTaskUnsafeRepair = errors.New("SNMP task repair requires manual review of the previous agent schedule or an outstanding task attempt")

// ensureSNMPTask is DB-only. The caller owns the transaction; existing native
// Windows synchronization and POSIX scheduled jobs perform all agent I/O later.
func ensureSNMPTask(tx *gorm.DB, siteID, scriptID, agentID int64, apiURL, taskName string, now time.Time) (int64, error) {
	if _, err := readRow(tx, "clients_site", siteID, true); err != nil {
		return 0, err
	}
	var ids []int64
	if err := tx.Table("autotasks_automatedtask t").Joins("JOIN agents_agent a ON a.id=t.agent_id").Where("t.name=? AND a.site_id=?", taskName, siteID).Order("t.id").Limit(1).Pluck("t.id", &ids).Error; err != nil {
		return 0, err
	}
	// Lock agents before tasks, matching the native scheduler's lock order.
	lockIDs := []int64{agentID}
	var oldID int64
	if len(ids) > 0 {
		if err := tx.Table("autotasks_automatedtask").Select("agent_id").Where("id=?", ids[0]).Scan(&oldID).Error; err != nil {
			return 0, err
		}
		lockIDs = append(lockIDs, oldID)
	}
	var locked []int64
	if err := tx.Raw("SELECT id FROM agents_agent WHERE id IN ? ORDER BY id FOR UPDATE", lockIDs).Scan(&locked).Error; err != nil {
		return 0, err
	}
	agent, err := readRow(tx, "agents_agent", agentID, false)
	if err != nil {
		return 0, err
	}
	seen, err := time.Parse(time.RFC3339Nano, checkResultText(agent["last_seen"]))
	if err != nil || int64(checkResultInt(agent["site_id"])) != siteID || agentStatus(&agentListRow{LastSeen: &seen, OfflineTime: int64(checkResultInt(agent["offline_time"])), OverdueTime: int64(checkResultInt(agent["overdue_time"]))}, now) != "online" {
		return 0, errors.New("SNMP probe must be online at the same site")
	}
	platform := checkResultText(agent["plat"])
	if platform != "windows" && platform != "linux" && platform != "darwin" {
		return 0, errors.New("unsupported SNMP probe platform")
	}
	script, err := readRow(tx, "scripts_script", scriptID, false)
	if err != nil {
		return 0, err
	}
	actions := []any{map[string]any{
		"type": "script", "script": scriptID, "name": script["name"], "timeout": 300,
		"script_args": []string{"--url", strings.TrimRight(apiURL, "/"), "--agent-id", "{{agent.agent_id}}"},
		"env_vars":    []string{fmt.Sprintf("QDT_SNMP_API_KEY={{global.snmp_api_key_%d}}", siteID)},
	}}
	raw, err := json.Marshal(actions)
	if err != nil {
		return 0, err
	}
	var taskID int64
	changed := false
	if len(ids) == 0 {
		suffix := make([]byte, 35)
		if _, err := rand.Read(suffix); err != nil {
			return 0, err
		}
		const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
		for i := range suffix {
			suffix[i] = letters[int(suffix[i])%len(letters)]
		}
		result := tx.Raw(`INSERT INTO autotasks_automatedtask(agent_id,name,actions,enabled,collector_all_output,continue_on_error,alert_severity,email_alert,text_alert,dashboard_alert,task_type,win_task_name,run_time_date,daily_interval,task_repetition_interval,task_repetition_duration,stop_task_at_duration_end,remove_if_not_scheduled,run_asap_after_missed,task_instance_policy,task_supported_platforms,managed_by_policy,created_time,modified_time) VALUES(?,?,?::jsonb,true,false,true,'info',false,false,false,'daily',?,?,1,'5M','1D',false,false,false,1,ARRAY['windows'],false,?,?) RETURNING id`, agentID, taskName, string(raw), "TacticalRMM_"+string(suffix), now, now, now).Scan(&taskID)
		if result.Error != nil {
			return 0, result.Error
		}
	} else {
		taskID = ids[0]
		task, err := readRow(tx, "autotasks_automatedtask", taskID, true)
		if err != nil {
			return 0, err
		}
		if int64(checkResultInt(task["agent_id"])) != oldID || checkResultInt(task["policy_id"]) != 0 {
			return 0, errSNMPTaskUnsafeRepair
		}
		if oldID != agentID {
			old, err := readRow(tx, "agents_agent", oldID, false)
			if err != nil {
				return 0, err
			}
			// Name-only deletion cannot safely remove an old Windows schedule while
			// Python/native writers may recreate it. Reject before any task mutation.
			if old["plat"] != "linux" && old["plat"] != "darwin" {
				return 0, errSNMPTaskUnsafeRepair
			}
		}
		var resultRows []map[string]any
		if err := tx.Table("autotasks_taskresult").Where("task_id=?", taskID).Find(&resultRows).Error; err != nil {
			return 0, err
		}
		for _, r := range resultRows {
			if r["sync_status"] == "syncing" || r["sync_status"] == "syncuncertain" || r["sync_status"] == "pendingdeletion" {
				return 0, errSNMPTaskUnsafeRepair
			}
		}
		var blocked bool
		if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM qdt_windows_task_sync_claim WHERE task_id=?)", taskID).Scan(&blocked).Error; err != nil {
			return 0, err
		}
		if blocked {
			return 0, errSNMPTaskUnsafeRepair
		}
		if oldID != agentID {
			for _, r := range resultRows {
				if r["run_status"] == "running" {
					return 0, errSNMPTaskUnsafeRepair
				}
			}
			// A publication without a subsequent callback remains ambiguous, even when
			// an administrator reset TaskResult.run_status. Preserve those durable claims.
			if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM qdt_scheduled_task_claim c LEFT JOIN autotasks_taskresult r ON r.agent_id=c.agent_id AND r.task_id=c.task_id WHERE c.task_id=? AND (c.state IN ('claimed','uncertain') OR (c.state='published' AND (r.last_run IS NULL OR r.last_run<c.claimed_at))))`, taskID).Scan(&blocked).Error; err != nil {
				return 0, err
			}
			if blocked {
				return 0, errSNMPTaskUnsafeRepair
			}
			// Check-remediation dispatch is optional. A deployment without its
			// outbox cannot contain a dispatch claim; errors still fail closed.
			var dispatchAvailable bool
			if err := tx.Raw("SELECT to_regclass('qdt_task_dispatch') IS NOT NULL").Scan(&dispatchAvailable).Error; err != nil {
				return 0, err
			}
			if dispatchAvailable {
				if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM qdt_task_dispatch WHERE task_id=? AND state IN ('claimed','published','uncertain'))", taskID).Scan(&blocked).Error; err != nil {
					return 0, err
				}
				if blocked {
					return 0, errSNMPTaskUnsafeRepair
				}
			}
		}
		var expected any
		if err := json.Unmarshal(raw, &expected); err != nil {
			return 0, err
		}
		// readRow uses JSON numbers; normalize both sides before comparing.
		previousRaw, err := json.Marshal(task["actions"])
		if err != nil {
			return 0, err
		}
		var previous any
		if err := json.Unmarshal(previousRaw, &previous); err != nil {
			return 0, err
		}
		changed = !reflect.DeepEqual(previous, expected) || task["enabled"] != true || oldID != agentID
		if changed {
			if err := tx.Exec("UPDATE autotasks_automatedtask SET agent_id=?,actions=?::jsonb,enabled=true,modified_time=? WHERE id=?", agentID, string(raw), now, taskID).Error; err != nil {
				return 0, err
			}
			if oldID != agentID {
				if err := tx.Exec("DELETE FROM autotasks_taskresult WHERE task_id=? AND agent_id=?", taskID, oldID).Error; err != nil {
					return 0, err
				}
			}
		}
	}
	syncStatus := "synced"
	if platform == "windows" {
		syncStatus = "initial"
	}
	if err := tx.Exec(`INSERT INTO autotasks_taskresult(agent_id,task_id,execution_time,status,sync_status) VALUES(?,?,'0.0000','pending',?) ON CONFLICT(agent_id,task_id) DO NOTHING`, agentID, taskID, syncStatus).Error; err != nil {
		return 0, err
	}
	if changed && platform == "windows" {
		if err := tx.Exec("UPDATE autotasks_taskresult SET sync_status='notsynced' WHERE agent_id=? AND task_id=? AND sync_status='synced'", agentID, taskID).Error; err != nil {
			return 0, err
		}
	}
	return taskID, nil
}
