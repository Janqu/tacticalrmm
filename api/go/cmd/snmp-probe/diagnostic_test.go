package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gosnmp/gosnmp"
)

func TestDiagnosticDumpMapping(t *testing.T) {
	data := map[string]any{
		sysDescr: "Drucker 日本", sysUptime: 900, printerPages: 15234,
		supplyDesc + "1": "HP 59A Black Cartridge", supplyMax + "1": 3000, supplyLevel + "1": 750,
		"1.3.6.1.2.1.43.11.1.1.5.1.1": 3, "1.3.6.1.2.1.43.11.1.1.3.1.1": 1, "1.3.6.1.2.1.43.12.1.1.4.1.1": "black",
		supplyDesc + "2": "Wartungskit", supplyMax + "2": -2, supplyLevel + "2": -3,
		trayName + "1": "Tray 1", trayMax + "1": 500, trayLevel + "1": 125, "1.3.6.1.2.1.43.8.2.1.12.1.1": "A4",
		trayName + "2": "Manual Feed", trayMax + "2": -2, trayLevel + "2": -3,
	}
	result, incomplete := dumpDevice("192.0.2.1", 161, fakeSNMP{data: data, complete: true})
	if incomplete || result["sys_descr"] != "Drucker 日本" {
		t.Fatal("complete dump lost identity")
	}
	supplies := result["supplies"].([]map[string]any)
	trays := result["trays"].([]map[string]any)
	if len(supplies) != 2 || supplies[0]["type"] != "toner" || supplies[0]["colorant"] != "black" || supplies[0]["percent"] != 25.0 || supplies[1]["percent"] != nil {
		t.Fatalf("wrong supplies: %+v", supplies)
	}
	if len(trays) != 2 || trays[0]["media"] != "A4" || trays[0]["percent"] != 25.0 || trays[1]["percent"] != nil {
		t.Fatalf("wrong trays: %+v", trays)
	}
	want := map[string]any{"supply.black": map[string]any{"oid": supplyLevel + "1", "max_oid": supplyMax + "1"}, "tray.tray_1": map[string]any{"oid": trayLevel + "1", "max_oid": trayMax + "1"}, "pages.total": map[string]any{"oid": printerPages}, "uptime.seconds": map[string]any{"oid": sysUptime, "scale": 0.01}}
	if !reflect.DeepEqual(result["suggested_metric_map"], want) {
		t.Fatalf("wrong suggestions: %+v", result["suggested_metric_map"])
	}
	partial, incomplete := dumpDevice("192.0.2.1", 161, fakeSNMP{data: data})
	if !incomplete || partial["incomplete"] != true {
		t.Fatal("partial walk reported complete")
	}
}

func TestDiscoveryHints(t *testing.T) {
	for _, tc := range []struct{ descr, name, oid, kind, vendor string }{
		{"Zebra ZD421", "", "", "printer", ""}, {"Brother NC-9600h", "", "", "printer", ""},
		{"Linux", "USW-24-PoE", "", "switch", "ubiquiti"}, {"Integrated Lights-Out 4 2.30", "", "", "server", "ilo"},
		{"Dell iDRAC9", "", "", "server", "idrac"}, {"", "", ".1.3.6.1.4.1.674.10892.5.1", "server", "idrac"},
	} {
		row, ok := discoveryRow(map[string]any{sysDescr: tc.descr, sysName: tc.name, sysObjectID: tc.oid})
		if !ok || row["device_type"] != tc.kind || (tc.vendor != "" && row["vendor"] != tc.vendor) {
			t.Fatalf("wrong hint: %+v", row)
		}
	}
	if _, ok := discoveryRow(map[string]any{}); ok {
		t.Fatal("empty response discovered")
	}
}

func TestScanScopeAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		cidr  string
		count int
	}{{"192.0.2.5/29", 6}, {"192.0.2.0/31", 2}, {"192.0.2.9/32", 1}, {"192.0.0.0/22", 1022}} {
		var lock sync.Mutex
		seen := map[string]bool{}
		rows, err := scanHosts(context.Background(), netip.MustParsePrefix(tc.cidr), func(_ context.Context, ip netip.Addr) (map[string]any, bool) {
			lock.Lock()
			defer lock.Unlock()
			if seen[ip.String()] {
				t.Error("duplicate host probe")
			}
			seen[ip.String()] = true
			return map[string]any{"sys_descr": "test"}, true
		})
		if err != nil || len(rows) != tc.count || len(seen) != tc.count {
			t.Fatalf("scope %s: %d %v", tc.cidr, len(rows), err)
		}
		for i := 1; i < len(rows); i++ {
			if !netip.MustParseAddr(rows[i-1]["ip"].(string)).Less(netip.MustParseAddr(rows[i]["ip"].(string))) {
				t.Fatal("scan not sorted numerically")
			}
		}
		if tc.count == 6 && (seen["192.0.2.0"] || seen["192.0.2.7"]) {
			t.Fatal("network/broadcast probed")
		}
	}
	for _, cidr := range []string{"192.0.0.0/21", "::/120", "224.0.0.0/24", "0.0.0.0/24"} {
		if _, err := scanHosts(context.Background(), netip.MustParsePrefix(cidr), nil); err == nil {
			t.Fatalf("invalid scan accepted: %s", cidr)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanHosts(ctx, netip.MustParsePrefix("192.0.2.1/32"), func(context.Context, netip.Addr) (map[string]any, bool) {
		t.Error("cancelled scan sent a probe")
		return nil, false
	}); err == nil {
		t.Fatal("cancellation ignored")
	}
}

func diagnosticUDP(t *testing.T, respond func(*gosnmp.SnmpPacket) []gosnmp.SnmpPDU) uint16 {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 65535)
		for {
			n, addr, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			packet, err := (&gosnmp.GoSNMP{}).SnmpDecodePacket(buffer[:n])
			if err != nil {
				t.Error(err)
				return
			}
			if packet.Community != "synthetic" {
				t.Error("wrong SNMP community")
			}
			packet.Variables = respond(packet)
			packet.PDUType = gosnmp.GetResponse
			data, err := packet.MarshalMsg()
			if err != nil {
				t.Error(err)
				return
			}
			if _, err = conn.WriteTo(data, addr); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { conn.Close(); <-done })
	return uint16(conn.LocalAddr().(*net.UDPAddr).Port)
}

