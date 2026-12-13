package sensors

import (
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"strings"

	"gorm.io/gorm"
)

const MaxProbesPerAgent = 200

var (
	ProbeTypes   = []string{"ping", "tcp", "http", "smtp", "imap", "pop3", "dns"}
	hostLabel    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	probePath    = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@%/?-]{0,499}$`)
	defaultPorts = map[string]int{"http": 80, "smtp": 25, "imap": 143, "pop3": 110, "dns": 53}
)

// ValidTarget accepts an IP address or a DNS host name, never a URL.
func ValidTarget(target string) bool {
	if _, err := netip.ParseAddr(target); err == nil {
		return true
	}
	name := strings.TrimSuffix(target, ".")
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

type Probe struct {
	ID        int64           `json:"id"`
	SiteID    *int64          `json:"site_id,omitempty"`
	AgentID   *int64          `json:"agent_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Type      string          `json:"type"`
	Target    string          `json:"target"`
	Port      *int            `json:"port,omitempty"`
	IntervalS int             `json:"interval_s"`
	Expect    json.RawMessage `json:"expect"`
	Enabled   bool            `json:"enabled"`
}

// ValidateProbe checks type, target, port, interval and the expect keys of
// one probe and fills in the default port.
func ValidateProbe(p *Probe) error {
	known := false
	for _, t := range ProbeTypes {
		known = known || t == p.Type
	}
	if !known {
		return errors.New("Unbekannter Prüftyp.")
	}
	if !ValidTarget(p.Target) {
		return errors.New("Ziel muss ein Hostname oder eine IP-Adresse sein.")
	}
	if p.IntervalS < 60 || p.IntervalS > 86400 {
		return errors.New("Das Intervall muss zwischen 60 und 86400 Sekunden liegen.")
	}
	if p.Type == "ping" && p.Port != nil {
		return errors.New("Ping hat keinen Port.")
	}
	if p.Port == nil && p.Type != "ping" {
		port, ok := defaultPorts[p.Type]
		if !ok {
			return errors.New("Für TCP ist ein Port erforderlich.")
		}
		p.Port = &port
	}
	if p.Port != nil && (*p.Port < 1 || *p.Port > 65535) {
		return errors.New("Ungültiger Port.")
	}
	if len(p.Name) > 200 {
		return errors.New("Der Name ist zu lang.")
	}
	expect := map[string]any{}
	if len(p.Expect) > 0 && string(p.Expect) != "null" {
		if err := json.Unmarshal(p.Expect, &expect); err != nil || len(p.Expect) > 2048 {
			return errors.New("expect muss ein JSON-Objekt sein.")
		}
	}
	for key, v := range expect {
		ok := false
		switch key {
		case "max_ms":
			n, isNum := v.(float64)
			ok = isNum && n >= 1 && n <= 60000 && n == float64(int(n))
		case "tls":
			_, ok = v.(bool)
			ok = ok && p.Type != "ping" && p.Type != "dns"
		case "scheme":
			ok = p.Type == "http" && (v == "http" || v == "https")
		case "path":
			s, isText := v.(string)
			ok = p.Type == "http" && isText && probePath.MatchString(s)
		case "status":
			n, isNum := v.(float64)
			ok = p.Type == "http" && isNum && n >= 100 && n <= 599 && n == float64(int(n))
		case "contains":
			s, isText := v.(string)
			ok = (p.Type == "http" || p.Type == "smtp" || p.Type == "imap" || p.Type == "pop3") && isText && len(s) <= 200
		case "record":
			ok = p.Type == "dns" && (v == "A" || v == "AAAA" || v == "MX" || v == "TXT" || v == "CNAME" || v == "NS")
		case "name":
			s, isText := v.(string)
			ok = p.Type == "dns" && isText && ValidTarget(s)
		case "answer":
			s, isText := v.(string)
			ok = p.Type == "dns" && isText && len(s) <= 253
		}
		if !ok {
			return errors.New("Ungültige Erwartung " + key + " für " + p.Type + ".")
		}
	}
	raw, _ := json.Marshal(expect)
	p.Expect = raw
	return nil
}

type Override struct {
	Sensor    string `json:"sensor"`
	IntervalS *int   `json:"interval_s,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

// AgentConfig is the "sensors_config" document for one agent: its own and its
// site's enabled probes, and per-sensor overrides resolved per field
// (agent > site > client > global).
func AgentConfig(tx *gorm.DB, agentPK int64) (string, error) {
	probes := []Probe{}
	if err := tx.Raw(`SELECT p.id,p.type,p.target,p.port,p.interval_s,p.expect FROM qdt_sensor_probe p
 WHERE p.enabled AND (p.agent_id=? OR p.site_id=(SELECT site_id FROM agents_agent WHERE id=?)) ORDER BY p.id LIMIT ?`, agentPK, agentPK, MaxProbesPerAgent).Scan(&probes).Error; err != nil {
		return "", err
	}
	var rows []struct {
		Sensor    string
		IntervalS *int
		Enabled   *bool
	}
	if err := tx.Raw(`SELECT o.sensor,o.interval_s,o.enabled FROM qdt_sensor_override o
 JOIN agents_agent a ON a.id=? JOIN clients_site s ON s.id=a.site_id
 WHERE o.scope='global' OR (o.scope='client' AND o.scope_id=s.client_id) OR (o.scope='site' AND o.scope_id=s.id) OR (o.scope='agent' AND o.scope_id=a.id)
 ORDER BY o.sensor, CASE o.scope WHEN 'agent' THEN 0 WHEN 'site' THEN 1 WHEN 'client' THEN 2 ELSE 3 END`, agentPK).Scan(&rows).Error; err != nil {
		return "", err
	}
	overrides := []Override{}
	for _, r := range rows {
		if n := len(overrides); n == 0 || overrides[n-1].Sensor != r.Sensor {
			overrides = append(overrides, Override{Sensor: r.Sensor})
		}
		o := &overrides[len(overrides)-1]
		if o.IntervalS == nil {
			o.IntervalS = r.IntervalS
		}
		if o.Enabled == nil {
			o.Enabled = r.Enabled
		}
	}
	type wireProbe struct {
		ID        int64           `json:"id"`
		Type      string          `json:"type"`
		Target    string          `json:"target"`
		Port      *int            `json:"port,omitempty"`
		IntervalS int             `json:"interval_s"`
		Expect    json.RawMessage `json:"expect"`
	}
	wire := make([]wireProbe, len(probes))
	for i, p := range probes {
		wire[i] = wireProbe{p.ID, p.Type, p.Target, p.Port, p.IntervalS, p.Expect}
	}
	raw, err := json.Marshal(map[string]any{"probes": wire, "overrides": overrides})
	return string(raw), err
}
