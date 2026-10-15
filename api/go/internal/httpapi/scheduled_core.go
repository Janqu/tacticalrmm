package httpapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/amidaware/tacticalrmm/api/go/internal/jobs"
	"gorm.io/gorm"
)

const (
	cacheDBFieldsLock   int64 = 0x54524d4d43414348
	coreMaintenanceLock int64 = 0x54524d4d4d41494e
)

type agentCheckSummary struct {
	Total, Passing, Failing, Warning, Info int64
}

func (c agentCheckSummary) hasFailing() bool { return c.Failing > 0 || c.Warning > 0 }

// pickle encodes calculate_agent_checks' dict as a protocol-2 pickle, the value
// Django's Redis cache stores and agentChecks/unpickleFlatDict read back.
func (c agentCheckSummary) pickle() []byte {
	out := []byte{0x80, 2, '}', '('}
	key := func(k string) {
		out = append(out, 'X')
		out = binary.LittleEndian.AppendUint32(out, uint32(len(k)))
		out = append(out, k...)
	}
	for _, kv := range []struct {
		k string
		v int64
	}{{"total", c.Total}, {"passing", c.Passing}, {"failing", c.Failing}, {"warning", c.Warning}, {"info", c.Info}} {
		key(kv.k)
		out = append(out, 'J')
		out = binary.LittleEndian.AppendUint32(out, uint32(int32(kv.v)))
	}
	key("has_failing_checks")
	if c.hasFailing() {
		out = append(out, 0x88)
	} else {
		out = append(out, 0x89)
	}
	return append(out, 'u', '.')
}

// calculateAgentChecks mirrors agents.utils.calculate_agent_checks over fresh
// effective checks (overrides recomputed instead of read from overridden_by_policy).
func calculateAgentChecks(tx *gorm.DB, agentPK int64, agentID string) (agentCheckSummary, error) {
	var out agentCheckSummary
	ids, err := effectiveRunnableChecks(tx, agentPK, agentID)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	var rows []struct {
		Status, Severity *string
	}
	err = tx.Raw(`SELECT r.status,
 CASE WHEN c.check_type IN ('memory','cpuload','diskspace','script') THEN r.alert_severity ELSE c.alert_severity END AS severity
 FROM checks_check c LEFT JOIN checks_checkresult r ON r.assigned_check_id=c.id AND r.agent_id=?
 WHERE c.id IN ?`, agentPK, ids).Scan(&rows).Error
	if err != nil {
		return out, err
	}
	out.Total = int64(len(ids))
	for _, row := range rows {
		status, severity := "", ""
		if row.Status != nil {
			status = *row.Status
		}
		if row.Severity != nil {
			severity = *row.Severity
		}
		switch {
		case row.Status == nil || status == "passing": // no result counts as passing
			out.Passing++
		case status == "failing" && severity == "error":
			out.Failing++
		case status == "failing" && severity == "warning":
			out.Warning++
		case status == "failing" && severity == "info":
			out.Info++
		}
	}
	return out, nil
}

type cacheAgent struct {
	ID                                                         int64
	AgentID                                                    string
	SiteID, ClientID                                           int64
	MaintenanceMode                                            bool
	OverdueEmailAlert, OverdueTextAlert, OverdueDashboardAlert bool
	LastSeen                                                   *time.Time
	OfflineTime, OverdueTime                                   int64
	checks                                                     agentCheckSummary
	taskError, taskWarning                                     bool
}

// failingData mirrors core.tasks._get_failing_data, including the break on the
// first maintenance-mode agent (agents iterate in id order).
func failingData(agents []*cacheAgent, now time.Time) map[string]bool {
	errorFlag, warning := false, false
	for _, a := range agents {
		if a.MaintenanceMode {
			break
		}
		if a.OverdueEmailAlert || a.OverdueTextAlert || a.OverdueDashboardAlert {
			if agentStatus(&agentListRow{LastSeen: a.LastSeen, OfflineTime: a.OfflineTime, OverdueTime: a.OverdueTime}, now) == "overdue" {
				errorFlag = true
				break
			}
		}
		if a.checks.hasFailing() {
			if a.checks.Warning > 0 {
				warning = true
			}
			if a.checks.Failing > 0 {
				errorFlag = true
				break
			}
		}
		if !errorFlag && !warning {
			errorFlag, warning = a.taskError, a.taskWarning
		}
	}
	return map[string]bool{"error": errorFlag, "warning": warning}
}

type CacheDBFieldsStats struct {
	Job            string `json:"job"`
	Agents         int    `json:"agents"`
	Sites          int    `json:"sites"`
	Clients        int    `json:"clients"`
	Cached         int    `json:"cached"`
	DryRun         bool   `json:"dry_run"`
	AlreadyRunning bool   `json:"already_running"`
}

