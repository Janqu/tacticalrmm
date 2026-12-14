package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/sensors"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Agent sensors: latest readings, hourly history, state changes, fleet
// overview and thresholds. Readings arrive via agent telemetry
// (agentbus "agent-sensors"); the sensor-events worker turns confirmed state
// changes into alerts and flow runs.
func (s *Server) registerSensors(app *fiber.App) {
	app.Get("/agents/:agent_id/sensors/", s.authenticate, require("can_list_agents"), s.agentSensors)
	app.Post("/agents/:agent_id/sensors/refresh/", s.authenticate, require("can_list_agents"),
		s.mcpLimitRate("agent-sensors-refresh", 12, time.Minute, mcpRateOwner), s.refreshAgentSensors)
	app.Get("/agents/:agent_id/sensors/history/", s.authenticate, require("can_list_agents"), s.agentSensorHistory)
	app.Get("/agents/:agent_id/sensors/events/", s.authenticate, require("can_list_agents"), s.agentSensorEvents)
	app.Get("/sensors/overview/", s.authenticate, require("can_list_agents"), s.sensorOverview)
	app.Get("/sensors/thresholds/", s.authenticate, requireRead("can_view_core_settings", "can_edit_core_settings"), s.sensorThresholds)
	app.Post("/sensors/thresholds/", s.authenticate, require("can_edit_core_settings"), s.saveSensorThreshold)
	app.Put("/sensors/thresholds/:pk/", s.authenticate, require("can_edit_core_settings"), s.saveSensorThreshold)
	app.Delete("/sensors/thresholds/:pk/", s.authenticate, require("can_edit_core_settings"), s.deleteSensorThreshold)
}

type sensorReadingRow struct {
	Sensor     string          `json:"sensor"`
	Subject    string          `json:"subject"`
	Metric     string          `json:"metric"`
	Value      *float64        `json:"value"`
	Text       string          `json:"text"`
	Unit       string          `json:"unit"`
	State      string          `json:"state"`
	AgentState string          `json:"agent_state"`
	Message    string          `json:"message"`
	Attrs      json.RawMessage `json:"attrs"`
	UpdatedAt  time.Time       `json:"updated_at"`
	StateSince time.Time       `json:"state_since"`
	AlertID    *int64          `json:"alert_id"`
}

const sensorStateOrder = "CASE l.state WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 WHEN 'unknown' THEN 2 ELSE 3 END"

func (s *Server) sensorAgent(c fiber.Ctx) (string, int64, error) {
	id, err := agentID(c)
	if err != nil {
		return "", 0, err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return "", 0, err
	}
	pk, err := s.agentPK(c, id)
	return id, pk, err
}

func sensorFilter(c fiber.Ctx, key string, valid func(string) bool) (string, error) {
	v := c.Query(key)
	if v != "" && !valid(v) {
		return "", fiber.NewError(400, "Ungültiger Filter "+key+".")
	}
	return v, nil
}

func sensorSnapshot(tx *gorm.DB, agentID string, pk int64, sensor, state string) (fiber.Map, error) {
	q := tx.Table("qdt_sensor_latest l").Where("l.agent_id=?", pk)
	if sensor != "" {
		q = q.Where("l.sensor=?", sensor)
	}
	if state != "" {
		q = q.Where("l.state=?", state)
	}
	rows := []sensorReadingRow{}
	if err := q.Select("l.sensor,l.subject,l.metric,l.value,l.text,l.unit,l.state,l.agent_state,l.message,l.attrs,l.updated_at,l.state_since,l.alert_id").
		Order(sensorStateOrder + ",l.sensor,l.subject,l.metric").Scan(&rows).Error; err != nil {
		return nil, err
	}
	counts := map[string]int{"ok": 0, "warning": 0, "critical": 0, "unknown": 0}
	var updated *time.Time
	for i := range rows {
		counts[rows[i].State]++
		if updated == nil || rows[i].UpdatedAt.After(*updated) {
			updated = &rows[i].UpdatedAt
		}
	}
	return fiber.Map{"agent_id": agentID, "readings": rows, "counts": counts, "updated_at": updated}, nil
}

