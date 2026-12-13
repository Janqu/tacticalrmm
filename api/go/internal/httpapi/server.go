package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const productVersion = "0.1.0-dev"

type Server struct {
	AutomationFlowsEnabled     bool
	AndroidSettings            *AndroidSettings
	Android                    *AndroidClient
	InventoryAttachmentKeyFile string
	BackupControlKeyFile       string
	PushDeliveriesEnabled      bool
	PushSender                 *PushSender
	MatrixDeliveriesEnabled    bool
	EmailDeliveriesEnabled     bool
	SMSDeliveriesEnabled       bool
	AlertActionsEnabled        bool
	AgentRecoveriesEnabled     bool
	AgentRemovalsEnabled       bool
	ServerScriptsDisabled      bool
	TaskDispatchEnabled        bool
	RemoteProxyEnabled         bool
	Guacd                      *GuacdConnector
	RemoteTunnelBind           string
	AgentAPIURL                string
	AgentArtifactBaseURL       string
	SNMPProbeDir               string
	WindowsSetupFile           string
	WindowsSetupSHA256         string
	AgentCheckin               *AgentCheckinConfig
	BackupS3                   *BackupS3Config
	DB                         *gorm.DB
	Logger                     *slog.Logger
	Auth                       accounts.Authenticator
	TOTPIssuer                 string
	Login                      LoginConfig
	ServiceDesk                ServiceDeskConfig
	Scanner                    *avscan.Scanner      // nil: attachments stay unscanned
	Attachments                *AttachmentStore     // nil: ticket attachments stay in PostgreSQL
	CredentialKeys             *attachcrypt.Keyring // nil: device credential and firewall config endpoints answer 503
	AgentTokenRotation         time.Duration        // age after which agents are asked to rotate their token; 0: never by age
	passwordExchange           *servicePasswordExchange
	microsoftSetup             *serviceMicrosoftSetup
	RootUser                   string
	Cache                      *redis.Client // Django cache (db 10); agent check summaries
	NATS                       *agentbus.Client
	NATSAuth                   *agentbus.Provisioner // nil: NATS_AUTH_CONFIG unset
	LatestAgentVersion         string
	NushellEnableConfig        bool
	DenoDefaultPermissions     string
	tickets                    *serverState
}

type Config struct {
	AutomationFlowsEnabled     bool
	ServiceDesk                ServiceDeskConfig
	Scanner                    *avscan.Scanner
	Attachments                *AttachmentStore
	CredentialKeys             *attachcrypt.Keyring
	AgentTokenRotation         time.Duration
	AndroidSettings            *AndroidSettings
	Android                    *AndroidClient
	InventoryAttachmentKeyFile string
	BackupControlKeyFile       string
	PushDeliveriesEnabled      bool
	PushSender                 *PushSender
	MatrixDeliveriesEnabled    bool
	EmailDeliveriesEnabled     bool
	SMSDeliveriesEnabled       bool
	AlertActionsEnabled        bool
	AgentRecoveriesEnabled     bool
	AgentRemovalsEnabled       bool
	ServerScriptsDisabled      bool
	TaskDispatchEnabled        bool
	RemoteProxyEnabled         bool
	Guacd                      *GuacdConnector
	RemoteTunnelBind           string
	AgentAPIURL                string
	AgentArtifactBaseURL       string
	SNMPProbeDir               string
	WindowsSetupFile           string
	WindowsSetupSHA256         string
	AgentCheckin               *AgentCheckinConfig
	BackupS3                   *BackupS3Config
	Origins                    []string
	Login                      LoginConfig
	RootUser                   string
	Cache                      *redis.Client
	NATS                       *agentbus.Client
	NATSAuth                   *agentbus.Provisioner
	LatestAgentVersion         string
	NushellEnableConfig        bool
	DenoDefaultPermissions     *string
}

