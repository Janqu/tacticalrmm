package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/jobs"
	"github.com/Janqu/qdt-rmm-go/internal/sensors"
)

type FlowGraph struct {
	SchemaVersion int        `json:"schema_version"`
	Nodes         []FlowNode `json:"nodes"`
	Edges         []FlowEdge `json:"edges"`
}

type FlowNode struct {
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
}

type FlowEdge struct {
	Source string `json:"source"`
	Port   string `json:"port"`
	Target string `json:"target"`
}

func (g FlowGraph) Start() FlowNode {
	for _, n := range g.Nodes {
		if n.Type == "start" {
			return n
		}
	}
	return FlowNode{}
}

func (g FlowGraph) Node(id string) (FlowNode, bool) {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return FlowNode{}, false
}

func (g FlowGraph) Next(id, port string) string {
	for _, e := range g.Edges {
		if e.Source == id && e.Port == port {
			return e.Target
		}
	}
	return ""
}

var flowIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
var flowServiceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_. $-]{0,127}$`)

func flowText(config map[string]any, key string) string {
	v, _ := config[key].(string)
	return v
}

func flowNumber(v any) (float64, bool) {
	var n float64
	switch v := v.(type) {
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case json.Number:
		var err error
		n, err = v.Float64()
		if err != nil {
			return 0, false
		}
	case float64:
		n = v
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && math.Abs(n) <= (1<<53)-1
}

func flowInt(v any, low, high int) (int, bool) {
	n, ok := flowNumber(v)
	return int(n), ok && n == math.Trunc(n) && n >= float64(low) && n <= float64(high)
}

func flowIsText(v any, limit int, emptyOK bool) bool {
	s, ok := v.(string)
	return ok && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && len(s) <= limit && (emptyOK || strings.TrimSpace(s) != "")
}

func flowKeys(config map[string]any, allowed ...string) error {
	for key := range config {
		if !slices.Contains(allowed, key) {
			return errors.New("Unbekanntes Konfigurationsfeld.")
		}
	}
	return nil
}

type flowSchedule struct {
	jobs.ReportSchedule
	SecondRunTime string
	AnchorWeek    time.Time
}

func FlowSchedule(config map[string]any) (flowSchedule, error) {
	s := flowSchedule{ReportSchedule: jobs.ReportSchedule{Frequency: flowText(config, "frequency"), RunTime: flowText(config, "run_time"), Timezone: flowText(config, "timezone"), MonthDay: 1}}
	fields := []string{"trigger", "frequency", "run_time", "timezone"}
	var ok bool
	switch s.Frequency {
	case "daily":
		if raw, exists := config["weekdays"]; exists {
			fields = append(fields, "weekdays")
			days, valid := raw.([]any)
			valid = valid && len(days) > 0 && len(days) <= 7
			for _, v := range days {
				day, inRange := flowInt(v, 0, 6)
				if !inRange || slices.Contains(s.Weekdays, day) {
					valid = false
					break
				}
				s.Weekdays = append(s.Weekdays, day)
			}
			if !valid {
				return s, errors.New("Die Wochentage müssen 0 (Montag) bis 6 (Sonntag) sein, jeder höchstens einmal.")
			}
		}
	case "weekly", "biweekly":
		fields = append(fields, "weekday")
		if s.Weekday, ok = flowInt(config["weekday"], 0, 6); !ok {
			return s, errors.New("Der Wochentag muss zwischen 0 (Montag) und 6 (Sonntag) liegen.")
		}
		if s.Frequency == "biweekly" {
			fields = append(fields, "week_start")
			anchor := flowText(config, "week_start")
			day, err := time.Parse("2006-01-02", anchor)
			if err != nil || day.Format("2006-01-02") != anchor {
				return s, errors.New("Für den Zweiwochenrhythmus ist ein gültiges Startdatum erforderlich.")
			}
			s.AnchorWeek = day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
		}
	case "monthly":
		fields = append(fields, "month_day")
		if s.MonthDay, ok = flowInt(config["month_day"], 1, 31); !ok {
			return s, errors.New("Der Tag im Monat muss zwischen 1 und 31 liegen.")
		}
	default:
		return s, errors.New("Unbekanntes Zeitplanintervall.")
	}
	if extra, exists := config["second_run_time"]; exists {
		fields = append(fields, "second_run_time")
		if !flowIsText(extra, 5, false) || extra == s.RunTime {
			return s, errors.New("Die zweite Uhrzeit muss gültig und von der ersten verschieden sein.")
		}
		s.SecondRunTime = extra.(string)
	}
	if err := flowKeys(config, fields...); err != nil {
		return s, err
	}
	_, err := nextFlowOccurrence(s, time.Unix(0, 0))
	return s, err
}

func nextFlowOccurrence(s flowSchedule, after time.Time) (time.Time, error) {
	base := s.ReportSchedule
	if base.Frequency == "biweekly" {
		base.Frequency = "weekly"
		zone, err := time.LoadLocation(base.Timezone)
		if err != nil || base.Timezone == "Local" {
			return time.Time{}, errors.New("Ungültige Zeitzone.")
		}
		start := time.Date(s.AnchorWeek.Year(), s.AnchorWeek.Month(), s.AnchorWeek.Day(), 0, 0, 0, 0, zone)
		if after.Before(start) {
			after = start.Add(-time.Nanosecond)
		}
	}
	var next time.Time
	for _, clock := range []string{s.RunTime, s.SecondRunTime} {
		if clock == "" {
			continue
		}
		base.RunTime = clock
		candidate, err := jobs.NextReportOccurrence(base, after)
		if err != nil {
			return time.Time{}, err
		}
		if s.Frequency == "biweekly" {
			zone, _ := time.LoadLocation(s.Timezone)
			local := candidate.In(zone)
			day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
			week := day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
			if int(week.Sub(s.AnchorWeek)/(7*24*time.Hour))%2 != 0 {
				candidate, err = jobs.NextReportOccurrence(base, candidate)
				if err != nil {
					return time.Time{}, err
				}
			}
		}
		if next.IsZero() || candidate.Before(next) {
			next = candidate
		}
	}
	return next, nil
}

func flowInputDeclaration(start FlowNode) (map[string]any, error) {
	raw, exists := start.Config["inputs"]
	if !exists {
		return nil, nil
	}
	fields, ok := raw.(map[string]any)
	if !ok || fields == nil || len(fields) > 16 {
		return nil, errors.New("Für Webhooks sind höchstens 16 Eingabefelder zulässig.")
	}
	for field, kind := range fields {
		if !flowIdentifier.MatchString(field) || (kind != "string" && kind != "boolean" && kind != "number") {
			return nil, errors.New("Ungültiger Name oder Typ eines Eingabefelds.")
		}
	}
	return fields, nil
}

func flowValueMatches(v any, kind string) bool {
	switch kind {
	case "string":
		return flowIsText(v, 1024, true)
	case "number":
		_, ok := flowNumber(v)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	default:
		return false
	}
}

func ValidateFlowWebhookInput(start FlowNode, input map[string]any) error {
	fields, err := flowInputDeclaration(start)
	if err != nil {
		return err
	}
	if len(input) != len(fields) {
		return errors.New("Die Eingabefelder müssen der veröffentlichten Definition entsprechen.")
	}
	for name, kind := range fields {
		if !flowValueMatches(input[name], kind.(string)) {
			return fmt.Errorf("Ungültiger Wert für das Eingabefeld %s.", name)
		}
	}
	return nil
}

func validateFlowConfig(n FlowNode) error {
	c := n.Config
	if c == nil {
		return errors.New("Die Konfiguration fehlt.")
	}
	switch n.Type {
	case "start":
		switch flowText(c, "trigger") {
		case "manual":
			return flowKeys(c, "trigger")
		case "webhook":
			if _, err := flowInputDeclaration(n); err != nil {
				return err
			}
			return flowKeys(c, "trigger", "inputs")
		case "alarm":
			if _, ok := flowInt(c["check_id"], 1, math.MaxInt32); !ok {
				return errors.New("Für den Alarm ist eine gültige Check-ID erforderlich.")
			}
			return flowKeys(c, "trigger", "check_id")
		case "schedule":
			_, err := FlowSchedule(c)
			return err
		case "sensor":
			if !sensors.ValidSensor(flowText(c, "sensor")) {
				return errors.New("Für den Sensor-Auslöser ist ein gültiger Sensor erforderlich.")
			}
			if err := validFlowSensorFilter(c); err != nil {
				return err
			}
			if raw, set := c["states"]; set {
				states, ok := raw.([]any)
				ok = ok && len(states) > 0 && len(states) <= len(sensors.States)
				for i, v := range states {
					state, isText := v.(string)
					if !isText || !sensors.ValidState(state) || slices.Contains(states[:i], v) {
						ok = false
					}
				}
				if !ok {
					return errors.New("Die Zustände müssen ok, warning, critical oder unknown sein, jeder höchstens einmal.")
				}
			}
			return flowKeys(c, "trigger", "sensor", "metric", "subject", "states")
		default:
			return errors.New("Unbekannter Auslöser.")
		}
	case "sensors":
		if v, set := c["sensor"]; set && !(flowIsText(v, 40, false) && sensors.ValidSensor(v.(string))) {
			return errors.New("Ungültiger Sensor.")
		}
		if err := validFlowSensorFilter(c); err != nil {
			return err
		}
		return flowKeys(c, "sensor", "metric", "subject")
	case "wait":
		if _, ok := flowInt(c["seconds"], 1, 86400); !ok {
			return errors.New("Die Wartezeit muss zwischen 1 und 86400 Sekunden liegen.")
		}
		return flowKeys(c, "seconds")
	case "recheck":
		if _, ok := flowInt(c["check_id"], 1, math.MaxInt32); !ok {
			return errors.New("Ungültige Check-ID.")
		}
		return flowKeys(c, "check_id")
	case "manual_task":
		if _, ok := flowInt(c["task_id"], 1, math.MaxInt32); !ok {
			return errors.New("Ungültige Aufgaben-ID.")
		}
		return flowKeys(c, "task_id")
	case "service":
		if !flowServiceName.MatchString(flowText(c, "name")) || !slices.Contains([]string{"start", "stop", "restart"}, flowText(c, "action")) {
			return errors.New("Ungültiger Dienstname oder ungültige Dienstaktion.")
		}
		return flowKeys(c, "name", "action")
	case "ticket":
		if !flowIsText(c["title"], 200, false) {
			return errors.New("Ein Tickettitel mit maximal 200 Bytes ist erforderlich.")
		}
		if v, set := c["description"]; set && !flowIsText(v, 4096, true) {
			return errors.New("Ungültige Ticketbeschreibung.")
		}
		if _, set := c["priority"]; set && !slices.Contains([]string{"low", "normal", "high", "urgent"}, flowText(c, "priority")) {
			return errors.New("Ungültige Ticketpriorität.")
		}
		return flowKeys(c, "title", "description", "priority")
	case "notify":
		if !flowIsText(c["message"], 2048, false) {
			return errors.New("Eine Nachricht mit maximal 2048 Bytes ist erforderlich.")
		}
		switch flowText(c, "channel") {
		case "email":
			return flowKeys(c, "channel", "message")
		case "matrix":
			if _, ok := flowInt(c["channel_id"], 1, math.MaxInt32); !ok {
				return errors.New("Eine gültige Matrix-Kanal-ID ist erforderlich.")
			}
			return flowKeys(c, "channel", "message", "channel_id")
		default:
			return errors.New("Unbekannter Benachrichtigungskanal.")
		}
	case "condition":
		if !flowIdentifier.MatchString(flowText(c, "source")) || !flowIdentifier.MatchString(flowText(c, "field")) {
			return errors.New("Ungültige Quelle oder ungültiges Feld für die Bedingung.")
		}
		return flowKeys(c, "source", "field", "operator", "value")
	default:
		return errors.New("Unbekannter Schritttyp.")
	}
}

// validFlowSensorFilter checks the optional metric and subject (glob) of a
// sensor trigger or "sensors" step.
func validFlowSensorFilter(c map[string]any) error {
	if v, set := c["metric"]; set && !(flowIsText(v, 40, false) && sensors.ValidMetric(v.(string))) {
		return errors.New("Ungültiger Messwert.")
	}
	if v, set := c["subject"]; set && !flowIsText(v, 200, false) {
		return errors.New("Ungültiges Subjekt.")
	}
	return nil
}

func flowAllowedPort(nodeType, port string) bool {
	switch nodeType {
	case "start":
		return port == "success"
	case "condition":
		return port == "true" || port == "false"
	default:
		return port == "success" || port == "error"
	}
}

func flowOutputType(n FlowNode, field string) string {
	switch n.Type {
	case "recheck":
		if field == "passing" || field == "confirmed_problem" {
			return "boolean"
		}
	case "ticket":
		if field == "ticket_id" {
			return "number"
		}
	case "sensors":
		switch field {
		case "worst_state", "message":
			return "string"
		case "readings", "problem_count", "max_value":
			return "number"
		}
	case "start":
		if n.Config["trigger"] == "sensor" {
			switch field {
			case "sensor", "subject", "metric", "from_state", "to_state", "message", "text":
				return "string"
			case "value":
				return "number"
			}
			return ""
		}
		fields, _ := flowInputDeclaration(n)
		kind, _ := fields[field].(string)
		return kind
	}
	return ""
}

func validateFlowComparison(c map[string]any, kind string) error {
	if !flowValueMatches(c["value"], kind) {
		return errors.New("Der Vergleichswert muss zum Datentyp des gewählten Ausgabefelds passen.")
	}
	switch flowText(c, "operator") {
	case "eq", "ne":
		return nil
	case "gt", "gte", "lt", "lte":
		if kind == "number" {
			return nil
		}
	}
	return errors.New("Der Vergleichsoperator passt nicht zum ausgewählten Datentyp.")
}

func EvaluateFlowCondition(node FlowNode, outputs map[string]map[string]any) (bool, error) {
	c := node.Config
	actual := outputs[flowText(c, "source")][flowText(c, "field")]
	operator := flowText(c, "operator")
	var kind string
	switch actual.(type) {
	case bool:
		kind = "boolean"
	case string:
		kind = "string"
	default:
		kind = "number"
	}
	if !flowValueMatches(actual, kind) {
		return false, errors.New("Das ausgewählte Ergebnis fehlt oder hat einen ungültigen Datentyp.")
	}
	if err := validateFlowComparison(c, kind); err != nil {
		return false, err
	}
	if kind == "number" {
		a, _ := flowNumber(actual)
		b, _ := flowNumber(c["value"])
		switch operator {
		case "gt":
			return a > b, nil
		case "gte":
			return a >= b, nil
		case "lt":
			return a < b, nil
		case "lte":
			return a <= b, nil
		case "eq":
			return a == b, nil
		default:
			return a != b, nil
		}
	}
	if operator == "ne" {
		return actual != c["value"], nil
	}
	return actual == c["value"], nil
}

func ValidateFlowGraph(g FlowGraph) error {
	if g.SchemaVersion != 1 || len(g.Nodes) < 2 || len(g.Nodes) > 100 || len(g.Edges) > 198 {
		return errors.New("Ein Flow der Version 1 benötigt zwischen 2 und 100 Schritte.")
	}
	nodes := make(map[string]FlowNode, len(g.Nodes))
	var start string
	for _, n := range g.Nodes {
		if !flowIdentifier.MatchString(n.ID) {
			return errors.New("Ungültige Schritt-ID.")
		}
		if _, exists := nodes[n.ID]; exists {
			return fmt.Errorf("Die Schritt-ID %s ist doppelt vorhanden.", n.ID)
		}
		if err := validateFlowConfig(n); err != nil {
			return fmt.Errorf("Schritt %s: %w", n.ID, err)
		}
		nodes[n.ID] = n
		if n.Type == "start" {
			if start != "" {
				return errors.New("Ein Flow darf nur einen Startschritt haben.")
			}
			start = n.ID
		}
	}
	if start == "" {
		return errors.New("Der Startschritt fehlt.")
	}
	outgoing := map[string][]FlowEdge{}
	pending := map[string]int{}
	for _, e := range g.Edges {
		from, sourceExists := nodes[e.Source]
		_, targetExists := nodes[e.Target]
		if !sourceExists || !targetExists || e.Target == start || !flowAllowedPort(from.Type, e.Port) {
			return errors.New("Ungültiger Schritt oder Ausgang in einer Verbindung.")
		}
		for _, existing := range outgoing[e.Source] {
			if existing.Port == e.Port {
				return fmt.Errorf("Der Ausgang %s am Schritt %s ist bereits belegt.", e.Port, e.Source)
			}
		}
		outgoing[e.Source] = append(outgoing[e.Source], e)
		pending[e.Target]++
	}

	// A successful value may be read after a merge only if every incoming path produced it.
	available := map[string]map[string]bool{start: {}}
	queue := []string{start}
	visited := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		visited++
		n := nodes[id]
		if n.Type == "condition" {
			source := flowText(n.Config, "source")
			if !available[id][source] {
				return fmt.Errorf("Schritt %s: Die Quelle %s liefert nicht auf allen Pfaden ein Ergebnis.", id, source)
			}
			kind := flowOutputType(nodes[source], flowText(n.Config, "field"))
			if err := validateFlowComparison(n.Config, kind); err != nil {
				return fmt.Errorf("Schritt %s: %w", id, err)
			}
		}
		for _, e := range outgoing[id] {
			path := maps.Clone(available[id])
			if e.Port == "success" {
				path[id] = true
			}
			if shared, seen := available[e.Target]; seen {
				maps.DeleteFunc(shared, func(k string, _ bool) bool { return !path[k] })
			} else {
				available[e.Target] = path
			}
			pending[e.Target]--
			if pending[e.Target] == 0 {
				queue = append(queue, e.Target)
			}
		}
	}
	if visited != len(nodes) {
		return errors.New("Der Flow enthält eine Schleife oder einen unerreichbaren Schritt.")
	}
	return nil
}
