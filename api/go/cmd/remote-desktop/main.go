package main

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("Remote desktop stopped; check database, NATS and listener configuration")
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
	address := os.Getenv("NATS_URL")
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "nats" && u.Scheme != "tls") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return errors.New("invalid NATS configuration")
	}
	user, password := os.Getenv("NATS_USER"), os.Getenv("NATS_PASSWORD")
	if user == "" {
		user = "tacticalrmm"
	}
	if password == "" {
		// Legacy installs share the Django SECRET_KEY with NATS; keep them running.
		logger.Warn("NATS_PASSWORD is not set; falling back to the session signing key as NATS password. Set a separate NATS_PASSWORD (also in the NATS server config): a leak of one secret currently exposes both.")
		password = os.Getenv("API_SECRET_KEY")
	}
	if password == "" {
		password = os.Getenv("DJANGO_SECRET_KEY")
	}
	if password == "" {
		return errors.New("missing NATS credentials")
	}
	bus := &agentbus.Client{URL: address, User: user, Password: password,
		TLSCAFile: os.Getenv("NATS_TLS_CA_FILE"), TLSCertFile: os.Getenv("NATS_TLS_CERT_FILE"), TLSKeyFile: os.Getenv("NATS_TLS_KEY_FILE")}
	if u.Scheme == "tls" && !bus.VerifiedTLS() {
		return errors.New("unverified NATS TLS")
	}
	origins := []string{}
	for _, origin := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			origins = append(origins, origin)
		}
	}
	if len(origins) == 0 {
		return errors.New("remote desktop requires allowed origins")
	}
	app := httpapi.NewRemoteDesktop(db, logger, httpapi.Config{Origins: origins, NATS: bus, RootUser: os.Getenv("ROOT_USER"),
		Login: httpapi.LoginConfig{SecretKey: httpapi.SessionSecretKey(os.Getenv)}})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); _ = app.ShutdownWithTimeout(10 * time.Second) }()
	return app.Listen("127.0.0.1:18088")
}