func New(db *gorm.DB, logger *slog.Logger, config Config) *fiber.App {
	s := &Server{DB: db, Logger: logger, Auth: accounts.Authenticator{DB: db}, Login: config.Login, RootUser: config.RootUser, Cache: config.Cache, NATS: config.NATS, NATSAuth: config.NATSAuth}
	if logger != nil {
		logger.Info("X-Forwarded-For is trusted only from these proxies (TRUSTED_PROXIES)", "prefixes", fmt.Sprint(trustedProxies()))
	}
	s.tickets = newServerState()
	s.ServiceDesk = config.ServiceDesk
	s.Scanner = config.Scanner
	s.Attachments = config.Attachments
	s.CredentialKeys = config.CredentialKeys
	UseSecretKeyring(config.CredentialKeys)
	s.AgentTokenRotation = config.AgentTokenRotation
	s.AutomationFlowsEnabled = config.AutomationFlowsEnabled
	s.WindowsSetupFile = config.WindowsSetupFile
	s.WindowsSetupSHA256 = config.WindowsSetupSHA256
	s.AgentAPIURL = config.AgentAPIURL
	s.Android = config.Android
	s.AndroidSettings = config.AndroidSettings
	s.InventoryAttachmentKeyFile = config.InventoryAttachmentKeyFile
	s.BackupControlKeyFile = config.BackupControlKeyFile
	s.PushDeliveriesEnabled = config.PushDeliveriesEnabled
	s.PushSender = config.PushSender
	s.MatrixDeliveriesEnabled = config.MatrixDeliveriesEnabled
	s.EmailDeliveriesEnabled = config.EmailDeliveriesEnabled
	s.SMSDeliveriesEnabled = config.SMSDeliveriesEnabled
	s.AlertActionsEnabled = config.AlertActionsEnabled
	s.AgentRecoveriesEnabled = config.AgentRecoveriesEnabled
	s.AgentRemovalsEnabled = config.AgentRemovalsEnabled
	s.ServerScriptsDisabled = config.ServerScriptsDisabled
	s.TaskDispatchEnabled = config.TaskDispatchEnabled
	s.RemoteProxyEnabled = config.RemoteProxyEnabled && config.NATS.SecureLink()
	s.Guacd = config.Guacd
	s.RemoteTunnelBind = config.RemoteTunnelBind
	s.AgentArtifactBaseURL = config.AgentArtifactBaseURL
	s.SNMPProbeDir = config.SNMPProbeDir
	s.AgentCheckin = config.AgentCheckin
	s.BackupS3 = config.BackupS3
	s.LatestAgentVersion = config.LatestAgentVersion
	s.NushellEnableConfig = config.NushellEnableConfig
	s.DenoDefaultPermissions = "--allow-all"
	if config.DenoDefaultPermissions != nil {
		s.DenoDefaultPermissions = *config.DenoDefaultPermissions
	}
	if s.LatestAgentVersion == "" {
		s.LatestAgentVersion = "2.11.0"
	}
	origins := config.Origins
	if len(origins) > 0 {
		if origin, err := url.Parse(origins[0]); err == nil {
			s.TOTPIssuer = origin.Host
		}
	}
	app := fiber.New(fiber.Config{
		AppName:                      "QDT RMM Go API",
		StrictRouting:                true,
		CaseSensitive:                true,
		BodyLimit:                    attachmentMaxBytes + 1<<20, // the 4 MiB guard below applies to everything else
		DisablePreParseMultipartForm: true,
		ReadTimeout:                  30 * time.Second,
		WriteTimeout:                 200 * time.Second,
		IdleTimeout:                  60 * time.Second,
		ErrorHandler:                 s.handleError,
	})
	app.Use(requestid.New(), recover.New(), compressJSON)
	app.Use(securityHeaders)
	app.Use(func(c fiber.Ctx) error {
		limit := 4 * 1024 * 1024
		if c.Method() == fiber.MethodPatch && c.Path() == "/api/v3/checkrunner/" {
			limit = 16 * 1024 * 1024 // Event-log check results can exceed the ordinary API limit.
		}
		if len(c.Body()) > limit && !largeUpload(c.Method(), c.Path()) {
			return fiber.ErrRequestEntityTooLarge
		}
		return c.Next()
	})
	if len(origins) > 0 {
		app.Use(cors.New(cors.Config{
			AllowOrigins:     origins,
			AllowCredentials: true,
			ExposeHeaders:    []string{"Content-Disposition"},
			AllowHeaders:     []string{"Authorization", "Content-Type", "X-API-KEY", "X-CSRFToken", "X-QDT-CSRF", "MCP-Protocol-Version", "X-File-Offset", "X-File-SHA256", "X-Portal-Request", "Idempotency-Key"},
			AllowMethods:     []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
			MaxAge:           600,
		}))
	}
	app.Use(func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), timeoutForRequest(c.Method(), c.Path()))
		defer cancel()
		c.SetContext(ctx)
		return c.Next()
	})
	app.Use(s.dashboardCookieMiddleware)
	app.Get("/", s.optionalAuth, func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok"})
	})
	app.Get("/core/version/", s.authenticate, func(c fiber.Ctx) error {
		return c.JSON(productVersion)
	})
	s.registerFrontendErrors(app, origins)
	app.Post("/logout/", s.setupAuthentication, s.logout)
	app.Post("/v2/checkcreds/", s.optionalAuth, s.loginThrottle, s.login)
	app.Post("/v2/login/", s.optionalAuth, s.loginThrottle, s.login)
	app.Post("/logoutall/", s.tokenAuthentication, s.logoutAll)
	s.registerDashboardSession(app)
	app.Get("/_allauth/browser/v1/config/", s.allauthConfig)
	s.registerDashboard(app, config.Origins)
	s.registerAgentCmdWS(app, config.Origins)
	s.registerAgentTerminalWS(app, config.Origins)
	s.registerAgentRemoteWS(app, config.Origins)
	s.registerAgentRemoteProxyWS(app, config.Origins)
	s.registerTrmmCLIWS(app)
	s.registerMDM(app)
	s.registerSNMPReads(app)
	s.registerSNMPHistory(app)
	s.registerSNMPPresetWrites(app)
	s.registerSNMPDiscover(app)
	s.registerSNMPWrites(app)
	s.registerSNMPProvision(app)
	s.registerSNMPScan(app)
	s.registerAgentInstaller(app)
	s.registerAgentEnrollment(app)
	s.registerSnmpProbeDevices(app)
	s.registerServiceDesk(app)
	s.registerInventoryReads(app)
	s.registerInventoryWrites(app)
	s.registerInventoryProfiles(app)
	s.registerInventoryTransfer(app)
	s.registerInventoryNameplate(app)
	s.RegisterInventorySourceReads(app)
	s.registerInventorySourceWrites(app)
	s.registerInventoryAttachments(app)
	s.registerInventoryNotes(app)
	s.registerInventoryCredentials(app)
	s.registerInventoryFloorplans(app)
	s.registerBackupRoutes(app)
	s.registerBackupControl(app)
	s.registerAlertChannelOptions(app)
	s.registerMatrixTestMessage(app)
	s.registerAlertChannelsMatrix(app)
	s.registerReportReads(app)
	s.registerReportWrites(app)
	s.registerReportArchive(app)
	s.registerReportDeliveries(app)
	s.registerEEReporting(app)
	s.registerServerMaintenance(app)
	readMethods := []string{fiber.MethodGet, fiber.MethodHead}
	for _, path := range []string{"/clients/", "/clients/:pk<regex(^[0-9]+$)>/"} {
		app.Add(readMethods, path, s.authenticate, requireRead("can_list_clients", "can_manage_clients"), s.readClients)
	}
	for _, path := range []string{"/clients/sites/", "/clients/sites/:pk<regex(^[0-9]+$)>/"} {
		app.Add(readMethods, path, s.authenticate, requireRead("can_list_sites", "can_manage_sites"), s.readSites)
	}
	app.Post("/accounts/users/", s.authenticate, require("can_manage_accounts"), s.addAccount)
	app.Add(readMethods, "/accounts/users/", s.authenticate, requireRead("can_list_accounts", "can_manage_accounts"), s.users)
	app.Put("/accounts/:pk<regex(^[0-9]+$)>/users/", s.authenticate, require("can_manage_accounts"), s.updateAccount)
	app.Delete("/accounts/:pk<regex(^[0-9]+$)>/users/", s.authenticate, require("can_manage_accounts"), s.deleteUser)
	app.Add(readMethods, "/accounts/:pk<regex(^[0-9]+$)>/users/", s.authenticate, requireRead("can_list_accounts", "can_manage_accounts"), s.user)
	app.Add(readMethods, "/accounts/users/:pk<regex(^[0-9]+$)>/sessions/", s.authenticate, requireRead("can_list_accounts", "can_manage_accounts"), s.sessions)
	app.Delete("/accounts/users/:pk<regex(^[0-9]+$)>/sessions/", s.authenticate, require("can_manage_accounts"), s.deleteSessions)
	app.Delete("/accounts/sessions/:digest/", s.authenticate, require("can_manage_accounts"), s.deleteSession)
	app.Add(readMethods, "/accounts/roles/", s.authenticate, requireRead("can_list_roles", "can_manage_roles"), s.roles)
	app.Post("/accounts/roles/", s.authenticate, require("can_manage_roles"), s.addRole)
	app.Add(readMethods, "/accounts/roles/:pk<regex(^[0-9]+$)>/", s.authenticate, requireRead("can_list_roles", "can_manage_roles"), s.role)
	app.Add([]string{fiber.MethodPut, fiber.MethodDelete}, "/accounts/roles/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_roles"), s.mutateRole)
	app.Add(readMethods, "/accounts/apikeys/", s.authenticate, requireRead("can_list_api_keys", "can_manage_api_keys"), s.apiKeys)
	app.Post("/accounts/apikeys/", s.authenticate, require("can_manage_api_keys"), s.addAPIKey)
	app.Put("/accounts/apikeys/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_api_keys"), s.updateAPIKey)
	app.Delete("/accounts/apikeys/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_api_keys"), s.deleteAPIKey)
	app.Patch("/accounts/users/ui/", s.authenticate, s.userUI)
	app.Put("/accounts/resetpw/", s.tokenAuthentication, s.loginThrottle, s.localAccount, s.resetPassword)
	app.Put("/accounts/reset2fa/", s.tokenAuthentication, s.loginThrottle, s.localAccount, s.resetTwoFactor)
	app.Post("/accounts/users/setup_totp/", s.setupAuthentication, s.setupTOTP)
	for _, path := range []string{"/accounts/users/reset/", "/accounts/users/reset_totp/"} {
		app.Add([]string{fiber.MethodPost, fiber.MethodPut}, path, s.tokenAuthentication, s.loginThrottle, s.userAction)
	}
	s.coreRoutes(app)
	s.registerCoreStatus(app)
	s.registerCoreSchedules(app)
	s.registerURLActionRun(app)
	s.registerSMSTest(app)
	s.registerServerScriptTest(app)
	s.registerAgentVersions(app)
	s.registerRustDesk(app)
	s.registerRustDeskOIDC(app, config.Origins)
	s.registerRemoteConsent(app)
	s.registerPushTokens(app)
	s.registerScriptHistory(app)
	s.registerAgentReads(app)
	s.registerTerminalDefaults(app)
	s.registerAgentCommands(app)
	s.registerRemoteProxy(app)
	s.registerAgentWOL(app)
	s.registerAgentBulk(app)
	s.registerAgentRecovery(app)
	s.registerAgentCallbacks(app)
	s.registerAgentTokenRotation(app)
	s.registerSNMPProbeDelivery(app)
	s.registerAgentChocoCallback(app)
	s.registerClientDeployments(app)
	s.registerCheckResults(app)
	s.registerTaskRunner(app)
	s.registerRawCommands(app)
	s.registerScriptExecution(app)
	s.registerAgentScreenshot(app)
	s.registerHistoryCallbacks(app)
	s.registerEventLogReads(app)
	s.registerRegistryReads(app)
	s.registerRegistryWrites(app)
	s.registerScheduledReboot(app)
	s.registerAgentProcesses(app)
	s.registerAgentFileBrowser(app)
	s.registerServiceReads(app)
	s.registerServiceWrites(app)
	s.registerAgentUSB(app)
	s.registerAgentSecurityPolicy(app)
	s.registerAgentUSBEvents(app)
	s.registerScriptReads(app)
	s.registerScriptSnippetRoutes(app)
	s.registerScriptWrites(app)
	s.registerAutomationReads(app)
	if config.AutomationFlowsEnabled {
		s.registerAutomationFlows(app)
	}
	s.registerPatchPolicyWrites(app)
	s.registerPatchPolicyReset(app)
	s.registerAlertReads(app)
	s.registerSIEMReads(app)
	s.registerSIEMExceptions(app)
	s.registerWazuh(app)
	s.registerFirewall(app)
	s.registerSensors(app)
	s.registerSensorRules(app)
	s.registerAlertWrites(app)
	s.registerAutomationPolicyWrites(app)
	s.registerAutomationPolicyTasks(app)
	s.registerAlertTemplateWrites(app)
	s.registerCheckReads(app)
	s.registerCheckWrites(app)
	s.registerTaskWrites(app)
	s.registerAgentCheckReads(app)
	s.registerAutoTaskReads(app)
	s.registerAgentTaskReads(app)
	s.registerAlertQueries(app)
	s.registerLogReads(app)
	s.registerSoftwareReads(app)
	s.registerSoftwareWrites(app)
	s.registerWinUpdates(app)
	s.registerAgentPatchInventory(app)
	s.registerAgentProxmox(app)
	s.registerPatchTransactions(app)
	s.registerWinUpdateCommands(app)
	s.registerWinUpdateCallbacks(app)
	s.registerPendingActions(app)
	s.registerCheckActions(app)
	s.registerTaskRun(app)
	s.registerScriptTestDownload(app)
	s.registerSoftwareUninstall(app)
	s.registerClientSiteWrites(app)
	s.registerSSO(app)
	s.registerAIChat(app)
	s.registerAISkills(app)
	s.registerAIOpenAI(app)
	s.registerMCP(app, config.Origins)
	s.registerMCPRemote(app)
	s.registerAgentWrites(app)
	s.registerCodeSignWrites(app)
	app.Use(func(c fiber.Ctx) error { return fiber.NewError(404, "Not found.") })
	return app
}

