package httpapi

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) agentDetail(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	row, err := readRow(db, "agents_agent", pk, false)
	if err != nil {
		return lookupError(err, "Agent")
	}
	var meta struct {
		Client, SiteName, Plat, DefaultShell, DefaultShellCustom, TimeZone string
		LastSeen                                                           *time.Time
		OfflineTime, OverdueTime                                           int64
		AlertTemplateID                                                    *int64
	}
	if err := db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id JOIN clients_client cl ON cl.id=s.client_id").
		Select("cl.name AS client,s.name AS site_name,a.plat,a.default_shell,a.default_shell_custom,a.time_zone,a.last_seen,a.offline_time,a.overdue_time,a.alert_template_id").Where("a.id=?", pk).Take(&meta).Error; err != nil {
		return err
	}
	var core struct {
		Terminal        terminalCore `gorm:"embedded"`
		DefaultTimeZone string
	}
	if err := db.Table("core_coresettings").Order("id").Take(&core).Error; err != nil {
		return err
	}
	row["client"], row["site_name"] = meta.Client, meta.SiteName
	row["timezone"] = meta.TimeZone
	if meta.TimeZone == "" {
		row["timezone"] = core.DefaultTimeZone
	}
	row["all_timezones"] = allTimezones
	row["effective_default_shell"] = effectiveTerminalShell(meta.Plat, meta.DefaultShell, meta.DefaultShellCustom, &core.Terminal)
	row["last_seen"] = datetime(meta.LastSeen)
	row["status"] = agentStatus(&agentListRow{LastSeen: meta.LastSeen, OfflineTime: meta.OfflineTime, OverdueTime: meta.OverdueTime}, time.Now())
	wmiJSON, err := json.Marshal(row["wmi_detail"])
	if err != nil {
		return err
	}
	wmi := decodeWMI(wmiJSON)
	if proxmox := agentProxmox(meta.Plat, wmi); proxmox != nil {
		row["proxmox"] = proxmox
	}
	row["cpu_model"], row["local_ips"], row["make_model"] = cpuModel(meta.Plat, wmi), localIPs(meta.Plat, wmi), makeModel(meta.Plat, wmi)
	row["physical_disks"], row["graphics"] = physicalDisks(meta.Plat, wmi), graphics(meta.Plat, wmi)
	var custom struct{ Raw json.RawMessage }
	if err := db.Raw(`SELECT COALESCE(jsonb_agg(jsonb_build_object('id',v.id,'agent',v.agent_id,'field',v.field_id,
 'value',CASE f.type WHEN 'multiple' THEN to_jsonb(v.multiple_value) WHEN 'checkbox' THEN to_jsonb(v.bool_value) ELSE to_jsonb(v.string_value) END) ORDER BY v.id),'[]'::jsonb) AS raw
 FROM agents_agentcustomfield v JOIN core_customfield f ON f.id=v.field_id WHERE v.agent_id=?`, pk).Scan(&custom).Error; err != nil {
		return err
	}
	row["custom_fields"] = custom.Raw
	channels := []int64{}
	if err := db.Table("agents_agent_matrix_channels").Where("agent_id=?", pk).Order("matrixchannel_id").Pluck("matrixchannel_id", &channels).Error; err != nil {
		return err
	}
	row["matrix_channels"] = channels
	var policies struct{ Raw json.RawMessage }
	if err := db.Raw(`SELECT COALESCE(jsonb_agg((to_jsonb(w)-'agent_id'-'policy_id') || jsonb_build_object('agent',w.agent_id,'policy',w.policy_id) ORDER BY w.id),'[]'::jsonb) AS raw FROM winupdate_winupdatepolicy w WHERE w.agent_id=?`, pk).Scan(&policies).Error; err != nil {
		return err
	}
	row["winupdatepolicy"] = policies.Raw
	if err := db.Transaction(func(tx *gorm.DB) error {
		policy, err := effectiveWinUpdatePolicy(tx, id, nil)
		if err == nil {
			row["effective_patch_policy"] = patchPolicyProjection(policy)
		}
		return err
	}); err != nil {
		return err
	}
	applied, err := detailAppliedPolicies(db, pk)
	if err != nil {
		return err
	}
	row["applied_policies"] = applied
	checks, err := s.agentChecks(c.Context(), []int64{pk})
	if err != nil {
		return err
	}
	row["checks"] = checks[pk]
	if meta.AlertTemplateID != nil {
		template, err := readRow(db, "alerts_alerttemplate", *meta.AlertTemplateID, false)
		if err != nil {
			return err
		}
		if err := serializeAlertTemplate(db, template, false); err != nil {
			return err
		}
		row["alert_template"] = template
	} else {
		row["alert_template"] = nil
	}
	delete(row, "alert_template_id")
	renameAlertFields(row, "site", "policy")
	delete(row, "id")
	// readRow returns every column; the USB snapshot is a device list the USB
	// tab fetches on its own and would only bloat this response.
	delete(row, "usb_snapshot")
	return c.JSON(row)
}

