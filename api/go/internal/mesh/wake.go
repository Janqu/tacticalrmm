package mesh

import (
	"context"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// WakeNode preserves the existing MeshCentral WOL transport. The Tactical
// agent has no WOL NATS command; MeshCentral owns interface/MAC discovery and
// chooses its available relays using the authenticated MeshCentral rights.
func WakeNode(ctx context.Context, site, username, key, node string) error {
	payload, err := wakePayload(node)
	if err != nil {
		return err
	}
	base, err := url.Parse(site)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return errors.New("invalid MeshCentral HTTPS site")
	}
	base.Scheme = "wss"
	_, err = (client{base.String(), username, key}).request(ctx, payload)
	return err
}

func wakePayload(node string) (map[string]any, error) {
	decoded, err := hex.DecodeString(node)
	if err != nil || len(decoded) != 48 {
		return nil, errors.New("invalid MeshCentral node ID")
	}
	return map[string]any{"action": "wakedevices", "nodeids": []string{"node//" + meshBase64.EncodeToString(decoded)}}, nil
}

// MeshCentral replies with a relay count for a single node, and "ok" for a
// batch. A zero count can still mean the MeshCentral server sent the packet.
func wakeAcknowledged(result string) bool {
	if result == "ok" {
		return true
	}
	count, ok := strings.CutPrefix(result, "Used ")
	if !ok {
		return false
	}
	count, ok = strings.CutSuffix(count, " device(s) to send wake packets")
	if !ok || count == "" || strings.Trim(count, "0123456789") != "" {
		return false
	}
	n, err := strconv.ParseUint(count, 10, 32)
	return err == nil && n <= 1_000_000
}
