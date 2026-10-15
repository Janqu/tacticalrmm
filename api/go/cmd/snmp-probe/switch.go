package main

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

type switchSnapshot struct {
	Ports      []map[string]any `json:"ports"`
	PoEPorts   []map[string]any `json:"poe_ports"`
	PoEPower   []map[string]any `json:"poe_power"`
	Incomplete bool             `json:"incomplete"`
}

var switchColumns = [][2]string{
	{"name", "1.3.6.1.2.1.31.1.1.1.1"}, {"alias", "1.3.6.1.2.1.31.1.1.1.18"},
	{"if_type", "1.3.6.1.2.1.2.2.1.3"}, {"admin_status", "1.3.6.1.2.1.2.2.1.7"}, {"oper_status", "1.3.6.1.2.1.2.2.1.8"},
	{"speed_mbps", "1.3.6.1.2.1.31.1.1.1.15"}, {"in_octets", "1.3.6.1.2.1.31.1.1.1.6"}, {"out_octets", "1.3.6.1.2.1.31.1.1.1.10"},
	{"in_errors", "1.3.6.1.2.1.2.2.1.14"}, {"out_errors", "1.3.6.1.2.1.2.2.1.20"}, {"in_discards", "1.3.6.1.2.1.2.2.1.13"}, {"out_discards", "1.3.6.1.2.1.2.2.1.19"},
}

func indexNumber(s string) (int, bool) {
	n, err := strconv.ParseInt(s, 10, 32)
	return int(n), err == nil && n > 0
}

func pollSwitch(s snmpReader) *switchSnapshot {
	if real, ok := s.(*snmpClient); ok {
		ctx, cancel := context.WithTimeout(real.client.Context, 40*time.Second)
		defer cancel()
		oldCtx, oldRetries := real.client.Context, real.client.Retries
		real.client.Context, real.client.Retries = ctx, 0
		defer func() { real.client.Context, real.client.Retries = oldCtx, oldRetries }()
	}
	out := &switchSnapshot{Ports: []map[string]any{}, PoEPorts: []map[string]any{}, PoEPower: []map[string]any{}}
	walk := func(root string) map[string]any {
		values, complete := s.walk(root, 256, true)
		if !complete {
			out.Incomplete = true
		}
		result := map[string]any{}
		for oid, value := range values {
			if suffix, ok := strings.CutPrefix(oid, root+"."); ok {
				result[suffix] = value
			}
		}
		return result
	}
	ports := map[string]map[string]any{}
	for index, name := range walk("1.3.6.1.2.1.2.2.1.2") {
		if n, ok := indexNumber(index); ok {
			if text := textValue(name); text != nil {
				ports[index] = map[string]any{"index": n, "name": *text}
			}
		}
	}
	for _, column := range switchColumns {
		if len(ports) == 0 {
			break
		}
		field := column[0]
		for index, value := range walk(column[1]) {
			port := ports[index]
			if port == nil {
				continue
			}
			if field == "name" || field == "alias" {
				if text := textValue(value); text != nil && *text != "" {
					port[field] = *text
				}
				continue
			}
			bits := 32
			if strings.HasSuffix(field, "octets") {
				bits = 64
			}
			n, ok := unsigned(value, bits)
			if !ok {
				continue
			}
			if field == "admin_status" && (n < 1 || n > 3) || field == "oper_status" && (n < 1 || n > 7) {
				continue
			}
			if bits == 64 {
				port[field] = strconv.FormatUint(n, 10)
			} else {
				port[field] = n
			}
		}
	}
	for _, port := range ports {
		out.Ports = append(out.Ports, port)
	}
	sort.Slice(out.Ports, func(i, j int) bool { return out.Ports[i]["index"].(int) < out.Ports[j]["index"].(int) })
	for index, value := range walk("1.3.6.1.2.1.105.1.1.1.6") {
		parts := strings.Split(index, ".")
		if len(parts) != 2 {
			continue
		}
		group, gOK := indexNumber(parts[0])
		port, pOK := indexNumber(parts[1])
		status, sOK := unsigned(value, 32)
		if gOK && pOK && sOK && status >= 1 && status <= 6 {
			out.PoEPorts = append(out.PoEPorts, map[string]any{"group": group, "port": port, "status": status})
		}
	}
	for index, value := range walk("1.3.6.1.2.1.105.1.3.1.1.4") {
		group, gOK := indexNumber(index)
		watts, wOK := unsigned(value, 32)
		if gOK && wOK {
			out.PoEPower = append(out.PoEPower, map[string]any{"group": group, "watts": watts})
		}
	}
	return out
}
