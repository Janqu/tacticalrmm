package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := database.Open(ctx, os.Getenv("DATABASE_URL"))
	cancel()
	if err != nil {
		logger.Error("dashboard database connection failed")
		os.Exit(1)
	}
	pool, err := db.DB()
	if err != nil {
		logger.Error("dashboard database pool unavailable")
		os.Exit(1)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(10)
	app := httpapi.NewDashboardLive(db, logger, strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ","))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			logger.Warn("dashboard shutdown timed out")
		}
	}()
	if err := app.Listen("127.0.0.1:18089"); err != nil {
		logger.Error("dashboard listener failed")
		os.Exit(1)
	}
}
