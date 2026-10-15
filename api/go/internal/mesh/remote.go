package mesh

import (
	"context"
	"encoding/hex"
	"errors"
	"net/url"
)

// NodeID converts the stored hex node id to MeshCentral's "node//<base64>"
// form (Django's misnamed Agent.hex_mesh_node_id).
func NodeID(hexNode string) (string, error) {
	decoded, err := hex.DecodeString(hexNode)
	if err != nil || len(decoded) != 48 {
		return "", errors.New("invalid MeshCentral node ID")
	}
	return "node//" + meshBase64.EncodeToString(decoded), nil
}

func siteClient(site, username, key string) (client, error) {
	base, err := url.Parse(site)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return client{}, errors.New("invalid MeshCentral HTTPS site")
	}
	base.Scheme = "wss"
	return client{base.String(), username, key}, nil
}

// RunCommands is core.utils.send_command_with_mesh. Django sends without
// waiting; here reply=false makes MeshCentral acknowledge with "OK" once the
// command was handed to a connected agent, so failures are reported instead
// of silently dropped. The command is sent exactly once.
func RunCommands(ctx context.Context, site, username, key, hexNode, cmd string, shell int) error {
	node, err := NodeID(hexNode)
	if err != nil {
		return err
	}
	c, err := siteClient(site, username, key)
	if err != nil {
		return err
	}
	_, err = c.request(ctx, map[string]any{"action": "runcommands", "cmds": cmd, "nodeids": []string{node}, "runAsUser": 0, "type": shell, "reply": false})
	return err
}

// Cookie is the WebVNC getcookie exchange. MeshCentral does not answer when
// the user lacks remote-control rights; the caller's deadline bounds that.
func Cookie(ctx context.Context, site, username, key, hexNode string, port int) (string, error) {
	node, err := NodeID(hexNode)
	if err != nil {
		return "", err
	}
	c, err := siteClient(site, username, key)
	if err != nil {
		return "", err
	}
	result, err := c.request(ctx, map[string]any{"action": "getcookie", "name": nil, "nodeid": node, "tag": "novnc", "tcpaddr": nil, "tcpport": port})
	return result.Cookie, err
}
