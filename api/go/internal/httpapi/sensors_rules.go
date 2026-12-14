package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/mailer"
	"github.com/Janqu/qdt-rmm-go/internal/sensors"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Sensor rules on top of thresholds: weekly pause windows and per-recipient
// notifications with an escalation delay. Delivery reuses the existing
// transports: SMTP settings and alert mail rendering (email), the push queue
// (push), the RMM incident ticket (ticket) and a morning digest mail sent by
// the inventory-due-digest job (digest).

type sensorRule struct {
	slots  sensors.Slots
	zone   *time.Location
	notify bool
}

func (r sensorRule) paused(now time.Time) bool { return sensors.Paused(r.slots, now, r.zone) }

func loadSensorRule(tx *gorm.DB, thresholdID *int64) (sensorRule, error) {
	var rule sensorRule
	if thresholdID == nil {
		return rule, nil
	}
	var row struct {
		PauseSlots sensors.Slots
		Notify     bool
		Zone       *string
	}
	if err := tx.Raw(`SELECT t.pause_slots, EXISTS(SELECT 1 FROM qdt_sensor_notify n WHERE n.threshold_id=t.id) AS notify,
 (SELECT default_time_zone FROM core_coresettings ORDER BY id LIMIT 1) AS zone FROM qdt_sensor_threshold t WHERE t.id=?`, *thresholdID).Scan(&row).Error; err != nil {
		return rule, err
	}
	rule.slots, rule.notify, rule.zone = row.PauseSlots, row.Notify, time.UTC
	if row.Zone != nil {
		if zone, err := time.LoadLocation(*row.Zone); err == nil {
			rule.zone = zone
		}
	}
	return rule, nil
}

type sensorNotifyInput struct {
	ID           int64  `json:"id,omitempty"`
	TargetType   string `json:"target_type"`
	TargetID     int64  `json:"target_id"`
	Channel      string `json:"channel"`
	DelayMinutes int    `json:"delay_minutes"`
}

func validSensorNotify(tx *gorm.DB, list []sensorNotifyInput) error {
	if len(list) > 20 {
		return fiber.NewError(400, "Höchstens 20 Benachrichtigungen je Regel.")
	}
	for _, n := range list {
		if !slices.Contains([]string{"email", "push", "ticket", "digest"}, n.Channel) || n.DelayMinutes < 0 || n.DelayMinutes > 10080 {
			return fiber.NewError(400, "Kanal muss email, push, ticket oder digest sein, Verzögerung 0 bis 10080 Minuten.")
		}
		var exists bool
		var err error
		switch n.TargetType {
		case "user":
			err = tx.Raw("SELECT EXISTS(SELECT 1 FROM accounts_user WHERE id=? AND is_active AND agent_id IS NULL AND NOT is_installer_user)", n.TargetID).Scan(&exists).Error
		case "role":
			err = tx.Raw("SELECT EXISTS(SELECT 1 FROM accounts_role WHERE id=?)", n.TargetID).Scan(&exists).Error
		default:
			return fiber.NewError(400, "Empfänger muss user oder role sein.")
		}
		if err != nil {
			return err
		}
		if !exists {
			return fiber.NewError(400, fmt.Sprintf("Empfänger %s %d gibt es nicht.", n.TargetType, n.TargetID))
		}
	}
	return nil
}

// saveSensorNotify replaces a rule's recipients. Unchanged entries keep their
// IDs, so open alerts do not escalate twice.
func saveSensorNotify(tx *gorm.DB, thresholdID int64, list []sensorNotifyInput) error {
	keep := []int64{0}
	for _, n := range list {
		var id int64
		if err := tx.Raw(`INSERT INTO qdt_sensor_notify(threshold_id,target_type,target_id,channel,delay_minutes) VALUES(?,?,?,?,?)
 ON CONFLICT (threshold_id,target_type,target_id,channel,delay_minutes) DO UPDATE SET channel=EXCLUDED.channel RETURNING id`,
			thresholdID, n.TargetType, n.TargetID, n.Channel, n.DelayMinutes).Scan(&id).Error; err != nil {
			return err
		}
		keep = append(keep, id)
	}
	return tx.Exec("DELETE FROM qdt_sensor_notify WHERE threshold_id=? AND id NOT IN ?", thresholdID, keep).Error
}