func (s *Server) agentSensors(c fiber.Ctx) error {
	id, pk, err := s.sensorAgent(c)
	if err != nil {
		return err
	}
	sensor, err := sensorFilter(c, "sensor", sensors.ValidSensor)
	if err != nil {
		return err
	}
	state, err := sensorFilter(c, "state", sensors.ValidState)
	if err != nil {
		return err
	}
	out, err := sensorSnapshot(s.DB.WithContext(c.Context()), id, pk, sensor, state)
	if err != nil {
		return err
	}
	return c.JSON(out)
}

// refreshAgentSensors pulls a fresh report (bypassing the agent's caches),
// stores it like a push and returns the stored state.
func (s *Server) refreshAgentSensors(c fiber.Ctx) error {
	id, pk, err := s.sensorAgent(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "sensors", "payload": map[string]string{"refresh": "1"}}, 45*time.Second)
	if err != nil {
		return fiber.NewError(502, "Der Agent hat keine Sensordaten geliefert.")
	}
	report, err := sensors.Parse(reply, time.Now())
	if err != nil || report.AgentID != id {
		return fiber.NewError(502, "Der Agent hat ungültige Sensordaten geliefert.")
	}
	if _, err := sensors.Ingest(c.Context(), s.DB, pk, report); err != nil {
		return err
	}
	out, err := sensorSnapshot(s.DB.WithContext(c.Context()), id, pk, "", "")
	if err != nil {
		return err
	}
	return c.JSON(out)
}

func sensorTime(raw string, end bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	day, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, fiber.NewError(400, "Zeitangaben müssen RFC 3339 oder JJJJ-MM-TT sein.")
	}
	if end {
		day = day.Add(24*time.Hour - time.Nanosecond)
	}
	return day, nil
}

func (s *Server) agentSensorHistory(c fiber.Ctx) error {
	id, pk, err := s.sensorAgent(c)
	if err != nil {
		return err
	}
	sensor, metric := c.Query("sensor"), c.Query("metric")
	if !sensors.ValidSensor(sensor) || !sensors.ValidMetric(metric) {
		return fiber.NewError(400, "Sensor und Messwert sind erforderlich.")
	}
	to, from := time.Now().UTC(), time.Time{}
	if raw := c.Query("to"); raw != "" {
		if to, err = sensorTime(raw, true); err != nil {
			return err
		}
	}
	from = to.AddDate(0, 0, -7)
	if raw := c.Query("from"); raw != "" {
		if from, err = sensorTime(raw, false); err != nil {
			return err
		}
	}
	if from.After(to) || to.Sub(from) > 90*24*time.Hour+time.Hour {
		return fiber.NewError(400, "Der Zeitraum darf höchstens 90 Tage umfassen.")
	}
	q := s.DB.WithContext(c.Context()).Table("qdt_sensor_hourly").
		Where("agent_id=? AND sensor=? AND metric=? AND hour>=? AND hour<=?", pk, sensor, metric, from.Truncate(time.Hour), to)
	if subject, set := c.Queries()["subject"]; set {
		if len(subject) > 200 {
			return fiber.NewError(400, "Ungültiges Subjekt.")
		}
		q = q.Where("subject=?", subject)
	}
	var rows []struct {
		Subject       string
		Hour          time.Time
		Min, Max, Avg float64
		Samples       int
	}
	if err := q.Select("subject,hour,min,max,avg,samples").Order("subject,hour").Limit(20000).Scan(&rows).Error; err != nil {
		return err
	}
	series := []fiber.Map{}
	index := map[string]int{}
	for _, r := range rows {
		i, ok := index[r.Subject]
		if !ok {
			i = len(series)
			index[r.Subject] = i
			series = append(series, fiber.Map{"subject": r.Subject, "points": []fiber.Map{}})
		}
		series[i]["points"] = append(series[i]["points"].([]fiber.Map), fiber.Map{"hour": r.Hour, "min": r.Min, "max": r.Max, "avg": math.Round(r.Avg*1000) / 1000, "samples": r.Samples})
	}
	return c.JSON(fiber.Map{"agent_id": id, "sensor": sensor, "metric": metric, "from": from, "to": to, "series": series})
}

