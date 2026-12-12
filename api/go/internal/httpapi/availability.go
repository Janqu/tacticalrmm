package httpapi

import (
	"context"
	"fmt"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/Janqu/qdt-rmm-go/internal/pep440"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AvailabilityStats struct {
	Created        int  `json:"created"`
	Resolved       int  `json:"resolved"`
	Limited        int  `json:"limited"`
	AlreadyRunning bool `json:"already_running"`
}

// ProcessAgentAvailability explicitly replaces agent_outages_task and the
// availability portion of resolve_alerts_task. Network I/O stays in the outboxes.
func (s *Server) ProcessAgentAvailability(ctx context.Context, now time.Time, dryRun bool) (AvailabilityStats, error) {
	return s.processAgentAvailability(ctx, now, dryRun, false)
}

// ResolveAvailabilityAlerts replaces resolve_alerts_task alone: recoveries only,
// no outage alert creation. It shares the availability lock with the full sweep.
func (s *Server) ResolveAvailabilityAlerts(ctx context.Context, now time.Time, dryRun bool) (AvailabilityStats, error) {
	return s.processAgentAvailability(ctx, now, dryRun, true)
}

func (s *Server) processAgentAvailability(ctx context.Context, now time.Time, dryRun, resolveOnly bool) (AvailabilityStats, error) {
	var stats AvailabilityStats
	now = now.UTC()
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// One transaction serializes the scan through the advisory lock. Agent rows are
		// read without a row lock: holding every scanned agent until commit blocked
		// check-ins and callbacks for the whole sweep. Availability alerts have no
		// other writer; alert rows are locked where they are changed.
		var acquired bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", int64(0x514454415641)).Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			stats.AlreadyRunning = true
			return nil
		}
		// One read for all agents and their open availability alerts instead
		// of two queries per agent; only the fields the sweep, its alert
		// template lookup and syncServiceRMMTicket use (no inventory columns).
		var agentRows [][]byte
		if err := tx.Raw(`SELECT jsonb_build_object('id',id,'agent_id',agent_id,'hostname',hostname,'site_id',site_id,
 'monitoring_type',monitoring_type,'policy_id',policy_id,'maintenance_mode',maintenance_mode,'last_seen',last_seen,
 'offline_time',offline_time,'overdue_time',overdue_time,'version',version,'overdue_dashboard_alert',overdue_dashboard_alert,
 'overdue_email_alert',overdue_email_alert,'overdue_text_alert',overdue_text_alert) FROM agents_agent ORDER BY id`).Scan(&agentRows).Error; err != nil {
			return err
		}
		var openRows []struct{ AgentID, ID int64 }
		if err := tx.Raw("SELECT agent_id, id FROM alerts_alert WHERE alert_type='availability' AND resolved=false AND agent_id IS NOT NULL ORDER BY id").Scan(&openRows).Error; err != nil {
			return err
		}
		openByAgent := map[int64][]int64{}
		for _, row := range openRows {
			openByAgent[row.AgentID] = append(openByAgent[row.AgentID], row.ID)
		}
		for _, raw := range agentRows {
			agent, err := decodeRow(raw)
			if err != nil {
				return err
			}
			id := int64(checkResultInt(agent["id"]))
			if agent["maintenance_mode"] == true {
				continue
			}
			seen, err := time.Parse(time.RFC3339Nano, checkResultText(agent["last_seen"]))
			if err != nil {
				continue
			}
			status := agentStatus(&agentListRow{LastSeen: &seen, OfflineTime: int64(checkResultInt(agent["offline_time"])), OverdueTime: int64(checkResultInt(agent["overdue_time"]))}, now)
			recovery := status == "online"
			if (status != "overdue" || resolveOnly) && !recovery {
				continue
			}
			if recovery {
				version, err := agentCompatibilityVersion(checkResultText(agent["version"]))
				minimum, _ := pep440.Parse("1.6.0")
				if err != nil || pep440.Compare(version, minimum) < 0 {
					continue
				}
			}
			open := openByAgent[id]
			if recovery && len(open) == 0 {
				continue
			}
			template, err := effectiveCheckAlertTemplate(tx, agent)
			if err != nil {
				return err
			}
			flag := func(key string) bool { return template[key] == true }
			var matrix bool
			if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM agents_agent_matrix_channels r JOIN alerts_matrixchannel m ON m.id=r.matrixchannel_id WHERE r.agent_id=? AND m.enabled)
    OR EXISTS(SELECT 1 FROM alerts_alerttemplate_matrix_channels r JOIN alerts_matrixchannel m ON m.id=r.matrixchannel_id WHERE r.alerttemplate_id=? AND m.enabled)`, id, checkResultInt(template["id"])).Scan(&matrix).Error; err != nil {
				return err
			}
			dashboard := agent["overdue_dashboard_alert"] == true || flag("agent_always_alert")
			email := agent["overdue_email_alert"] == true || flag("agent_always_email")
			sms := agent["overdue_text_alert"] == true || flag("agent_always_text")
			actions := flag("agent_script_actions") && (template["action_id"] != nil || template["action_rest_id"] != nil)
			creationActions := actions || (flag("agent_script_actions") && (template["resolved_action_id"] != nil || template["resolved_action_rest_id"] != nil))
			if recovery {
				email = agent["overdue_email_alert"] == true || flag("agent_email_on_resolved")
				sms = agent["overdue_text_alert"] == true || flag("agent_text_on_resolved")
				actions = flag("agent_script_actions") && (template["resolved_action_id"] != nil || template["resolved_action_rest_id"] != nil)
			}
			if len(open) == 0 && !(dashboard || email || sms || creationActions || matrix || flag("agent_create_ticket")) {
				continue
			}
			if (sms && !s.SMSDeliveriesEnabled) || (actions && !s.AlertActionsEnabled) || (!recovery && creationActions && !s.AlertActionsEnabled) || (email && !s.EmailDeliveriesEnabled) || (matrix && !s.MatrixDeliveriesEnabled) {
				stats.Limited++
			}
			if recovery {
				stats.Resolved += len(open)
			} else if len(open) == 0 {
				stats.Created++
			} else {
				stats.Resolved += len(open) - 1
			}
			if dryRun {
				continue
			}
			created := len(open) == 0
			if created {
				var names struct{ ClientName, SiteName string }
				if err := tx.Raw(`SELECT c.name client_name,s.name site_name FROM clients_site s JOIN clients_client c ON c.id=s.client_id WHERE s.id=?`, agent["site_id"]).Scan(&names).Error; err != nil {
					return err
				}
				row := map[string]any{"agent_id": id, "alert_type": "availability", "message": fmt.Sprintf("%s in %s, %s is overdue.", agent["hostname"], names.ClientName, names.SiteName), "alert_time": now, "severity": "error", "hidden": true, "resolved": false, "snoozed": false}
				if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
					return err
				}
				open = append(open, int64(checkResultInt(row["id"])))
			}
			alertID := open[len(open)-1]
			resolve := open[:len(open)-1]
			if recovery {
				resolve = open
			}
			if len(resolve) > 0 {
				if err := tx.Table("alerts_alert").Where("id IN ?", resolve).Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil}).Error; err != nil {
					return err
				}
			}
			if !recovery {
				changes := map[string]any{"severity": "error"}
				if dashboard {
					changes["hidden"] = false
				}
				if err := tx.Table("alerts_alert").Where("id=?", alertID).Updates(changes).Error; err != nil {
					return err
				}
			}
			if err := syncServiceRMMTicket(tx, alertID, agent, template, "agent", now); err != nil {
				return err
			}
			if err := s.enqueueEmailAlert(tx, alertID, recovery); err != nil {
				return err
			}
			if err := s.enqueueMatrixAlert(tx, alertID, recovery); err != nil {
				return err
			}
			if err := s.enqueueSMSAlert(tx, alertID, recovery); err != nil {
				return err
			}
			if err := s.enqueueAlertAction(tx, alertID, recovery); err != nil {
				return err
			}
		}
		return nil
	})
	return stats, err
}

func availabilityMailMessage(m alertMailContext, client, site string, recovery bool) mailer.Message {
	hostname := checkResultText(m.agent["hostname"])
	suffix, body := "data overdue", fmt.Sprintf("Data has not been received from client %s, site %s, agent %s within the expected time.", client, site, hostname)
	if recovery {
		suffix, body = "data received", fmt.Sprintf("Data has been received from client %s, site %s, agent %s after an interruption in data transmission.", client, site, hostname)
	}
	message := mailer.Message{Subject: fmt.Sprintf("%s, %s, %s - %s", client, site, hostname, suffix), Body: body, From: checkResultText(m.template["email_from"])}
	for _, value := range checkResultArray(m.template["email_recipients"]) {
		message.Recipients = append(message.Recipients, checkResultText(value))
	}
	return message
}
