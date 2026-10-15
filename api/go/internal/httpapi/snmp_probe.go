package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Readiness compares the managed launcher scripts to the payloads shipped with
// this release. Scheduled polling runs qdt-snmp-probe; these scripts only locate it.
const (
	snmpProbeWindowsSHA256 = "2e883711684a895cbd60f4d313db10c154794f9b4740863c370d72af8b85cecb"
	snmpProbeUnixSHA256    = "aa6da1beda83937207f13249e776ee61fbbfa74378a2db04aabb46d505ef425c"
)

func snmpProbeScriptCurrent(body, shell string) bool {
	digest := sha256.Sum256([]byte(body))
	sum := hex.EncodeToString(digest[:])
	switch shell {
	case "cmd":
		return sum == snmpProbeWindowsSHA256
	case "shell":
		return sum == snmpProbeUnixSHA256
	default:
		return false
	}
}

func snmpProbeLauncher(platform string) (name, shell, body string, ok bool) {
	switch platform {
	case "windows":
		return "QDT SNMP Poller Windows", "cmd", snmpProvisionWindows, true
	case "linux", "darwin":
		return "QDT SNMP Poller Unix", "shell", snmpProvisionUnix, true
	default:
		return "", "", "", false
	}
}

func snmpProbeArgsReady(actions json.RawMessage, siteID int64) bool {
	var entries []map[string]any
	if json.Unmarshal(actions, &entries) != nil || len(entries) != 1 {
		return false
	}
	key := fmt.Sprintf("QDT_SNMP_API_KEY={{global.snmp_api_key_%d}}", siteID)
	env, ok := entries[0]["env_vars"].([]any)
	if !ok {
		return false
	}
	for _, item := range env {
		if value, ok := item.(string); ok && value == key {
			return true
		}
	}
	return false
}

func (s *Server) snmpSiteProbe(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	if err := hasPermOnObject(db, c, true, id); err != nil {
		return err
	}
	var siteCount int64
	if err := db.Table("clients_site").Where("id = ?", id).Count(&siteCount).Error; err != nil {
		return err
	}
	if siteCount == 0 {
		return lookupError(gorm.ErrRecordNotFound, "Site")
	}
	return s.snmpProbeStatus(c, id, nil)
}

func (s *Server) snmpProbeStatus(c fiber.Ctx, id int64, assigned *int64) error {
	db := s.DB.WithContext(c.Context())
	agents := []agentListRow{}
	if err := db.Table("agents_agent").Select("id, hostname, monitoring_type, last_seen, offline_time, overdue_time, plat").
		Where("site_id = ?", id).Order("hostname").Find(&agents).Error; err != nil {
		return err
	}
	now := time.Now()
	choices := []fiber.Map{}
	var candidate *agentListRow
	for i := range agents {
		agent := &agents[i]
		online := agentStatus(agent, now) == "online"
		choices = append(choices, fiber.Map{"id": agent.ID, "hostname": agent.Hostname, "online": online})
		if online && (candidate == nil || agent.MonitoringType < candidate.MonitoringType) {
			candidate = agent
		}
	}
	var task struct {
		ID      int64
		AgentID int64
		Enabled bool
		Actions json.RawMessage
	}
	taskName := "QDT SNMP Poller"
	if assigned != nil {
		var count int64
		if err := db.Table("autotasks_automatedtask").Where("name=? AND agent_id=?", taskName, *assigned).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			taskName = fmt.Sprintf("QDT SNMP Poller - Agent %d", *assigned)
		}
	}
	if err := db.Table("autotasks_automatedtask t").Select("t.id, t.agent_id, t.enabled, t.actions").
		Joins("JOIN agents_agent a ON a.id = t.agent_id").Where("t.name = ? AND a.site_id = ?", taskName, id).
		Order("t.id").Limit(1).Find(&task).Error; err != nil {
		return err
	}
	var configured *agentListRow
	if task.ID != 0 {
		candidate = nil // A configured offline poller must not imply a working replacement.
		for i := range agents {
			if agents[i].ID == task.AgentID {
				configured = &agents[i]
				if agentStatus(configured, now) == "online" {
					candidate = configured
				}
				break
			}
		}
	}
	platform := ""
	if configured != nil {
		platform = configured.Plat
	} else if candidate != nil {
		platform = candidate.Plat
	} else if assigned != nil {
		for i := range agents {
			if agents[i].ID == *assigned {
				platform = agents[i].Plat
				break
			}
		}
	}
	var script struct {
		ID           int64
		ScriptBody   string
		Shell        string
		ExpectedName string
	}
	if name, shell, _, ok := snmpProbeLauncher(platform); ok {
		script.ExpectedName = name
		if err := db.Table("scripts_script").Select("id, script_body, shell").Where("name = ? AND category = ?", name, "QDT").
			Order("id").Limit(1).Find(&script).Error; err != nil {
			return err
		}
		_ = shell
	}
	var key struct {
		ID    int64
		Ready bool
	}
	if err := db.Table("accounts_apikey k").Select(`k.id, ((k.expiration IS NULL OR k.expiration > ?) AND
		EXISTS (SELECT 1 FROM core_globalkvstore v WHERE v.name = ? AND v.value = k.key)) AS ready`, now, fmt.Sprintf("snmp_api_key_%d", id)).
		Joins("JOIN accounts_user u ON u.id = k.user_id").Where("k.name = ? AND u.is_active", fmt.Sprintf("snmp-probe-%d", id)).
		Order("k.id").Limit(1).Find(&key).Error; err != nil {
		return err
	}
	scriptReady := script.ID != 0 && snmpProbeScriptCurrent(script.ScriptBody, script.Shell)
	ready := scriptReady && key.Ready && task.ID != 0 && task.Enabled &&
		configured != nil && (assigned == nil || task.AgentID == *assigned) && agentStatus(configured, now) == "online" && snmpProbeArgsReady(task.Actions, id)
	out := fiber.Map{"agents": choices, "agent_id": nil, "script": scriptReady, "api_key": key.Ready,
		"needs_repair": !ready, "online_agent": nil, "task": nil}
	if assigned != nil {
		candidate = nil
		for i := range agents {
			if agents[i].ID == *assigned {
				candidate = &agents[i]
				break
			}
		}
	}
	if candidate != nil {
		out["online_agent"] = candidate.Hostname
	}
	if task.ID != 0 && configured != nil {
		out["agent_id"] = task.AgentID
		out["task"] = fiber.Map{"enabled": task.Enabled, "agent": configured.Hostname}
	}
	return c.JSON(out)
}
