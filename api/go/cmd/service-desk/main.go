package main

import (
	"context"
	"flag"
	"fmt"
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
	if len(os.Args) > 1 && os.Args[1] == "move-attachments-to-s3" {
		os.Exit(moveAttachments(os.Args[2:]))
	}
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
	store, err := httpapi.LoadAttachmentStore(os.Getenv)
	if err != nil {
		logger.Error("ticket attachment storage misconfigured", "reason", err.Error())
		return err
	}
	app := httpapi.NewServiceDesk(db, logger, origins, config)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := httpapi.LoadSecretKeyring(os.Getenv); err != nil {
		return err
	}
	attachments := &httpapi.Server{DB: db, Logger: logger, Scanner: scanner, Attachments: store}
	go func() { _ = attachments.RunAttachmentScanner(ctx) }()
	// Automatic AI analysis of new tickets; idle unless switched on in the KI-Assistent settings.
	go func() { _ = (&httpapi.Server{DB: db, Logger: logger}).RunTicketAIAuto(ctx) }()
	if config.Graph != nil || config.Settings != nil {
		worker := &httpapi.Server{DB: db, Logger: logger, ServiceDesk: config}
		go func() { _ = worker.RunServiceDeskMail(ctx) }()
	}
	go func() { <-ctx.Done(); _ = app.ShutdownWithTimeout(10 * time.Second) }()
	return app.Listen("127.0.0.1:18085")
}

// moveAttachments copies ticket attachments from PostgreSQL to encrypted S3 objects.
// Resumable: every row is committed on its own; rerun after an interruption.
func moveAttachments(args []string) int {
	flags := flag.NewFlagSet("move-attachments-to-s3", flag.ContinueOnError)
	dryRun := flags.Bool("dry-run", false, "only count what would be moved")
	limit := flags.Int("limit", 0, "move at most this many attachments (0 = all)")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *limit < 0 {
		return 2
	}
	store, err := httpapi.LoadAttachmentStore(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := database.Open(ctx, os.Getenv("DATABASE_URL"))
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "database connection failed; check DATABASE_URL")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := (&httpapi.Server{DB: db, Attachments: store}).MoveAttachmentsToS3(ctx, *dryRun, *limit, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "move stopped:", err)
		return 1
	}
	return 0
}
