package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	sysDescr           = "1.3.6.1.2.1.1.1.0"
	sysName            = "1.3.6.1.2.1.1.5.0"
	sysUptime          = "1.3.6.1.2.1.1.3.0"
	printerSerial      = "1.3.6.1.2.1.43.5.1.1.17.1"
	printerPages       = "1.3.6.1.2.1.43.10.2.1.4.1.1"
	supplyDesc         = "1.3.6.1.2.1.43.11.1.1.6.1."
	supplyMax          = "1.3.6.1.2.1.43.11.1.1.8.1."
	supplyLevel        = "1.3.6.1.2.1.43.11.1.1.9.1."
	trayName           = "1.3.6.1.2.1.43.8.2.1.13.1."
	trayDesc           = "1.3.6.1.2.1.43.8.2.1.18.1."
	trayMax            = "1.3.6.1.2.1.43.8.2.1.9.1."
	trayLevel          = "1.3.6.1.2.1.43.8.2.1.10.1."
	brotherMaintenance = "1.3.6.1.4.1.2435.2.3.9.4.2.1.5.5.8.0"
	printerStatus      = "1.3.6.1.2.1.25.3.5.1.1."
	printerErrors      = "1.3.6.1.2.1.25.3.5.1.2."
)

var slugChars = regexp.MustCompile(`[^a-z0-9]+`)
var zebraName = regexp.MustCompile(`(?i)\bzebra\b`)

func slug(value any) string {
	s, _ := value.(string)
	s = strings.Trim(slugChars.ReplaceAllString(strings.ToLower(s), "_"), "_")
	if s == "" {
		return "supply"
	}
	return s
}

func rounded(value float64, places int) float64 {
	factor := math.Pow10(places)
	return math.RoundToEven(value*factor) / factor
}

func percent(raw, maximum any) (float64, bool) {
	v, ok := number(raw)
	max, valid := number(maximum)
	if !ok || !valid || v < 0 || max <= 0 {
		return 0, false
	}
	return rounded(v/max*100, 1), true
}

func pollDevice(d device, s snmpReader) reading {
	result := reading{ID: d.ID, Metrics: map[string]any{}}
	metrics := result.Metrics
	oids := []string{sysDescr, sysName, sysUptime, "1.3.6.1.2.1.2.1.0"}
	ups := map[string]string{"battery.charge_percent": "1.3.6.1.2.1.33.1.2.4.0", "battery.minutes_remaining": "1.3.6.1.2.1.33.1.2.3.0", "battery.status": "1.3.6.1.2.1.33.1.2.1.0", "output.load_percent": "1.3.6.1.2.1.33.1.4.4.1.5.1"}
	if len(d.MetricMap) > 0 {
		set := map[string]bool{sysDescr: true}
		for _, spec := range d.MetricMap {
			set[strings.TrimPrefix(spec.OID, ".")] = true
			if spec.MaxOID != "" {
				set[strings.TrimPrefix(spec.MaxOID, ".")] = true
			}
		}
		oids = nil
		for oid := range set {
			oids = append(oids, oid)
		}
		sort.Strings(oids)
	} else if d.Kind == "printer" {
		oids = []string{sysDescr, sysName, printerSerial, printerPages}
	} else if d.Kind == "ups" {
		oids = []string{sysDescr}
		for _, oid := range ups {
			oids = append(oids, oid)
		}
		sort.Strings(oids)
	}
	data, err := s.get(oids)
	if err != nil || len(data) == 0 {
		return reading{ID: d.ID, Error: "No usable SNMP response"}
	}
	result.Reachable = true
	result.Model = textValue(data[sysDescr])
	if len(d.MetricMap) > 0 {
		for metric, spec := range d.MetricMap {
			raw := data[strings.TrimPrefix(spec.OID, ".")]
			if spec.MaxOID != "" {
				if v, ok := percent(raw, data[strings.TrimPrefix(spec.MaxOID, ".")]); ok {
					metrics[metric] = v
				}
				continue
			}
			if v, ok := number(raw); ok {
				scale := 1.0
				if spec.Scale != nil {
					scale = *spec.Scale
				}
				v = rounded(v*scale, 2)
				if !math.IsInf(v, 0) && !math.IsNaN(v) {
					metrics[metric] = v
				}
			}
		}
	} else {
		switch d.Kind {
		case "printer":
			result.Serial = textValue(data[printerSerial])
			if v, ok := number(data[printerPages]); ok {
				metrics["pages.total"] = v
			}
			pollPrinterExtras(s, metrics)
		case "ups":
			for metric, oid := range ups {
				if v, ok := number(data[oid]); ok {
					metrics[metric] = v
				}
			}
		default:
			if v, ok := number(data[sysUptime]); ok {
				metrics["uptime.seconds"] = v / 100
			}
			if v, ok := number(data["1.3.6.1.2.1.2.1.0"]); ok {
				metrics["interfaces.count"] = v
			}
		}
	}
	descr, _ := data[sysDescr].(string)
	if d.Kind == "printer" && strings.Contains(strings.ToLower(descr), "brother") {
		if extra, err := s.get([]string{brotherMaintenance}); err == nil {
			for key, value := range brotherToner(extra[brotherMaintenance]) {
				if _, explicit := d.MetricMap[key]; !explicit {
					metrics[key] = value
				}
			}
		}
	}
	if zebraName.MatchString(descr) {
		values, complete := s.walk("1.3.6.1.2.1.25.3.5.1", 16, false)
		if !complete {
			values = nil
		}
		for key, value := range zebraStatus(values) {
			metrics[key] = value
		}
	}
	if d.Kind == "switch" {
		result.Switch = pollSwitch(s)
	}
	// Reject oversized/invalid results instead of making the whole API batch fail.
	if len(metrics) > 64 {
		return reading{ID: d.ID, Error: "SNMP result exceeds 64 metrics"}
	}
	for key, value := range metrics {
		if len([]rune(key)) > 100 {
			return reading{ID: d.ID, Error: "SNMP metric name exceeds 100 characters"}
		}
		if value != nil {
			if _, ok := number(value); !ok {
				return reading{ID: d.ID, Error: "Invalid SNMP numeric reading"}
			}
		}
	}
	return result
}

