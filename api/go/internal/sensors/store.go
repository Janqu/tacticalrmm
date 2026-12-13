package sensors

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type storedRow struct {
	Sensor       string            `json:"sensor"`
	Subject      string            `json:"subject"`
	Metric       string            `json:"metric"`
	Value        *float64          `json:"value"`
	Text         string            `json:"text"`
	Unit         string            `json:"unit"`
	State        string            `json:"state"`
	AgentState   string            `json:"agent_state"`
	PendingState *string           `json:"pending_state"`
	PendingCount int               `json:"pending_count"`
	Message      string            `json:"message"`
	Attrs        map[string]string `json:"attrs"`
	FromState    string            `json:"from_state"`
	Changed      bool              `json:"changed"`
	ThresholdID  *int64            `json:"threshold_id"`
}

const recordset = `jsonb_to_recordset(?::jsonb) AS r(sensor text, subject text, metric text, value double precision, text text,
 unit text, state text, agent_state text, pending_state text, pending_count int, message text, attrs jsonb, from_state text, changed boolean,
 threshold_id bigint)`

// Ingest stores one report for the agent with primary key agentPK. It runs a
// fixed number of statements regardless of the reading count: lock, agent scope,
// thresholds, previous states, one upsert each for latest and hourly rows,
// and one insert for confirmed state changes. It returns those changes.
func Ingest(ctx context.Context, db *gorm.DB, agentPK int64, rep Report) (events int, err error) {
	if len(rep.Readings) == 0 {
		return 0, nil
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var scope struct{ SiteID, ClientID int64 }
		// The advisory lock serializes a push and a manual refresh of the same agent.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("qdt-sensors:%d", agentPK)).Error; err != nil {
			return err
		}
		q := tx.Raw("SELECT a.site_id, s.client_id FROM agents_agent a JOIN clients_site s ON s.id=a.site_id WHERE a.id=?", agentPK).Scan(&scope)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		thresholds, err := LoadThresholds(tx, agentPK, scope.SiteID, scope.ClientID)
		if err != nil {
			return err
		}
		var prior []struct {
			Sensor, Subject, Metric, State string
			PendingState                   *string
			PendingCount                   int
		}
		if err := tx.Raw("SELECT sensor,subject,metric,state,pending_state,pending_count FROM qdt_sensor_latest WHERE agent_id=?", agentPK).Scan(&prior).Error; err != nil {
			return err
		}
		known := make(map[[3]string]Prior, len(prior))
		for _, p := range prior {
			pending := ""
			if p.PendingState != nil {
				pending = *p.PendingState
			}
			known[[3]string{p.Sensor, p.Subject, p.Metric}] = Prior{Exists: true, State: p.State, PendingState: pending, PendingCount: p.PendingCount}
		}
		rows := make([]storedRow, 0, len(rep.Readings))
		for _, r := range rep.Readings {
			t := Resolve(thresholds, r)
			evaluated := Evaluate(t, r)
			p := known[[3]string{r.Sensor, r.Subject, r.Metric}]
			state, pending, count, changed := Debounce(p, evaluated, Need(t, evaluated))
			from := p.State
			if !p.Exists {
				from = "unknown"
			}
			row := storedRow{Sensor: r.Sensor, Subject: r.Subject, Metric: r.Metric, Value: r.Value, Text: r.Text, Unit: r.Unit,
				State: state, AgentState: r.State, PendingCount: count, Message: r.Message, Attrs: r.Attrs, FromState: from, Changed: changed}
			if pending != "" {
				row.PendingState = &pending
			}
			if t != nil {
				row.ThresholdID = &t.ID
			}
			if row.Attrs == nil {
				row.Attrs = map[string]string{}
			}
			if changed {
				events++
			}
			rows = append(rows, row)
		}
		payload, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		at := rep.CollectedAt.UTC()
		if err := tx.Exec(`INSERT INTO qdt_sensor_latest(agent_id,sensor,subject,metric,value,text,unit,state,agent_state,pending_state,pending_count,message,attrs,updated_at,state_since,threshold_id)
 SELECT ?,r.sensor,r.subject,r.metric,r.value,r.text,r.unit,r.state,r.agent_state,r.pending_state,r.pending_count,r.message,r.attrs,?,?,r.threshold_id FROM `+recordset+`
 ON CONFLICT (agent_id,sensor,subject,metric) DO UPDATE SET value=EXCLUDED.value,text=EXCLUDED.text,unit=EXCLUDED.unit,
 state=EXCLUDED.state,agent_state=EXCLUDED.agent_state,pending_state=EXCLUDED.pending_state,pending_count=EXCLUDED.pending_count,
 message=EXCLUDED.message,attrs=EXCLUDED.attrs,updated_at=EXCLUDED.updated_at,threshold_id=EXCLUDED.threshold_id,
 state_since=CASE WHEN qdt_sensor_latest.state=EXCLUDED.state THEN qdt_sensor_latest.state_since ELSE EXCLUDED.state_since END`,
			agentPK, at, at, string(payload)).Error; err != nil {
			return fmt.Errorf("sensor latest: %w", err)
		}
		if err := tx.Exec(`INSERT INTO qdt_sensor_hourly AS h(agent_id,sensor,subject,metric,hour,min,max,avg,samples)
 SELECT ?,r.sensor,r.subject,r.metric,?,r.value,r.value,r.value,1 FROM `+recordset+` WHERE r.value IS NOT NULL
 ON CONFLICT (agent_id,sensor,subject,metric,hour) DO UPDATE SET min=LEAST(h.min,EXCLUDED.min),max=GREATEST(h.max,EXCLUDED.max),
 avg=(h.avg*h.samples+EXCLUDED.avg)/(h.samples+1),samples=h.samples+1`,
			agentPK, at.Truncate(time.Hour), string(payload)).Error; err != nil {
			return fmt.Errorf("sensor hourly: %w", err)
		}
		if events == 0 {
			return nil
		}
		return tx.Exec(`INSERT INTO qdt_sensor_event(agent_id,sensor,subject,metric,from_state,to_state,value,text,message,at)
 SELECT ?,r.sensor,r.subject,r.metric,r.from_state,r.state,r.value,r.text,r.message,? FROM `+recordset+` WHERE r.changed`,
			agentPK, at, string(payload)).Error
	})
	if err != nil {
		events = 0
	}
	return events, err
}

