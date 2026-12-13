package httpapi

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// NewDashboardLive serves the dashboard stream without starting other API workers.
func NewDashboardLive(db *gorm.DB, logger *slog.Logger, origins []string) *fiber.App {
	s := &Server{DB: db, Logger: logger, Auth: accounts.Authenticator{DB: db}, Login: LoginConfig{SecretKey: SessionSecretKey(os.Getenv)}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(securityHeaders)
	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok") })
	app.Use(func(c fiber.Ctx) error {
		if c.Path() != "/ws/dashinfo/" {
			return fiber.ErrNotFound
		}
		return c.Next()
	})
	s.useDashboardSession(app)
	s.registerDashboard(app, origins)
	return app
}

type dashboardAgentPresence struct {
	AgentID  string     `json:"agent_id"`
	Status   string     `json:"status"`
	LastSeen *time.Time `json:"last_seen"`
}

func (s *Server) dashboardPresence(ctx context.Context, p *accounts.Principal) ([]dashboardAgentPresence, error) {
	presence := make([]dashboardAgentPresence, 0)
	if !p.Can("can_list_agents") {
		return presence, nil
	}
	query := agentScopeFor(s.DB.WithContext(ctx).Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id=a.site_id"), p)
	var rows []agentListRow
	if err := query.Select("a.agent_id,a.last_seen,a.offline_time,a.overdue_time").Order("a.id").Find(&rows).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	for _, row := range rows {
		presence = append(presence, dashboardAgentPresence{AgentID: row.AgentID, Status: agentStatus(&row, now), LastSeen: row.LastSeen})
	}
	return presence, nil
}
