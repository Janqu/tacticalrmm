package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/agentbus"
	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/amidaware/tacticalrmm/api/go/internal/httpapi"
)

func run() error {
	dry := flag.Bool("dry-run", false, "inspect without changing state or contacting agents")
	matrix := flag.Bool("matrix", false, "queue alerts to existing assigned Matrix channels")
	verify := flag.Bool("verify", false, "schedule full read verification on eligible agents")
	interval := flag.Duration("verify-interval", 7*24*time.Hour, "full verification interval per profile and copy")
	maxRun := flag.Duration("max-run", 24*time.Hour, "maximum expected backup runtime")
	batch := flag.Int("verification-batch", 1, "maximum verification claims per invocation")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	db, err := database.Open(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("database connection failed")
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	s := &httpapi.Server{DB: db, MatrixDeliveriesEnabled: *matrix, AgentAPIURL: os.Getenv("AGENT_API_URL")}
	now := time.Now().UTC()
	monitor, err := s.MonitorBackups(ctx, now, *maxRun, *dry)
	if err != nil {
		return errors.New("backup monitoring failed")
	}
	result := map[string]any{"monitor": monitor}
	if *verify {
		if !*dry {
			if os.Getenv("NATS_URL") == "" || os.Getenv("NATS_USER") == "" || os.Getenv("NATS_PASSWORD") == "" {
				return errors.New("explicit NATS credentials required")
			}
			s.NATS = &agentbus.Client{URL: os.Getenv("NATS_URL"), User: os.Getenv("NATS_USER"), Password: os.Getenv("NATS_PASSWORD"), TLSCAFile: os.Getenv("NATS_TLS_CA_FILE"), TLSCertFile: os.Getenv("NATS_TLS_CERT_FILE"), TLSKeyFile: os.Getenv("NATS_TLS_KEY_FILE")}
		}
		stats, err := s.ScheduleBackupVerifications(ctx, now, *interval, *batch, *dry)
		if err != nil {
			return errors.New("backup verification scheduling failed")
		}
		result["verification"] = stats
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
