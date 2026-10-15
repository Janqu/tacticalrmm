package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

var backupNativeSource = regexp.MustCompile(`^(database://(postgresql|mariadb|mysql|mssql)|image://windows)/([A-Za-z0-9][A-Za-z0-9_-]{0,63})$`)
var backupZFSSource = regexp.MustCompile(`^zfs://[A-Za-z][A-Za-z0-9_.:-]*(/[A-Za-z0-9_][A-Za-z0-9_.:-]*)*$`)

func backupNativePaths(raw json.RawMessage) (bool, error) {
	found := false
	for _, path := range backupList(raw) {
		if strings.HasPrefix(path, "database:") || strings.HasPrefix(path, "image:") || strings.HasPrefix(path, "zfs:") {
			if !backupNativeSource.MatchString(path) && !backupZFSSource.MatchString(path) {
				return false, validationError{"paths": {"Ungültige native Quelle; erwartet database://postgresql/alias, database://mariadb/alias, database://mysql/alias, database://mssql/alias, image://windows/alias oder zfs://pool/dataset."}}
			}
			found = true
		}
	}
	return found, nil
}

func (s *Server) backupRequireNative(ctx context.Context, agent string, paths json.RawMessage) error {
	required, err := backupNativePaths(paths)
	if err != nil || !required {
		return err
	}
	if s.NATS != nil {
		reply, err := s.NATS.Request(ctx, agent, map[string]any{"func": "backup_capabilities"}, 5*time.Second)
		if caps, ok := reply.(map[string]any); err == nil && ok && caps["backup_native"] == true {
			return nil
		}
	}
	return fiber.NewError(409, "Datenbank-, Image- und ZFS-Backups benötigen einen erreichbaren, aktualisierten Agenten mit nativen Backup-Exporten.")
}
