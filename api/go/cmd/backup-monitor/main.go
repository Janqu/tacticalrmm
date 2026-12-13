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

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
)

func run() error {
	dry := flag.Bool("dry-run", false, "inspect without changing state or contacting agents")
	matrix := flag.Bool("matrix", false, "queue alerts to existing assigned Matrix channels")
	verify := flag.Bool("verify", false, "schedule full read verification on eligible agents")
	interval := flag.Duration("verify-interval", 7*24*time.Hour, "full verification interval per profile and copy")
	maxRun := flag.Duration("max-run", 24*time.Hour, "maximum expected backup runtime")
	batch := flag.Int("verification-batch", 1, "maximum verification claims per invocation")
	notify := flag.Bool("notify", false, "only send notifications about controller backups")
	diskPath := flag.String("disk-path", "/", "file system of this server to watch; empty disables the check")
	diskFree := flag.Int("disk-free-percent", 10, "report file systems with less free space")
	flag.Parse()
	if *diskFree < 0 || *diskFree > 99 {
		return errors.New("disk-free-percent must be 0 to 99")
	}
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
	if err := httpapi.LoadSecretKeyring(os.Getenv); err != nil {
		return err
	}
	s := &httpapi.Server{DB: db, MatrixDeliveriesEnabled: *matrix, AgentAPIURL: os.Getenv("AGENT_API_URL")}
	now := time.Now().UTC()
	if *notify {
		s.BackupControlKeyFile, s.InventoryAttachmentKeyFile = os.Getenv("QDT_BACKUP_CONTROL_KEY_FILE"), os.Getenv("QDT_INVENTORY_ATTACHMENT_KEY_FILE")
		// Without the key every site would look as if its credential had failed.
		if err = s.BackupControlKeyReady(); err != nil {
			return errors.New("backup control key not readable; set QDT_BACKUP_CONTROL_KEY_FILE")
		}
		stats, err := s.RunBackupNotify(ctx, now, httpapi.BackupNotifyOptions{DiskPath: *diskPath, DiskFreePercent: *diskFree, DryRun: *dry, Deadline: now.Add(3*time.Minute + 10*time.Second)})
		if err != nil {
			return errors.New("backup notification failed")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"notify": stats})
	}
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