type sensorEventRow struct {
	ID        int64     `json:"id"`
	Sensor    string    `json:"sensor"`
	Subject   string    `json:"subject"`
	Metric    string    `json:"metric"`
	FromState string    `json:"from_state"`
	ToState   string    `json:"to_state"`
	Value     *float64  `json:"value"`
	Text      string    `json:"text"`
	Message   string    `json:"message"`
	At        time.Time `json:"at"`
}

func (s *Server) agentSensorEvents(c fiber.Ctx) error {
	id, pk, err := s.sensorAgent(c)
	if err != nil {
		return err
	}
	sensor, err := sensorFilter(c, "sensor", sensors.ValidSensor)
	if err != nil {
		return err
	}
	limit := 100
	if raw := c.Query("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > 500 {
			return fiber.NewError(400, "limit muss zwischen 1 und 500 liegen.")
		}
	}
	q := s.DB.WithContext(c.Context()).Table("qdt_sensor_event").Where("agent_id=?", pk)
	if sensor != "" {
		q = q.Where("sensor=?", sensor)
	}
	rows := []sensorEventRow{}
	if err := q.Select("id,sensor,subject,metric,from_state,to_state,value,text,message,at").Order("at DESC,id DESC").Limit(limit).Scan(&rows).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"agent_id": id, "events": rows})
}

// sensorOverview is the fleet view: counts per sensor and state, devices per
// state and the problem readings (critical first), all within the role scope.
// Reports and dashboards can use the counts directly.
func (s *Server) sensorOverview(c fiber.Ctx) error {
	sensor, err := sensorFilter(c, "sensor", sensors.ValidSensor)
	if err != nil {
		return err
	}
	state, err := sensorFilter(c, "state", sensors.ValidState)
	if err != nil {
		return err
	}
	base := func() *gorm.DB {
		q := agentScope(s.DB.WithContext(c.Context()).Table("qdt_sensor_latest l").
			Joins("JOIN agents_agent a ON a.id=l.agent_id JOIN clients_site s ON s.id=a.site_id JOIN clients_client cl ON cl.id=s.client_id"), c)
		for key, column := range map[string]string{"client": "cl", "site": "s"} {
			raw := c.Query(key)
			if raw == "" {
				continue
			}
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
				q = q.Where(column+".id=?", n)
			} else {
				q = q.Where(column+".name=?", raw)
			}
		}
		if sensor != "" {
			q = q.Where("l.sensor=?", sensor)
		}
		return q
	}
	counts := []struct {
		Sensor  string `json:"sensor"`
		State   string `json:"state"`
		Count   int64  `json:"readings"`
		Devices int64  `json:"devices"`
	}{}
	if err := base().Select("l.sensor,l.state,count(*) AS count,count(DISTINCT l.agent_id) AS devices").Group("l.sensor,l.state").Order("l.sensor,l.state").Scan(&counts).Error; err != nil {
		return err
	}
	var devices []struct {
		State string
		N     int64
	}
	if err := base().Select("l.state,count(DISTINCT l.agent_id) AS n").Group("l.state").Scan(&devices).Error; err != nil {
		return err
	}
	perState := map[string]int64{"ok": 0, "warning": 0, "critical": 0, "unknown": 0}
	for _, d := range devices {
		perState[d.State] = d.N
	}
	problems := []struct {
		AgentID    string    `json:"agent_id"`
		Hostname   string    `json:"hostname"`
		Client     string    `json:"client"`
		Site       string    `json:"site"`
		Sensor     string    `json:"sensor"`
		Subject    string    `json:"subject"`
		Metric     string    `json:"metric"`
		Value      *float64  `json:"value"`
		Text       string    `json:"text"`
		Unit       string    `json:"unit"`
		State      string    `json:"state"`
		Message    string    `json:"message"`
		StateSince time.Time `json:"state_since"`
	}{}
	q := base()
	if state != "" {
		q = q.Where("l.state=?", state)
	} else {
		q = q.Where("l.state IN ('warning','critical')")
	}
	const limit = 200
	if err := q.Select("a.agent_id,a.hostname,cl.name AS client,s.name AS site,l.sensor,l.subject,l.metric,l.value,l.text,l.unit,l.state,l.message,l.state_since").
		Order(sensorStateOrder + ",l.state_since,a.hostname,l.sensor,l.subject").Limit(limit + 1).Scan(&problems).Error; err != nil {
		return err
	}
	truncated := len(problems) > limit
	if truncated {
		problems = problems[:limit]
	}
	return c.JSON(fiber.Map{"counts": counts, "devices_by_state": perState, "problems": problems, "truncated": truncated})
}