func loadSensorNotify(tx *gorm.DB, ids []int64) (map[int64][]sensorNotifyInput, error) {
	var rows []struct {
		ThresholdID int64
		sensorNotifyInput
	}
	out := map[int64][]sensorNotifyInput{}
	if len(ids) == 0 {
		return out, nil
	}
	if err := tx.Raw("SELECT threshold_id,id,target_type,target_id,channel,delay_minutes FROM qdt_sensor_notify WHERE threshold_id IN ? ORDER BY delay_minutes,id", ids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ThresholdID] = append(out[r.ThresholdID], r.sensorNotifyInput)
	}
	return out, nil
}

// sensorThresholdView adds the pause windows and recipients to a threshold.
func sensorThresholdView(tx *gorm.DB, rows []sensors.Threshold) ([]fiber.Map, error) {
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	notify, err := loadSensorNotify(tx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]fiber.Map, len(rows))
	for i, r := range rows {
		list := notify[r.ID]
		if list == nil {
			list = []sensorNotifyInput{}
		}
		out[i] = fiber.Map{"id": r.ID, "scope": r.Scope, "scope_id": r.ScopeID, "sensor": r.Sensor, "metric": r.Metric,
			"subject_pattern": r.SubjectPattern, "warning": r.Warning, "critical": r.Critical, "direction": r.Direction,
			"consecutive": r.Consecutive, "enabled": r.Enabled, "pause": sensors.WindowsFromSlots(r.PauseSlots), "notify": list}
	}
	return out, nil
}

// deliverSensorNotifications runs every worker tick: alerts deferred by a
// pause that ended, due escalation steps, and resolved notices.
func (s *Server) deliverSensorNotifications(ctx context.Context, now time.Time) error {
	return errors.Join(s.sensorDeferred(ctx, now), s.sensorEscalate(ctx, now), s.sensorResolvedNotices(ctx))
}

