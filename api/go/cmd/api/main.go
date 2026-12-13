package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/Janqu/qdt-rmm-go/internal/httpapi"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		// Connection errors can include a DSN, so do not print the raw error.
		logger.Error("API stopped", "reason", safeReason(err))
		os.Exit(1)
	}
}

var errConfiguration = errors.New("invalid configuration: verify database, login, Redis, NATS and script settings")

func safeReason(err error) string {
	if errors.Is(err, errConfiguration) {
		return errConfiguration.Error()
	}
	return "startup or listener failure; verify database connectivity and listen address"
}

func run(logger *slog.Logger) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errConfiguration
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := database.Open(ctx, dsn)
	cancel()
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	var origins []string
	for _, origin := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			origins = append(origins, origin)
		}
	}
	secretKey := os.Getenv("API_SECRET_KEY")
	if secretKey == "" {
		secretKey = os.Getenv("DJANGO_SECRET_KEY") // Existing installations retain their signing key.
	}
	login := httpapi.LoginConfig{SecretKey: secretKey, CookieDomain: os.Getenv("SESSION_COOKIE_DOMAIN"), ThrottlePrefix: os.Getenv("LOGIN_THROTTLE_PREFIX")}
	redisURL := os.Getenv("REDIS_URL")
	if (login.SecretKey == "") != (redisURL == "") {
		return errConfiguration
	}
	if redisURL != "" {
		options, err := redis.ParseURL(redisURL)
		if err != nil {
			return errConfiguration
		}
		options.ContextTimeoutEnabled = true
		login.Redis = redis.NewClient(options)
		defer login.Redis.Close()
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = login.Redis.Ping(pingCtx).Err()
		pingCancel()
		if err != nil {
			return err
		}
	}
	for name, value := range map[string]*int{
		"TRMM_CHECK_CREDS_MIN_THROTTLE": &login.CheckMinute, "TRMM_CHECK_CREDS_DAY_THROTTLE": &login.CheckDay,
		"TRMM_LOGIN_MIN_THROTTLE": &login.LoginMinute, "TRMM_LOGIN_DAY_THROTTLE": &login.LoginDay,
	} {
		if raw := os.Getenv(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 || n > 10000 {
				return errConfiguration
			}
			*value = n
		}
	}
	var cache *redis.Client
	if cacheURL := os.Getenv("DJANGO_CACHE_REDIS_URL"); cacheURL != "" {
		options, err := redis.ParseURL(cacheURL)
		if err != nil {
			return errConfiguration
		}
		options.ContextTimeoutEnabled = true
		cache = redis.NewClient(options)
		defer cache.Close()
	}
	var bus *agentbus.Client
	if address := os.Getenv("NATS_URL"); address != "" {
		endpoint, err := url.Parse(address)
		if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "nats" && endpoint.Scheme != "tls") || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path != "" {
			return errConfiguration
		}
		user, password := os.Getenv("NATS_USER"), os.Getenv("NATS_PASSWORD")
		if user == "" {
			user = "tacticalrmm"
		}
		if password == "" {
			// Legacy installs share the Django SECRET_KEY with NATS; keep them running.
			logger.Warn("NATS_PASSWORD is not set; falling back to the session signing key as NATS password. Set a separate NATS_PASSWORD (also in the NATS server config): a leak of one secret currently exposes both.")
			password = secretKey
		}
		if password == "" {
			return errConfiguration
		}
		bus = &agentbus.Client{URL: address, User: user, Password: password, TLSCAFile: os.Getenv("NATS_TLS_CA_FILE"), TLSCertFile: os.Getenv("NATS_TLS_CERT_FILE"), TLSKeyFile: os.Getenv("NATS_TLS_KEY_FILE")}
		if endpoint.Scheme == "tls" && !bus.VerifiedTLS() {
			return errConfiguration
		}
	}
	scriptConfig, err := scriptRuntimeConfig()
	if err != nil {
		return err
	}
	scriptConfig.Origins, scriptConfig.Login = origins, login
	scriptConfig.ServiceDesk, err = httpapi.LoadServiceDeskConfig()
	if err != nil {
		return errConfiguration
	}
	if scriptConfig.Scanner, err = avscan.FromEnv(); err != nil {
		return errConfiguration
	}
	if scriptConfig.Attachments, err = httpapi.LoadAttachmentStore(os.Getenv); err != nil {
		logger.Error("ticket attachment storage misconfigured", "reason", err.Error())
		return errConfiguration
	}
	// Device credentials share the attachment keyring (QDT_ATTACHMENT_KEY); S3 is not required.
	if scriptConfig.Attachments != nil {
		scriptConfig.CredentialKeys = scriptConfig.Attachments.Keys
	} else if scriptConfig.CredentialKeys, err = attachcrypt.FromEnv(os.Getenv); err != nil {
		logger.Error("attachment key misconfigured", "reason", err.Error())
		return errConfiguration
	}
	scriptConfig.RootUser, scriptConfig.Cache, scriptConfig.NATS = os.Getenv("ROOT_USER"), cache, bus
	scriptConfig.LatestAgentVersion = os.Getenv("LATEST_AGENT_VER")
	if scriptConfig.AgentTokenRotation, err = httpapi.AgentTokenRotationFromEnv(os.Getenv); err != nil {
		logger.Error("agent token rotation misconfigured", "reason", err.Error())
		return errConfiguration
	}
	scriptConfig.WindowsSetupFile = os.Getenv("WINDOWS_SETUP_FILE")
	scriptConfig.WindowsSetupSHA256 = os.Getenv("WINDOWS_SETUP_SHA256")
	scriptConfig.AgentAPIURL = os.Getenv("AGENT_API_URL")
	scriptConfig.AgentArtifactBaseURL = os.Getenv("AGENT_ARTIFACT_BASE_URL")
	scriptConfig.SNMPProbeDir = os.Getenv("SNMP_PROBE_ARTIFACT_DIR")
	scriptConfig.InventoryAttachmentKeyFile = os.Getenv("QDT_INVENTORY_ATTACHMENT_KEY_FILE")
	scriptConfig.BackupControlKeyFile = os.Getenv("QDT_BACKUP_CONTROL_KEY_FILE")
	scriptConfig.Android, err = httpapi.NewAndroidClient(os.Getenv("QDT_ANDROID_CREDENTIALS_FILE"))
	if err != nil {
		return errConfiguration
	}
	scriptConfig.AndroidSettings, err = httpapi.NewAndroidSettings(os.Getenv("QDT_MDM_SETTINGS_DIR"), scriptConfig.Android)
	if err != nil {
		return errConfiguration
	}
	scriptConfig.AgentCheckin, err = httpapi.LoadAgentCheckinConfig(os.Getenv)
	if err != nil {
		return errConfiguration
	}
	backupS3 := httpapi.BackupS3Config{
		Endpoint: os.Getenv("QDT_BACKUP_S3_ENDPOINT"), Region: os.Getenv("QDT_BACKUP_S3_REGION"),
		Bucket: os.Getenv("QDT_BACKUP_S3_BUCKET"), AccessKey: os.Getenv("QDT_BACKUP_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("QDT_BACKUP_S3_SECRET_KEY"), Prefix: os.Getenv("QDT_BACKUP_S3_PREFIX"),
	}
	if backupS3.Enabled() {
		if !backupS3.Valid() {
			return errConfiguration
		}
		scriptConfig.BackupS3 = &backupS3
	}
	if value := os.Getenv("QDT_AUTOMATION_FLOWS_ENABLED"); value != "" {
		scriptConfig.AutomationFlowsEnabled, err = strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
	}
	if value := os.Getenv("QDT_TASK_DISPATCH_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.TaskDispatchEnabled = enabled
		if enabled && bus == nil {
			return errConfiguration
		}
	}
	if value := os.Getenv("QDT_REMOTE_PROXY_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.RemoteProxyEnabled = enabled
		if enabled && !bus.SecureLink() {
			return errConfiguration
		}
	}
	// guacd is only needed for RDP; VNC is tunnelled natively through the Go agent.
	if address := os.Getenv("GUACD_ADDR"); scriptConfig.RemoteProxyEnabled && address != "" {
		scriptConfig.Guacd, err = httpapi.NewGuacdConnector(address)
		scriptConfig.RemoteTunnelBind = os.Getenv("REMOTE_TUNNEL_BIND")
		if err != nil || !httpapi.ValidRemoteTunnelBind(scriptConfig.RemoteTunnelBind) {
			return errConfiguration
		}
	}
	if value := os.Getenv("QDT_MATRIX_DELIVERIES_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.MatrixDeliveriesEnabled = enabled
	}
	if value := os.Getenv("QDT_EMAIL_DELIVERIES_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.EmailDeliveriesEnabled = enabled
	}
	if value := os.Getenv("QDT_SMS_DELIVERIES_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.SMSDeliveriesEnabled = enabled
	}
	if value := os.Getenv("QDT_ALERT_ACTIONS_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.AlertActionsEnabled = enabled
		if enabled && bus == nil {
			return errConfiguration
		}
	}
	if value := os.Getenv("QDT_AGENT_RECOVERIES_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.AgentRecoveriesEnabled = enabled
		if enabled && bus == nil {
			return errConfiguration
		}
	}
	externalProvisioner := false
	if raw := os.Getenv("NATS_EXTERNAL_PROVISIONER"); raw != "" {
		var err error
		externalProvisioner, err = strconv.ParseBool(raw)
		if err != nil {
			return errConfiguration
		}
	}
	if value := os.Getenv("QDT_AGENT_REMOVALS_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.AgentRemovalsEnabled = enabled
		if enabled && (bus == nil || (os.Getenv("NATS_AUTH_CONFIG") == "" && !externalProvisioner)) {
			return errConfiguration
		}
	}
	if scriptConfig.ServerScriptsDisabled, err = serverScriptsDisabled(); err != nil {
		return errConfiguration
	}
	if value := os.Getenv("QDT_PUSH_DELIVERIES_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return errConfiguration
		}
		scriptConfig.PushDeliveriesEnabled = enabled
		if enabled {
			sender, err := httpapi.NewPushSender(os.Getenv("QDT_FIREBASE_CREDENTIALS_FILE"))
			if err != nil || sender == nil {
				return errConfiguration
			}
			scriptConfig.PushSender = sender
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if path := os.Getenv("NATS_AUTH_CONFIG"); path != "" {
		if bus == nil {
			return errConfiguration
		}
		provisioner, err := agentbus.NewProvisioner(path, bus.User, bus.Password)
		if err != nil {
			return errConfiguration
		}
		switch provisioner.StrictPublish = os.Getenv("AGENT_BUS_STRICT_PUBLISH"); provisioner.StrictPublish {
		case "", "all":
		case "off":
			logger.Warn("AGENT_BUS_STRICT_PUBLISH=off: agents may publish on their own command subject")
		default:
			logger.Warn("AGENT_BUS_STRICT_PUBLISH unknown; using default (strict for agents checking in on <id>.checkin)")
			provisioner.StrictPublish = ""
		}
		if err := provisioner.Sync(ctx, db); err != nil {
			return err
		}
		go provisioner.Run(ctx, db, logger)
		scriptConfig.NATSAuth = provisioner
	}
	if os.Getenv("AGENT_TELEMETRY") == "true" {
		if bus == nil {
			return errConfiguration
		}
		go func() {
			for ctx.Err() == nil {
				if err := bus.RunTelemetry(ctx, db, logger); err != nil && ctx.Err() == nil {
					logger.Error("telemetry connection failed; retrying")
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
		}()
	}
	app := httpapi.New(db, logger, scriptConfig)
	if sealed, err := httpapi.SealLegacySecrets(ctx, db, logger); err != nil {
		logger.Error("database secrets were not sealed", "reason", err.Error())
	} else if sealed > 0 {
		logger.Info("sealed plaintext database secrets", "count", sealed)
	}
	workersEnabled, err := backgroundWorkersEnabled()
	if err != nil {
		return errConfiguration
	}
	apiWorker, err := apiWorkers(os.Getenv("QDT_API_WORKERS"))
	if err != nil {
		logger.Error("QDT_API_WORKERS is invalid", "reason", err.Error())
		return errConfiguration
	}
	if workersEnabled && apiWorker("remediation-outbox") {
		worker := &httpapi.Server{DB: db, Logger: logger, MatrixDeliveriesEnabled: scriptConfig.MatrixDeliveriesEnabled,
			PushDeliveriesEnabled: scriptConfig.PushDeliveriesEnabled, PushSender: scriptConfig.PushSender}
		go func() { _ = worker.RunRemediationOutboxMonitor(ctx) }()
	}
	if workersEnabled && apiWorker("service-desk-sla") {
		var slaReady bool
		if err := db.Raw("SELECT to_regclass('go_service_sla_policy') IS NOT NULL").Scan(&slaReady).Error; err != nil {
			return err
		}
		if slaReady {
			sla := &httpapi.Server{DB: db, Logger: logger, EmailDeliveriesEnabled: scriptConfig.EmailDeliveriesEnabled}
			go func() { _ = sla.RunServiceDeskSLA(ctx) }()
		}
	}
	if workersEnabled && apiWorker("attachment-scanner") {
		scanner := &httpapi.Server{DB: db, Logger: logger, Scanner: scriptConfig.Scanner, Attachments: scriptConfig.Attachments}
		go func() { _ = scanner.RunAttachmentScanner(ctx) }()
	}
	if workersEnabled && apiWorker("service-desk-mail") && (scriptConfig.ServiceDesk.Graph != nil || scriptConfig.ServiceDesk.Settings != nil) {
		worker := &httpapi.Server{DB: db, Logger: logger, ServiceDesk: scriptConfig.ServiceDesk}
		go func() { _ = worker.RunServiceDeskMail(ctx) }()
	}
	if workersEnabled && apiWorker("siem-import") && bus != nil {
		var ready bool
		if err := db.Raw("SELECT to_regclass('go_siem_cursor') IS NOT NULL AND to_regclass('go_siem_alert') IS NOT NULL").Scan(&ready).Error; err != nil {
			return err
		}
		if ready {
			worker := &httpapi.Server{DB: db, Logger: logger, NATS: bus}
			go worker.RunSIEMImport(ctx)
		}
	}
	if workersEnabled && apiWorker("automation-flows") && scriptConfig.AutomationFlowsEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, NATS: bus, AutomationFlowsEnabled: true, EmailDeliveriesEnabled: scriptConfig.EmailDeliveriesEnabled, MatrixDeliveriesEnabled: scriptConfig.MatrixDeliveriesEnabled}
		go worker.RunAutomationFlows(ctx)
	}
	if workersEnabled && apiWorker("sensor-events") {
		var ready bool
		if err := db.Raw("SELECT to_regclass('qdt_sensor_event') IS NOT NULL").Scan(&ready).Error; err != nil {
			return err
		}
		if ready {
			worker := &httpapi.Server{DB: db, Logger: logger, AutomationFlowsEnabled: scriptConfig.AutomationFlowsEnabled,
				EmailDeliveriesEnabled: scriptConfig.EmailDeliveriesEnabled, MatrixDeliveriesEnabled: scriptConfig.MatrixDeliveriesEnabled,
				SMSDeliveriesEnabled: scriptConfig.SMSDeliveriesEnabled, PushDeliveriesEnabled: scriptConfig.PushDeliveriesEnabled, PushSender: scriptConfig.PushSender}
			go func() {
				if err := worker.RunSensorEvents(ctx); err != nil && ctx.Err() == nil {
					logger.Error("Sensor event worker stopped")
				}
			}()
		}
	}
	if workersEnabled && apiWorker("task-dispatch") && scriptConfig.TaskDispatchEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, NATS: bus, TaskDispatchEnabled: true}
		go func() {
			if err := worker.RunTaskDispatch(ctx); err != nil && ctx.Err() == nil {
				logger.Error("Task dispatch worker stopped")
			}
		}()
	}
	if workersEnabled && apiWorker("matrix") && scriptConfig.MatrixDeliveriesEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, MatrixDeliveriesEnabled: true}
		go func() {
			if err := worker.RunMatrixDeliveries(ctx); err != nil && ctx.Err() == nil {
				logger.Error("Matrix delivery worker stopped")
			}
		}()
	}
	if workersEnabled && apiWorker("email") && scriptConfig.EmailDeliveriesEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, EmailDeliveriesEnabled: true}
		go func() {
			if err := worker.RunEmailDeliveries(ctx); err != nil && ctx.Err() == nil {
				logger.Error("SMTP delivery worker stopped")
			}
		}()
	}
	if workersEnabled && scriptConfig.AlertActionsEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, NATS: bus, AlertActionsEnabled: true,
			ServerScriptsDisabled: scriptConfig.ServerScriptsDisabled, NushellEnableConfig: scriptConfig.NushellEnableConfig,
			DenoDefaultPermissions: "--allow-all"}
		if scriptConfig.DenoDefaultPermissions != nil {
			worker.DenoDefaultPermissions = *scriptConfig.DenoDefaultPermissions
		}
		go func() {
			if err := worker.RunAlertActions(ctx); err != nil && ctx.Err() == nil {
				logger.Error("Alert action worker stopped")
			}
		}()
	}
	if workersEnabled && scriptConfig.AgentRecoveriesEnabled {
		if err := db.Exec("SELECT 1 FROM qdt_agent_recovery_queue LIMIT 0").Error; err != nil {
			return errors.New("agent recovery migration is missing")
		}
		worker := &httpapi.Server{DB: db, Logger: logger, NATS: bus, AgentRecoveriesEnabled: true}
		go func() {
			if err := worker.RunAgentRecoveries(ctx); err != nil && ctx.Err() == nil {
				logger.Error("Agent recovery worker stopped")
			}
		}()
	}
	if workersEnabled && scriptConfig.AgentRemovalsEnabled {
		if err := db.Exec("SELECT 1 FROM go_agent_removal LIMIT 0").Error; err != nil {
			return errors.New("agent removal migration is missing")
		}
		worker := &httpapi.Server{DB: db, Logger: logger, NATS: bus, NATSAuth: scriptConfig.NATSAuth, AgentRemovalsEnabled: true}
		go func() {
			for ctx.Err() == nil {
				attempt, cancel := context.WithTimeout(ctx, 3*time.Minute)
				processed, err := worker.ProcessAgentRemovals(attempt)
				cancel()
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					logger.Error("Agent removal incomplete; intent retained for retry or review")
				}
				if processed && err == nil {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		}()
	}
	if workersEnabled && scriptConfig.SMSDeliveriesEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, SMSDeliveriesEnabled: true}
		go func() {
			if err := worker.RunSMSDeliveries(ctx); err != nil && ctx.Err() == nil {
				logger.Error("SMS delivery worker stopped")
			}
		}()
	}
	if scriptConfig.PushDeliveriesEnabled || os.Getenv("QDT_APNS_KEY_FILE") != "" {
		worker := &httpapi.Server{DB: db, Logger: logger, Login: scriptConfig.Login, PushDeliveriesEnabled: scriptConfig.PushDeliveriesEnabled, PushSender: scriptConfig.PushSender}
		go worker.RunMCPFlowApprovalPushes(ctx)
	}
	if workersEnabled && scriptConfig.PushDeliveriesEnabled {
		worker := &httpapi.Server{DB: db, Logger: logger, PushDeliveriesEnabled: true, PushSender: scriptConfig.PushSender}
		go func() {
			if err := worker.RunPushDeliveries(ctx); err != nil && ctx.Err() == nil {
				logger.Error("Push delivery worker stopped")
			}
		}()
	}
	address := os.Getenv("LISTEN_ADDR")
	if address == "" {
		address = "127.0.0.1:8080"
	}
	logger.Info("starting API", "address", address)
	return app.Listen(address, fiber.ListenConfig{
		GracefulContext:       ctx,
		ShutdownTimeout:       15 * time.Second,
		DisableStartupMessage: true,
	})
}

