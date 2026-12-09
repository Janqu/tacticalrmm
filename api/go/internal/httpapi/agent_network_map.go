package httpapi

import (
	"cmp"
	"encoding/hex"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type socketPeer struct {
	Address string `json:"address"`
	Port    uint16 `json:"port"`
	Count   int    `json:"count"`
}

// Linux prints addresses as native-endian 32-bit words in the TCP socket tables.
func procPeer(endpoint string, ipv6, bigEndian bool) (socketPeer, bool) {
	addr, port, found := strings.Cut(endpoint, ":")
	if !found || len(port) != 4 || len(addr) != 8 && !ipv6 || len(addr) != 32 && ipv6 {
		return socketPeer{}, false
	}
	raw, err := hex.DecodeString(addr)
	if err != nil {
		return socketPeer{}, false
	}
	n, err := strconv.ParseUint(port, 16, 16)
	if err != nil || n == 0 {
		return socketPeer{}, false
	}
	if !bigEndian {
		for i := 0; i < len(raw); i += 4 {
			slices.Reverse(raw[i : i+4])
		}
	}
	ip, ok := netip.AddrFromSlice(raw)
	if !ok || ip.IsUnspecified() {
		return socketPeer{}, false
	}
	return socketPeer{Address: ip.Unmap().String(), Port: uint16(n)}, true
}

func readSocketPeers(content []byte, ipv6, bigEndian bool, counts map[socketPeer]int) bool {
	header, rows, ok := strings.Cut(string(content), "\n")
	if !ok || !strings.Contains(header, "local_address") || !strings.Contains(header, "st") {
		return false
	}
	for line := range strings.SplitSeq(rows, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "01" {
			continue
		}
		if peer, ok := procPeer(f[2], ipv6, bigEndian); ok {
			counts[peer]++
		}
	}
	return true
}

func (s *Server) agentNetworkMap(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || p.User.BlockDashboardLogin {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err = s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	var device struct{ Plat, Goarch string }
	res := s.DB.WithContext(c.Context()).Table("agents_agent").Select("plat, goarch").Where("agent_id = ?", id).Take(&device)
	if err = lookupError(res.Error, "Agent"); err != nil {
		return err
	}
	if device.Plat != "linux" || s.NATS == nil {
		return fiber.ErrNotImplemented
	}
	bigEndian := slices.Contains([]string{"s390x", "ppc64", "mips", "mips64"}, device.Goarch)
	counts := map[socketPeer]int{}
	missing := []string{}
	for i, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "file_read", "payload": map[string]string{"path": path}}, 3*time.Second)
		_, _, data, _ := fileReadResponse(reply, err)
		if !readSocketPeers(data, i == 1, bigEndian, counts) {
			missing = append(missing, []string{"IPv4", "IPv6"}[i])
		}
	}
	if len(missing) == 2 {
		return fiber.ErrServiceUnavailable
	}
	peers := make([]socketPeer, 0, len(counts))
	total := 0
	for peer, n := range counts {
		peer.Count = n
		peers = append(peers, peer)
		total += n
	}
	slices.SortFunc(peers, func(a, b socketPeer) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Address, b.Address), cmp.Compare(a.Port, b.Port))
	})
	peerCount := len(peers)
	if c.Query("scope") != "all" && peerCount > 50 {
		peers = peers[:50]
	}
	return c.JSON(fiber.Map{"peers": peers, "peer_count": peerCount, "total": total, "missing": missing, "sampled_at": time.Now().UTC()})
}