const (
	supplyTable   = "1.3.6.1.2.1.43.11.1.1"   // prtMarkerSuppliesEntry.<column>.<hrDeviceIndex>.<index>
	colorantValue = "1.3.6.1.2.1.43.12.1.1.4" // prtMarkerColorantValue.<hrDeviceIndex>.<colorantIndex>
	trayTable     = "1.3.6.1.2.1.43.8.2.1"    // prtInputEntry.<column>.<hrDeviceIndex>.<index>
	maxSupplies   = 24
	maxTrays      = 8
)

var colourWord = regexp.MustCompile(`(?i)black|cyan|magenta|yellow|schwarz|gelb|photo|gr[ae]y|matte`)

// printerRows groups a walked Printer-MIB table by "<hrDeviceIndex>.<index>",
// returned in numeric index order so duplicate names resolve deterministically.
func printerRows(values map[string]any, root string) ([]string, map[string]map[string]any) {
	rows := map[string]map[string]any{}
	for oid, value := range values {
		column, key, ok := strings.Cut(strings.TrimPrefix(oid, root+"."), ".")
		if !ok || strings.Count(key, ".") != 1 {
			continue
		}
		if rows[key] == nil {
			rows[key] = map[string]any{}
		}
		rows[key][column] = value
	}
	keys := make([]string, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := strings.Split(keys[i], "."), strings.Split(keys[j], ".")
		for k := range a {
			x, _ := strconv.Atoi(a[k])
			y, _ := strconv.Atoi(b[k])
			if x != y {
				return x < y
			}
		}
		return false
	})
	return keys, rows
}

// uniqueMetric keeps the first supply under its plain name, so existing
// history continues; later supplies with the same name get their index.
func uniqueMetric(metrics map[string]any, metric, key string) string {
	if _, taken := metrics[metric]; !taken {
		return metric
	}
	return metric + "_" + strings.ReplaceAll(key, ".", "_")
}

// pollPrinterExtras walks the supply and input tables, so printers with more
// than eight supplies, sparse indexes or a marker on hrDeviceIndex != 1 are
// read completely. Agents whose walk fails fall back to the fixed GET.
func pollPrinterExtras(s snmpReader, metrics map[string]any) {
	values, complete := s.walk(supplyTable, 512, true)
	keys, rows := printerRows(values, supplyTable)
	if !complete || len(keys) == 0 {
		pollPrinterExtrasFixed(s, metrics, false)
	} else {
		colours, _ := s.walk(colorantValue, 64, true)
		count := 0
		for _, key := range keys {
			row := rows[key]
			v, ok := percent(row["9"], row["8"])
			if !ok || count >= maxSupplies {
				continue
			}
			desc, _ := row["6"].(string)
			device, _, _ := strings.Cut(key, ".")
			if colour, _ := colours[fmt.Sprint(colorantValue, ".", device, ".", row["3"])].(string); colour != "" && !colourWord.MatchString(desc) && !strings.EqualFold(colour, "unknown") {
				desc = strings.TrimSpace(desc + " " + colour)
			}
			metrics[uniqueMetric(metrics, "supply."+slug(desc), key)] = v
			count++
		}
	}
	values, complete = s.walk(trayTable, 256, true)
	keys, rows = printerRows(values, trayTable)
	if !complete || len(keys) == 0 {
		pollPrinterExtrasFixed(s, metrics, true)
		return
	}
	count := 0
	for _, key := range keys {
		row := rows[key]
		v, ok := percent(row["10"], row["9"])
		if !ok || count >= maxTrays {
			continue
		}
		name, _ := row["13"].(string)
		if name == "" {
			name, _ = row["18"].(string)
		}
		metric := "tray." + strings.ReplaceAll(key, ".", "_")
		if name != "" {
			metric = "tray." + slug(name)
		}
		metrics[uniqueMetric(metrics, metric, key)] = v
		count++
	}
}