// CacheDBFields replaces core.tasks.cache_db_fields_task: site/client
// failing_checks in PostgreSQL and per-agent check summaries in Django's cache.
func (s *Server) CacheDBFields(ctx context.Context, now time.Time, dryRun bool) (CacheDBFieldsStats, error) {
	stats := CacheDBFieldsStats{Job: "cache-db-fields", DryRun: dryRun}
	if s.Cache == nil && !dryRun {
		return stats, errors.New("DJANGO_CACHE_REDIS_URL is required")
	}
	now = now.UTC()
	var agents []*cacheAgent
	err := withJobLock(ctx, s.DB, cacheDBFieldsLock, &stats.AlreadyRunning, func(conn *gorm.DB) error {
		if err := conn.Raw(`SELECT a.id,a.agent_id,a.site_id,s.client_id,a.maintenance_mode,a.overdue_email_alert,a.overdue_text_alert,
 a.overdue_dashboard_alert,a.last_seen,a.offline_time,a.overdue_time
 FROM agents_agent a JOIN clients_site s ON s.id=a.site_id ORDER BY a.id`).Scan(&agents).Error; err != nil {
			return err
		}
		bySite, byClient := map[int64][]*cacheAgent{}, map[int64][]*cacheAgent{}
		for _, a := range agents {
			context, err := resolveAgentPolicies(conn, a.AgentID)
			if err != nil {
				return err
			}
			if a.checks, err = calculateAgentChecks(conn, a.ID, a.AgentID); err != nil {
				return err
			}
			policyIDs := []int64{0}
			for _, p := range context.Policies {
				policyIDs = append(policyIDs, p.ID)
			}
			var severities []string
			if err := conn.Raw(`SELECT DISTINCT t.alert_severity FROM autotasks_automatedtask t
 JOIN autotasks_taskresult r ON r.task_id=t.id AND r.agent_id=?
 WHERE r.status='failing' AND (t.agent_id=? OR (t.policy_id IN ? AND ?=ANY(t.task_supported_platforms)))`,
				a.ID, a.ID, policyIDs, context.Platform).Scan(&severities).Error; err != nil {
				return err
			}
			for _, severity := range severities {
				a.taskError = a.taskError || severity == "error"
				a.taskWarning = a.taskWarning || severity == "warning"
			}
			bySite[a.SiteID] = append(bySite[a.SiteID], a)
			byClient[a.ClientID] = append(byClient[a.ClientID], a)
		}
		stats.Agents = len(agents)
		return conn.Transaction(func(tx *gorm.DB) error {
			for _, target := range []struct {
				table  string
				groups map[int64][]*cacheAgent
				count  *int
			}{{"clients_site", bySite, &stats.Sites}, {"clients_client", byClient, &stats.Clients}} {
				var ids []int64
				if err := tx.Table(target.table).Order("id").Pluck("id", &ids).Error; err != nil {
					return err
				}
				*target.count = len(ids)
				for _, id := range ids {
					encoded, _ := json.Marshal(failingData(target.groups[id], now))
					if !dryRun {
						if err := tx.Exec("UPDATE "+target.table+" SET failing_checks=?::jsonb WHERE id=?", string(encoded), id).Error; err != nil {
							return err
						}
					}
				}
			}
			return nil
		})
	})
	if err != nil || dryRun || stats.AlreadyRunning {
		return stats, err
	}
	pipe := s.Cache.Pipeline()
	for _, a := range agents {
		pipe.Set(ctx, fmt.Sprintf("%s%d", agentChecksKeyPrefix, a.ID), a.checks.pickle(), 24*time.Hour)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return stats, errors.New("write agent check cache")
	}
	stats.Cached = len(agents)
	return stats, nil
}

type CoreMaintenanceStats struct {
	Job            string           `json:"job"`
	Rows           map[string]int64 `json:"rows"`
	DryRun         bool             `json:"dry_run"`
	AlreadyRunning bool             `json:"already_running"`
}