func (s *Server) sensorThresholds(c fiber.Ctx) error {
	rows := []sensors.Threshold{}
	db := s.DB.WithContext(c.Context())
	if err := db.Raw(`SELECT id,scope,scope_id,sensor,metric,subject_pattern,warning,critical,direction,consecutive,enabled,pause_slots FROM qdt_sensor_threshold
 ORDER BY CASE scope WHEN 'global' THEN 0 WHEN 'client' THEN 1 WHEN 'site' THEN 2 ELSE 3 END,scope_id,sensor,metric,subject_pattern`).Scan(&rows).Error; err != nil {
		return err
	}
	out, err := sensorThresholdView(db, rows)
	if err != nil {
		return err
	}
	return c.JSON(out)
}

type sensorThresholdInput struct {
	Scope          string   `json:"scope"`
	ScopeID        *int64   `json:"scope_id"`
	AgentID        string   `json:"agent_id"`
	Sensor         string   `json:"sensor"`
	Metric         string   `json:"metric"`
	SubjectPattern *string  `json:"subject_pattern"`
	Warning        *float64 `json:"warning"`
	Critical       *float64 `json:"critical"`
	Direction      string   `json:"direction"`
	Consecutive    *int     `json:"consecutive"`
	Enabled        *bool    `json:"enabled"`
	// nil keeps the stored pause windows and recipients on update.
	Pause  *[]sensors.PauseWindow `json:"pause"`
	Notify *[]sensorNotifyInput   `json:"notify"`
	slots  sensors.Slots
}

func validSensorThreshold(in *sensorThresholdInput) error {
	if !slices.Contains([]string{"global", "client", "site", "agent"}, in.Scope) {
		return fiber.NewError(400, "Ungültiger Geltungsbereich.")
	}
	if !sensors.ValidSensor(in.Sensor) || !sensors.ValidMetric(in.Metric) {
		return fiber.NewError(400, "Ungültiger Sensor oder Messwert.")
	}
	if in.SubjectPattern == nil || *in.SubjectPattern == "" {
		all := "*"
		in.SubjectPattern = &all
	}
	if len(*in.SubjectPattern) > 200 || strings.ContainsRune(*in.SubjectPattern, 0) {
		return fiber.NewError(400, "Ungültiges Subjektmuster.")
	}
	if in.Pause != nil {
		slots, err := sensors.SlotsFromWindows(*in.Pause)
		if err != nil {
			return fiber.NewError(400, err.Error())
		}
		in.slots = slots
	}
	for _, v := range []*float64{in.Warning, in.Critical} {
		if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
			return fiber.NewError(400, "Ungültiger Schwellwert.")
		}
	}
	if in.Direction == "" {
		in.Direction = "above"
	}
	if in.Direction != "above" && in.Direction != "below" {
		return fiber.NewError(400, "Richtung muss above oder below sein.")
	}
	if in.Warning != nil && in.Critical != nil && (in.Direction == "above" && *in.Critical < *in.Warning || in.Direction == "below" && *in.Critical > *in.Warning) {
		return fiber.NewError(400, "Die kritische Schwelle muss hinter der Warnschwelle liegen.")
	}
	if in.Consecutive == nil {
		two := 2
		in.Consecutive = &two
	}
	if *in.Consecutive < 1 || *in.Consecutive > 20 {
		return fiber.NewError(400, "Wiederholungen müssen zwischen 1 und 20 liegen.")
	}
	if in.Enabled == nil {
		yes := true
		in.Enabled = &yes
	}
	return nil
}