func (s *Server) authenticate(c fiber.Ctx) error        { return s.authenticateWith(c, false) }
func (s *Server) tokenAuthentication(c fiber.Ctx) error { return s.authenticateWith(c, true) }

func (s *Server) setupAuthentication(c fiber.Ctx) error {
	p, err := s.Auth.AuthenticateSetup(c.Context(), c.Get("Authorization"))
	if err != nil {
		return err
	}
	c.Locals("principal", p)
	return c.Next()
}

func (s *Server) optionalAuth(c fiber.Ctx) error {
	parts := strings.Fields(c.Get("Authorization"))
	if c.Get("X-API-KEY") == "" && (len(parts) == 0 || !strings.EqualFold(parts[0], "Token")) {
		return c.Next()
	}
	return s.authenticate(c)
}

func (s *Server) authenticateWith(c fiber.Ctx, tokenOnly bool) error {
	if credential, ok := c.RequestCtx().UserValue(mcpInternalCredentialKey{}).(string); ok && !tokenOnly {
		p, err := s.authenticateMCPCredential(c.Context(), credential)
		if err != nil {
			return err
		}
		c.Locals("principal", p)
		return c.Next()
	}
	p, err := s.Auth.Authenticate(c.Context(), c.Get("Authorization"), c.Get("X-API-KEY"), tokenOnly)
	if err != nil {
		return err
	}
	c.Locals("principal", p)
	return c.Next()
}