// CoreMaintenance replaces core.tasks.core_maintenance_tasks, running each
// dispatched sub-task in-line with the retention configured in CoreSettings.
// Agent-history and resolved-alert pruning reuse jobs.Housekeeping.
func (s *Server) CoreMaintenance(ctx context.Context, now time.Time, dryRun bool) (CoreMaintenanceStats, error) {
	stats := CoreMaintenanceStats{Job: "core-maintenance", Rows: map[string]int64{}, DryRun: dryRun}
	now = now.UTC()
	err := withJobLock(ctx, s.DB, coreMaintenanceLock, &stats.AlreadyRunning, func(conn *gorm.DB) error {
		var core struct {
			CheckHistoryPruneDays, ResolvedAlertsPruneDays, AgentHistoryPruneDays int
			DebugLogPruneDays, AuditLogPruneDays, ClearFaultsDays                 int
			ReportHistoryPruneDays                                                int
		}
		if err := conn.Raw(`SELECT check_history_prune_days,resolved_alerts_prune_days,agent_history_prune_days,debug_log_prune_days,
 audit_log_prune_days,clear_faults_days,report_history_prune_days FROM core_coresettings ORDER BY id LIMIT 1`).Scan(&core).Error; err != nil {
			return err
		}
		prune := func(name, table, where string, args ...any) error {
			query := conn.Table(table).Where(where, args...)
			var n int64
			if dryRun {
				if err := query.Count(&n).Error; err != nil {
					return err
				}
			} else {
				result := query.Delete(map[string]any{})
				if result.Error != nil {
					return result.Error
				}
				n = result.RowsAffected
			}
			stats.Rows[name] = n
			return nil
		}
		// Queryset delete: no AutomatedTask.delete hook, so no agent-side removal.
		if err := conn.Transaction(func(tx *gorm.DB) error {
			var ids []int64
			if err := tx.Raw("SELECT id FROM autotasks_automatedtask WHERE remove_if_not_scheduled AND expire_date < ? ORDER BY id FOR UPDATE", now).Scan(&ids).Error; err != nil {
				return err
			}
			stats.Rows["expired_tasks"] = int64(len(ids))
			if dryRun || len(ids) == 0 {
				return nil
			}
			var alerts []int64
			if err := tx.Raw("SELECT id FROM alerts_alert WHERE assigned_task_id IN ? ORDER BY id FOR UPDATE", ids).Scan(&alerts).Error; err != nil {
				return err
			}
			if _, err := database.DeleteAlerts(tx, alerts); err != nil {
				return err
			}
			if err := tx.Exec("DELETE FROM autotasks_taskresult WHERE task_id IN ?", ids).Error; err != nil {
				return err
			}
			return tx.Exec("DELETE FROM autotasks_automatedtask WHERE id IN ?", ids).Error
		}); err != nil {
			return err
		}
		// NULL agent_id rows survive: Django drops None from the IN list.
		if err := prune("orphaned_check_history", "checks_checkhistory h", "h.agent_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM agents_agent a WHERE a.agent_id=h.agent_id)"); err != nil {
			return err
		}
		cutoff := func(days int) time.Time { return now.AddDate(0, 0, -days) }
		for _, p := range []struct {
			days                int
			name, table, column string
		}{
			{core.CheckHistoryPruneDays, "check_history", "checks_checkhistory", "x"},
			{core.DebugLogPruneDays, "debug_log", "logs_debuglog", "entry_time"},
			{core.AuditLogPruneDays, "audit_log", "logs_auditlog", "entry_time"},
			{core.ReportHistoryPruneDays, "report_history", "reporting_reporthistory", "date_created"},
		} {
			if p.days > 0 {
				if err := prune(p.name, p.table, p.column+" < ?", cutoff(p.days)); err != nil {
					return err
				}
			}
		}
		for _, p := range []struct {
			days int
			job  string
		}{{core.ResolvedAlertsPruneDays, "prune-resolved-alerts"}, {core.AgentHistoryPruneDays, "prune-agent-history"}} {
			if p.days > 0 {
				report, err := jobs.Housekeeping(ctx, s.DB, p.job, now, p.days, dryRun)
				if err != nil {
					return err
				}
				stats.Rows[p.job] = report.Eligible
			}
		}
		if core.ClearFaultsDays > 0 {
			return clearFaults(conn, now, cutoff(core.ClearFaultsDays), dryRun, stats.Rows)
		}
		return nil
	})
	return stats, err
}

// clearFaults mirrors agents.tasks.clear_faults_task for agents last seen before
// the cutoff: results of all their checks (overridden ones included) become
// passing, unresolved check alerts resolve unless in maintenance, overdue
// notification flags are cleared.
func clearFaults(conn *gorm.DB, now, cutoff time.Time, dryRun bool, rows map[string]int64) error {
	var agents []struct {
		ID              int64
		AgentID         string
		MaintenanceMode bool
	}
	if err := conn.Raw("SELECT id,agent_id,maintenance_mode FROM agents_agent WHERE last_seen IS NOT NULL AND last_seen < ? ORDER BY id", cutoff).Scan(&agents).Error; err != nil {
		return err
	}
	rows["clear_faults_agents"] = int64(len(agents))
	if dryRun {
		return nil
	}
	for _, agent := range agents {
		err := conn.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT 1 FROM agents_agent WHERE id=? FOR UPDATE", agent.ID).Error; err != nil {
				return err
			}
			ids, err := effectiveRunnableChecks(tx, agent.ID, agent.AgentID)
			if err != nil {
				return err
			}
			var direct []int64
			if err := tx.Table("checks_check").Where("agent_id=?", agent.ID).Pluck("id", &direct).Error; err != nil {
				return err
			}
			ids = append(ids, direct...)
			if len(ids) > 0 {
				if err := tx.Exec("UPDATE checks_checkresult SET status='passing' WHERE agent_id=? AND assigned_check_id IN ?", agent.ID, ids).Error; err != nil {
					return err
				}
				if !agent.MaintenanceMode {
					result := tx.Exec("UPDATE alerts_alert SET resolved=true,resolved_on=?,snoozed=false,snooze_until=NULL WHERE agent_id=? AND assigned_check_id IN ? AND resolved=false", now, agent.ID, ids)
					if result.Error != nil {
						return result.Error
					}
					rows["clear_faults_alerts"] += result.RowsAffected
				}
			}
			return tx.Exec("UPDATE agents_agent SET overdue_email_alert=false,overdue_text_alert=false,overdue_dashboard_alert=false WHERE id=?", agent.ID).Error
		})
		if err != nil {
			return err
		}
	}
	return nil
}
