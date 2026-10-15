package httpapi

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

type ClientSiteCheckRefreshStats struct {
	Agents         int   `json:"agents"`
	Sites          int   `json:"sites"`
	Clients        int   `json:"clients"`
	ChangedSites   int64 `json:"changed_sites"`
	ChangedClients int64 `json:"changed_clients"`
	DryRun         bool  `json:"dry_run"`
	AlreadyRunning bool  `json:"already_running"`
}

type clientSiteCheckFlags struct {
	Error   bool `json:"error"`
	Warning bool `json:"warning"`
}

func (f clientSiteCheckFlags) merge(other clientSiteCheckFlags) clientSiteCheckFlags {
	return clientSiteCheckFlags{Error: f.Error || other.Error, Warning: f.Warning || other.Warning}
}

// RefreshClientSiteChecks replaces cache_db_fields_task's database badges. Go
// already reads agent check summaries live, so no Django pickle cache is written.
// Maintenance skips only that agent; error/warning flags are order-independent,
// fixing the old Python early-break and warning-suppresses-task-error behavior.
func (s *Server) RefreshClientSiteChecks(ctx context.Context, now time.Time, dryRun bool) (ClientSiteCheckRefreshStats, error) {
	stats := ClientSiteCheckRefreshStats{DryRun: dryRun}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", int64(0x5144544241444745)).Scan(&locked).Error; err != nil {
			return err
		}
		if !locked {
			stats.AlreadyRunning = true
			return nil
		}
		var sites []struct{ ID, ClientID int64 }
		if err := tx.Table("clients_site").Select("id,client_id").Order("id").Find(&sites).Error; err != nil {
			return err
		}
		var clients []int64
		if err := tx.Table("clients_client").Order("id").Pluck("id", &clients).Error; err != nil {
			return err
		}
		siteFlags, clientFlags := map[int64]clientSiteCheckFlags{}, map[int64]clientSiteCheckFlags{}
		for _, site := range sites {
			siteFlags[site.ID] = clientSiteCheckFlags{}
		}
		for _, id := range clients {
			clientFlags[id] = clientSiteCheckFlags{}
		}
		stats.Sites, stats.Clients = len(sites), len(clients)
		var agents []struct {
			ID, SiteID                                                 int64
			MaintenanceMode                                            bool
			OverdueEmailAlert, OverdueTextAlert, OverdueDashboardAlert bool
			LastSeen                                                   *time.Time
			OfflineTime, OverdueTime                                   int64
		}
		if err := tx.Table("agents_agent").Select("id,site_id,maintenance_mode,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,last_seen,offline_time,overdue_time").Order("id").Find(&agents).Error; err != nil {
			return err
		}
		stats.Agents = len(agents)
		for start := 0; start < len(agents); start += 500 {
			chunk := agents[start:min(start+500, len(agents))]
			ids := []int64{}
			for _, agent := range chunk {
				if !agent.MaintenanceMode {
					ids = append(ids, agent.ID)
				}
			}
			checks, err := agentCheckSummaries(tx, ids)
			if err != nil {
				return err
			}
			tasks, err := batchFailingTaskFlags(tx, ids)
			if err != nil {
				return err
			}
			for _, agent := range chunk {
				if agent.MaintenanceMode {
					continue
				}
				flags := tasks[agent.ID]
				summary := checks[agent.ID]
				flags.Warning = flags.Warning || checkResultInt(summary["warning"]) > 0
				flags.Error = flags.Error || checkResultInt(summary["failing"]) > 0
				if agent.OverdueEmailAlert || agent.OverdueTextAlert || agent.OverdueDashboardAlert {
					flags.Error = flags.Error || agentStatus(&agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime, OverdueTime: agent.OverdueTime}, now) == "overdue"
				}
				siteFlags[agent.SiteID] = siteFlags[agent.SiteID].merge(flags)
			}
		}
		for _, site := range sites {
			clientFlags[site.ClientID] = clientFlags[site.ClientID].merge(siteFlags[site.ID])
		}
		var err error
		stats.ChangedSites, err = writeClientSiteCheckFlags(tx, "clients_site", siteFlags, dryRun)
		if err != nil {
			return err
		}
		stats.ChangedClients, err = writeClientSiteCheckFlags(tx, "clients_client", clientFlags, dryRun)
		return err
	})
	return stats, err
}

func batchFailingTaskFlags(db *gorm.DB, ids []int64) (map[int64]clientSiteCheckFlags, error) {
	out := map[int64]clientSiteCheckFlags{}
	if len(ids) == 0 {
		return out, nil
	}
	contexts, err := batchAgentPolicies(db, ids)
	if err != nil {
		return nil, err
	}
	policies := map[int64]map[int64]bool{}
	platforms := map[int64]string{}
	for _, agent := range contexts {
		platforms[agent.ID] = agent.Platform
		policies[agent.ID] = map[int64]bool{}
		for _, policy := range agent.Policies {
			policies[agent.ID][policy.ID] = true
		}
	}
	var rows []struct {
		AgentID           int64
		OwnerID, PolicyID *int64
		Severity          string
		Platforms         json.RawMessage
	}
	if err := db.Table("autotasks_taskresult r").Joins("JOIN autotasks_automatedtask t ON t.id=r.task_id").Select("r.agent_id,t.agent_id AS owner_id,t.policy_id,t.alert_severity AS severity,to_jsonb(t.task_supported_platforms) AS platforms").Where("r.agent_id IN ? AND r.status='failing' AND t.alert_severity IN ('error','warning')", ids).Order("r.id").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.OwnerID != nil {
			if *row.OwnerID != row.AgentID {
				continue
			}
		} else {
			if row.PolicyID == nil || !policies[row.AgentID][*row.PolicyID] {
				continue
			}
			var supported []string
			if err := json.Unmarshal(row.Platforms, &supported); err != nil {
				return nil, err
			}
			matches := false
			for _, platform := range supported {
				if platform == platforms[row.AgentID] {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}
		}
		flags := out[row.AgentID]
		flags.Error = flags.Error || row.Severity == "error"
		flags.Warning = flags.Warning || row.Severity == "warning"
		out[row.AgentID] = flags
	}
	return out, nil
}

func writeClientSiteCheckFlags(tx *gorm.DB, table string, flags map[int64]clientSiteCheckFlags, dryRun bool) (int64, error) {
	type update struct {
		ID    int64                `json:"id"`
		Flags clientSiteCheckFlags `json:"flags"`
	}
	rows := make([]update, 0, len(flags))
	for id, value := range flags {
		rows = append(rows, update{id, value})
	}
	if len(rows) == 0 {
		return 0, nil
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return 0, err
	}
	// table is an internal constant supplied only by RefreshClientSiteChecks.
	from := " FROM jsonb_to_recordset(?::jsonb) AS incoming(id bigint,flags jsonb) WHERE target.id=incoming.id AND target.failing_checks IS DISTINCT FROM incoming.flags"
	if dryRun {
		var count int64
		err := tx.Raw("SELECT count(*) FROM "+table+" target JOIN jsonb_to_recordset(?::jsonb) AS incoming(id bigint,flags jsonb) ON target.id=incoming.id WHERE target.failing_checks IS DISTINCT FROM incoming.flags", string(raw)).Scan(&count).Error
		return count, err
	}
	result := tx.Exec("UPDATE "+table+" AS target SET failing_checks=incoming.flags"+from, string(raw))
	return result.RowsAffected, result.Error
}
