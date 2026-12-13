package httpapi

import (
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
)

// trustedProxies are the peers whose X-Forwarded-For is believed. Default:
// loopback, plus the container's own networks when running in Docker (the
// nginx container). TRUSTED_PROXIES (comma-separated CIDRs or IPs) replaces
// the default.
var trustedProxies = sync.OnceValue(func() []netip.Prefix {
	return loadTrustedProxies(os.Getenv("TRUSTED_PROXIES"), dockerNetworks)
})

func loadTrustedProxies(raw string, detect func() []netip.Prefix) []netip.Prefix {
	prefixes := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	if strings.TrimSpace(raw) == "" {
		return append(prefixes, detect()...)
	}
	prefixes = prefixes[:0]
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			addr, addrErr := netip.ParseAddr(item)
			if addrErr != nil {
				slog.Warn("TRUSTED_PROXIES: invalid entry ignored", "entry", item)
				continue
			}
			prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes
}

func dockerNetworks() []netip.Prefix {
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var prefixes []netip.Prefix
	for _, addr := range addrs {
		network, ok := addr.(*net.IPNet)
		if !ok || network.IP.IsLoopback() {
			continue
		}
		if prefix, err := netip.ParsePrefix(network.String()); err == nil {
			prefixes = append(prefixes, prefix.Masked())
		}
	}
	return prefixes
}

// clientIP is the address of the browser or agent: the direct peer, or for a
// trusted proxy the right-most X-Forwarded-For hop that is not itself a
// trusted proxy. Client-supplied entries further left are ignored.
func clientIP(c fiber.Ctx) string {
	peer, _ := netip.AddrFromSlice(c.RequestCtx().RemoteIP())
	var forwarded []string
	for _, value := range c.Request().Header.PeekAll(fiber.HeaderXForwardedFor) {
		forwarded = append(forwarded, string(value))
	}
	return forwardedClientIP(peer, strings.Join(forwarded, ","), trustedProxies())
}

func forwardedClientIP(peer netip.Addr, forwarded string, trusted []netip.Prefix) string {
	peer = peer.Unmap()
	if !peer.IsValid() {
		return ""
	}
	isTrusted := func(addr netip.Addr) bool {
		for _, prefix := range trusted {
			if prefix.Contains(addr) {
				return true
			}
		}
		return false
	}
	client := peer
	if !isTrusted(peer) || strings.TrimSpace(forwarded) == "" {
		return client.String()
	}
	hops := strings.Split(forwarded, ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // unparseable: stop at the last hop a trusted proxy vouched for
		}
		client = hop.Unmap()
		if !isTrusted(client) {
			break
		}
	}
	return client.String()
}