func detailAppliedPolicies(db *gorm.DB, pk int64) (map[string]any, error) {
	var candidates []struct {
		Kind     string
		PolicyID *int64
	}
	err := db.Raw(`SELECT candidate.kind,candidate.policy_id FROM agents_agent a
 JOIN clients_site s ON s.id=a.site_id JOIN clients_client c ON c.id=s.client_id
 CROSS JOIN LATERAL (SELECT * FROM core_coresettings ORDER BY id LIMIT 1) cs
 CROSS JOIN LATERAL (VALUES
 ('agent_policy',a.policy_id,false),
 ('site_policy',CASE a.monitoring_type WHEN 'server' THEN s.server_policy_id WHEN 'workstation' THEN s.workstation_policy_id END,a.block_policy_inheritance),
 ('client_policy',CASE a.monitoring_type WHEN 'server' THEN c.server_policy_id WHEN 'workstation' THEN c.workstation_policy_id END,a.block_policy_inheritance OR s.block_policy_inheritance),
 ('default_policy',CASE a.monitoring_type WHEN 'server' THEN cs.server_policy_id WHEN 'workstation' THEN cs.workstation_policy_id END,a.block_policy_inheritance OR s.block_policy_inheritance OR c.block_policy_inheritance)
 ) candidate(kind,policy_id,blocked)
 WHERE a.id=? AND NOT candidate.blocked
 AND NOT EXISTS(SELECT 1 FROM automation_policy_excluded_agents e WHERE e.policy_id=candidate.policy_id AND e.agent_id=a.id)
 AND NOT EXISTS(SELECT 1 FROM automation_policy_excluded_sites e WHERE e.policy_id=candidate.policy_id AND e.site_id=s.id)
 AND NOT EXISTS(SELECT 1 FROM automation_policy_excluded_clients e WHERE e.policy_id=candidate.policy_id AND e.client_id=c.id)`, pk).Scan(&candidates).Error
	if err != nil {
		return nil, err
	}
	out := map[string]any{"agent_policy": nil, "site_policy": nil, "client_policy": nil, "default_policy": nil}
	ids := make([]int64, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.PolicyID != nil {
			ids = append(ids, *candidate.PolicyID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	var policies []AutomationPolicyRow
	if err := db.Table("automation_policy p").Select(automationPolicyFields).Where("p.id IN ?", ids).Find(&policies).Error; err != nil {
		return nil, err
	}
	byID := make(map[int64]AutomationPolicyRow, len(policies))
	for _, policy := range policies {
		byID[policy.ID] = policy
	}
	for _, candidate := range candidates {
		if candidate.PolicyID == nil {
			continue
		}
		policy, exists := byID[*candidate.PolicyID]
		if !exists {
			return nil, gorm.ErrRecordNotFound
		}
		out[candidate.Kind] = policy
	}
	return out, nil
}