// Agent operations have different bounded reply times. Extend only exact routes,
// leaving every other request under the default deadline.
func timeoutForRequest(method, path string) time.Duration {
	if method == fiber.MethodPost && path == "/remote-control/ai/remote_open/" {
		return 190 * time.Second // agent start plus up to 120 s device consent
	}
	if method == fiber.MethodPost && strings.HasPrefix(path, "/remote-control/ai/") {
		return 60 * time.Second // remote_wait waits up to 25 s
	}
	if method == fiber.MethodPost && path == "/core/openai/generate/" {
		return 65 * time.Second
	}
	if method == fiber.MethodPost && strings.HasPrefix(path, "/qdt_backup/runs/") && strings.HasSuffix(path, "/inspect/") {
		return 70 * time.Second
	}

	if method == fiber.MethodPost && path == "/qdt_snmp/scan/" {
		return 50 * time.Second // up to three 5 s capability checks plus the 28 s scan
	}
	if method == fiber.MethodPost && path == "/qdt_snmp/discover/" {
		return 130 * time.Second
	}
	if method != fiber.MethodPost && method != fiber.MethodGet && method != fiber.MethodDelete {
		return 30 * time.Second
	}
	parts := strings.Split(path, "/")
	if len(parts) >= 6 && parts[0] == "" && parts[1] == "agents" && parts[3] == "proxmox" && parts[len(parts)-1] == "" {
		if method == fiber.MethodGet && (len(parts) == 6 && parts[4] == "status" || len(parts) == 7 && parts[4] == "guests") {
			return 70 * time.Second
		}
		if method == fiber.MethodPost && len(parts) == 8 && parts[4] == "guests" && parts[6] == "actions" {
			return 190 * time.Second // proxmoxActionWait plus margin, below WriteTimeout
		}
	}
	if (len(parts) < 5 || len(parts) > 7) || parts[0] != "" || parts[len(parts)-1] != "" {
		return 30 * time.Second
	}
	agent, err := url.PathUnescape(parts[2])
	if err != nil || utf8.RuneCountInString(agent) < 21 || strings.Contains(agent, "/") {
		return 30 * time.Second
	}
	if method == fiber.MethodPost && len(parts) == 5 && parts[1] == "services" {
		service, err := url.PathUnescape(parts[3])
		if err == nil && service != "" && !strings.Contains(service, "/") {
			return 75 * time.Second
		}
	}
	if method == fiber.MethodPost && parts[1] == "agents" && parts[3] == "patch-runs" {
		if len(parts) == 5 {
			return 190 * time.Second
		}
		if len(parts) == 7 && parts[5] == "reconcile" {
			return 130 * time.Second
		}
	}
	if method == fiber.MethodPost && len(parts) == 5 && (parts[1] == "agents" && (parts[3] == "cmd" || parts[3] == "runscript") || parts[1] == "scripts" && parts[3] == "test") {
		return 190 * time.Second
	}
	if len(parts) == 6 && parts[1] == "agents" && parts[3] == "registry" {
		if method == fiber.MethodPost {
			switch parts[4] {
			case "rename-key":
				return 70 * time.Second
			case "create-key", "create-value", "rename-value", "modify-value":
				return 40 * time.Second
			}
		}
		if method == fiber.MethodDelete && (parts[4] == "delete-key" || parts[4] == "delete-value") {
			return 40 * time.Second
		}
	}
	if parts[1] == "agents" && parts[3] == "firewall" {
		switch {
		case method == fiber.MethodGet && len(parts) == 6 && parts[4] == "status",
			method == fiber.MethodPost && len(parts) == 7 && parts[4] == "configs" && parts[5] == "capture":
			return 70 * time.Second
		case method == fiber.MethodPost && len(parts) == 6 && parts[4] == "actions":
			return 190 * time.Second // the 200 s server WriteTimeout caps any synchronous wait
		}
	}
	if method == fiber.MethodGet && parts[1] == "agents" {
		if len(parts) == 5 && (parts[3] == "patch-inventory" || parts[3] == "software-inventory") {
			return 130 * time.Second
		}
		if len(parts) == 5 && parts[3] == "registry" {
			return 40 * time.Second
		}
		if len(parts) == 7 && parts[3] == "eventlog" {
			logtype, logErr := url.PathUnescape(parts[4])
			days, daysErr := url.PathUnescape(parts[5])
			if logErr == nil && logtype != "" && !strings.Contains(logtype, "/") &&
				daysErr == nil && days != "" && strings.Trim(days, "0123456789") == "" {
				if logtype == "Security" {
					return 195 * time.Second
				}
				return 40 * time.Second
			}
		}
	}
	return 30 * time.Second
}

