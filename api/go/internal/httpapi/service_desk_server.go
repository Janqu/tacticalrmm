package httpapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"gorm.io/gorm"
)

// NewServiceDesk exposes only the service-desk API, without agent routes or workers.
func NewServiceDesk(db *gorm.DB, logger *slog.Logger, origins []string, configs ...ServiceDeskConfig) *fiber.App {
	s := &Server{DB: db, Logger: logger, Auth: accounts.Authenticator{DB: db}}
	if len(configs) > 0 {
		s.ServiceDesk = configs[0]
	}
	app := fiber.New(fiber.Config{AppName: "QDT Service Desk", StrictRouting: true, CaseSensitive: true, BodyLimit: 11 * 1024 * 1024, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, ErrorHandler: s.handleError})
	app.Use(recover.New())
	if len(origins) > 0 {
		app.Use(cors.New(cors.Config{AllowOrigins: origins, AllowCredentials: true, AllowHeaders: []string{"Authorization", "Content-Type", "X-API-KEY", "X-Portal-Request"}, AllowMethods: []string{"GET", "POST", "PUT", "OPTIONS"}, MaxAge: 600}))
	}
	app.Use(func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 25*time.Second)
		defer cancel()
		c.SetContext(ctx)
		return c.Next()
	})
	app.Get("/health/", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"status": "ok", "service": "service-desk"}) })
	s.registerServiceDesk(app)
	return app
}
