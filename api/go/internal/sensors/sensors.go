// Package sensors validates, evaluates and stores the standardized agent
// sensor readings ("agent-sensors" telemetry and the "sensors" pull request).
package sensors

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxReadings = 1000
	// MaxEncodedBytes bounds one MessagePack report before it is decoded.
	MaxEncodedBytes = 256 << 10
)

var (
	ErrInvalid     = errors.New("invalid sensor report")
	sensorPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	metricPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	attrKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	States         = []string{"ok", "warning", "critical", "unknown"}
)

type Reading struct {
	Sensor  string            `json:"sensor"`
	Subject string            `json:"subject"`
	Metric  string            `json:"metric"`
	Value   *float64          `json:"value"`
	Text    string            `json:"text"`
	Unit    string            `json:"unit"`
	State   string            `json:"state"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs"`
}

type Report struct {
	AgentID     string
	CollectedAt time.Time
	Readings    []Reading
}

func ValidSensor(s string) bool { return sensorPattern.MatchString(s) }
func ValidMetric(s string) bool { return metricPattern.MatchString(s) }
func ValidState(s string) bool {
	for _, v := range States {
		if v == s {
			return true
		}
	}
	return false
}

func cleanText(v any, limit int) (string, bool) {
	if v == nil {
		return "", true
	}
	s, ok := v.(string)
	return s, ok && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func number(v any) (*float64, bool) {
	var n float64
	switch x := v.(type) {
	case nil:
		return nil, true
	case float64:
		n = x
	case float32:
		n = float64(x)
	case int64:
		n = float64(x)
	case uint64:
		n = float64(x)
	default:
		return nil, false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, false
	}
	return &n, true
}

// Parse validates a decoded report (map from MessagePack or JSON). Times must
// be RFC 3339 strings; MessagePack time values never reach here because the
// agent bus decoder rejects extension types. Later duplicates of one
// sensor/subject/metric replace earlier ones so one upsert can take them all.
func Parse(value any, now time.Time) (Report, error) {
	var r Report
	p, ok := value.(map[string]any)
	if !ok {
		return r, ErrInvalid
	}
	if r.AgentID, ok = cleanText(p["agent_id"], 200); !ok || r.AgentID == "" {
		return r, ErrInvalid
	}
	raw, ok := p["collected_at"].(string)
	if !ok {
		return r, ErrInvalid
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || at.After(now.Add(time.Hour)) || at.Before(now.AddDate(0, 0, -7)) {
		return r, ErrInvalid
	}
	r.CollectedAt = at.UTC()
	if at.After(now) {
		r.CollectedAt = now.UTC()
	}
	items, ok := p["readings"].([]any)
	if !ok && p["readings"] != nil {
		return r, ErrInvalid
	}
	if len(items) > MaxReadings {
		return r, ErrInvalid
	}
	index := map[[3]string]int{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return r, ErrInvalid
		}
		var x Reading
		var good [7]bool
		x.Sensor, good[0] = m["sensor"].(string)
		x.Subject, good[1] = cleanText(m["subject"], 200)
		x.Metric, good[2] = m["metric"].(string)
		x.Value, good[3] = number(m["value"])
		x.Text, good[4] = cleanText(m["text"], 500)
		x.Unit, good[5] = cleanText(m["unit"], 32)
		x.Message, good[6] = cleanText(m["message"], 300)
		for _, g := range good {
			if !g {
				return r, ErrInvalid
			}
		}
		if !ValidSensor(x.Sensor) || !ValidMetric(x.Metric) {
			return r, ErrInvalid
		}
		state, ok := cleanText(m["state"], 16)
		if state == "" {
			state = "unknown"
		}
		if !ok || !ValidState(state) {
			return r, ErrInvalid
		}
		x.State = state
		if attrs, exists := m["attrs"]; exists && attrs != nil {
			am, ok := attrs.(map[string]any)
			if !ok || len(am) > 16 {
				return r, ErrInvalid
			}
			x.Attrs = make(map[string]string, len(am))
			for k, v := range am {
				s, ok := cleanText(v, 200)
				if !ok || !attrKeyPattern.MatchString(k) {
					return r, ErrInvalid
				}
				x.Attrs[k] = s
			}
		}
		key := [3]string{x.Sensor, x.Subject, x.Metric}
		if i, seen := index[key]; seen {
			r.Readings[i] = x
			continue
		}
		index[key] = len(r.Readings)
		r.Readings = append(r.Readings, x)
	}
	return r, nil
}

// Threshold is a server-side rule. The most specific scope wins
// (agent > site > client > global); within one scope an exact subject beats a
// glob, and a longer pattern beats a shorter one.
type Threshold struct {
	ID             int64    `json:"id"`
	Scope          string   `json:"scope"`
	ScopeID        *int64   `json:"scope_id"`
	Sensor         string   `json:"sensor"`
	Metric         string   `json:"metric"`
	SubjectPattern string   `json:"subject_pattern"`
	Warning        *float64 `json:"warning"`
	Critical       *float64 `json:"critical"`
	Direction      string   `json:"direction"`
	Consecutive    int      `json:"consecutive"`
	Enabled        bool     `json:"enabled"`
	PauseSlots     Slots    `json:"pause_slots"`
}

// Glob matches * (any run) and ? (one rune); unlike path.Match, * spans "/".
func Glob(pattern, s string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	p, t := []rune(pattern), []rune(s)
	// Iterative wildcard match with single backtrack point.
	pi, ti, star, mark := 0, 0, -1, 0
	for ti < len(t) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]):
			pi++
			ti++
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, ti
			pi++
		case star >= 0:
			pi, mark = star+1, mark+1
			ti = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