// sensorThresholdScope resolves and authorizes the scope target: global needs
// no ID; agent accepts agent_id instead of the numeric scope_id.
func (s *Server) sensorThresholdScope(tx *gorm.DB, c fiber.Ctx, in *sensorThresholdInput) error {
	switch in.Scope {
	case "global":
		in.ScopeID = nil
		return nil
	case "agent":
		if in.ScopeID == nil && in.AgentID != "" {
			pk, err := s.agentPK(c, in.AgentID)
			if err != nil {
				return err
			}
			in.ScopeID = &pk
		}
		if in.ScopeID == nil {
			return fiber.NewError(400, "Für Geräteschwellen ist agent_id oder scope_id erforderlich.")
		}
		var agent string
		q := tx.Table("agents_agent").Select("agent_id").Where("id=?", *in.ScopeID).Scan(&agent)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			return agentNotFound()
		}
		return s.hasPermOnAgent(c, agent)
	default:
		if in.ScopeID == nil || *in.ScopeID < 1 {
			return fiber.NewError(400, "Für Kunden- und Standortschwellen ist scope_id erforderlich.")
		}
		return hasPermOnObject(tx, c, in.Scope == "site", *in.ScopeID)
	}
}

func (s *Server) saveSensorThreshold(c fiber.Ctx) error {
	var id int64
	var err error
	if c.Method() == fiber.MethodPut {
		if id, err = identifier(c); err != nil {
			return err
		}
	}
	var in sensorThresholdInput
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return fiber.NewError(400, "Ungültige Anfrage.")
	}
	if err := validSensorThreshold(&in); err != nil {
		return err
	}
	p := principal(c)
	var saved fiber.Map
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := s.sensorThresholdScope(tx, c, &in); err != nil {
			return err
		}
		var before map[string]any
		if id != 0 {
			row, err := s.lockSensorThreshold(tx, c, id)
			if err != nil {
				return err
			}
			before = row
		}
		values := map[string]any{"scope": in.Scope, "scope_id": in.ScopeID, "sensor": in.Sensor, "metric": in.Metric,
			"subject_pattern": *in.SubjectPattern, "warning": in.Warning, "critical": in.Critical, "direction": in.Direction,
			"consecutive": *in.Consecutive, "enabled": *in.Enabled, "updated_at": time.Now().UTC()}
		if in.Pause != nil || id == 0 {
			values["pause_slots"] = in.slots
		}
		if in.Notify != nil {
			if err := validSensorNotify(tx, *in.Notify); err != nil {
				return err
			}
		}
		var result *gorm.DB
		if id == 0 {
			result = tx.Table("qdt_sensor_threshold").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values)
			id = int64(checkResultInt(values["id"]))
		} else {
			result = tx.Table("qdt_sensor_threshold").Where("id=?", id).Updates(values)
		}
		if result.Error != nil {
			if strings.Contains(result.Error.Error(), "qdt_sensor_threshold_unique") {
				return fiber.NewError(400, "Für diesen Geltungsbereich gibt es diese Schwelle schon.")
			}
			return result.Error
		}
		if in.Notify != nil {
			if err := saveSensorNotify(tx, id, *in.Notify); err != nil {
				return err
			}
		}
		var rows []sensors.Threshold
		if err := tx.Raw("SELECT id,scope,scope_id,sensor,metric,subject_pattern,warning,critical,direction,consecutive,enabled,pause_slots FROM qdt_sensor_threshold WHERE id=?", id).Scan(&rows).Error; err != nil {
			return err
		}
		view, err := sensorThresholdView(tx, rows)
		if err != nil || len(view) != 1 {
			return errors.Join(err, errors.New("saved threshold missing"))
		}
		saved = view[0]
		action := "add"
		if before != nil {
			action = "modify"
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "sensor_threshold", Action: action,
			Message:     fmt.Sprintf("%s changed sensor threshold %s.%s (%s)", p.User.Username, in.Sensor, in.Metric, in.Scope),
			BeforeValue: before, AfterValue: saved})
	})
	if err != nil {
		return err
	}
	return c.JSON(saved)
}

func (s *Server) deleteSensorThreshold(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	p := principal(c)
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := s.lockSensorThreshold(tx, c, id)
		if err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM qdt_sensor_threshold WHERE id=?", id).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "sensor_threshold", Action: "delete",
			Message: fmt.Sprintf("%s deleted sensor threshold %v.%v", p.User.Username, before["sensor"], before["metric"]), BeforeValue: before})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"deleted": id})
}

