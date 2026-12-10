package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// agentPresenceEvent is one online/offline transition from
// qdt_agent_presence_event (recorded by a database trigger, migration 125).
type agentPresenceEvent struct {
	AgentID int64
	Online  bool
	At      time.Time
}

// buildPowerReportTopic lists when each device was switched on and off
// "today" in the report timezone (config["timezone"], default Europe/Berlin).
func buildPowerReportTopic(db *gorm.DB, agents []healthReportAgent, config fiber.Map, now time.Time) (*reportTopic, error) {
	zoneName, _ := config["timezone"].(string)
	zone, err := time.LoadLocation(zoneName)
	if zoneName == "" || zoneName == "Local" || err != nil {
		zone, _ = time.LoadLocation("Europe/Berlin")
	}
	local := now.In(zone)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	events := map[int64][]agentPresenceEvent{}
	if len(agents) > 0 {
		ids := make([]int64, 0, len(agents))
		for _, agent := range agents {
			ids = append(ids, agent.ID)
		}
		var rows []agentPresenceEvent
		if err := db.Table("qdt_agent_presence_event").Select("agent_id,online,at").Where("agent_id IN ? AND at>=? AND at<=?", ids, dayStart, now).Order("at,id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			events[row.AgentID] = append(events[row.AgentID], row)
		}
	}
	return assemblePowerReportTopic(agents, events, dayStart, now, zone), nil
}

func assemblePowerReportTopic(agents []healthReportAgent, events map[int64][]agentPresenceEvent, dayStart, now time.Time, zone *time.Location) *reportTopic {
	topic := &reportTopic{TableTitle: "Ein-/Ausschaltzeiten heute", Headers: []string{"Gerät", "Standort", "Eingeschaltet", "Ausgeschaltet", "Status"}, Rows: [][]any{}, Notes: []string{
		"Eingeschaltet: erster Systemstart bzw. erste Verbindung heute. Ausgeschaltet: letzte Verbindung vor einer Unterbrechung. Zeiten beruhen auf den Meldungen des Agenten.",
	}, Actions: []fiber.Map{}, EmptyMessage: "Keine Geräte vorhanden."}
	online := int64(0)
	for _, agent := range agents {
		isOnline := agentStatus(&agentListRow{LastSeen: agent.LastSeen, OfflineTime: agent.OfflineTime, OverdueTime: agent.OverdueTime}, now) == "online"
		on, off := powerTimes(agent, events[agent.ID], isOnline, dayStart)
		status := "Offline"
		if isOnline {
			status = "Online"
			online++
		}
		clock := func(at *time.Time) string {
			if at == nil {
				return "–"
			}
			return at.In(zone).Format("15:04")
		}
		topic.Rows = append(topic.Rows, []any{agent.Hostname, agent.Site, clock(on), clock(off), status})
	}
	topic.Metrics = []reportTopicMetric{{"power_online", "Eingeschaltet", online}, {"power_offline", "Ausgeschaltet", int64(len(agents)) - online}, {"total_agents", "Gesamt", int64(len(agents))}}
	return topic
}

// powerTimes: switched on = earliest of today's boot and today's first online
// transition; switched off = the last offline transition today, shown only
// while the device is offline or when it happened after switching on. Offline
// transitions are written when the agent reconnects, so a device that is
// offline now was switched off at its last check-in.
func powerTimes(agent healthReportAgent, events []agentPresenceEvent, online bool, dayStart time.Time) (on, off *time.Time) {
	if agent.BootTime != nil && *agent.BootTime > 0 {
		boot := time.Unix(0, int64(*agent.BootTime*float64(time.Second))).UTC()
		if !boot.Before(dayStart) {
			on = &boot
		}
	}
	for i := range events {
		event := events[i]
		if event.At.Before(dayStart) {
			continue
		}
		if event.Online && (on == nil || event.At.Before(*on)) {
			on = &event.At
		}
		if !event.Online {
			off = &event.At
		}
	}
	if !online && agent.LastSeen != nil && !agent.LastSeen.Before(dayStart) && (off == nil || agent.LastSeen.After(*off)) {
		seen := *agent.LastSeen
		off = &seen
	}
	// An online device keeps an off time only if it was switched off after
	// switching on today, not for last night's shutdown recorded this morning.
	if off != nil && online && (on == nil || !off.After(*on)) {
		off = nil
	}
	return on, off
}
