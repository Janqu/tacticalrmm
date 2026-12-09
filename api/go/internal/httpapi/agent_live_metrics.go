package httpapi

import (
	"errors"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
)

func (s *Server) agentLiveMetrics(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || p.User.BlockDashboardLogin {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	var platform string
	res := s.DB.WithContext(c.Context()).Table("agents_agent").Select("plat").Where("agent_id = ?", id).Limit(1).Scan(&platform)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return agentNotFound()
	}
	if s.NATS == nil {
		return fiber.ErrNotImplemented
	}
	if platform == "linux" {
		if sample := s.linuxMetrics(c.Context(), id); len(sample) > 0 {
			return c.JSON(sample)
		}
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "live_metrics"}, 3*time.Second)
	if errors.Is(err, agentbus.ErrTimeout) {
		return fiber.ErrGatewayTimeout
	}
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	sample := liveMetricsSample(reply, time.Now())
	if len(sample) == 0 {
		return fiber.ErrServiceUnavailable
	}
	return c.JSON(sample)
}

func liveMetricsSample(reply any, now time.Time) fiber.Map {
	row, _ := reply.(map[string]any)
	sample := fiber.Map{}
	cpu := row["cpu_percent"]
	if value, ok := cpu.(float32); ok {
		cpu = float64(value)
	}
	if percent, ok := flowNumber(cpu); ok && percent >= 0 && percent <= 100 {
		sample["cpu_percent"] = percent
	}
	if total, ok := remoteNumber(row["memory_total_bytes"], 1, (1<<53)-1); ok {
		if available, ok := remoteNumber(row["memory_available_bytes"], 0, total); ok {
			sample["memory_total_bytes"] = total
			sample["memory_available_bytes"] = available
		}
	}
	if len(sample) > 0 {
		sample["sampled_at"] = now.UTC().Format(time.RFC3339Nano)
	}
	return sample
}
