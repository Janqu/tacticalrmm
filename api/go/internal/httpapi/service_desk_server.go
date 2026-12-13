package httpapi

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"gorm.io/gorm"
)

// NewServiceDesk exposes only the service-desk API, without agent routes or workers.
// The attachment scanner comes from QDT_CLAMD_ADDR and the S3 attachment store from
// QDT_ATTACHMENT_*; callers validate them with avscan.FromEnv and LoadAttachmentStore first.
func NewServiceDesk(db *gorm.DB, logger *slog.Logger, origins []string, configs ...ServiceDeskConfig) *fiber.App {
	s := &Server{DB: db, Logger: logger, Auth: accounts.Authenticator{DB: db}, Login: LoginConfig{SecretKey: SessionSecretKey(os.Getenv)}}
	s.Scanner, _ = avscan.FromEnv()
	s.Attachments, _ = LoadAttachmentStore(os.Getenv) // validated by the caller
	if len(configs) > 0 {
		s.ServiceDesk = configs[0]
	}
	app := fiber.New(fiber.Config{AppName: "QDT Service Desk", StrictRouting: true, CaseSensitive: true, BodyLimit: attachmentMaxBytes + 1<<20, ReadTimeout: 120 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, ErrorHandler: s.handleError})
	app.Use(recover.New(), securityHeaders)
	app.Use(func(c fiber.Ctx) error {
		// Only raw attachment uploads may use the large body limit (and the long read timeout).
		if len(c.Body()) > 11*1024*1024 && !portalAttachmentUpload(c.Method(), c.Path()) {
			return fiber.ErrRequestEntityTooLarge
		}
		return c.Next()
	})
	if len(origins) > 0 {
		app.Use(cors.New(cors.Config{AllowOrigins: origins, AllowCredentials: true, AllowHeaders: []string{"Authorization", "Content-Type", "X-API-KEY", dashboardCSRFHeader, "X-Portal-Request", "Idempotency-Key"}, AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, MaxAge: 600}))
	}
	app.Use(func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 25*time.Second)
		defer cancel()
		c.SetContext(ctx)
		return c.Next()
	})
	s.useDashboardSession(app)
	app.Get("/health/", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"status": "ok", "service": "service-desk"}) })
	s.registerServiceDesk(app)
	return app
}
