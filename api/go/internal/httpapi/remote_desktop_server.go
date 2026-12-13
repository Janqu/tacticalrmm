package httpapi

import (
	"log/slog"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"gorm.io/gorm"
)

// NewRemoteDesktop exposes only desktop preflight, ticket lifecycle and the
// desktop websocket. It starts no background workers or unrelated API routes.
func NewRemoteDesktop(db *gorm.DB, logger *slog.Logger, config Config) *fiber.App {
	s := &Server{DB: db, Logger: logger, Auth: accounts.Authenticator{DB: db}, Login: config.Login,
		RootUser: config.RootUser, NATS: config.NATS, tickets: newServerState()}
	app := fiber.New(fiber.Config{AppName: "QDT Remote Desktop", StrictRouting: true, CaseSensitive: true,
		BodyLimit: 128 << 10, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, ErrorHandler: s.handleError})
	app.Use(requestid.New(), recover.New(), securityHeaders)
	if len(config.Origins) > 0 {
		app.Use(cors.New(cors.Config{AllowOrigins: config.Origins, AllowCredentials: true,
			AllowHeaders: []string{"Origin", "Content-Type", "Accept", "Authorization", "X-API-KEY", dashboardCSRFHeader}, AllowMethods: []string{"GET", "POST", "DELETE", "OPTIONS"}}))
	}
	s.useDashboardSession(app)
	app.Get("/agents/:agent_id/remote-control/preflight/", s.authenticate, require("can_use_mesh"), s.remotePreflight)
	app.Post("/agents/:agent_id/remote-control/session/", s.tokenAuthentication, require("can_use_mesh"), s.startRemoteControlSession)
	app.Delete("/agents/:agent_id/remote-control/session/:session_id/", s.authenticate, require("can_use_mesh"), s.stopRemoteControlSession)
	s.registerAgentRemoteWS(app, config.Origins)
	s.registerRemoteDesktopBridge(app)
	return app
}