// lockSensorThreshold loads a stored threshold and authorizes its current scope.
func (s *Server) lockSensorThreshold(tx *gorm.DB, c fiber.Ctx, id int64) (map[string]any, error) {
	before, err := readRow(tx, "qdt_sensor_threshold", id, true)
	if err != nil {
		return nil, lookupError(err, "SensorThreshold")
	}
	in := sensorThresholdInput{Scope: checkResultText(before["scope"])}
	if before["scope_id"] != nil {
		scopeID := int64(checkResultInt(before["scope_id"]))
		in.ScopeID = &scopeID
	}
	return before, s.sensorThresholdScope(tx, c, &in)
}

// RunSensorEvents dispatches confirmed sensor state changes to alerts and
// flows, delivers due rule notifications, and applies sensor retention once
// an hour. The 10 s tick is the escalation scheduler.
func (s *Server) RunSensorEvents(ctx context.Context) error {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	var pruned time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-tick.C:
			if err := s.dispatchSensorEvents(ctx); err != nil && ctx.Err() == nil {
				s.Logger.Error("Sensor event processing failed", "error", err)
			}
			if err := s.deliverSensorNotifications(ctx, now.UTC()); err != nil && ctx.Err() == nil {
				s.Logger.Error("Sensor notification processing failed", "error", err)
			}
			if now.Sub(pruned) >= time.Hour {
				pruned = now
				if _, err := sensors.Prune(ctx, s.DB, now.UTC()); err != nil && ctx.Err() == nil {
					s.Logger.Error("Sensor retention failed", "error", err)
				}
			}
		}
	}
}

func (s *Server) dispatchSensorEvents(ctx context.Context) error {
	const batch = 100
	var firstErr error
	for range 20 {
		var ids []int64
		if err := s.DB.WithContext(ctx).Raw("SELECT id FROM qdt_sensor_event WHERE NOT dispatched ORDER BY id LIMIT ?", batch).Scan(&ids).Error; err != nil {
			return err
		}
		failed := 0
		for _, id := range ids {
			// A failing event must not block the ones behind it; it is retried next tick.
			if err := s.dispatchSensorEvent(ctx, id); err != nil {
				failed++
				if firstErr == nil {
					firstErr = fmt.Errorf("sensor event %d: %w", id, err)
				}
			}
		}
		if len(ids) < batch || failed > 0 {
			break
		}
	}
	return firstErr
}

type sensorEvent struct {
	ID                                int64
	AgentPK                           int64
	AgentID                           string
	Sensor, Subject, Metric           string
	FromState, ToState, Text, Message string
	Value                             *float64
	At                                time.Time
}

func (s *Server) dispatchSensorEvent(ctx context.Context, id int64) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e sensorEvent
		q := tx.Raw(`SELECT e.id,e.agent_id AS agent_pk,a.agent_id,e.sensor,e.subject,e.metric,e.from_state,e.to_state,e.text,e.message,e.value,e.at
 FROM qdt_sensor_event e JOIN agents_agent a ON a.id=e.agent_id WHERE e.id=? AND NOT e.dispatched FOR UPDATE OF e SKIP LOCKED`, id).Scan(&e)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		paused, err := s.sensorAlert(tx, e)
		if err != nil {
			return err
		}
		// A pause silences everything but storage: no alert, notification or flow.
		if s.AutomationFlowsEnabled && !paused {
			if err := s.sensorFlows(tx, e); err != nil {
				return err
			}
		}
		return tx.Exec("UPDATE qdt_sensor_event SET dispatched=true WHERE id=?", e.ID).Error
	})
}

func sensorAlertMessage(hostname string, e sensorEvent) string {
	what := e.Sensor
	if e.Subject != "" {
		what += " " + e.Subject
	}
	detail := e.Message
	if detail == "" {
		detail = e.Metric + " " + map[string]string{"ok": "wieder in Ordnung", "warning": "Warnung", "critical": "kritisch"}[e.ToState]
		if e.Value != nil {
			detail += fmt.Sprintf(" (%g)", *e.Value)
		}
	}
	return fmt.Sprintf("%s · Sensor %s: %s", hostname, what, detail)
}