func pollPrinterExtrasFixed(s snmpReader, metrics map[string]any, tray bool) {
	{
		columns := []string{supplyDesc, supplyMax, supplyLevel}
		if tray {
			columns = []string{trayName, trayDesc, trayMax, trayLevel}
		}
		var oids []string
		for i := 1; i <= 8; i++ {
			for _, column := range columns {
				oids = append(oids, fmt.Sprint(column, i))
			}
		}
		data, err := s.get(oids)
		if err != nil {
			return
		}
		for i := 1; i <= 8; i++ {
			suffix := fmt.Sprint(i)
			name := slug(data[supplyDesc+suffix])
			metric := "supply." + name
			raw, max := data[supplyLevel+suffix], data[supplyMax+suffix]
			if tray {
				name, _ := data[trayName+suffix].(string)
				if name == "" {
					name, _ = data[trayDesc+suffix].(string)
				}
				metric = "tray." + suffix
				if name != "" {
					metric = "tray." + slug(name)
				}
				raw, max = data[trayLevel+suffix], data[trayMax+suffix]
			}
			if v, ok := percent(raw, max); ok {
				metrics[metric] = v
			}
		}
	}
}

func brotherToner(value any) map[string]any {
	data, ok := value.([]byte)
	if !ok {
		return nil
	}
	records := map[byte]uint32{}
	for len(data) > 0 && string(data) != "\xff" && string(data) != "\xff\xff\xff\xff" {
		if len(data) < 7 || data[1] != 1 || data[2] != 4 {
			return nil
		}
		if _, duplicate := records[data[0]]; duplicate {
			return nil
		}
		records[data[0]] = binary.BigEndian.Uint32(data[3:7])
		data = data[7:]
	}
	out := map[string]any{}
	for i, color := range []string{"black", "cyan", "magenta", "yellow"} {
		if n, ok := records[byte(0x81+i)]; ok {
			var value any
			if n <= 100 {
				value = float64(n)
			}
			out["supply."+color] = value
		}
	}
	return out
}

var zebraErrors = []string{"media_low", "media_out", "supply_low", "supply_out", "cover_open", "jammed", "offline", "service", "input_missing", "output_missing", "supply_missing", "output_near_full", "output_full", "input_empty", "maintenance"}

func zebraStatus(values map[string]any) map[string]any {
	out := map[string]any{"printer.zebra": 1, "printer.state": 0}
	for _, name := range zebraErrors {
		out["printer.error."+name] = nil
	}
	var index string
	var state any
	count := 0
	for oid, value := range values {
		if strings.HasPrefix(oid, printerStatus) {
			index = strings.TrimPrefix(oid, printerStatus)
			state = value
			count++
		}
	}
	bits, ok := values[printerErrors+index].([]byte)
	if count != 1 || !ok || len(bits) == 0 {
		return out
	}
	warning, critical := false, false
	for i, name := range zebraErrors {
		flag := i/8 < len(bits) && bits[i/8]&(0x80>>uint(i%8)) != 0
		out["printer.error."+name] = 0
		if flag {
			out["printer.error."+name] = 1
			switch i {
			case 0, 2, 7, 11, 14:
				warning = true
			default:
				critical = true
			}
		}
	}
	switch {
	case critical:
		out["printer.state"] = 5
	case warning:
		out["printer.state"] = 4
	default:
		if len(bits) > 1 && bits[1]&1 != 0 {
			return out
		}
		for _, b := range bits[min(2, len(bits)):] {
			if b != 0 {
				return out
			}
		}
		n, _ := number(state)
		switch n {
		case 3:
			out["printer.state"] = 1
		case 4:
			out["printer.state"] = 2
		case 5:
			out["printer.state"] = 3
		}
	}
	return out
}
