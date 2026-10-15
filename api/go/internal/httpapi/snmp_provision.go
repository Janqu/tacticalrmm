package httpapi

import (
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

//go:embed payloads/snmp_probe_windows.cmd
var snmpProvisionWindows string

//go:embed payloads/snmp_probe_unix.sh
var snmpProvisionUnix string

func (s *Server) registerSNMPProvision(app *fiber.App) {
	site := "/qdt_snmp/sites/:pk<regex(^[0-9]+$)>/probe/"
	device := "/qdt_snmp/devices/:pk<regex(^[0-9]+$)>/probe/"
	app.Post(site, s.authenticate, require("can_manage_sites"), require("can_run_scripts"), s.provisionSNMPSite)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, device, s.authenticate, require("can_list_sites"), s.snmpDeviceProbe)
	app.Post(device, s.authenticate, require("can_manage_sites"), require("can_run_scripts"), s.snmpDeviceProbe)
}

func (s *Server) provisionSNMPSite(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	if err := hasPermOnObject(db, c, true, id); err != nil {
		return err
	}
	if _, err := loadOrg(db, true, id, false); err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var selected int64
	if raw, ok := input["agent_id"]; ok {
		var messages []string
		selected, messages = positiveIntegerField(raw)
		if (len(messages) == 0 && selected < 1) || (len(messages) > 0 && messages[0] == "Ensure this value is greater than or equal to 0.") {
			messages = []string{"Ensure this value is greater than or equal to 1."}
		}
		if len(messages) > 0 {
			return validationError{"agent_id": messages}
		}
	}
	if err := s.ensureSNMPProbe(c, id, 0, selected); err != nil {
		return snmpProvisionResponseError(c, err)
	}
	return s.snmpProbeStatus(c, id, nil)
}

