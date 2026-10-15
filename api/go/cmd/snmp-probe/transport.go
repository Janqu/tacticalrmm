package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"
)

type metricSpec struct {
	OID    string   `json:"oid"`
	MaxOID string   `json:"max_oid"`
	Scale  *float64 `json:"scale"`
}
type device struct {
	ID        int64                 `json:"id"`
	IP        string                `json:"ip"`
	Port      uint16                `json:"port"`
	Community string                `json:"community"`
	Kind      string                `json:"device_type"`
	MetricMap map[string]metricSpec `json:"metric_map"`
}
type reading struct {
	ID        int64           `json:"id"`
	Reachable bool            `json:"reachable"`
	Model     *string         `json:"model_name,omitempty"`
	Serial    *string         `json:"serial,omitempty"`
	Metrics   map[string]any  `json:"metrics,omitempty"`
	Switch    *switchSnapshot `json:"switch_snapshot,omitempty"`
	Error     string          `json:"error,omitempty"`
}

var hostname = regexp.MustCompile(`^[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?(\.[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?)*\.?$`)

func validateDevices(devices []device) error {
	if len(devices) > 1000 {
		return errors.New("device list exceeds 1000 entries")
	}
	seen := map[int64]bool{}
	for _, d := range devices {
		ip, err := netip.ParseAddr(d.IP)
		if d.ID < 1 || seen[d.ID] || len(d.IP) > 253 || (err != nil && !hostname.MatchString(d.IP)) || ip.IsUnspecified() || ip.IsMulticast() || d.Port == 0 || d.Community == "" || len(d.Community) > 1024 || strings.ContainsAny(d.Community, "\x00\r\n") {
			return errors.New("invalid device identity, address, port or credentials")
		}
		seen[d.ID] = true
		if len(d.MetricMap) > 64 {
			return errors.New("metric map exceeds 64 entries")
		}
		for name, spec := range d.MetricMap {
			if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, 0) || !validOID(spec.OID) || (spec.MaxOID != "" && !validOID(spec.MaxOID)) || (spec.Scale != nil && (math.IsInf(*spec.Scale, 0) || math.IsNaN(*spec.Scale))) {
				return errors.New("invalid metric map")
			}
		}
	}
	return nil
}

func validOID(oid string) bool {
	parts := strings.Split(strings.TrimPrefix(oid, "."), ".")
	if len(parts) < 2 || len(parts) > 128 {
		return false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || (i == 0 && n > 2) || (i == 1 && parts[0] != "2" && n > 39) {
			return false
		}
	}
	return true
}

// Production uses GoSNMP; tests supply an in-memory reader without network I/O.
type snmpReader interface {
	get([]string) (map[string]any, error)
	walk(string, int, bool) (map[string]any, bool)
}
type snmpClient struct{ client *gosnmp.GoSNMP }

func pollNetwork(ctx context.Context, d device, timeout time.Duration, retries int) reading {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	client := &gosnmp.GoSNMP{Target: d.IP, Port: d.Port, Community: d.Community, Version: gosnmp.Version2c, Context: ctx, Timeout: timeout, Retries: retries, MaxOids: 16}
	if err := client.Connect(); err != nil {
		return reading{ID: d.ID, Error: "SNMP connection failed"}
	}
	defer client.Conn.Close()
	return pollDevice(d, &snmpClient{client})
}

func pduValue(p gosnmp.SnmpPDU) any {
	switch p.Type {
	case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView, gosnmp.Null:
		return nil
	case gosnmp.OctetString:
		b, ok := p.Value.([]byte)
		if !ok {
			return nil
		}
		oid := strings.TrimPrefix(p.Name, ".")
		if oid == brotherMaintenance || strings.HasPrefix(oid, printerErrors) {
			return b
		}
		return strings.TrimSpace(strings.Trim(strings.ToValidUTF8(string(b), "\ufffd"), "\x00"))
	default:
		return p.Value
	}
}

func (s *snmpClient) get(oids []string) (map[string]any, error) {
	out := map[string]any{}
	for start := 0; start < len(oids); start += 16 {
		packet, err := s.client.Get(oids[start:min(start+16, len(oids))])
		if err != nil || packet == nil || packet.Error != gosnmp.NoError {
			return nil, errors.New("SNMP request failed")
		}
		for _, pdu := range packet.Variables {
			if value := pduValue(pdu); value != nil {
				out[strings.TrimPrefix(pdu.Name, ".")] = value
			}
		}
	}
	return out, nil
}

func oidAfter(next, current string) bool {
	a, b := strings.Split(next, "."), strings.Split(current, ".")
	for i := 0; i < min(len(a), len(b)); i++ {
		x, e1 := strconv.ParseUint(a[i], 10, 32)
		y, e2 := strconv.ParseUint(b[i], 10, 32)
		if e1 != nil || e2 != nil {
			return false
		}
		if x != y {
			return x > y
		}
	}
	return len(a) > len(b)
}

func (s *snmpClient) walk(root string, limit int, bulk bool) (map[string]any, bool) {
	out, current := map[string]any{}, root
	// Bound both row count and packets; a malformed/missing-only walk cannot loop.
	for range limit + 1 {
		var packet *gosnmp.SnmpPacket
		var err error
		if bulk {
			packet, err = s.client.GetBulk([]string{current}, 0, 16)
		} else {
			packet, err = s.client.GetNext([]string{current})
		}
		if err != nil || packet == nil || packet.Error != gosnmp.NoError {
			return out, false
		}
		if len(packet.Variables) == 0 {
			return out, true
		}
		for _, pdu := range packet.Variables {
			oid := strings.TrimPrefix(pdu.Name, ".")
			if pdu.Type == gosnmp.EndOfMibView || pdu.Type == gosnmp.NoSuchObject || pdu.Type == gosnmp.NoSuchInstance || !strings.HasPrefix(oid, root+".") {
				return out, true
			}
			if !oidAfter(oid, current) || len(out) >= limit {
				return out, false
			}
			current = oid
			if value := pduValue(pdu); value != nil {
				out[oid] = value
			}
		}
	}
	return out, false
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float64:
		return v, !math.IsInf(v, 0) && !math.IsNaN(v)
	default:
		return 0, false
	}
}

func textValue(value any) *string {
	s, ok := value.(string)
	if !ok {
		return nil
	}
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\ufffd"), "\x00", "")
	runes := []rune(s)
	if len(runes) > 255 {
		s = string(runes[:255])
	}
	return &s
}

func unsigned(value any, bits int) (uint64, bool) {
	// Avoid float64 conversion: interface octet counters may exceed 2^53.
	switch value.(type) {
	case int, int64, uint, uint32, uint64:
	default:
		return 0, false
	}
	n, err := strconv.ParseUint(fmt.Sprint(value), 10, bits)
	return n, err == nil
}
