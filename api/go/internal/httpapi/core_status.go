package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// Monitoring status (core.views.status/status_v2), cache clearing and the
// web-terminal feature probe. Deployment settings that Django reads from
// local_settings.py come from the environment of the same name: MON_TOKEN,
// CERT_FILE, NATS_STANDARD_PORT, NATS_WEBSOCKET_PORT, MESH_PORT, HOSTED, DEMO,
// TRMM_DISABLE_WEB_TERMINAL.

func (s *Server) registerCoreStatus(app *fiber.App) {
	if !envTrue("DEMO") {
		app.All("/core/status/", s.monitoringStatusV1)
		app.All("/core/v2/status/", s.monitoringStatusV2)
	}
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/core/clearcache/", s.authenticate, require("can_do_server_maint"), s.clearCache)
	app.Post("/core/webtermperms/", s.authenticate, require("can_use_webterm"), s.webTermPerms)
}

// envTrue reads a Django boolean setting from the environment.
func envTrue(name string) bool {
	value, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv(name)))
	return value
}

func (s *Server) clearCache(c fiber.Ctx) error {
	if err := s.clearScriptPolicyCache(c.Context()); err != nil {
		return err
	}
	return c.JSON("Cache was cleared!")
}

func (s *Server) webTermPerms(c fiber.Ctx) error {
	row, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	if envTrue("HOSTED") || envTrue("TRMM_DISABLE_WEB_TERMINAL") || envTrue("DEMO") || row["enable_server_webterminal"] != true {
		return c.Status(412).JSON("This feature is disabled. It can be enabled in Global Settings.")
	}
	return c.JSON("ok")
}

func monitoringText(c fiber.Ctx, status int, text string) error {
	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Status(status).SendString(text)
}

func monitoringTokenMatches(given string) (bool, string) {
	token := os.Getenv("MON_TOKEN")
	if token == "" {
		return false, ""
	}
	return subtle.ConstantTimeCompare([]byte(given), []byte(token)) == 1, token
}

// monitoringStatusV1 is the deprecated core.decorators.monitoring_view endpoint.
func (s *Server) monitoringStatusV1(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return monitoringText(c, 400, "Invalid request type\n")
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(c.Body(), &data) != nil {
		var other any
		if json.Unmarshal(c.Body(), &other) != nil {
			return monitoringText(c, 400, "Invalid json\n")
		}
		return monitoringText(c, 400, "Invalid payload\n") // Django: AttributeError (500)
	}
	raw, ok := data["auth"]
	if !ok {
		return monitoringText(c, 400, "Invalid payload\n")
	}
	var given string
	_ = json.Unmarshal(raw, &given)
	matched, token := monitoringTokenMatches(given)
	if token == "" {
		return monitoringText(c, 401, "Missing token\n")
	}
	if !matched {
		return monitoringText(c, 401, "Not authenticated\n")
	}
	return s.monitoringStatus(c, false)
}

func (s *Server) monitoringStatusV2(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet {
		return monitoringText(c, 400, "Invalid request type\n")
	}
	given := c.Get("X-Mon-Token")
	if given == "" {
		return monitoringText(c, 401, "Missing X-Mon-Token header\n")
	}
	matched, token := monitoringTokenMatches(given)
	if token == "" {
		return monitoringText(c, 401, "Missing mon token\n")
	}
	if !matched {
		return monitoringText(c, 401, "Not authenticated\n")
	}
	return s.monitoringStatus(c, true)
}

type statusV1 struct {
	Version              string `json:"version"`
	LatestAgentVersion   string `json:"latest_agent_version"`
	AgentCount           int64  `json:"agent_count"`
	ClientCount          int64  `json:"client_count"`
	SiteCount            int64  `json:"site_count"`
	DiskUsagePercent     int    `json:"disk_usage_percent"`
	MemUsagePercent      int    `json:"mem_usage_percent"`
	DaysUntilCertExpires int    `json:"days_until_cert_expires"`
	CertExpired          bool   `json:"cert_expired"`
	RedisPing            bool   `json:"redis_ping"`
	ServicesRunning      any    `json:"services_running"`
}

type statusV2 struct {
	Version              string          `json:"version"`
	LatestAgentVersion   string          `json:"latest_agent_version"`
	AgentCount           int64           `json:"agent_count"`
	ClientCount          int64           `json:"client_count"`
	SiteCount            int64           `json:"site_count"`
	DiskUsagePercent     int             `json:"disk_usage_percent"`
	MemUsagePercent      int             `json:"mem_usage_percent"`
	DaysUntilCertExpires int             `json:"days_until_cert_expires"`
	CertExpired          bool            `json:"cert_expired"`
	RedisPing            bool            `json:"redis_ping"`
	CeleryQueueLen       int64           `json:"celery_queue_len"`
	CeleryQueueHealth    string          `json:"celery_queue_health"`
	NatsStdPing          bool            `json:"nats_std_ping"`
	NatsWsPing           bool            `json:"nats_ws_ping"`
	MeshPing             bool            `json:"mesh_ping"`
	ServicesRunning      json.RawMessage `json:"services_running"`
}