func (s *Server) snmpDeviceProbe(c fiber.Ctx) error {
	if err := snmpHuman(c); err != nil {
		return err
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var siteID int64
	if err := db.Table("qdt_snmp_snmpdevice").Select("site_id").Where("id=?", id).Take(&siteID).Error; err != nil {
		return lookupError(err, "SnmpDevice")
	}
	if err := hasPermOnObject(db, c, true, siteID); err != nil {
		return err
	}
	row, err := s.snmpDevice(c, id)
	if err != nil {
		return err
	}
	if c.Method() == fiber.MethodPost {
		if err := s.ensureSNMPProbe(c, row.Site, id, 0); err != nil {
			return snmpProvisionResponseError(c, err)
		}
		row, err = s.snmpDevice(c, id)
		if err != nil {
			return err
		}
	}
	return s.snmpProbeStatus(c, row.Site, row.ProbeAgent)
}

type snmpProvisionAgent struct {
	ID, SiteID                              int64
	AgentID, Hostname, MonitoringType, Plat string
	LastSeen                                *time.Time
	OfflineTime, OverdueTime                int64
}

func (a snmpProvisionAgent) online(now time.Time) bool {
	return agentStatus(&agentListRow{LastSeen: a.LastSeen, OfflineTime: a.OfflineTime, OverdueTime: a.OverdueTime}, now) == "online"
}

func (s *Server) ensureSNMPProbe(c fiber.Ctx, siteID, deviceID, selected int64) error {
	if s.Cache == nil {
		return fiber.NewError(503, "Django cache is required for probe identity repair.")
	}
	if err := s.Cache.Ping(c.Context()).Err(); err != nil {
		return err
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		local := *s
		local.DB = tx
		var assigned *int64
		if deviceID != 0 {
			if _, err := readRow(tx, "qdt_snmp_snmpdevice", deviceID, true); err != nil {
				return lookupError(err, "SNMP device")
			}
			device, err := local.snmpDevice(c, deviceID)
			if err != nil {
				return err
			}
			siteID, assigned = device.Site, device.ProbeAgent
			if assigned != nil {
				selected = *assigned
			}
		}
		if err := hasPermOnObject(tx, c, true, siteID); err != nil {
			return err
		}
		site, err := loadOrg(tx, true, siteID, true)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		var agents []snmpProvisionAgent
		query := tx.Table("agents_agent").Select("id,site_id,agent_id,hostname,monitoring_type,plat,last_seen,offline_time,overdue_time").Where("site_id=?", siteID)
		if selected != 0 {
			query = query.Where("id=?", selected)
		}
		if err := query.Order("monitoring_type,id").Find(&agents).Error; err != nil {
			return err
		}
		if selected != 0 && len(agents) == 0 {
			return lookupError(gorm.ErrRecordNotFound, "Agent")
		}
		var chosen *snmpProvisionAgent
		var configured int64
		if selected == 0 {
			if err := tx.Table("autotasks_automatedtask t").Joins("JOIN agents_agent a ON a.id=t.agent_id").Where("t.name=? AND a.site_id=?", "QDT SNMP Poller", siteID).Select("t.agent_id").Order("t.id").Limit(1).Scan(&configured).Error; err != nil {
				return err
			}
		}
		for i := range agents {
			a := &agents[i]
			if !a.online(now) {
				continue
			}
			if chosen == nil || a.ID == configured {
				chosen = a
			}
			if a.ID == configured {
				break
			}
		}
		if chosen == nil {
			if assigned != nil {
				return fiber.NewError(400, "The selected device probe must be online at the same site.")
			}
			return fiber.NewError(400, fmt.Sprintf("no online agent at %s to run the poller on", site.Name))
		}
		if err := local.hasPermOnAgent(c, chosen.AgentID); err != nil {
			return err
		}
		var locked snmpProvisionAgent
		if err := tx.Raw("SELECT id,site_id,agent_id,plat,last_seen,offline_time,overdue_time FROM agents_agent WHERE id=? FOR SHARE", chosen.ID).Scan(&locked).Error; err != nil {
			return err
		}
		if locked.ID == 0 || locked.SiteID != siteID || !locked.online(now) {
			return fiber.NewError(409, "Probe agent changed; retry provisioning.")
		}
		apiURL, err := installerURL(s.AgentAPIURL)
		if err != nil {
			return err
		}
		if err := ensureSNMPProvisionIdentity(tx, siteID, now); err != nil {
			return err
		}
		scriptID, err := ensureSNMPProvisionScript(tx, locked.Plat, now)
		if err != nil {
			return err
		}
		name := "QDT SNMP Poller"
		if assigned != nil {
			var count int64
			if err := tx.Table("autotasks_automatedtask").Where("name=? AND agent_id=?", name, *assigned).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				name = fmt.Sprintf("QDT SNMP Poller - Agent %d", *assigned)
			}
		}
		_, err = ensureSNMPTask(tx, siteID, scriptID, chosen.ID, apiURL, name, now)
		return err
	})
	if errors.Is(err, errSNMPTaskUnsafeRepair) {
		return fiber.NewError(409, errSNMPTaskUnsafeRepair.Error())
	}
	if errors.Is(err, errSNMPProvisionIdentityConflict) {
		return fiber.NewError(409, errSNMPProvisionIdentityConflict.Error())
	}
	if err != nil {
		return err
	}
	// Match Django Role.save after commit; cached broad permissions must not survive a repair.
	return s.Cache.Del(c.Context(), fmt.Sprintf(":1:role_snmp-probe-%d", siteID)).Err()
}

func (s *Server) snmpProvisionWarning(c fiber.Ctx, row snmpDeviceRow) string {
	if row.ProbeAgent == nil {
		var count int64
		err := s.DB.WithContext(c.Context()).Table("autotasks_automatedtask t").Joins("JOIN agents_agent a ON a.id=t.agent_id").Where("t.name=? AND a.site_id=?", "QDT SNMP Poller", row.Site).Count(&count).Error
		if err != nil {
			return "Poller setup failed; check the selected agent."
		}
		if count > 0 {
			return ""
		}
	}
	if !principal(c).Can("can_run_scripts") {
		return "Poller setup requires can_run_scripts permission."
	}
	err := s.ensureSNMPProbe(c, row.Site, row.ID, 0)
	if err == nil {
		return ""
	}
	if problem, ok := err.(*fiber.Error); ok {
		if problem.Code == 403 {
			return "No permission to run this poller agent."
		}
		if problem.Code == 400 || problem.Code == 409 {
			return problem.Message
		}
	}
	return "Poller setup failed; check the selected agent."
}

func snmpProvisionResponseError(c fiber.Ctx, err error) error {
	if problem, ok := err.(*fiber.Error); ok && problem.Code == 400 {
		return c.Status(400).JSON(problem.Message)
	}
	return err
}