// apiWorkerNames are the background workers QDT_API_WORKERS can select.
var apiWorkerNames = []string{"task-dispatch", "matrix", "email", "remediation-outbox", "service-desk-sla",
	"attachment-scanner", "service-desk-mail", "siem-import", "automation-flows", "sensor-events"}

// apiWorkers parses QDT_API_WORKERS, a comma-separated list of apiWorkerNames.
// Unset or empty starts every one of them (the behaviour before the variable
// existed); otherwise only the listed ones start. Either way each worker still
// needs QDT_BACKGROUND_WORKERS_ENABLED and its own config flag. Use it to keep
// workers that another service runs (rmm-service-desk: service-desk-mail,
// attachment-scanner) out of the API. Workers not named here are unaffected.
// Unknown names are a startup error so a typo cannot silently stop a worker.
func apiWorkers(raw string) (func(string) bool, error) {
	if strings.TrimSpace(raw) == "" {
		return func(string) bool { return true }, nil
	}
	selected := map[string]bool{}
	for _, name := range strings.Split(raw, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !slices.Contains(apiWorkerNames, name) {
			return nil, fmt.Errorf("unknown worker %q", name)
		}
		selected[name] = true
	}
	return func(name string) bool { return selected[name] }, nil
}

func backgroundWorkersEnabled() (bool, error) {
	if raw := os.Getenv("QDT_BACKGROUND_WORKERS_ENABLED"); raw != "" {
		return strconv.ParseBool(raw)
	}
	return true, nil
}

// Server scripts run on the RMM host itself: off unless the operator sets
// TRMM_DISABLE_SERVER_SCRIPTS=false. A true HOSTED or DEMO always disables them.
func serverScriptsDisabled() (bool, error) {
	disabled := true
	for _, name := range []string{"TRMM_DISABLE_SERVER_SCRIPTS", "HOSTED", "DEMO"} {
		raw := os.Getenv(name)
		if raw == "" {
			continue
		}
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return true, err
		}
		if name == "TRMM_DISABLE_SERVER_SCRIPTS" {
			disabled = value
		} else if value {
			disabled = true
		}
	}
	return disabled, nil
}

func scriptRuntimeConfig() (httpapi.Config, error) {
	var config httpapi.Config
	if raw, present := os.LookupEnv("NUSHELL_ENABLE_CONFIG"); present {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return config, errConfiguration
		}
		config.NushellEnableConfig = value
	}
	if value, present := os.LookupEnv("DENO_DEFAULT_PERMISSIONS"); present {
		config.DenoDefaultPermissions = &value
	}
	return config, nil
}