var scopeRank = map[string]int{"global": 1, "client": 2, "site": 3, "agent": 4}

// Resolve returns the winning enabled threshold for a reading, or nil. The
// caller passes only thresholds of the agent's own scopes.
func Resolve(ths []Threshold, r Reading) *Threshold {
	var best *Threshold
	score := func(t *Threshold) [3]int {
		exact := 0
		if !strings.ContainsAny(t.SubjectPattern, "*?") {
			exact = 1
		}
		return [3]int{scopeRank[t.Scope], exact, len(t.SubjectPattern)}
	}
	for i := range ths {
		t := &ths[i]
		if !t.Enabled || t.Sensor != r.Sensor || t.Metric != r.Metric || !Glob(t.SubjectPattern, r.Subject) {
			continue
		}
		if best == nil {
			best = t
			continue
		}
		a, b := score(t), score(best)
		if a[0] > b[0] || a[0] == b[0] && (a[1] > b[1] || a[1] == b[1] && a[2] > b[2]) {
			best = t
		}
	}
	return best
}

// Evaluate applies a threshold to a numeric reading. Without threshold,
// limits (a rule only for pauses and notifications) or value the agent's own
// state stands.
func Evaluate(t *Threshold, r Reading) string {
	if t == nil || r.Value == nil || t.Warning == nil && t.Critical == nil {
		return r.State
	}
	v := *r.Value
	hit := func(limit *float64) bool {
		if limit == nil {
			return false
		}
		if t.Direction == "below" {
			return v <= *limit
		}
		return v >= *limit
	}
	switch {
	case hit(t.Critical):
		return "critical"
	case hit(t.Warning):
		return "warning"
	}
	return "ok"
}

// Prior is the stored debounce state of one reading.
type Prior struct {
	Exists       bool
	State        string
	PendingState string
	PendingCount int
}

// Debounce confirms a new state only after it held for need consecutive
// readings. A first sighting that is ok/unknown is taken as is and is no
// transition; a first problem starts as unknown and pending.
func Debounce(p Prior, evaluated string, need int) (state, pending string, count int, changed bool) {
	need = max(1, need)
	if !p.Exists {
		if evaluated == "ok" || evaluated == "unknown" {
			return evaluated, "", 0, false
		}
		p = Prior{Exists: true, State: "unknown"}
	}
	if evaluated == p.State {
		return p.State, "", 0, false
	}
	count = 1
	if evaluated == p.PendingState {
		count = p.PendingCount + 1
	}
	if count >= need {
		return evaluated, "", 0, true
	}
	return p.State, evaluated, count, false
}

// Need is the number of consecutive readings a transition requires: the
// threshold's own count for problem states, two otherwise.
func Need(t *Threshold, evaluated string) int {
	if t != nil && t.Consecutive > 0 && (evaluated == "warning" || evaluated == "critical") {
		return t.Consecutive
	}
	return 2
}