func (s *Server) sensorDeferred(ctx context.Context, now time.Time) error {
	var rows []struct {
		AgentPK                                       int64
		AgentID, Sensor, Subject, Metric, State, Text string
		Message                                       string
		Value                                         *float64
		ThresholdID                                   *int64
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT l.agent_id AS agent_pk,a.agent_id,l.sensor,l.subject,l.metric,l.state,l.text,l.message,l.value,l.threshold_id
 FROM qdt_sensor_latest l JOIN agents_agent a ON a.id=l.agent_id WHERE l.deferred ORDER BY l.agent_id LIMIT 200`).Scan(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			rule, err := loadSensorRule(tx, r.ThresholdID)
			if err != nil {
				return err
			}
			problem := r.State == "warning" || r.State == "critical"
			if problem && rule.paused(now) {
				return nil
			}
			if !problem {
				return tx.Exec("UPDATE qdt_sensor_latest SET deferred=false WHERE agent_id=? AND sensor=? AND subject=? AND metric=?", r.AgentPK, r.Sensor, r.Subject, r.Metric).Error
			}
			_, err = s.sensorAlert(tx, sensorEvent{AgentPK: r.AgentPK, AgentID: r.AgentID, Sensor: r.Sensor, Subject: r.Subject, Metric: r.Metric,
				ToState: r.State, Text: r.Text, Message: r.Message, Value: r.Value, At: now})
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

type sensorMail struct {
	alertID, userID int64
	recovery        bool
	address         string
}

func (s *Server) sensorEscalate(ctx context.Context, now time.Time) error {
	var steps []struct {
		AlertID, NotifyID, TargetID, AgentPK, SiteID int64
		TargetType, Channel                          string
		ThresholdID                                  *int64
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT al.id AS alert_id,n.id AS notify_id,n.target_type,n.target_id,n.channel,l.agent_id AS agent_pk,a.site_id,l.threshold_id
 FROM qdt_sensor_latest l JOIN alerts_alert al ON al.id=l.alert_id AND NOT al.resolved AND NOT al.snoozed
 JOIN agents_agent a ON a.id=l.agent_id AND NOT a.maintenance_mode
 JOIN qdt_sensor_notify n ON n.threshold_id=l.threshold_id
 WHERE al.alert_time <= ?::timestamptz - make_interval(mins => n.delay_minutes)
 AND NOT EXISTS (SELECT 1 FROM qdt_sensor_escalation x WHERE x.alert_id=al.id AND x.notify_id=n.id)
 ORDER BY al.id,n.delay_minutes,n.id LIMIT 200`, now).Scan(&steps).Error; err != nil {
		return err
	}
	rules := map[int64]sensorRule{}
	var mails []sensorMail
	for _, step := range steps {
		rule, cached := rules[*step.ThresholdID]
		if !cached {
			var err error
			if rule, err = loadSensorRule(s.DB.WithContext(ctx), step.ThresholdID); err != nil {
				return err
			}
			rules[*step.ThresholdID] = rule
		}
		if rule.paused(now) {
			continue
		}
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			claim := tx.Exec("INSERT INTO qdt_sensor_escalation(alert_id,notify_id,at) VALUES(?,?,?) ON CONFLICT DO NOTHING", step.AlertID, step.NotifyID, now)
			if claim.Error != nil || claim.RowsAffected == 0 {
				return claim.Error
			}
			if step.Channel == "ticket" {
				inserted, err := sensorNotificationRow(tx, step.AlertID, "ticket", 0, step.NotifyID, "sent")
				if err != nil || !inserted {
					return err
				}
				agent, err := resultAgent(tx, step.AgentPK, false)
				if err != nil {
					return err
				}
				if err := syncServiceRMMTicket(tx, step.AlertID, agent, map[string]any{"sensor_create_ticket": true}, "sensor", now); err != nil {
					return err
				}
				return linkSensorTicket(tx, step.AlertID)
			}
			users := []int64{step.TargetID}
			if step.TargetType == "role" {
				users = nil
				if err := tx.Raw("SELECT id FROM accounts_user WHERE role_id=? AND is_active ORDER BY id LIMIT 100", step.TargetID).Scan(&users).Error; err != nil {
					return err
				}
			}
			for _, uid := range users {
				allowed, err := pushUserAllowed(tx, uid, step.SiteID)
				if err != nil {
					return err
				}
				if !allowed {
					continue
				}
				state := map[string]string{"email": "sending", "push": "sent", "digest": "queued"}[step.Channel]
				if step.Channel == "push" && (!s.PushDeliveriesEnabled || s.PushSender == nil) {
					state = "failed"
				}
				// One notice per alert and recipient, also across steps.
				inserted, err := sensorNotificationRow(tx, step.AlertID, step.Channel, uid, step.NotifyID, state)
				if err != nil {
					return err
				}
				if !inserted {
					continue
				}
				switch {
				case step.Channel == "push" && state == "sent":
					if err := tx.Exec(`INSERT INTO qdt_push_delivery_queue(alert_id,token_id,user_id,site_id) SELECT ?,id,user_id,? FROM agents_pushtoken WHERE user_id=?
 ON CONFLICT(alert_id,token_id) DO NOTHING`, step.AlertID, step.SiteID, uid).Error; err != nil {
						return err
					}
				case step.Channel == "email":
					var address string
					if err := tx.Raw("SELECT email FROM accounts_user WHERE id=?", uid).Scan(&address).Error; err != nil {
						return err
					}
					mails = append(mails, sensorMail{alertID: step.AlertID, userID: uid, address: address})
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	s.sendSensorMails(ctx, mails)
	return nil
}

func sensorNotificationRow(tx *gorm.DB, alertID int64, channel string, userID, notifyID int64, state string) (bool, error) {
	result := tx.Exec(`INSERT INTO qdt_sensor_notification(alert_id,channel,user_id,notify_id,state) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`,
		alertID, channel, userID, notifyID, state)
	return result.RowsAffected == 1, result.Error
}

// sendSensorMails sends after the claims committed and never resends: a
// crash or ambiguous SMTP failure leaves the row failed or sending.
func (s *Server) sendSensorMails(ctx context.Context, mails []sensorMail) {
	for _, m := range mails {
		state := "failed"
		var settings mailer.Settings
		var message mailer.Message
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			core, err := readCore(tx, false)
			if err != nil {
				return err
			}
			settings = coreMailSettings(core)
			alert, err := loadAlertMail(tx, m.alertID)
			if err != nil {
				return err
			}
			message, err = alertMailMessage(tx, alert, m.recovery)
			return err
		})
		if err == nil && s.EmailDeliveriesEnabled && settings.Configured() && strings.Contains(m.address, "@") {
			message.Recipients = []string{m.address}
			if mailer.Send(ctx, settings, message) == nil {
				state = "sent"
			}
		}
		column := "state"
		if m.recovery {
			column = "resolved_state"
		}
		if err := s.DB.WithContext(context.WithoutCancel(ctx)).Exec("UPDATE qdt_sensor_notification SET "+column+"=? WHERE alert_id=? AND channel='email' AND user_id=?", state, m.alertID, m.userID).Error; err != nil && s.Logger != nil {
			s.Logger.Error("Sensor notification state not saved", "alert_id", m.alertID)
		}
	}
}

// sensorResolvedNotices tells only recipients that got the problem notice.
func (s *Server) sensorResolvedNotices(ctx context.Context) error {
	var rows []struct {
		AlertID, UserID int64
		Channel, State  string
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT x.alert_id,x.user_id,x.channel,x.state FROM qdt_sensor_notification x JOIN alerts_alert al ON al.id=x.alert_id AND al.resolved
 WHERE x.resolved_state IS NULL AND x.state='sent' ORDER BY x.alert_id LIMIT 200`).Scan(&rows).Error; err != nil {
		return err
	}
	var mails []sensorMail
	for _, r := range rows {
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			next := map[string]string{"email": "sending", "push": "skipped", "digest": "queued", "ticket": "sent"}[r.Channel]
			claim := tx.Exec("UPDATE qdt_sensor_notification SET resolved_state=?,resolved_at=now() WHERE alert_id=? AND channel=? AND user_id=? AND resolved_state IS NULL", next, r.AlertID, r.Channel, r.UserID)
			if claim.Error != nil || claim.RowsAffected == 0 {
				return claim.Error
			}
			switch r.Channel {
			case "ticket":
				var agentPK int64
				if err := tx.Raw("SELECT agent_id FROM alerts_alert WHERE id=?", r.AlertID).Scan(&agentPK).Error; err != nil {
					return err
				}
				agent, err := resultAgent(tx, agentPK, false)
				if err != nil {
					return err
				}
				return syncServiceRMMTicket(tx, r.AlertID, agent, map[string]any{"sensor_create_ticket": true}, "sensor", time.Now().UTC())
			case "email":
				var address string
				if err := tx.Raw("SELECT email FROM accounts_user WHERE id=?", r.UserID).Scan(&address).Error; err != nil {
					return err
				}
				mails = append(mails, sensorMail{alertID: r.AlertID, userID: r.UserID, recovery: true, address: address})
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	s.sendSensorMails(ctx, mails)
	return nil
}

type SensorDigestStats struct {
	Users   int `json:"users"`
	Entries int `json:"entries"`
	Sent    int `json:"sent"`
	Failed  int `json:"failed"`
}

// SendSensorDigest mails each digest recipient one summary of the sensor
// alerts queued for them (new problems and resolutions). It runs with the
// morning inventory-due-digest job.
func (s *Server) SendSensorDigest(ctx context.Context, now time.Time, dryRun bool) (SensorDigestStats, error) {
	return s.sendSensorDigest(ctx, now, dryRun, mailer.Send)
}

func (s *Server) sendSensorDigest(ctx context.Context, now time.Time, dryRun bool, send func(context.Context, mailer.Settings, mailer.Message) error) (SensorDigestStats, error) {
	var stats SensorDigestStats
	var rows []struct {
		AlertID, UserID          int64
		State                    string
		ResolvedState            *string
		Email, Message, Severity string
		Resolved                 bool
		AlertTime                time.Time
	}
	var settings mailer.Settings
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ready bool
		if err := tx.Raw("SELECT to_regclass('qdt_sensor_notification') IS NOT NULL").Scan(&ready).Error; err != nil || !ready {
			return err
		}
		query := `SELECT x.alert_id,x.user_id,x.state,x.resolved_state,u.email,al.message,al.severity,al.resolved,al.alert_time
 FROM qdt_sensor_notification x JOIN accounts_user u ON u.id=x.user_id JOIN alerts_alert al ON al.id=x.alert_id
 WHERE x.channel='digest' AND (x.state='queued' OR x.resolved_state='queued') ORDER BY x.user_id,al.alert_time`
		if !dryRun {
			query += " FOR UPDATE OF x SKIP LOCKED"
		}
		if err := tx.Raw(query).Scan(&rows).Error; err != nil {
			return err
		}
		if dryRun || len(rows) == 0 {
			return nil
		}
		core, err := readCore(tx, false)
		if err != nil {
			return err
		}
		settings = coreMailSettings(core)
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.AlertID
		}
		// Claimed before SMTP: never resent after an ambiguous failure.
		return tx.Exec(`UPDATE qdt_sensor_notification SET state=CASE WHEN state='queued' THEN 'sending' ELSE state END,
 resolved_state=CASE WHEN resolved_state='queued' THEN 'sending' ELSE resolved_state END
 WHERE channel='digest' AND (state='queued' OR resolved_state='queued') AND alert_id IN ?`, ids).Error
	})
	stats.Entries = len(rows)
	if err != nil || dryRun || len(rows) == 0 {
		return stats, err
	}
	byUser := map[int64][]string{}
	address := map[int64]string{}
	order := []int64{}
	for _, r := range rows {
		if _, seen := byUser[r.UserID]; !seen {
			order = append(order, r.UserID)
		}
		status := "OFFEN"
		if r.Resolved {
			status = "behoben"
		}
		byUser[r.UserID] = append(byUser[r.UserID], fmt.Sprintf("- [%s] %s (%s, seit %s)", status, r.Message, r.Severity, r.AlertTime.UTC().Format("2006-01-02 15:04 UTC")))
		address[r.UserID] = r.Email
	}
	stats.Users = len(order)
	for _, uid := range order {
		state := "failed"
		if settings.Configured() && strings.Contains(address[uid], "@") {
			body := fmt.Sprintf("Sensor-Zusammenfassung (%d Einträge):\n\n%s", len(byUser[uid]), strings.Join(byUser[uid], "\n"))
			if send(ctx, settings, mailer.Message{Subject: "QDT RMM: Sensor-Zusammenfassung", Body: body, Recipients: []string{address[uid]}}) == nil {
				state = "sent"
			}
		}
		if state == "sent" {
			stats.Sent++
		} else {
			stats.Failed++
		}
		if err := s.DB.WithContext(context.WithoutCancel(ctx)).Exec(`UPDATE qdt_sensor_notification SET
 state=CASE WHEN state='sending' THEN ? ELSE state END,
 resolved_state=CASE WHEN resolved_state='sending' OR (state='sending' AND resolved_state IS NULL AND alert_id IN (SELECT id FROM alerts_alert WHERE resolved)) THEN ? ELSE resolved_state END
 WHERE channel='digest' AND user_id=?`, state, state, uid).Error; err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// Probes: network checks the agents run (ping/tcp/http/smtp/imap/pop3/dns).
func (s *Server) registerSensorRules(app *fiber.App) {
	app.Get("/sensors/probes/", s.authenticate, require("can_list_checks"), s.sensorProbes)
	app.Post("/sensors/probes/", s.authenticate, require("can_manage_checks"), s.saveSensorProbe)
	app.Put("/sensors/probes/:pk/", s.authenticate, require("can_manage_checks"), s.saveSensorProbe)
	app.Delete("/sensors/probes/:pk/", s.authenticate, require("can_manage_checks"), s.deleteSensorProbe)
	app.Get("/sensors/overrides/", s.authenticate, requireRead("can_view_core_settings", "can_edit_core_settings"), s.sensorOverrides)
	app.Post("/sensors/overrides/", s.authenticate, require("can_edit_core_settings"), s.saveSensorOverride)
	app.Put("/sensors/overrides/:pk/", s.authenticate, require("can_edit_core_settings"), s.saveSensorOverride)
	app.Delete("/sensors/overrides/:pk/", s.authenticate, require("can_edit_core_settings"), s.deleteSensorOverride)
}

const sensorProbeColumns = "id,site_id,agent_id,name,type,target,port,interval_s,expect,enabled"

func (s *Server) sensorProbes(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	rows := []sensors.Probe{}
	if id := c.Query("agent_id"); id != "" {
		if err := s.hasPermOnAgent(c, id); err != nil {
			return err
		}
		pk, err := s.agentPK(c, id)
		if err != nil {
			return err
		}
		err = db.Raw("SELECT "+sensorProbeColumns+" FROM qdt_sensor_probe WHERE agent_id=? OR site_id=(SELECT site_id FROM agents_agent WHERE id=?) ORDER BY id", pk, pk).Scan(&rows).Error
		if err != nil {
			return err
		}
		return c.JSON(rows)
	}
	site := fiber.Query[int64](c, "site_id")
	if site < 1 {
		return fiber.NewError(400, "agent_id oder site_id ist erforderlich.")
	}
	if err := hasPermOnObject(db, c, true, site); err != nil {
		return err
	}
	if err := db.Raw("SELECT "+sensorProbeColumns+" FROM qdt_sensor_probe WHERE site_id=? OR agent_id IN (SELECT id FROM agents_agent WHERE site_id=?) ORDER BY id", site, site).Scan(&rows).Error; err != nil {
		return err
	}
	return c.JSON(rows)
}

// sensorProbeScope authorizes the probe's target scope and returns the
// agents it runs on. agent_id may be given as the agent's string ID.
func (s *Server) sensorProbeScope(tx *gorm.DB, c fiber.Ctx, siteID, agentPK *int64) ([]int64, error) {
	if agentPK != nil {
		var agent string
		q := tx.Table("agents_agent").Select("agent_id").Where("id=?", *agentPK).Scan(&agent)
		if q.Error != nil {
			return nil, q.Error
		}
		if q.RowsAffected == 0 {
			return nil, agentNotFound()
		}
		return []int64{*agentPK}, s.hasPermOnAgent(c, agent)
	}
	if err := hasPermOnObject(tx, c, true, *siteID); err != nil {
		return nil, err
	}
	var ids []int64
	return ids, tx.Raw("SELECT id FROM agents_agent WHERE site_id=?", *siteID).Scan(&ids).Error
}

type sensorProbeInput struct {
	sensors.Probe
	AgentRef string `json:"agent"`
}

func (s *Server) saveSensorProbe(c fiber.Ctx) error {
	var id int64
	var err error
	if c.Method() == fiber.MethodPut {
		if id, err = identifier(c); err != nil {
			return err
		}
	}
	var in sensorProbeInput
	in.Enabled = true
	in.IntervalS = 300
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	if in.AgentID == nil && in.AgentRef != "" {
		pk, err := s.agentPK(c, in.AgentRef)
		if err != nil {
			return err
		}
		in.AgentID = &pk
	}
	if (in.SiteID == nil) == (in.AgentID == nil) {
		return fiber.NewError(400, "Genau eines von site_id oder agent ist erforderlich.")
	}
	if err := sensors.ValidateProbe(&in.Probe); err != nil {
		return fiber.NewError(400, err.Error())
	}
	p := principal(c)
	var affected []int64
	var saved sensors.Probe
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before map[string]any
		if id != 0 {
			row, err := readRow(tx, "qdt_sensor_probe", id, true)
			if err != nil {
				return lookupError(err, "SensorProbe")
			}
			old, err := s.sensorProbeScope(tx, c, optionalID(row["site_id"]), optionalID(row["agent_id"]))
			if err != nil {
				return err
			}
			before, affected = row, old
		}
		agents, err := s.sensorProbeScope(tx, c, in.SiteID, in.AgentID)
		if err != nil {
			return err
		}
		affected = append(affected, agents...)
		// Per executing agent: own probes plus its site's, at most 200.
		var most int64
		if err := tx.Raw(`SELECT COALESCE(max((SELECT count(*) FROM qdt_sensor_probe p WHERE p.id<>? AND (p.agent_id=a.id OR p.site_id=a.site_id))),0)
 FROM agents_agent a WHERE a.id IN ?`, id, append(agents, 0)).Scan(&most).Error; err != nil {
			return err
		}
		if most >= sensors.MaxProbesPerAgent {
			return fiber.NewError(400, "Höchstens 200 Prüfungen je Gerät.")
		}
		values := map[string]any{"site_id": in.SiteID, "agent_id": in.AgentID, "name": in.Name, "type": in.Type, "target": in.Target,
			"port": in.Port, "interval_s": in.IntervalS, "expect": string(in.Expect), "enabled": in.Enabled, "updated_at": time.Now().UTC()}
		if id == 0 {
			if err := tx.Table("qdt_sensor_probe").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
				return err
			}
			id = int64(checkResultInt(values["id"]))
		} else if err := tx.Table("qdt_sensor_probe").Where("id=?", id).Updates(values).Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT "+sensorProbeColumns+" FROM qdt_sensor_probe WHERE id=?", id).Scan(&saved).Error; err != nil {
			return err
		}
		action := map[bool]string{true: "modify", false: "add"}[before != nil]
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "sensor_probe", Action: action,
			Message: fmt.Sprintf("%s saved sensor probe %s %s", p.User.Username, in.Type, in.Target), BeforeValue: before, AfterValue: saved})
	})
	if err != nil {
		return err
	}
	s.pushSensorsConfig(affected)
	return c.JSON(saved)
}

func optionalID(v any) *int64 {
	if v == nil {
		return nil
	}
	n := int64(checkResultInt(v))
	return &n
}

func (s *Server) deleteSensorProbe(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	p := principal(c)
	var affected []int64
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		row, err := readRow(tx, "qdt_sensor_probe", id, true)
		if err != nil {
			return lookupError(err, "SensorProbe")
		}
		if affected, err = s.sensorProbeScope(tx, c, optionalID(row["site_id"]), optionalID(row["agent_id"])); err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM qdt_sensor_probe WHERE id=?", id).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "sensor_probe", Action: "delete",
			Message: fmt.Sprintf("%s deleted sensor probe %d", p.User.Username, id), BeforeValue: row})
	})
	if err != nil {
		return err
	}
	s.pushSensorsConfig(affected)
	return c.JSON(fiber.Map{"deleted": id})
}

type sensorOverrideRow struct {
	ID        int64  `json:"id"`
	Scope     string `json:"scope"`
	ScopeID   *int64 `json:"scope_id"`
	Sensor    string `json:"sensor"`
	IntervalS *int   `json:"interval_s"`
	Enabled   *bool  `json:"enabled"`
	AgentID   string `json:"agent_id,omitempty" gorm:"-"`
}

func (s *Server) sensorOverrides(c fiber.Ctx) error {
	rows := []sensorOverrideRow{}
	if err := s.DB.WithContext(c.Context()).Raw(`SELECT id,scope,scope_id,sensor,interval_s,enabled FROM qdt_sensor_override
 ORDER BY CASE scope WHEN 'global' THEN 0 WHEN 'client' THEN 1 WHEN 'site' THEN 2 ELSE 3 END,scope_id,sensor`).Scan(&rows).Error; err != nil {
		return err
	}
	return c.JSON(rows)
}

// sensorScopeAgents lists the agents a scope covers.
func sensorScopeAgents(tx *gorm.DB, scope string, scopeID *int64) ([]int64, error) {
	var ids []int64
	q := tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id")
	switch scope {
	case "agent":
		q = q.Where("a.id=?", *scopeID)
	case "site":
		q = q.Where("s.id=?", *scopeID)
	case "client":
		q = q.Where("s.client_id=?", *scopeID)
	}
	return ids, q.Pluck("a.id", &ids).Error
}

func (s *Server) saveSensorOverride(c fiber.Ctx) error {
	var id int64
	var err error
	if c.Method() == fiber.MethodPut {
		if id, err = identifier(c); err != nil {
			return err
		}
	}
	var in sensorOverrideRow
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	if !sensors.ValidSensor(in.Sensor) || in.IntervalS == nil && in.Enabled == nil || in.IntervalS != nil && (*in.IntervalS < 60 || *in.IntervalS > 86400) {
		return fiber.NewError(400, "Sensor und Intervall (60 bis 86400 s) oder Aktiv-Schalter sind erforderlich.")
	}
	scope := sensorThresholdInput{Scope: in.Scope, ScopeID: in.ScopeID, AgentID: in.AgentID}
	if !slices.Contains([]string{"global", "client", "site", "agent"}, in.Scope) {
		return fiber.NewError(400, "Ungültiger Geltungsbereich.")
	}
	p := principal(c)
	var affected []int64
	var saved sensorOverrideRow
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before map[string]any
		if id != 0 {
			row, err := readRow(tx, "qdt_sensor_override", id, true)
			if err != nil {
				return lookupError(err, "SensorOverride")
			}
			old := sensorThresholdInput{Scope: checkResultText(row["scope"]), ScopeID: optionalID(row["scope_id"])}
			if err := s.sensorThresholdScope(tx, c, &old); err != nil {
				return err
			}
			if affected, err = sensorScopeAgents(tx, old.Scope, old.ScopeID); err != nil {
				return err
			}
			before = row
		}
		if err := s.sensorThresholdScope(tx, c, &scope); err != nil {
			return err
		}
		agents, err := sensorScopeAgents(tx, scope.Scope, scope.ScopeID)
		if err != nil {
			return err
		}
		affected = append(affected, agents...)
		values := map[string]any{"scope": scope.Scope, "scope_id": scope.ScopeID, "sensor": in.Sensor, "interval_s": in.IntervalS, "enabled": in.Enabled, "updated_at": time.Now().UTC()}
		var result *gorm.DB
		if id == 0 {
			result = tx.Table("qdt_sensor_override").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values)
			id = int64(checkResultInt(values["id"]))
		} else {
			result = tx.Table("qdt_sensor_override").Where("id=?", id).Updates(values)
		}
		if result.Error != nil {
			if strings.Contains(result.Error.Error(), "qdt_sensor_override_unique") {
				return fiber.NewError(400, "Für diesen Geltungsbereich gibt es schon eine Einstellung für diesen Sensor.")
			}
			return result.Error
		}
		if err := tx.Raw("SELECT id,scope,scope_id,sensor,interval_s,enabled FROM qdt_sensor_override WHERE id=?", id).Scan(&saved).Error; err != nil {
			return err
		}
		action := map[bool]string{true: "modify", false: "add"}[before != nil]
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "sensor_override", Action: action,
			Message: fmt.Sprintf("%s changed sensor override %s (%s)", p.User.Username, in.Sensor, scope.Scope), BeforeValue: before, AfterValue: saved})
	})
	if err != nil {
		return err
	}
	s.pushSensorsConfig(affected)
	return c.JSON(saved)
}

func (s *Server) deleteSensorOverride(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	p := principal(c)
	var affected []int64
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		row, err := readRow(tx, "qdt_sensor_override", id, true)
		if err != nil {
			return lookupError(err, "SensorOverride")
		}
		old := sensorThresholdInput{Scope: checkResultText(row["scope"]), ScopeID: optionalID(row["scope_id"])}
		if err := s.sensorThresholdScope(tx, c, &old); err != nil {
			return err
		}
		if affected, err = sensorScopeAgents(tx, old.Scope, old.ScopeID); err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM qdt_sensor_override WHERE id=?", id).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "sensor_override", Action: "delete",
			Message: fmt.Sprintf("%s deleted sensor override %d", p.User.Username, id), BeforeValue: row})
	})
	if err != nil {
		return err
	}
	s.pushSensorsConfig(affected)
	return c.JSON(fiber.Map{"deleted": id})
}

// pushSensorsConfig sends "sensors_config" to the agents a change covers, in
// the background after the change committed. Agents that are offline get it
// with their next hello (agentbus telemetry).
func (s *Server) pushSensorsConfig(agentPKs []int64) {
	if s.NATS == nil || len(agentPKs) == 0 {
		return
	}
	slices.Sort(agentPKs)
	agentPKs = slices.Compact(agentPKs)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		messages, err := sensorConfigMessages(s.DB.WithContext(ctx), agentPKs)
		if err == nil {
			err = s.NATS.PublishMany(ctx, messages, 30*time.Second)
		}
		if err != nil && s.Logger != nil {
			s.Logger.Warn("Sensor configuration not delivered", "agents", len(agentPKs), "error", err)
		}
	}()
}

func sensorConfigMessages(tx *gorm.DB, agentPKs []int64) ([]agentbus.Message, error) {
	var agents []struct {
		ID      int64
		AgentID string
	}
	if err := tx.Table("agents_agent").Select("id,agent_id").Where("id IN ?", agentPKs).Scan(&agents).Error; err != nil {
		return nil, err
	}
	messages := make([]agentbus.Message, 0, len(agents))
	for _, a := range agents {
		config, err := sensors.AgentConfig(tx, a.ID)
		if err != nil {
			return nil, err
		}
		messages = append(messages, agentbus.Message{Subject: a.AgentID, Payload: map[string]any{"func": "sensors_config", "payload": map[string]string{"config": config}}})
	}
	return messages, nil
}