func TestDiagnosticCLILoopback(t *testing.T) {
	t.Setenv("QDT_SNMP_API_KEY", "unused-invalid\nkey") // Diagnostics must not require/read the API credential.
	pdus := []gosnmp.SnmpPDU{
		{Name: sysDescr, Type: gosnmp.OctetString, Value: []byte("Brother NC-9600h 日本")},
		{Name: sysUptime, Type: gosnmp.TimeTicks, Value: uint32(900)},
		{Name: printerPages, Type: gosnmp.Counter32, Value: uint32(15234)},
		{Name: supplyDesc + "1", Type: gosnmp.OctetString, Value: []byte("Black Toner")},
		{Name: supplyMax + "1", Type: gosnmp.Integer, Value: 3000},
		{Name: supplyLevel + "1", Type: gosnmp.Integer, Value: 750},
	}
	port := diagnosticUDP(t, func(packet *gosnmp.SnmpPacket) []gosnmp.SnmpPDU {
		if packet.PDUType == gosnmp.GetRequest {
			return pdus[:1]
		}
		if packet.PDUType != gosnmp.GetNextRequest {
			t.Error("dump must use GETNEXT")
		}
		current := strings.TrimPrefix(packet.Variables[0].Name, ".")
		for _, pdu := range pdus {
			if oidAfter(pdu.Name, current) {
				return []gosnmp.SnmpPDU{pdu}
			}
		}
		return []gosnmp.SnmpPDU{{Name: current, Type: gosnmp.EndOfMibView, Value: nil}}
	})
	common := []string{"--community", "synthetic", "--port", strconv.Itoa(int(port)), "--timeout", "0.1", "--retries", "0"}
	var out bytes.Buffer
	if code := run(append([]string{"--scan", "127.0.0.1/32"}, common...), &out); code != 0 {
		t.Fatalf("scan exit %d: %s", code, &out)
	}
	var rows []map[string]any
	if json.Unmarshal(out.Bytes(), &rows) != nil || len(rows) != 1 || rows[0]["device_type"] != "printer" {
		t.Fatalf("scan output: %s", &out)
	}
	out.Reset()
	if code := run(append([]string{"--dump", "127.0.0.1"}, common...), &out); code != 0 {
		t.Fatalf("dump exit %d: %s", code, &out)
	}
	var result map[string]any
	if json.Unmarshal(out.Bytes(), &result) != nil || result["incomplete"] != false || len(result["suggested_metric_map"].(map[string]any)) != 3 {
		t.Fatalf("dump output: %s", &out)
	}
	if !strings.Contains(result["sys_descr"].(string), "日本") {
		t.Fatal("Unicode identity lost")
	}
}

func TestDiagnosticCLIRejectsInvalidOptions(t *testing.T) {
	for _, args := range [][]string{{"--dump", "127.0.0.1", "--scan", "127.0.0.1/32"}, {"--scan", "192.0.0.0/16"}, {"--dump", "127.0.0.1", "--port", "65536"}, {"--dump", "127.0.0.1", "--api-key-file", "/must-not-read"}, {"--dump", "invalid/host"}} {
		if code := run(args, &bytes.Buffer{}); code != 2 {
			t.Fatalf("invalid args accepted: %v, exit %d", args, code)
		}
	}
}

func TestNativeCapabilitiesOffline(t *testing.T) {
	t.Setenv("QDT_SNMP_API_KEY", "unused-invalid\nkey")
	var out bytes.Buffer
	if run([]string{"--capabilities"}, &out) != 0 {
		t.Fatal("offline capability failed")
	}
	var caps map[string]any
	if json.Unmarshal(out.Bytes(), &caps) != nil || caps["protocol"] != float64(1) || caps["snmp_dump"] != true || caps["snmp_scan"] != true {
		t.Fatal("invalid native capabilities")
	}
	if run([]string{"--capabilities", "--dump", "127.0.0.1"}, &bytes.Buffer{}) != 2 {
		t.Fatal("capabilities combined with network action")
	}
}