func (s *Server) monitoringStatus(c fiber.Ctx, v2 bool) error {
	db := s.DB.WithContext(c.Context())
	var counts [3]int64
	for i, table := range []string{"agents_agent", "clients_client", "clients_site"} {
		if err := db.Table(table).Count(&counts[i]).Error; err != nil {
			return err
		}
	}
	days, err := certDaysRemaining(os.Getenv("CERT_FILE"), time.Now())
	if err != nil {
		return err // Django fails the same way when the certificate is unreadable.
	}
	base := statusV1{
		Version: productVersion, LatestAgentVersion: s.LatestAgentVersion,
		AgentCount: counts[0], ClientCount: counts[1], SiteCount: counts[2],
		DiskUsagePercent: diskUsagePercent("/"), MemUsagePercent: memUsagePercent(),
		DaysUntilCertExpires: days, CertExpired: days < 0, RedisPing: s.redisPing(c.Context()),
	}
	if !v2 {
		if _, err := exec.LookPath("systemctl"); err != nil {
			base.ServicesRunning = "not available in docker"
		} else {
			base.ServicesRunning = orderedServices("django:rmm", "mesh:meshcentral", "daphne", "celery", "celerybeat", "redis:redis-server", "postgres:postgresql", "mongo:mongod", "nats", "nats-api", "nginx")
		}
		return monitoringJSON(c, base)
	}
	queueLen, health := s.celeryQueueLen(c.Context())
	return monitoringJSON(c, statusV2{
		Version: base.Version, LatestAgentVersion: base.LatestAgentVersion,
		AgentCount: base.AgentCount, ClientCount: base.ClientCount, SiteCount: base.SiteCount,
		DiskUsagePercent: base.DiskUsagePercent, MemUsagePercent: base.MemUsagePercent,
		DaysUntilCertExpires: base.DaysUntilCertExpires, CertExpired: base.CertExpired, RedisPing: base.RedisPing,
		CeleryQueueLen: queueLen, CeleryQueueHealth: health,
		NatsStdPing:     localPortOpen(envPort("NATS_STANDARD_PORT", 4222)),
		NatsWsPing:      localPortOpen(envPort("NATS_WEBSOCKET_PORT", 9235)),
		MeshPing:        localPortOpen(envPort("MESH_PORT", 4430)),
		ServicesRunning: orderedServices("mesh:meshcentral", "daphne", "celery", "celerybeat", "redis:redis-server", "nats", "nats-api"),
	})
}

// monitoringJSON matches JsonResponse(json_dumps_params={"indent": 2}).
func monitoringJSON(c fiber.Ctx, value any) error {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	c.Set("Content-Type", "application/json")
	return c.Send(body)
}

// orderedServices keeps Django's key order; "key:unit" names the systemd unit
// when it differs from the key. A missing systemctl reports false.
func orderedServices(specs ...string) json.RawMessage {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, spec := range specs {
		key, unit, found := strings.Cut(spec, ":")
		if !found {
			unit = key
		}
		if i > 0 {
			out.WriteByte(',')
		}
		running := exec.Command("systemctl", "is-active", "--quiet", unit+".service").Run() == nil
		out.WriteString(strconv.Quote(key) + ":" + strconv.FormatBool(running))
	}
	out.WriteByte('}')
	return out.Bytes()
}

func certDaysRemaining(path string, now time.Time) (int, error) {
	if path == "" {
		return 0, errors.New("CERT_FILE is not configured")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return 0, errors.New("certificate file contains no PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return 0, err
	}
	// timedelta.days floors toward negative infinity.
	return int(math.Floor(cert.NotAfter.Sub(now).Hours() / 24)), nil
}

// pyRound is Python's round(round(x, 1)) as psutil percent + the view's round().
func pyRound(percent float64) int {
	return int(math.RoundToEven(math.Round(percent*10) / 10))
}

func diskUsagePercent(path string) int {
	var fs syscall.Statfs_t
	if syscall.Statfs(path, &fs) != nil {
		return -1
	}
	used, avail := float64(fs.Blocks-fs.Bfree), float64(fs.Bavail)
	if used+avail == 0 {
		return 0
	}
	return pyRound(used / (used + avail) * 100)
}

// memUsagePercent mirrors psutil on Linux: (MemTotal-MemAvailable)/MemTotal.
// Other platforms (no /proc/meminfo) report -1.
func memUsagePercent() int {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return -1
	}
	defer file.Close()
	values := map[string]float64{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 {
			n, _ := strconv.ParseFloat(fields[1], 64)
			values[strings.TrimSuffix(fields[0], ":")] = n
		}
	}
	if values["MemTotal"] == 0 {
		return -1
	}
	return pyRound((values["MemTotal"] - values["MemAvailable"]) / values["MemTotal"] * 100)
}

func (s *Server) redisPing(ctx context.Context) bool {
	if s.Cache == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.Cache.Ping(ctx).Err() == nil
}

// celeryQueueLen reads the Celery broker list on database 0 of the cache server.
func (s *Server) celeryQueueLen(ctx context.Context) (int64, string) {
	if s.Cache == nil {
		return -1, "unhealthy"
	}
	options := *s.Cache.Options()
	options.DB = 0
	broker := redis.NewClient(&options)
	defer broker.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	n, err := broker.LLen(ctx, "celery").Result()
	if err != nil {
		return -1, "unhealthy"
	}
	return n, "healthy"
}

func envPort(name string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return fallback
}

func localPortOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
