package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"
)

const sysObjectID = "1.3.6.1.2.1.1.2.0"

var dumpTrees = [][2]string{
	{"system", "1.3.6.1.2.1.1"}, {"printer.general", "1.3.6.1.2.1.43.5.1.1"},
	{"printer.marker", "1.3.6.1.2.1.43.10.2.1"}, {"printer.supplies", "1.3.6.1.2.1.43.11.1.1"},
	{"printer.colorant", "1.3.6.1.2.1.43.12.1.1"}, {"printer.input", "1.3.6.1.2.1.43.8.2.1"},
	{"host.device", "1.3.6.1.2.1.25.3.2.1"}, {"ups", "1.3.6.1.2.1.33"},
}

func runDiagnostic(ctx context.Context, dump, scan, community string, port uint16, timeout time.Duration, retries int, out io.Writer) int {
	d := device{ID: 1, IP: dump, Port: port, Community: community}
	if scan != "" {
		d.IP = "192.0.2.1"
	} // Validate shared connection fields before scanning.
	if err := validateDevices([]device{d}); err != nil {
		fmt.Fprintln(out, "Invalid diagnostic connection options.")
		return 2
	}
	var result any
	incomplete := false
	if scan != "" {
		prefix, err := netip.ParsePrefix(scan)
		if err != nil || !validScanPrefix(prefix) {
			fmt.Fprintln(out, "Scan requires an IPv4 subnet no larger than /22.")
			return 2
		}
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		rows, err := scanHosts(ctx, prefix, func(ctx context.Context, ip netip.Addr) (map[string]any, bool) {
			client := &gosnmp.GoSNMP{Target: ip.String(), Port: port, Community: community, Version: gosnmp.Version2c, Context: ctx, Timeout: timeout, Retries: retries, MaxOids: 3}
			if client.Connect() != nil {
				return nil, false
			}
			defer client.Conn.Close()
			data, err := (&snmpClient{client}).get([]string{sysDescr, sysName, sysObjectID})
			if err != nil {
				return nil, false
			}
			return discoveryRow(data)
		})
		if err != nil {
			fmt.Fprintln(out, "Scan cancelled or deadline exceeded; no complete result available.")
			return 1
		}
		result = rows
	} else {
		ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		client := &gosnmp.GoSNMP{Target: dump, Port: port, Community: community, Version: gosnmp.Version2c, Context: ctx, Timeout: timeout, Retries: retries, MaxOids: 16}
		if client.Connect() != nil {
			fmt.Fprintln(out, "SNMP connection failed.")
			return 1
		}
		defer client.Conn.Close()
		result, incomplete = dumpDevice(dump, port, &snmpClient{client})
	}
	encoder := json.NewEncoder(out)
	if dump != "" {
		encoder.SetIndent("", "  ")
	}
	if err := encoder.Encode(result); err != nil {
		return 1
	}
	if incomplete {
		return 1
	}
	return 0
}

func validScanPrefix(prefix netip.Prefix) bool {
	return prefix.IsValid() && prefix.Addr().Is4() && prefix.Bits() >= 22 && !prefix.Masked().Addr().IsUnspecified() && !prefix.Addr().IsMulticast()
}

// Same bounded worker pattern as the existing native agent scan patch.
func scanHosts(ctx context.Context, prefix netip.Prefix, probe func(context.Context, netip.Addr) (map[string]any, bool)) ([]map[string]any, error) {
	if !validScanPrefix(prefix) {
		return nil, errors.New("invalid scan range")
	}
	prefix = prefix.Masked()
	addresses := []netip.Addr{}
	for ip := prefix.Addr(); ip.IsValid() && prefix.Contains(ip); ip = ip.Next() {
		addresses = append(addresses, ip)
	}
	if prefix.Bits() < 31 {
		addresses = addresses[1 : len(addresses)-1]
	}
	jobs := make(chan netip.Addr, len(addresses))
	for _, ip := range addresses {
		jobs <- ip
	}
	close(jobs)
	rows := []map[string]any{}
	var lock sync.Mutex
	var workers sync.WaitGroup
	for range min(64, len(addresses)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for ip := range jobs {
				if ctx.Err() != nil {
					return
				}
				if row, ok := probe(ctx, ip); ok {
					row["ip"] = ip.String()
					lock.Lock()
					rows = append(rows, row)
					lock.Unlock()
				}
			}
		}()
	}
	workers.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	sort.Slice(rows, func(i, j int) bool {
		return netip.MustParseAddr(rows[i]["ip"].(string)).Less(netip.MustParseAddr(rows[j]["ip"].(string)))
	})
	return rows, nil
}

var brotherName = regexp.MustCompile(`(?i)\bBrother\s+NC-`)
var unifiName = regexp.MustCompile(`(?i)\bUSW(?:-|\b)|UniFi Switch|\bUS-(?:8|16|24|48|XG)(?:[-\s]|$)`)
var iloName = regexp.MustCompile(`(?i)integrated lights-?out|\bilo\d?\b`)
var idracName = regexp.MustCompile(`(?i)\bidrac\d*\b`)

