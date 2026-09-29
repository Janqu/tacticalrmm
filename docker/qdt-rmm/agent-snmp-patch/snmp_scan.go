package agent

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"
)

var nativeSNMPScanBusy = make(chan struct{}, 1)

func nativeSNMPScan(payload map[string]string) map[string]any {
	select {
	case nativeSNMPScanBusy <- struct{}{}:
		defer func() { <-nativeSNMPScanBusy }()
	default:
		return map[string]any{"error": "busy"}
	}
	prefix, err := netip.ParsePrefix(payload["cidr"])
	port, portErr := strconv.Atoi(payload["port"])
	community := payload["community"]
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 || portErr != nil || port < 1 || port > 65535 || community == "" || len(community) > 1024 || strings.ContainsAny(community, "\x00\r\n") {
		return map[string]any{"error": "invalid scan options"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	devices, err := scanSNMPHosts(ctx, prefix.Masked(), func(ctx context.Context, ip netip.Addr) (map[string]string, bool) {
		return snmpIdentity(ctx, ip, port, community)
	})
	if err != nil {
		return map[string]any{"error": "scan deadline exceeded"}
	}
	return map[string]any{"devices": devices}
}

func scanSNMPHosts(ctx context.Context, prefix netip.Prefix, probe func(context.Context, netip.Addr) (map[string]string, bool)) ([]map[string]string, error) {
	if !prefix.IsValid() || !prefix.Addr().Is4() || prefix.Bits() < 22 {
		return nil, errors.New("invalid scan range")
	}
	prefix = prefix.Masked()
	jobs := make(chan netip.Addr, 1024)
	addresses := []netip.Addr{}
	for ip := prefix.Addr(); ip.IsValid() && prefix.Contains(ip); ip = ip.Next() {
		addresses = append(addresses, ip)
	}
	if prefix.Bits() < 31 {
		addresses = addresses[1 : len(addresses)-1]
	}
	for _, ip := range addresses {
		jobs <- ip
	}
	close(jobs)
	results := []map[string]string{}
	var lock sync.Mutex
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range jobs {
				if ctx.Err() != nil {
					return
				}
				if found, ok := probe(ctx, ip); ok {
					found["ip"] = ip.String()
					lock.Lock()
					results = append(results, found)
					lock.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(results, func(i, j int) bool {
		return netip.MustParseAddr(results[i]["ip"]).Less(netip.MustParseAddr(results[j]["ip"]))
	})
	return results, nil
}

func snmpIdentity(ctx context.Context, ip netip.Addr, port int, community string) (map[string]string, bool) {
	client := &gosnmp.GoSNMP{Target: ip.String(), Port: uint16(port), Community: community, Version: gosnmp.Version2c, Context: ctx, Timeout: time.Second, Retries: 0, MaxOids: 3}
	if err := client.Connect(); err != nil {
		return nil, false
	}
	defer client.Conn.Close()
	packet, err := client.Get([]string{"1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.5.0", "1.3.6.1.2.1.1.2.0"})
	if err != nil || packet == nil || packet.Error != gosnmp.NoError {
		return nil, false
	}
	row := map[string]string{"device_type": "other"}
	hasValue := false
	for _, variable := range packet.Variables {
		if variable.Type == gosnmp.NoSuchObject || variable.Type == gosnmp.NoSuchInstance || variable.Type == gosnmp.EndOfMibView || variable.Type == gosnmp.Null {
			continue
		}
		key := ""
		switch strings.TrimPrefix(variable.Name, ".") {
		case "1.3.6.1.2.1.1.1.0":
			key = "sys_descr"
		case "1.3.6.1.2.1.1.5.0":
			key = "sys_name"
		case "1.3.6.1.2.1.1.2.0":
			key = "sys_object_id"
		default:
			continue
		}
		value := ""
		if bytes, ok := variable.Value.([]byte); ok {
			value = string(bytes)
		} else {
			value = fmt.Sprint(variable.Value)
		}
		value = strings.ReplaceAll(strings.ToValidUTF8(value, ""), "\x00", "")
		value = strings.ReplaceAll(value, community, "[redacted]")
		runes := []rune(value)
		if len(runes) > 256 {
			runes = runes[:256]
		}
		row[key] = string(runes)
		hasValue = true
	}
	if !hasValue {
		return nil, false
	}
	description := strings.ToLower(row["sys_descr"] + " " + row["sys_name"])
	for _, kind := range []struct {
		name    string
		matches []string
	}{{"printer", []string{"printer", "brother", "zebra", "laserjet"}}, {"switch", []string{"switch", "usw-", "usw ", "unifi switch"}}, {"ups", []string{"ups", "smart-ups"}}, {"firewall", []string{"fortigate", "firewall"}}, {"nas", []string{"synology", "qnap"}}} {
		for _, match := range kind.matches {
			if strings.Contains(description, match) {
				row["device_type"] = kind.name
				return row, true
			}
		}
	}
	return row, true
}
