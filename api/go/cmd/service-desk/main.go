package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("Service desk stopped; check database and listener configuration")
		os.Exit(1)
	}
}
func run(logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := database.Open(ctx, os.Getenv("DATABASE_URL"))
	cancel()
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(10)
	origins := []string{}
	for _, v := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			origins = append(origins, v)
		}
	}
	config, err := httpapi.LoadServiceDeskConfig()
	if err != nil {
		return err
	}
	scanner, err := avscan.FromEnv()
	if err != nil {
		return err
	}
	app := httpapi.NewServiceDesk(db, logger, origins, config)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	attachments := &httpapi.Server{DB: db, Logger: logger, Scanner: scanner}
	go func() { _ = attachments.RunAttachmentScanner(ctx) }()
	if config.Graph != nil || config.Settings != nil {
		worker := &httpapi.Server{DB: db, Logger: logger, ServiceDesk: config}
		go func() { _ = worker.RunServiceDeskMail(ctx) }()
	}
	go func() { <-ctx.Done(); _ = app.ShutdownWithTimeout(10 * time.Second) }()
	return app.Listen("127.0.0.1:18085")
}
