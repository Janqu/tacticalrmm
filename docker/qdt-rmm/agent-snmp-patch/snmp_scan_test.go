package agent

import (
	"context"
	"net/netip"
	"sync"
	"testing"
)

func TestNativeSNMPScanBoundedFakeTransport(t *testing.T) {
	var lock sync.Mutex
	seen := map[string]bool{}
	rows, err := scanSNMPHosts(context.Background(), netip.MustParsePrefix("192.0.2.0/29"), func(_ context.Context, ip netip.Addr) (map[string]string, bool) {
		lock.Lock()
		seen[ip.String()] = true
		lock.Unlock()
		return map[string]string{"sys_descr": "test"}, ip.String() == "192.0.2.3"
	})
	if err != nil || len(rows) != 1 || rows[0]["ip"] != "192.0.2.3" || len(seen) != 6 || seen["192.0.2.0"] || seen["192.0.2.7"] {
		t.Fatalf("scan scope: %v %v", rows, err)
	}
	for _, cidr := range []string{"192.0.2.0/21", "::/120"} {
		if _, err := scanSNMPHosts(context.Background(), netip.MustParsePrefix(cidr), nil); err == nil {
			t.Fatal("oversize/IPv6 accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanSNMPHosts(ctx, netip.MustParsePrefix("192.0.2.1/32"), func(context.Context, netip.Addr) (map[string]string, bool) {
		t.Fatal("canceled scan probed")
		return nil, false
	}); err == nil {
		t.Fatal("cancellation ignored")
	}
	nativeSNMPScanBusy <- struct{}{}
	result := nativeSNMPScan(map[string]string{})
	<-nativeSNMPScanBusy
	if result["error"] != "busy" {
		t.Fatal("concurrent scan accepted")
	}
}