func principal(c fiber.Ctx) *accounts.Principal { return c.Locals("principal").(*accounts.Principal) }

// requireSuperuser admits only superuser accounts or superuser roles.
func requireSuperuser(c fiber.Ctx) error {
	if !principalSuperuser(principal(c)) {
		return fiber.NewError(403, superuserOnly)
	}
	return c.Next()
}

func require(permission string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !principal(c).Can(permission) {
			return fiber.NewError(403, "You do not have permission to perform this action.")
		}
		return c.Next()
	}
}

// Django's AccountsPerms and RolesPerms treat HEAD as a management request.
func requireRead(read, write string) fiber.Handler {
	return func(c fiber.Ctx) error {
		permission := read
		if c.Method() == fiber.MethodHead {
			permission = write
		}
		return require(permission)(c)
	}
}

func identifier(c fiber.Ctx) (int64, error) {
	raw := c.Params("pk")
	if raw == "" || strings.Trim(raw, "0123456789") != "" {
		return 0, fiber.NewError(404, "Not found.")
	}
	raw = strings.TrimLeft(raw, "0")
	if raw == "" {
		raw = "0"
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0, fiber.NewError(404, "Not found.")
	}
	return id, nil
}

func (s *Server) handleError(c fiber.Ctx, err error) error {
	var auth *accounts.AuthError
	var httpError *fiber.Error
	var coded *backupControlError
	var validation validationError
	var pgError *pgconn.PgError
	switch {
	case errors.As(err, &pgError) && pgError.Code == "23503" &&
		(pgError.ConstraintName == "qdt_mdm_device_site_id_fkey" || pgError.ConstraintName == "qdt_mdm_event_site_id_fkey"):
		return c.Status(409).JSON(fiber.Map{"detail": "Der Standort enthält mobile Geräte oder deren Änderungsprotokolle und kann nicht gelöscht werden."})
	case errors.As(err, &pgError) && pgError.Code == "23503" && pgError.ConstraintName == "qdt_mdm_android_connection_client_id_fkey":
		return c.Status(409).JSON(fiber.Map{"detail": "Der Kunde hat eine Android-Enterprise-Verbindung und kann nicht gelöscht werden."})
	case errors.As(err, &validation):
		return c.Status(400).JSON(validation)
	case errors.As(err, &auth):
		c.Set("WWW-Authenticate", "Token")
		return c.Status(401).JSON(fiber.Map{"detail": auth.Detail})
	case errors.Is(err, gorm.ErrRecordNotFound):
		return c.Status(404).JSON(fiber.Map{"detail": "Not found."})
	case errors.As(err, &coded):
		return c.Status(coded.http.Code).JSON(fiber.Map{"detail": coded.http.Message, "code": coded.Code})
	case errors.As(err, &httpError):
		return c.Status(httpError.Code).JSON(fiber.Map{"detail": httpError.Message})
	default:
		// Never log SQL errors verbatim: they can include keys or passwords.
		s.Logger.Error("request failed", "request_id", requestid.FromContext(c), "error_type", fmt.Sprintf("%T", err))
		return c.Status(500).JSON(fiber.Map{"detail": "Internal server error."})
	}
}

func lookupError(err error, model string) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "No "+model+" matches the given query.")
	}
	return err
}

// DRF preserves all six microsecond digits, unlike time.Time's RFC3339Nano JSON.
func datetime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	format := "2006-01-02T15:04:05Z07:00"
	if t.Nanosecond() != 0 {
		format = "2006-01-02T15:04:05.000000Z07:00"
	}
	value := t.UTC().Format(format)
	return &value
}

// securityHeaders sets defaults before the handler runs; handlers that need
// their own policy (sandboxed file downloads, OAuth pages) override them
// with c.Set.
func securityHeaders(c fiber.Ctx) error {
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
	c.Set(fiber.HeaderReferrerPolicy, "no-referrer")
	c.Set(fiber.HeaderXFrameOptions, "DENY")
	c.Set(fiber.HeaderContentSecurityPolicy, "frame-ancestors 'none'")
	return c.Next()
}
