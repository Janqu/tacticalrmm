package httpapi

import (
	"database/sql"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type securityBucket struct {
	Slot       int   `json:"-"`
	High       int64 `json:"high"`
	Medium     int64 `json:"medium"`
	Low        int64 `json:"low"`
	Unassigned int64 `json:"unassigned"`
}
type securityProcess struct {
	Process  string    `json:"process"`
	Total    int64     `json:"total"`
	High     int64     `json:"high"`
	LastSeen time.Time `json:"last_seen"`
	AlertID  int64     `json:"alert_id"`
}

func (s *Server) securityAnalytics(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	if p.User.AgentID != nil || p.User.IsInstallerUser || !p.Can("can_list_alerts") || !p.Can("can_list_agents") {
		return errForbidden()
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	slots, width := 24, time.Hour
	switch c.Query("period", "24h") {
	case "24h":
	case "7d":
		slots, width = 7, 24*time.Hour
	default:
		return fiber.ErrBadRequest
	}
	end := time.Now().UTC()
	start := end.Add(-time.Duration(slots) * width)
	buckets := make([]securityBucket, slots)
	processes := []securityProcess{}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var agent struct{ ID, SiteID int64 }
		if err := agentScopeFor(tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Where("a.agent_id=?", id), p).Select("a.id,a.site_id").Take(&agent).Error; err != nil {
			return lookupError(err, "Agent")
		}
		events := func() *gorm.DB {
			return tx.Table("go_siem_alert e").Where("e.agent_id=? AND e.site_id=? AND e.time>=? AND e.time<?", agent.ID, agent.SiteID, start, end).Where("NOT EXISTS (SELECT 1 FROM go_siem_site_mute m WHERE " + siemMuteMatch + ")")
		}
		var counts []securityBucket
		if err := events().Select("floor(extract(epoch from (e.time - ?::timestamptz)) / ?)::int AS slot, count(*) FILTER(WHERE severity='high') AS high, count(*) FILTER(WHERE severity='medium') AS medium,count(*) FILTER(WHERE severity='low') AS low,count(*) FILTER(WHERE btrim(process)='') AS unassigned", start, int64(width.Seconds())).Group("slot").Scan(&counts).Error; err != nil {
			return err
		}
		for _, row := range counts {
			if row.Slot >= 0 && row.Slot < slots {
				buckets[row.Slot] = row
			}
		}
		return events().Where("btrim(process)<>''").Select("btrim(process) AS process,count(*) AS total,count(*) FILTER(WHERE severity='high') AS high,max(e.time) AS last_seen,(array_agg(e.id ORDER BY e.time DESC,e.id DESC))[1] AS alert_id").Group("btrim(process)").Order("total DESC,high DESC,process ASC").Limit(10).Scan(&processes).Error
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"start": start, "end": end, "bucket_seconds": int64(width.Seconds()), "buckets": buckets, "processes": processes})
}
