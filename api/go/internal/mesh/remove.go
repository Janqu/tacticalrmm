package mesh

import "context"

// RemoveDevice is core.utils.remove_mesh_agent. Django sends removedevices and
// closes without reading; here MeshCentral's {"result":"ok"} acknowledgement is
// awaited so failures can be recorded. The request is sent exactly once.
func RemoveDevice(ctx context.Context, site, username, key, hexNode string) error {
	node, err := NodeID(hexNode)
	if err != nil {
		return err
	}
	c, err := siteClient(site, username, key)
	if err != nil {
		return err
	}
	_, err = c.request(ctx, map[string]any{"action": "removedevices", "nodeids": []string{node}})
	return err
}
