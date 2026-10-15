package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

var backupProxmoxSource = regexp.MustCompile(`^proxmox://(qemu|lxc)/([1-9][0-9]{2,8})$`)

func backupProxmoxPaths(raw json.RawMessage) (bool, error) {
	found := false
	for _, path := range backupList(raw) {
		if strings.HasPrefix(path, "proxmox:") {
			if !backupProxmoxSource.MatchString(path) {
				return false, validationError{"paths": {"Proxmox-Quellen müssen proxmox://qemu/100 oder proxmox://lxc/100 entsprechen (Gast-ID 100–999999999)."}}
			}
			found = true
		}
	}
	return found, nil
}

func (s *Server) backupRequireProxmox(ctx context.Context, agent string, paths json.RawMessage) error {
	required, err := backupProxmoxPaths(paths)
	if err != nil || !required {
		return err
	}
	if s.NATS != nil {
		reply, err := s.NATS.Request(ctx, agent, map[string]any{"func": "backup_capabilities"}, 5*time.Second)
		if caps, ok := reply.(map[string]any); err == nil && ok && caps["backup_proxmox"] == true {
			return nil
		}
	}
	return fiber.NewError(409, "Proxmox-Backup benötigt einen erreichbaren, aktualisierten Agenten direkt auf dem Proxmox-Host mit vzdump-Unterstützung.")
}