// sensorAlert opens, updates or resolves the one alert of a reading through
// the existing alert path: alerts_alert (type "sensor"), the agent's
// effective alert template (check settings), and the push, Matrix, email and
// SMS queues. Maintenance mode suppresses new alerts like for checks.
// A rule (the matched threshold) adds pause windows and its own recipients:
// with recipients, the template's email/SMS/push are replaced by the
// escalation in deliverSensorNotifications. It reports whether the rule is paused.
func (s *Server) sensorAlert(tx *gorm.DB, e sensorEvent) (bool, error) {
	if e.ToState != "ok" && e.ToState != "warning" && e.ToState != "critical" {
		return false, nil
	}
	var link struct {
		AlertID     *int64
		Resolved    *bool
		Severity    *string
		ThresholdID *int64
	}
	q := tx.Raw(`SELECT l.alert_id,al.resolved,al.severity,l.threshold_id FROM qdt_sensor_latest l LEFT JOIN alerts_alert al ON al.id=l.alert_id
 WHERE l.agent_id=? AND l.sensor=? AND l.subject=? AND l.metric=? FOR UPDATE OF l`, e.AgentPK, e.Sensor, e.Subject, e.Metric).Scan(&link)
	if q.Error != nil || q.RowsAffected == 0 {
		return false, q.Error
	}
	rule, err := loadSensorRule(tx, link.ThresholdID)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	paused := rule.paused(now)
	open := link.AlertID != nil && link.Resolved != nil && !*link.Resolved
	key := []any{e.AgentPK, e.Sensor, e.Subject, e.Metric}
	setLink := func(id *int64, deferred bool) error {
		return tx.Exec("UPDATE qdt_sensor_latest SET alert_id=?,deferred=? WHERE agent_id=? AND sensor=? AND subject=? AND metric=?", append([]any{id, deferred}, key...)...).Error
	}
	agent, err := resultAgent(tx, e.AgentPK, false)
	if err != nil {
		return paused, err
	}
	message := sensorAlertMessage(checkResultText(agent["hostname"]), e)
	if e.ToState == "ok" {
		if !open {
			return paused, setLink(nil, false)
		}
		id := *link.AlertID
		if err := tx.Table("alerts_alert").Where("id=?", id).Updates(map[string]any{"resolved": true, "resolved_on": now, "snoozed": false, "snooze_until": nil, "message": message}).Error; err != nil {
			return paused, err
		}
		if err := setLink(nil, false); err != nil {
			return paused, err
		}
		// A ticket of this alert gets the recovery comment like check tickets.
		if err := syncServiceRMMTicket(tx, id, agent, map[string]any{"sensor_create_ticket": true}, "sensor", now); err != nil {
			return paused, err
		}
		if paused {
			return paused, tx.Exec("UPDATE qdt_sensor_notification SET resolved_state='skipped',resolved_at=? WHERE alert_id=? AND resolved_state IS NULL", now, id).Error
		}
		if rule.notify {
			return paused, s.enqueueMatrixAlert(tx, id, true)
		}
		return paused, errors.Join(s.enqueueEmailAlert(tx, id, true), s.enqueueMatrixAlert(tx, id, true), s.enqueueSMSAlert(tx, id, true))
	}
	if agent["maintenance_mode"] == true {
		return paused, nil
	}
	if paused && !open {
		// Stored and logged, alerted once the pause is over if still a problem.
		return paused, setLink(nil, true)
	}
	severity := "warning"
	if e.ToState == "critical" {
		severity = "error"
	}
	template, err := effectiveCheckAlertTemplate(tx, agent)
	if err != nil {
		return paused, err
	}
	visible := true
	if allowed := checkResultArray(template["check_dashboard_alert_severity"]); len(allowed) > 0 {
		visible = slices.Contains(allowed, any(severity))
	}
	if open {
		id := *link.AlertID
		changes := map[string]any{"severity": severity, "message": message}
		if visible {
			changes["hidden"] = false
		}
		if err := tx.Table("alerts_alert").Where("id=?", id).Updates(changes).Error; err != nil {
			return paused, err
		}
		if paused || link.Severity != nil && *link.Severity == severity {
			return paused, nil
		}
		if rule.notify {
			return paused, s.enqueueMatrixAlert(tx, id, false)
		}
		return paused, errors.Join(s.enqueueMatrixAlert(tx, id, false), s.enqueueEmailAlert(tx, id, false), s.enqueueSMSAlert(tx, id, false))
	}
	row := map[string]any{"agent_id": e.AgentPK, "alert_type": "sensor", "message": message, "alert_time": now,
		"severity": severity, "hidden": !visible, "resolved": false, "snoozed": false}
	if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(row).Error; err != nil {
		return paused, err
	}
	id := int64(checkResultInt(row["id"]))
	if err := setLink(&id, false); err != nil {
		return paused, err
	}
	if rule.notify {
		return paused, s.enqueueMatrixAlert(tx, id, false)
	}
	return paused, errors.Join(s.enqueuePushAlert(tx, id), s.enqueueMatrixAlert(tx, id, false), s.enqueueEmailAlert(tx, id, false), s.enqueueSMSAlert(tx, id, false))
}

