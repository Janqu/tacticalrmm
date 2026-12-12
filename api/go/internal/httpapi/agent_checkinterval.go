package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) agentCheckInterval(c fiber.Ctx) error {
	id, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	interval, err := effectiveAgentCheckInterval(s.DB.WithContext(c.Context()), id, c.Params("agentid"))
	if err != nil {
		return err
	}
	// Configurable CHECK_INTERVAL_JITTER (default 1–60s) spreads periodic requests.
	return c.JSON(fiber.Map{"agent": id, "check_interval": interval + s.checkIntervalJitter()})
}

func effectiveAgentCheckInterval(db *gorm.DB, id int64, agentID string) (int, error) {
	var interval int
	if err := db.Table("agents_agent").Select("check_interval").Where("id=?", id).Scan(&interval).Error; err != nil {
		return 0, err
	}
	ids, err := effectiveRunnableChecks(db, id, agentID)
	if err != nil {
		return 0, err
	}
	return checkIntervalFor(db, interval, ids)
}

// checkIntervalFor lowers the agent's base interval to its shortest custom
// check interval among the effective checks ids.
func checkIntervalFor(db *gorm.DB, interval int, ids []int64) (int, error) {
	if len(ids) > 0 {
		var custom int
		if err := db.Table("checks_check").Select("COALESCE(MIN(run_interval),0)").Where("id IN ? AND run_interval>0", ids).Scan(&custom).Error; err != nil {
			return 0, err
		}
		if custom > 0 && custom < interval {
			interval = custom
		}
	}
	// A zero/invalid base interval must not turn the agent loop into a busy poll.
	return max(interval, 15), nil
}
