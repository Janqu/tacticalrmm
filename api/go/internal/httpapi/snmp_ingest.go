package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type snmpPollDevice struct {
	ID, SiteID                                 int64
	Name, IP, DeviceType, SiteName, ClientName string
	Thresholds                                 string
}

type snmpPollReading struct {
	DeviceID  int64
	Metric    string
	Value     *float64
	Text      *string
	Timestamp time.Time
}

const snmpProbeAssignment = `d.enabled AND d.site_id=? AND (d.probe_agent_id=? OR (d.probe_agent_id IS NULL AND ?=(SELECT t.agent_id FROM autotasks_automatedtask t JOIN agents_agent a ON a.id=t.agent_id WHERE t.name='QDT SNMP Poller' AND a.site_id=? ORDER BY t.id LIMIT 1)))`

func snmpScopedDeviceIDs(db *gorm.DB, agent snmpProbeAgent) ([]int64, error) {
	var ids []int64
	err := db.Table("qdt_snmp_snmpdevice d").Where(snmpProbeAssignment, agent.SiteID, agent.ID, agent.ID, agent.SiteID).Pluck("d.id", &ids).Error
	return ids, err
}

func (s *Server) ingestSNMPProbe(c fiber.Ctx) error {
	agent, err := s.snmpProbeScope(c)
	if err != nil {
		return err
	}
	rows, problems := parseSNMPIngest(c.Body())
	if problems != nil {
		return c.Status(400).JSON(problems)
	}
	ids := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if seen[row.ID] {
			return c.Status(400).JSON("duplicate device ids in poll")
		}
		seen[row.ID] = true
		ids = append(ids, row.ID)
	}
	db := s.DB.WithContext(c.Context())
	scoped, err := snmpScopedDeviceIDs(db, agent)
	if err != nil {
		return err
	}
	allowed := make(map[int64]bool, len(scoped))
	for _, id := range scoped {
		allowed[id] = true
	}
	unknown := []string{}
	for _, id := range ids {
		if !allowed[id] {
			unknown = append(unknown, fmt.Sprint(id))
		}
	}
	if len(unknown) > 0 {
		return c.Status(400).JSON("unknown or disabled device ids for this site: [" + strings.Join(unknown, ", ") + "]")
	}
	raised := []string{}
	readings := make([]snmpPollReading, 0)
	now := time.Now().UTC()
	err = db.Transaction(func(tx *gorm.DB) error {
		if len(ids) == 0 {
			return nil
		}
		// The credential identity is tied to the probe's site. Hold that binding
		// stable until all device state and notification origins commit.
		var currentAgent snmpProbeAgent
		if err := tx.Raw("SELECT id,site_id FROM agents_agent WHERE id=? FOR SHARE", agent.ID).Scan(&currentAgent).Error; err != nil {
			return err
		}
		if currentAgent.ID != agent.ID || currentAgent.SiteID != agent.SiteID {
			return alertActionError("device scope changed; retry the poll")
		}
		// Lock in stable order, shared with Django ingest; then re-read assignment
		// after waiting so a concurrent device move cannot authorize stale writes.
		var devices []snmpPollDevice
		if err := tx.Raw(`SELECT d.id,d.site_id,d.name,d.ip,d.device_type,d.thresholds::text AS thresholds,st.name AS site_name,cl.name AS client_name FROM qdt_snmp_snmpdevice d JOIN clients_site st ON st.id=d.site_id JOIN clients_client cl ON cl.id=st.client_id WHERE d.id IN ? ORDER BY d.id FOR UPDATE OF d`, ids).Scan(&devices).Error; err != nil {
			return err
		}
		current, err := snmpScopedDeviceIDs(tx, agent)
		if err != nil {
			return err
		}
		permitted := map[int64]bool{}
		for _, id := range current {
			permitted[id] = true
		}
		byID := map[int64]snmpPollDevice{}
		for _, device := range devices {
			byID[device.ID] = device
		}
		for _, row := range rows {
			device, found := byID[row.ID]
			if !found || !permitted[row.ID] {
				return alertActionError("device scope changed; retry the poll")
			}
			values := map[string]any{}
			if row.Reachable {
				values["last_seen"] = now
				values["last_error"] = nil
				if row.ModelName != nil && *row.ModelName != "" {
					values["model_name"] = *row.ModelName
				}
				if row.Serial != nil && *row.Serial != "" {
					values["serial"] = *row.Serial
				}
				if device.DeviceType == "switch" && row.SwitchSnapshot != nil {
					var snapshot map[string]json.RawMessage
					if err := json.Unmarshal(row.SwitchSnapshot, &snapshot); err != nil {
						return err
					}
					snapshot["collected_at"], _ = json.Marshal(now.Format("2006-01-02T15:04:05.000000+00:00"))
					raw, err := json.Marshal(snapshot)
					if err != nil {
						return err
					}
					values["switch_snapshot"] = gorm.Expr("?::jsonb", string(raw))
				}
			} else {
				values["last_error"] = "unreachable"
				if row.Error != nil && *row.Error != "" {
					values["last_error"] = *row.Error
				}
			}
			if err := tx.Table("qdt_snmp_snmpdevice").Where("id=?", row.ID).Updates(values).Error; err != nil {
				return err
			}
			metrics := row.Metrics
			if !row.Reachable {
				metrics = nil
			}
			for _, metric := range metrics {
				readings = append(readings, snmpPollReading{DeviceID: row.ID, Metric: metric.Name, Value: metric.Value, Timestamp: now})
			}
			messages, err := s.evaluateSNMPPoll(tx, device, metrics, row.Reachable, now)
			if err != nil {
				return err
			}
			raised = append(raised, messages...)
		}
		if len(readings) > 0 {
			return tx.Table("qdt_snmp_snmpreading").CreateInBatches(readings, 500).Error
		}
		return nil
	})
	if problem, ok := err.(alertActionError); ok {
		return c.Status(400).JSON(string(problem))
	}
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"devices": len(rows), "readings": len(readings), "alerts": raised})
}