// LoadThresholds returns the enabled thresholds of all scopes the agent is in.
func LoadThresholds(tx *gorm.DB, agentPK, siteID, clientID int64) ([]Threshold, error) {
	var out []Threshold
	err := tx.Raw(`SELECT id,scope,scope_id,sensor,metric,subject_pattern,warning,critical,direction,consecutive,enabled,pause_slots FROM qdt_sensor_threshold
 WHERE enabled AND (scope='global' OR (scope='client' AND scope_id=?) OR (scope='site' AND scope_id=?) OR (scope='agent' AND scope_id=?))`,
		clientID, siteID, agentPK).Scan(&out).Error
	return out, err
}

// Prune applies retention: hourly rows 90 days, events 180 days, and latest
// rows an agent stopped reporting 30 days ago (their open alert is resolved).
func Prune(ctx context.Context, db *gorm.DB, now time.Time) (int64, error) {
	var total int64
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout='2s'").Error; err != nil {
			return err
		}
		stale := now.AddDate(0, 0, -30)
		if err := tx.Exec(`UPDATE alerts_alert SET resolved=true,resolved_on=?,snoozed=false,snooze_until=NULL
 WHERE NOT resolved AND id IN (SELECT alert_id FROM qdt_sensor_latest WHERE updated_at<? AND alert_id IS NOT NULL)`, now, stale).Error; err != nil {
			return err
		}
		for _, step := range []struct {
			sql string
			at  time.Time
		}{
			{"DELETE FROM qdt_sensor_latest WHERE updated_at<?", stale},
			{"DELETE FROM qdt_sensor_hourly WHERE hour<?", now.AddDate(0, 0, -90)},
			{"DELETE FROM qdt_sensor_event WHERE at<?", now.AddDate(0, 0, -180)},
		} {
			result := tx.Exec(step.sql, step.at)
			if result.Error != nil {
				return result.Error
			}
			total += result.RowsAffected
		}
		return nil
	})
	return total, err
}
