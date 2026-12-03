package httpapi

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) backupControlImageConfig(c fiber.Ctx) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	agent := c.Params("agent_id")
	if !backupControlAgentID.MatchString(agent) {
		return fiber.ErrNotFound
	}
	var n int64
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, agent).Count(&n).Error; err != nil {
		return fiber.ErrServiceUnavailable
	}
	if n != 1 {
		return fiber.ErrNotFound
	}
	var input struct {
		Source string `json:"source"`
		Config struct {
			IncludeVolumes    []string `json:"include_volumes,omitempty"`
			VolumeConcurrency int      `json:"volume_concurrency,omitempty"`
			TimeoutSeconds    int      `json:"timeout_seconds,omitempty"`
			VolumeGroup       string   `json:"volume_group,omitempty"`
			LogicalVolume     string   `json:"logical_volume,omitempty"`
			SnapshotSizeMiB   int64    `json:"snapshot_size_mib,omitempty"`
			Label             string   `json:"label,omitempty"`
		} `json:"config"`
	}
	if err = backupControlDecode(c, &input); err != nil {
		return err
	}
	if len(input.Source) > 1024 || strings.ContainsAny(input.Source, "\x00\r\n") || (!strings.HasPrefix(input.Source, "image://windows/") && !strings.HasPrefix(input.Source, "image://lvm/") && !strings.HasPrefix(input.Source, "zfs://")) {
		return fiber.ErrBadRequest
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	// Without volumes the agent captures the whole system; older agents cannot.
	if strings.HasPrefix(input.Source, "image://windows/") && len(input.Config.IncludeVolumes) == 0 {
		status, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_key_status"}, 5*time.Second)
		if err != nil {
			return fiber.NewError(503, "Agent nicht erreichbar.")
		}
		if !backupControlSystemImage(status) {
			return fiber.NewError(409, "Ganzes Windows-System: Der Agent benötigt ein Update und muss auf Windows laufen.")
		}
	}
	raw, err := json.Marshal(input.Config)
	if err != nil {
		return fiber.ErrBadRequest
	}
	if err = s.backupControlAgentImage(c, agent, input.Source, string(raw)); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"configured": true, "source": input.Source})
}

func (s *Server) backupControlAgentImage(c fiber.Ctx, agent, source, config string) error {
	reply, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_control_image_config", "payload": map[string]string{"source": source, "config": config}}, 15*time.Second)
	if err != nil {
		return fiber.NewError(503, "Agent nicht erreichbar oder nicht aktuell.")
	}
	result, ok := reply.(map[string]any)
	if !ok || result["configured"] != true || result["source"] != source {
		return fiber.NewError(409, "Image-Konfiguration wurde vom Agenten abgelehnt; Agent-Protokoll prüfen.")
	}
	return nil
}

func backupControlSystemImage(status any) bool {
	caps, ok := status.(map[string]any)
	return ok && caps["windows_system_image"] == true
}
