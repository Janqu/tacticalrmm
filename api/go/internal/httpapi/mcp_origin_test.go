package httpapi

import (
	"net/netip"
	"testing"
)

func TestForwardedClientIP(t *testing.T) {
	trusted := loadTrustedProxies("", func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")} })
	for _, c := range []struct{ peer, chain, want string }{
		{"192.0.2.3", "198.51.100.99", "192.0.2.3"},                // untrusted peer: XFF ignored
		{"127.0.0.1", "198.51.100.99, 2001:db8::1", "2001:db8::1"}, // right-most hop
		{"127.0.0.1", "6.6.6.6, 198.51.100.7", "198.51.100.7"},     // spoofed left entry ignored
		{"172.18.0.5", "198.51.100.7, 172.18.0.9", "198.51.100.7"}, // docker proxy chain
		{"::1", "", "::1"},
		{"::1", "192.0.2.5, malformed", "::1"},
		{"::ffff:127.0.0.1", "198.51.100.8", "198.51.100.8"},
	} {
		if got := forwardedClientIP(netip.MustParseAddr(c.peer), c.chain, trusted); got != c.want {
			t.Errorf("peer %s chain %s: %s, want %s", c.peer, c.chain, got, c.want)
		}
	}
	custom := loadTrustedProxies("10.0.0.0/8, 192.0.2.1, bogus", nil)
	if len(custom) != 2 || !custom[1].Contains(netip.MustParseAddr("192.0.2.1")) || custom[0].Contains(netip.MustParseAddr("127.0.0.1")) {
		t.Fatalf("TRUSTED_PROXIES parsed as %v", custom)
	}
}

// trustTestPeer makes the in-memory peer of app.Test a trusted proxy, so
// tests can stand in for nginx with X-Forwarded-For.
func trustTestPeer(t *testing.T) {
	previous := trustedProxies
	trustedProxies = func() []netip.Prefix { return []netip.Prefix{netip.MustParsePrefix("0.0.0.0/32")} }
	t.Cleanup(func() { trustedProxies = previous })
}