func sensorTriggerMatches(config map[string]any, e sensorEvent) bool {
	if flowText(config, "sensor") != e.Sensor {
		return false
	}
	if m := flowText(config, "metric"); m != "" && m != e.Metric {
		return false
	}
	if sub, set := config["subject"].(string); set && !sensors.Glob(sub, e.Subject) {
		return false
	}
	states := []any{"warning", "critical"}
	if raw, ok := config["states"].([]any); ok {
		states = raw
	}
	return slices.Contains(states, any(e.ToState))
}

// sensorFlows starts every enabled flow whose start step listens for this
// sensor change on this device. The event ID is the idempotency key.
func (s *Server) sensorFlows(tx *gorm.DB, e sensorEvent) error {
	var ids []int64
	if err := tx.Raw(`SELECT f.id FROM go_automation_flow f JOIN go_automation_flow_version v ON v.flow_id=f.id AND v.version=f.version
 WHERE f.enabled AND f.activated_at IS NOT NULL AND f.activated_at<=? AND v.agent_ids @> jsonb_build_array(?::text)
 AND v.graph->'nodes' @> '[{"type":"start","config":{"trigger":"sensor"}}]'::jsonb ORDER BY f.id`, e.At, e.AgentID).Scan(&ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		v, found, err := loadFlowTrigger(tx, id)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		g, err := parseFlowGraph(v.VersionRow.Graph)
		if err != nil {
			continue
		}
		start := g.Start()
		if start.Config["trigger"] != "sensor" || !sensorTriggerMatches(start.Config, e) {
			continue
		}
		input := map[string]any{"sensor": e.Sensor, "subject": e.Subject, "metric": e.Metric, "from_state": e.FromState,
			"to_state": e.ToState, "message": e.Message, "text": e.Text}
		if e.Value != nil {
			input["value"] = *e.Value
		}
		data, err := json.Marshal(map[string]any{"input": input, "sensor_event_id": e.ID})
		if err != nil {
			return err
		}
		if err := s.flowAutomaticRun(tx, v, "sensor", strconv.FormatInt(e.ID, 10), e.AgentID, start.ID, data); err != nil {
			return err
		}
	}
	return nil
}

// flowSensorStep reads the device's current sensor state for a "sensors" step.
func flowSensorStep(tx *gorm.DB, agentID string, config map[string]any) (map[string]any, error) {
	q := tx.Table("qdt_sensor_latest l").Joins("JOIN agents_agent a ON a.id=l.agent_id").Where("a.agent_id=?", agentID)
	for _, key := range []string{"sensor", "metric"} {
		if v := flowText(config, key); v != "" {
			q = q.Where("l."+key+"=?", v)
		}
	}
	var rows []struct {
		Subject, State, Message string
		Value                   *float64
	}
	if err := q.Select("l.subject,l.state,l.message,l.value").Scan(&rows).Error; err != nil {
		return nil, err
	}
	rank := map[string]int{"ok": 1, "unknown": 2, "warning": 3, "critical": 4}
	out := map[string]any{"worst_state": "none", "message": "", "readings": 0, "problem_count": 0}
	worst, readings, problems := 0, 0, 0
	for _, r := range rows {
		if sub, set := config["subject"].(string); set && !sensors.Glob(sub, r.Subject) {
			continue
		}
		readings++
		if r.State == "warning" || r.State == "critical" {
			problems++
		}
		if rank[r.State] > worst {
			worst = rank[r.State]
			out["worst_state"], out["message"] = r.State, r.Message
		}
		if r.Value != nil {
			if m, ok := out["max_value"].(float64); !ok || *r.Value > m {
				out["max_value"] = *r.Value
			}
		}
	}
	out["readings"], out["problem_count"] = readings, problems
	return out, nil
}
