package httpapi

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerSIEMReads(app *fiber.App) {
	app.Get("/agents/:agent_id/security-analytics/", s.authenticate, s.securityAnalytics)
	base := "/alerts/siem/:pk<regex(^[0-9]+$)>/ai/"
	app.Get(base, s.authenticate, ticketWritePermission, s.siemAI)
	app.Post(base+":action<regex(^(analyze|ticket)$)>/", s.authenticate, ticketWritePermission, s.siemAI)
	app.Get("/alerts/siem/", s.authenticate, s.readSIEMAlerts)
	app.Get("/alerts/siem/:pk<regex(^[0-9]+$)>/", s.authenticate, s.readSIEMAlerts)
}

type siemAlert struct {
	ID              int64     `json:"id"`
	AgentID         string    `json:"agent_id"`
	Hostname        string    `json:"hostname"`
	Site            string    `json:"site"`
	Client          string    `json:"client"`
	StreamID        string    `json:"stream_id"`
	Sequence        int64     `json:"sequence"`
	Time            time.Time `json:"time"`
	Source          string    `json:"source"`
	Kind            string    `json:"kind"`
	Vector          string    `json:"vector"`
	Severity        string    `json:"severity"`
	Stage           string    `json:"stage,omitempty"`
	Direction       string    `json:"direction,omitempty"`
	SourceIP        string    `json:"source_ip,omitempty"`
	SourcePort      int       `json:"source_port,omitempty"`
	DestinationIP   string    `json:"destination_ip,omitempty"`
	DestinationPort int       `json:"destination_port,omitempty"`
	Protocol        string    `json:"protocol,omitempty"`
	Process         string    `json:"process,omitempty"`
	Detail          string    `json:"detail,omitempty"`
	EventID         int       `json:"event_id,omitempty"`
	MuteID          int64     `json:"mute_id,omitempty" gorm:"->"`
	CanReview       bool      `json:"can_review,omitempty" gorm:"-"`
	CanMute         bool      `json:"can_mute,omitempty" gorm:"-"`
}

type siemGap struct {
	AgentID        string    `json:"agent_id"`
	Hostname       string    `json:"hostname"`
	Site           string    `json:"site"`
	Client         string    `json:"client"`
	StreamID       string    `json:"stream_id"`
	Sequence       int64     `json:"sequence"`
	DroppedThrough int64     `json:"dropped_through"`
	DroppedPending int64     `json:"dropped_pending"`
	LostEvents     int64     `json:"lost_events"`
	Resets         int64     `json:"resets"`
	CheckedAt      time.Time `json:"checked_at"`
}

type siemAlertPage struct {
	Events     []siemAlert `json:"events"`
	Gaps       []siemGap   `json:"gaps"`
	NextBefore int64       `json:"next_before,omitempty"`
}

const siemAlertJoins = `JOIN agents_agent a ON a.id=e.agent_id
 JOIN clients_site s ON s.id=e.site_id AND s.id=a.site_id
 JOIN clients_client cl ON cl.id=s.client_id`

var siemSourcePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

const siemAlertColumns = `e.id,a.agent_id,a.hostname,s.name AS site,cl.name AS client,e.stream_id,e.sequence,e.time,
 e.source,e.kind,e.vector,e.severity,e.stage,e.direction,e.source_ip,e.source_port,e.destination_ip,e.destination_port,
 e.protocol,e.process,e.detail,e.event_id`

func (s *Server) readSIEMAlerts(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	p := principal(c)
	if p == nil || p.User.AgentID != nil || p.User.IsInstallerUser || !p.Can("can_list_alerts") {
		return errForbidden()
	}

	db := s.DB.WithContext(c.Context())
	query := agentScope(db.Table("go_siem_alert e").Joins(siemAlertJoins), c).Select(siemAlertColumns)
	if c.Params("pk") != "" {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		var alert siemAlert
		result := query.Where("e.id=?", id).Limit(1).Scan(&alert)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(404, "SIEM alert not found.")
		}
		alert.CanReview = ticketAIAllowed(p)
		alert.MuteID, alert.CanMute, err = s.siemMuteInfo(c, id)
		if err != nil {
			return err
		}
		return c.JSON(alert)
	}

	limit := 100
	if raw := c.Query("limit"); raw != "" {
		number, err := strconv.Atoi(raw)
		if err != nil || number < 1 || number > 200 {
			return fiber.NewError(400, "Limit must be between 1 and 200.")
		}
		limit = number
	}
	if raw := c.Query("before"); raw != "" {
		before, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || before <= 0 {
			return fiber.NewError(400, "Invalid SIEM alert cursor.")
		}
		query = query.Where("e.id<?", before)
	}
	if severity := c.Query("severity"); severity != "" {
		if !siemSeverity(severity) {
			return fiber.NewError(400, "Invalid SIEM severity.")
		}
		query = query.Where("e.severity=?", severity)
	}
	if source := c.Query("source"); source != "" {
		if !siemSourcePattern.MatchString(source) {
			return fiber.NewError(400, "Invalid SIEM source.")
		}
		query = query.Where("e.source=?", source)
	}
	gaps := agentScope(db.Table("go_siem_cursor e").Joins(siemAlertJoins), c).
		Where("e.lost_events>0 OR e.resets>0").
		Select(`a.agent_id,a.hostname,s.name AS site,cl.name AS client,e.stream_id,e.sequence,e.dropped_through,
 e.dropped_pending,e.lost_events,e.resets,e.checked_at`).Order("e.checked_at DESC, e.agent_id").Limit(200)
	if agent := c.Query("agent_id"); agent != "" {
		if len(agent) > 200 || strings.ContainsRune(agent, 0) {
			return fiber.NewError(400, "Invalid SIEM agent ID.")
		}
		query = query.Where("a.agent_id=?", agent)
		gaps = gaps.Where("a.agent_id=?", agent)
	}

	page := siemAlertPage{Events: []siemAlert{}, Gaps: []siemGap{}}
	query = s.excludeSIEMExceptions(query, c)
	if c.Query("include_muted") == "true" {
		query = query.Joins("LEFT JOIN go_siem_site_mute m ON " + siemMuteMatch).
			Select(siemAlertColumns + ", COALESCE(m.id, 0) AS mute_id")
	}
	if err := query.Order("e.id DESC").Limit(limit + 1).Scan(&page.Events).Error; err != nil {
		return err
	}
	if len(page.Events) > limit {
		page.Events = page.Events[:limit]
		page.NextBefore = page.Events[limit-1].ID
	}
	if err := gaps.Scan(&page.Gaps).Error; err != nil {
		return err
	}
	return c.JSON(page)
}
