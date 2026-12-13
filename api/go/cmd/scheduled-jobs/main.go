package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
	"github.com/Janqu/qdt-rmm-go/internal/jobs"
	"github.com/redis/go-redis/v9"
)

func envTruthy(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func run() error {
	job := flag.String("job", "", "one-shot job: resolve-pending-actions | auto-approve-win-updates | send-due-reports | inventory-due-digest | unsnooze-alerts | prune-agent-history | prune-resolved-alerts | prune-snmp-readings | prune-presence-events | prune-backup-retention | sync-posix-tasks | agent-availability | sync-windows-tasks | run-scheduled-tasks | run-backup-profiles | install-scheduled-win-updates | agent-auto-update | agent-rollout | resolve-alerts | cache-db-fields | refresh-client-site-checks | core-maintenance | remove-orphaned-tasks | sync-policy-cache | sync-rustdesk | firewall-config-capture")
	latest := flag.String("latest-agent-version", os.Getenv("LATEST_AGENT_VER"), "configured latest agent version")
	dryRun := flag.Bool("dry-run", false, "report eligible work without changing state or publishing")
	at := flag.String("now", "", "explicit RFC3339 job clock; defaults to current UTC time")
	days := flag.Int("older-than-days", -1, "required retention in days for prune-agent-history or prune-resolved-alerts")
	scanPause := flag.Duration("scan-pause", time.Second, "pause between auto-approve scan chunks of 40")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	now := time.Now().UTC()
	if *at != "" {
		var err error
		now, err = time.Parse(time.RFC3339Nano, *at)
		if err != nil {
			return errors.New("--now must be RFC3339")
		}
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	if err := httpapi.LoadSecretKeyring(os.Getenv); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch *job {
	case "send-due-reports", "inventory-due-digest", "unsnooze-alerts", "prune-agent-history", "prune-resolved-alerts", "prune-snmp-readings", "prune-presence-events", "prune-backup-retention", "sync-posix-tasks", "agent-availability", "sync-windows-tasks", "run-scheduled-tasks", "run-backup-profiles", "install-scheduled-win-updates", "agent-auto-update", "agent-rollout", "resolve-alerts", "cache-db-fields", "refresh-client-site-checks", "core-maintenance", "remove-orphaned-tasks", "sync-policy-cache", "sync-rustdesk", "firewall-config-capture":
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		db, err := database.Open(ctx, dsn)
		if err != nil {
			return errors.New("connect to PostgreSQL")
		}
		pool, err := db.DB()
		if err != nil {
			return errors.New("get PostgreSQL pool")
		}
		defer pool.Close()
		worker := &httpapi.Server{DB: db, Logger: slog.Default()}
		var report any
		if *job == "unsnooze-alerts" || *job == "prune-agent-history" || *job == "prune-resolved-alerts" || *job == "prune-snmp-readings" || *job == "prune-presence-events" {
			report, err = jobs.Housekeeping(ctx, db, *job, now, *days, *dryRun)
		} else if *job == "prune-backup-retention" {
			report, err = worker.PruneBackupRetention(ctx, now, *dryRun)
		} else if *job == "install-scheduled-win-updates" || (*job == "agent-auto-update" || *job == "agent-rollout") {
			if *scanPause < 0 {
				return errors.New("--scan-pause must not be negative")
			}
			var bus httpapi.JobPublisher
			if address := strings.TrimSpace(os.Getenv("NATS_URL")); address != "" && !*dryRun {
				bus = natsClient(address)
			}
			if *job == "agent-rollout" {
				report, err = worker.RunAgentRollout(ctx, bus, now, *dryRun)
			} else if *job == "agent-auto-update" {
				report, err = worker.AutoUpdateAgents(ctx, bus, now, *latest, os.Getenv("AGENT_ARTIFACT_BASE_URL"), *dryRun, envTruthy("TRMM_DISABLE_AGENT_AUTO_UPDATE_TASK"), *scanPause)
			} else {
				report, err = worker.InstallScheduledWinUpdates(ctx, bus, now, *dryRun, envTruthy("TRMM_DISABLE_WINUPDATES_INSTALL_TASK"), *scanPause)
			}
		} else if *job == "cache-db-fields" {
			if address := os.Getenv("DJANGO_CACHE_REDIS_URL"); address != "" {
				options, parseErr := redis.ParseURL(address)
				if parseErr != nil {
					return errors.New("invalid DJANGO_CACHE_REDIS_URL")
				}
				worker.Cache = redis.NewClient(options)
				defer worker.Cache.Close()
			}
			report, err = worker.CacheDBFields(ctx, now, *dryRun)
		} else if *job == "refresh-client-site-checks" {
			report, err = worker.RefreshClientSiteChecks(ctx, now, *dryRun)
		} else if *job == "sync-policy-cache" {
			if *dryRun {
				var pending bool
				err = db.Raw("SELECT EXISTS(SELECT 1 FROM go_policy_sync WHERE generation>completed_generation)").Scan(&pending).Error
				report = map[string]any{"pending": pending, "dry_run": true}
			} else {
				if cacheURL := os.Getenv("DJANGO_CACHE_REDIS_URL"); cacheURL != "" {
					options, parseErr := redis.ParseURL(cacheURL)
					if parseErr != nil {
						return errors.New("invalid DJANGO_CACHE_REDIS_URL")
					}
					worker.Cache = redis.NewClient(options)
					defer worker.Cache.Close()
				}
				var processed bool
				processed, err = worker.ProcessPolicySync(ctx)
				report = map[string]any{"processed": processed}
			}
		} else if *job == "sync-rustdesk" {
			if address := strings.TrimSpace(os.Getenv("NATS_URL")); address != "" && !*dryRun {
				worker.NATS = natsClient(address)
			}
			report, err = worker.SyncRustDesk(ctx, now, *dryRun)
		} else if *job == "firewall-config-capture" {
			if address := strings.TrimSpace(os.Getenv("NATS_URL")); address != "" && !*dryRun {
				worker.NATS = natsClient(address)
			}
			// Configs are sealed with the attachment keyring; without it the job refuses.
			if worker.CredentialKeys, err = attachcrypt.FromEnv(os.Getenv); err != nil {
				return errors.New("QDT_ATTACHMENT_KEY: " + err.Error())
			}
			report, err = worker.FirewallConfigBackup(ctx, now, *dryRun)
		} else if *job == "core-maintenance" {
			report, err = worker.CoreMaintenance(ctx, now, *dryRun)
		} else if *job == "agent-availability" || *job == "resolve-alerts" {
			for key, target := range map[string]*bool{
				"QDT_EMAIL_DELIVERIES_ENABLED":  &worker.EmailDeliveriesEnabled,
				"QDT_MATRIX_DELIVERIES_ENABLED": &worker.MatrixDeliveriesEnabled,
			} {
				if value := os.Getenv(key); value != "" {
					enabled, parseErr := strconv.ParseBool(value)
					if parseErr != nil {
						return fmt.Errorf("invalid %s", key)
					}
					*target = enabled
				}
			}
			if *job == "resolve-alerts" {
				report, err = worker.ResolveAvailabilityAlerts(ctx, now, *dryRun)
			} else {
				report, err = worker.ProcessAgentAvailability(ctx, now, *dryRun)
			}
		} else if *job == "sync-windows-tasks" || *job == "run-scheduled-tasks" || *job == "run-backup-profiles" || *job == "remove-orphaned-tasks" {
			if address := strings.TrimSpace(os.Getenv("NATS_URL")); address != "" && (!*dryRun || *job == "remove-orphaned-tasks") {
				worker.NATS = natsClient(address)
			}
			if *job == "run-scheduled-tasks" {
				report, err = worker.RunScheduledTasks(ctx, now, *dryRun)
			} else if *job == "run-backup-profiles" {
				worker.AgentAPIURL = os.Getenv("AGENT_API_URL")
				report, err = worker.RunScheduledBackups(ctx, now, *dryRun)
			} else if *job == "remove-orphaned-tasks" {
				report, err = worker.RemoveOrphanedWinTasks(ctx, now, *dryRun)
			} else {
				report, err = worker.SyncWindowsTasks(ctx, now, *dryRun)
			}
		} else if *job == "sync-posix-tasks" {
			report, err = worker.SyncPOSIXTasks(ctx, *dryRun)
		} else if *job == "inventory-due-digest" {
			// The morning digest also carries the sensor digest recipients.
			inventory, inventoryErr := worker.SendInventoryDigest(ctx, now, *dryRun)
			sensorDigest, sensorErr := worker.SendSensorDigest(ctx, now, *dryRun)
			report, err = map[string]any{"inventory": inventory, "sensors": sensorDigest}, errors.Join(inventoryErr, sensorErr)
		} else {
			report, err = worker.SendDueReports(ctx, now, *dryRun)
		}
		if err != nil {
			if *job == "install-scheduled-win-updates" || *job == "agent-auto-update" {
				// Partial counts (published/uncertain) are the explicit run log.
				_ = json.NewEncoder(os.Stdout).Encode(report)
				slog.Error("scheduled job failed", "job", *job, "reason", err.Error())
			}
			return errors.New("scheduled job failed")
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	case "resolve-pending-actions":
		if *latest == "" {
			return errors.New("--latest-agent-version or LATEST_AGENT_VER is required")
		}
		ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
		defer cancel()
		db, err := database.Open(ctx, dsn)
		if err != nil {
			return errors.New("connect to PostgreSQL")
		}
		pool, err := db.DB()
		if err != nil {
			return errors.New("get PostgreSQL pool")
		}
		defer pool.Close()
		report, err := jobs.ResolvePendingActions(ctx, db, jobs.PendingOptions{LatestVersion: *latest, Now: now, DryRun: *dryRun})
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)

	case "auto-approve-win-updates":
		if *scanPause < 0 {
			return errors.New("--scan-pause must not be negative")
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute+30*time.Second)
		defer cancel()
		db, err := database.Open(ctx, dsn)
		if err != nil {
			return errors.New("connect to PostgreSQL")
		}
		pool, err := db.DB()
		if err != nil {
			return errors.New("get PostgreSQL pool")
		}
		defer pool.Close()
		var bus *agentbus.Client
		if url := strings.TrimSpace(os.Getenv("NATS_URL")); url != "" && !*dryRun && !envTruthy("TRMM_DISABLE_APPROVE_UPDATES_TASK") {
			bus = natsClient(url)
		}
		if pauseEnv := strings.TrimSpace(os.Getenv("TRMM_WINUPDATE_APPROVE_SCAN_PAUSE_MS")); pauseEnv != "" {
			ms, err := strconv.Atoi(pauseEnv)
			if err != nil || ms < 0 {
				return errors.New("TRMM_WINUPDATE_APPROVE_SCAN_PAUSE_MS must be a non-negative integer")
			}
			*scanPause = time.Duration(ms) * time.Millisecond
		}
		report, err := jobs.AutoApproveUpdates(ctx, db, bus, jobs.AutoApproveOptions{
			Now:       now,
			DryRun:    *dryRun,
			Disabled:  envTruthy("TRMM_DISABLE_APPROVE_UPDATES_TASK"),
			ScanPause: *scanPause,
			Prune:     httpapi.PruneSupersededUpdates,
			Approve:   httpapi.ApproveAgentUpdatesBackground,
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)

	default:
		return errors.New("--job resolve-pending-actions|auto-approve-win-updates|send-due-reports|inventory-due-digest|unsnooze-alerts|prune-agent-history|prune-resolved-alerts|prune-snmp-readings|prune-presence-events|prune-backup-retention|sync-posix-tasks|agent-availability|sync-windows-tasks|run-scheduled-tasks|run-backup-profiles|install-scheduled-win-updates|agent-auto-update|resolve-alerts|cache-db-fields|refresh-client-site-checks|core-maintenance|remove-orphaned-tasks|sync-policy-cache|sync-rustdesk|firewall-config-capture is required")
	}
}

func natsClient(address string) *agentbus.Client {
	return &agentbus.Client{URL: address, User: os.Getenv("NATS_USER"), Password: os.Getenv("NATS_PASSWORD"), TLSCAFile: os.Getenv("NATS_TLS_CA_FILE"), TLSCertFile: os.Getenv("NATS_TLS_CERT_FILE"), TLSKeyFile: os.Getenv("NATS_TLS_KEY_FILE")}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
