package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

type fakeSNMP struct {
	data     map[string]any
	fail     bool
	complete bool
}

func (f fakeSNMP) get(oids []string) (map[string]any, error) {
	if f.fail {
		return nil, errors.New("private-community")
	}
	out := map[string]any{}
	for _, oid := range oids {
		if v, ok := f.data[oid]; ok {
			out[oid] = v
		}
	}
	return out, nil
}
func (f fakeSNMP) walk(root string, limit int, bulk bool) (map[string]any, bool) {
	out := map[string]any{}
	for oid, v := range f.data {
		if strings.HasPrefix(oid, root+".") {
			out[oid] = v
		}
	}
	return out, f.complete
}

func TestProfilesAndSentinels(t *testing.T) {
	d := device{ID: 1, Kind: "printer"}
	data := map[string]any{sysDescr: "HP LaserJet", printerSerial: "SN1", printerPages: 100, supplyDesc + "1": "Black Cartridge", supplyMax + "1": 3000, supplyLevel + "1": 1500, supplyDesc + "2": "Unknown", supplyMax + "2": -2, supplyLevel + "2": -3, trayName + "1": "Tray 1", trayMax + "1": 500, trayLevel + "1": 250}
	r := pollDevice(d, fakeSNMP{data: data, complete: true})
	if !r.Reachable || r.Serial == nil || *r.Serial != "SN1" || !reflect.DeepEqual(r.Metrics, map[string]any{"pages.total": 100.0, "supply.black_cartridge": 50.0, "tray.tray_1": 50.0}) {
		t.Fatalf("unexpected printer result: %+v", r)
	}
	d.Kind = "ups"
	r = pollDevice(d, fakeSNMP{data: map[string]any{sysDescr: "UPS", "1.3.6.1.2.1.33.1.2.4.0": 85}})
	if !r.Reachable || r.Metrics["battery.charge_percent"] != 85.0 {
		t.Fatalf("unexpected UPS: %+v", r)
	}
	d.Kind = "other"
	r = pollDevice(d, fakeSNMP{data: map[string]any{sysUptime: uint32(900), "1.3.6.1.2.1.2.1.0": 8}})
	if !reflect.DeepEqual(r.Metrics, map[string]any{"uptime.seconds": 9.0, "interfaces.count": 8.0}) {
		t.Fatalf("unexpected generic result: %+v", r)
	}
	for _, reader := range []fakeSNMP{{}, {fail: true}} {
		r = pollDevice(d, reader)
		if r.Reachable || strings.Contains(r.Error, "private-community") {
			t.Fatal("empty/failed poll accepted or leaked credentials")
		}
	}
}

func TestMappedMetricsAndBrother(t *testing.T) {
	scale, zero := 0.01, 0.0
	blob, _ := hex.DecodeString("81010400000028820104ffffffff8301040000000084010400000032ff")
	d := device{ID: 1, Kind: "printer", MetricMap: map[string]metricSpec{"supply.black": {OID: supplyLevel + "1", MaxOID: supplyMax + "1"}, "uptime.seconds": {OID: sysUptime, Scale: &scale}, "zero": {OID: sysUptime, Scale: &zero}, "missing": {OID: printerPages}}}
	r := pollDevice(d, fakeSNMP{data: map[string]any{sysDescr: "Brother NC-9600h", supplyLevel + "1": 750, supplyMax + "1": 3000, sysUptime: 900, brotherMaintenance: blob}})
	want := map[string]any{"supply.black": 25.0, "supply.cyan": nil, "supply.magenta": 0.0, "supply.yellow": 50.0, "uptime.seconds": 9.0, "zero": 0.0}
	if !reflect.DeepEqual(r.Metrics, want) {
		t.Fatalf("custom metrics/unknown sentinel lost: %#v", r.Metrics)
	}
	for _, bad := range []string{"81010400", "81020400000032ff", "8101040000000181010400000002"} {
		blob, _ := hex.DecodeString(bad)
		if len(brotherToner(blob)) != 0 {
			t.Fatal("malformed Brother record accepted")
		}
	}
}

func TestZebraState(t *testing.T) {
	for _, tc := range []struct {
		bits  []byte
		state int
	}{{[]byte{0, 0}, 1}, {[]byte{0x80, 0}, 4}, {[]byte{0x40, 0}, 5}, {[]byte{0, 1}, 0}, {nil, 0}} {
		values := map[string]any{printerStatus + "7": 3, printerErrors + "7": tc.bits}
		if got := zebraStatus(values)["printer.state"]; got != tc.state {
			t.Errorf("bits %x: got %v", tc.bits, got)
		}
		values[printerStatus+"8"] = 3
		if got := zebraStatus(values)["printer.state"]; got != 0 {
			t.Fatal("ambiguous printer row accepted")
		}
	}
}

