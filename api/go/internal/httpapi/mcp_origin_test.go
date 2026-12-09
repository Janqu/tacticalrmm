package httpapi

import "testing"

func TestMCPOriginIP(t *testing.T) {
	for _, c := range []struct{ peer, chain, want string }{
		{"192.0.2.3", "198.51.100.99", "192.0.2.3"},
		{"127.0.0.1", "198.51.100.99, 2001:db8::1", "2001:db8::1"},
		{"::1", "", ""},
		{"::1", "192.0.2.5, malformed", ""},
	} {
		if got := mcpOriginIP(c.peer, c.chain); got != c.want {
			t.Errorf("peer %s chain %s: %s", c.peer, c.chain, got)
		}
	}
}
