package mesh

import (
	"context"
	"errors"
	"strings"
)

type meshGroup struct {
	ID   string `json:"_id"`
	Name string `json:"name"`
}

// DeviceGroupID is core.utils.get_mesh_device_id: the ID of the first device
// group with this exact name, without its "mesh//" prefix.
func DeviceGroupID(ctx context.Context, baseURL, username, key, group string) (string, error) {
	r, err := (client{baseURL, username, key}).request(ctx, map[string]any{"action": "meshes"})
	if err != nil {
		return "", err
	}
	for _, m := range r.Meshes {
		if m.Name == group {
			if _, id, ok := strings.Cut(m.ID, "mesh//"); ok {
				return id, nil
			}
			break
		}
	}
	return "", errors.New("MeshCentral device group not found")
}