func TestSwitchPrecisionAndIncomplete(t *testing.T) {
	data := map[string]any{"1.3.6.1.2.1.2.2.1.2.7": "port7", "1.3.6.1.2.1.2.2.1.2.99": "port99", "1.3.6.1.2.1.31.1.1.1.6.7": uint64(math.MaxUint64), "1.3.6.1.2.1.2.2.1.7.7": 9, "1.3.6.1.2.1.105.1.1.1.6.2.3": 3, "1.3.6.1.2.1.105.1.3.1.1.4.2": 60}
	s := pollSwitch(fakeSNMP{data: data, complete: true})
	if s.Incomplete || len(s.Ports) != 2 || s.Ports[0]["index"] != 7 || s.Ports[0]["in_octets"] != "18446744073709551615" || s.Ports[0]["admin_status"] != nil {
		t.Fatalf("bad port snapshot: %+v", s)
	}
	if len(s.PoEPorts) != 1 || s.PoEPorts[0]["port"] != 3 || s.PoEPorts[0]["group"] != 2 {
		t.Fatal("PoE indices confused with ifIndex")
	}
	encoded, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(encoded), `"in_octets":"18446744073709551615"`) {
		t.Fatal("Counter64 precision lost")
	}
	if !pollSwitch(fakeSNMP{data: data}).Incomplete {
		t.Fatal("partial walk reported complete")
	}
}

func TestInputValidation(t *testing.T) {
	d := device{ID: 1, IP: "192.0.2.1", Port: 161, Community: "private"}
	if err := validateDevices([]device{d}); err != nil {
		t.Fatal(err)
	}
	d.IP = "printer.example.test"
	if err := validateDevices([]device{d}); err != nil {
		t.Fatal(err)
	}
	if err := validateDevices([]device{d, d}); err == nil {
		t.Fatal("duplicate IDs accepted")
	}
	for _, host := range []string{"", "239.0.0.1", "0.0.0.0", "http://example.test/", "host\nname"} {
		bad := d
		bad.IP = host
		if validateDevices([]device{bad}) == nil {
			t.Fatalf("invalid host accepted: %q", host)
		}
	}
	for _, oid := range []string{"1", "9.1", "1.99.1", "1.3.-2", "1.3.4294967296"} {
		bad := d
		bad.MetricMap = map[string]metricSpec{"x": {OID: oid}}
		if validateDevices([]device{bad}) == nil {
			t.Fatal("invalid OID accepted")
		}
	}
	for _, tc := range [][2]string{{"1.3.6.10", "1.3.6.9"}, {"1.3.6.1.0", "1.3.6.1"}} {
		if !oidAfter(tc[0], tc[1]) {
			t.Fatal("numeric OID ordering failed")
		}
	}
	if oidAfter("1.3.6.9", "1.3.6.10") || oidAfter("1.3.6", "1.3.6") {
		t.Fatal("non-increasing OID accepted")
	}
}

func TestPrinterSupplyWalk(t *testing.T) {
	data := map[string]any{
		// marker on hrDeviceIndex 2, sparse indexes beyond 8, generic names
		supplyTable + ".3.2.1": 1, supplyTable + ".6.2.1": "Toner", supplyTable + ".8.2.1": 100, supplyTable + ".9.2.1": 40,
		supplyTable + ".3.2.12": 2, supplyTable + ".6.2.12": "Toner", supplyTable + ".8.2.12": 200, supplyTable + ".9.2.12": 50,
		supplyTable + ".6.2.13": "Drum", supplyTable + ".8.2.13": 10, supplyTable + ".9.2.13": 9,
		supplyTable + ".6.2.14": "Drum", supplyTable + ".8.2.14": 10, supplyTable + ".9.2.14": 1,
		supplyTable + ".6.2.15": "Waste", supplyTable + ".8.2.15": -2, supplyTable + ".9.2.15": -3,
		colorantValue + ".2.1": "black", colorantValue + ".2.2": "cyan",
		trayTable + ".13.2.5": "Kassette", trayTable + ".9.2.5": 250, trayTable + ".10.2.5": 125,
	}
	metrics := map[string]any{}
	pollPrinterExtras(fakeSNMP{data: data, complete: true}, metrics)
	want := map[string]any{"supply.toner_black": 40.0, "supply.toner_cyan": 25.0, "supply.drum": 90.0, "supply.drum_2_14": 10.0, "tray.kassette": 50.0}
	if !reflect.DeepEqual(metrics, want) {
		t.Fatalf("got %v", metrics)
	}
	// An incomplete walk falls back to the fixed hrDeviceIndex 1 reads.
	metrics = map[string]any{}
	pollPrinterExtras(fakeSNMP{data: map[string]any{supplyDesc + "1": "Black", supplyMax + "1": 10, supplyLevel + "1": 5}}, metrics)
	if !reflect.DeepEqual(metrics, map[string]any{"supply.black": 50.0}) {
		t.Fatalf("fallback got %v", metrics)
	}
}