func discoveryRow(data map[string]any) (map[string]any, bool) {
	descr, name, object := textValue(data[sysDescr]), textValue(data[sysName]), textValue(data[sysObjectID])
	text := ""
	if descr != nil {
		text = *descr
	}
	identity := text
	if name != nil {
		identity += " " + *name
	}
	if text == "" && (name == nil || *name == "") && (object == nil || *object == "") {
		return nil, false
	}
	row := map[string]any{"sys_descr": text, "sys_name": name}
	switch {
	case zebraName.MatchString(text) || brotherName.MatchString(text):
		row["device_type"] = "printer"
	case unifiName.MatchString(identity):
		row["device_type"] = "switch"
		row["vendor"] = "ubiquiti"
	case iloName.MatchString(text):
		row["device_type"] = "server"
		row["vendor"] = "ilo"
	case idracName.MatchString(text) || (object != nil && strings.HasPrefix(strings.TrimPrefix(*object, "."), "1.3.6.1.4.1.674.10892")):
		row["device_type"] = "server"
		row["vendor"] = "idrac"
	}
	return row, true
}

func dumpDevice(host string, port uint16, s snmpReader) (map[string]any, bool) {
	trees := map[string]map[string]any{}
	incomplete := false
	for _, tree := range dumpTrees {
		values, complete := s.walk(tree[1], 200, false)
		if !complete {
			incomplete = true
			if values == nil {
				values = map[string]any{}
			}
			values["error"] = "SNMP walk incomplete"
		}
		for oid, value := range values {
			if data, ok := value.([]byte); ok {
				values[oid] = hex.EncodeToString(data)
			}
		}
		if len(values) > 0 {
			trees[tree[0]] = values
		}
	}
	supplies, trays := decodeSupplies(trees), decodeTrays(trees)
	suggestions := map[string]any{}
	for _, entries := range [][]map[string]any{supplies, trays} {
		for _, entry := range entries {
			if entry["percent"] != nil {
				suggestions[entry["suggested_metric"].(string)] = map[string]any{"oid": entry["level_oid"], "max_oid": entry["max_oid"]}
			}
		}
	}
	if _, ok := trees["printer.marker"][printerPages]; ok {
		suggestions["pages.total"] = map[string]any{"oid": printerPages}
	}
	if _, ok := trees["system"][sysUptime]; ok {
		suggestions["uptime.seconds"] = map[string]any{"oid": sysUptime, "scale": 0.01}
	}
	return map[string]any{"host": host, "port": port, "sys_descr": trees["system"][sysDescr], "supplies": supplies, "trays": trays, "suggested_metric_map": suggestions, "raw": trees, "incomplete": incomplete}, incomplete
}

func tableIndices(tree map[string]any, column string) []int {
	indices := []int{}
	for oid := range tree {
		if suffix, ok := strings.CutPrefix(oid, column); ok {
			if n, ok := indexNumber(suffix); ok {
				indices = append(indices, n)
			}
		}
	}
	sort.Ints(indices)
	return indices
}

var supplyTypes = []string{"", "other", "unknown", "toner", "wasteToner", "ink", "inkCartridge", "inkRibbon", "wasteInk", "opc", "developer", "fuserOil", "solidWax", "ribbonWax", "wasteWax", "fuser"}

func decodeSupplies(trees map[string]map[string]any) []map[string]any {
	tree := trees["printer.supplies"]
	out := []map[string]any{}
	for _, i := range tableIndices(tree, supplyLevel) {
		suffix := fmt.Sprint(i)
		level, maximum := tree[supplyLevel+suffix], tree[supplyMax+suffix]
		colorant := tree["1.3.6.1.2.1.43.11.1.1.3.1."+suffix]
		var color any
		if colorant != nil {
			color = trees["printer.colorant"]["1.3.6.1.2.1.43.12.1.1.4.1."+fmt.Sprint(colorant)]
		}
		name := slug(tree[supplyDesc+suffix])
		if text, ok := color.(string); ok && text != "" {
			name = slug(text)
		}
		kind := tree["1.3.6.1.2.1.43.11.1.1.5.1."+suffix]
		if n, ok := unsigned(kind, 32); ok && n > 0 && n < uint64(len(supplyTypes)) {
			kind = supplyTypes[n]
		}
		var percentage any
		if v, ok := percent(level, maximum); ok {
			percentage = v
		}
		out = append(out, map[string]any{"index": i, "description": tree[supplyDesc+suffix], "colorant": color, "type": kind, "level": level, "max": maximum, "percent": percentage, "suggested_metric": "supply." + name, "level_oid": supplyLevel + suffix, "max_oid": supplyMax + suffix})
	}
	return out
}

func decodeTrays(trees map[string]map[string]any) []map[string]any {
	tree := trees["printer.input"]
	out := []map[string]any{}
	for _, i := range tableIndices(tree, trayLevel) {
		suffix := fmt.Sprint(i)
		level, maximum := tree[trayLevel+suffix], tree[trayMax+suffix]
		name, _ := tree[trayName+suffix].(string)
		if name == "" {
			name, _ = tree[trayDesc+suffix].(string)
		}
		metric := "tray." + suffix
		if name != "" {
			metric = "tray." + slug(name)
		} else {
			name = "Schacht " + suffix
		}
		var percentage any
		if v, ok := percent(level, maximum); ok {
			percentage = v
		}
		out = append(out, map[string]any{"index": i, "name": name, "media": tree["1.3.6.1.2.1.43.8.2.1.12.1."+suffix], "level": level, "max": maximum, "percent": percentage, "suggested_metric": metric, "level_oid": trayLevel + suffix, "max_oid": trayMax + suffix})
	}
	return out
}
