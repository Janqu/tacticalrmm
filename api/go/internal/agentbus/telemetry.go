package agentbus

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"gorm.io/gorm"
)

var errInvalidTelemetry = errors.New("invalid agent telemetry")

// RunTelemetry consumes only agent check-ins; ordinary RPC requests are ignored.
// Broker ACLs must restrict agents to publishing on their own agent ID.
func (c *Client) RunTelemetry(ctx context.Context, db *gorm.DB, logger *slog.Logger) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil || db == nil || c.URL == "" {
		return ErrUnavailable
	}
	if logger == nil {
		logger = slog.Default()
	}
	closed := make(chan struct{})
	nc, err := nats.Connect(c.URL, nats.Name("qdt-rmm-telemetry"), nats.UserInfo(c.User, c.Password),
		nats.Timeout(3*time.Second), nats.MaxReconnects(-1), nats.ReconnectWait(2*time.Second),
		nats.ClosedHandler(func(_ *nats.Conn) { close(closed) }),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, _ error) { logger.Warn("agent telemetry broker error") }))
	if err != nil {
		return err
	}
	defer nc.Close()
	sub, err := nc.QueueSubscribe("*", "qdt-rmm-telemetry", func(msg *nats.Msg) {
		updates, err := telemetryUpdates(msg)
		if err != nil {
			logger.Warn("invalid agent telemetry rejected")
			return
		}
		if updates == nil {
			return
		}
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := storeTelemetry(callCtx, db, msg.Subject, updates); err != nil {
			logger.Error("agent telemetry update failed", "error", err)
		}
	})
	if err != nil {
		return err
	}
	defer sub.Unsubscribe()
	if err := sub.SetPendingLimits(256, 8<<20); err != nil {
		return err
	}
	if err := nc.FlushTimeout(3 * time.Second); err != nil {
		return err
	}
	if err := nc.LastError(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-closed:
		return ErrUnavailable
	}
}

func storeTelemetry(ctx context.Context, db *gorm.DB, agentID string, updates map[string]any) error {
	return db.WithContext(ctx).Table("agents_agent").Where(`agent_id = ? AND EXISTS (
 SELECT 1 FROM accounts_user u JOIN authtoken_token t ON t.user_id=u.id
 WHERE u.agent_id=agents_agent.id AND u.username=agents_agent.agent_id
 AND u.is_active AND NOT u.is_superuser AND NOT u.is_staff AND NOT u.is_installer_user
 AND length(t.key)>0)`, agentID).Updates(updates).Error
}

func telemetryUpdates(msg *nats.Msg) (map[string]any, error) {
	switch msg.Reply {
	case "agent-hello", "agent-agentinfo", "agent-disks", "agent-winsvc", "agent-wmi", "agent-publicip":
	default:
		return nil, nil
	}
	if !literalSubject(msg.Subject) || strings.Contains(msg.Subject, ".") || len(msg.Subject) > 200 {
		return nil, errInvalidTelemetry
	}
	value, err := decodeReply(msg.Data)
	if err != nil {
		return nil, errInvalidTelemetry
	}
	p, ok := value.(map[string]any)
	if !ok || p["agent_id"] != msg.Subject {
		return nil, errInvalidTelemetry
	}
	text := func(key string, required bool) (string, bool) {
		v, ok := p[key].(string)
		return v, ok && len(v) <= 255 && !strings.ContainsRune(v, 0) && (!required || v != "")
	}
	updates := map[string]any{}
	switch msg.Reply {
	case "agent-hello":
		v, ok := text("version", true)
		if !ok {
			return nil, errInvalidTelemetry
		}
		updates["version"], updates["last_seen"] = v, time.Now().UTC()
	case "agent-publicip":
		v, ok := text("public_ip", false)
		if !ok {
			return nil, errInvalidTelemetry
		}
		if v != "" {
			if _, err := netip.ParseAddr(v); err != nil {
				return nil, errInvalidTelemetry
			}
		}
		updates["public_ip"] = v
	case "agent-agentinfo":
		for _, key := range []string{"hostname", "operating_system", "plat", "logged_in_username", "goarch"} {
			v, ok := text(key, key == "hostname" || key == "plat")
			if !ok {
				return nil, errInvalidTelemetry
			}
			updates[key] = v
		}
		if p["plat"] != "windows" && p["plat"] != "linux" && p["plat"] != "darwin" {
			return nil, errInvalidTelemetry
		}
		ram, ok := telemetryNumber(p["total_ram"])
		if !ok || ram < 0 || ram > math.MaxInt32 {
			return nil, errInvalidTelemetry
		}
		boot, ok := telemetryNumber(p["boot_time"])
		if !ok || boot < 0 || boot > float64(time.Now().Add(24*time.Hour).Unix()) {
			return nil, errInvalidTelemetry
		}
		reboot, ok := p["needs_reboot"].(bool)
		if !ok {
			return nil, errInvalidTelemetry
		}
		updates["total_ram"], updates["boot_time"], updates["needs_reboot"] = int64(math.Round(ram)), boot, reboot
		if user := p["logged_in_username"]; user != "None" && user != "" {
			updates["last_logged_in_user"] = user
		}
		if meshUpdate, ok := telemetryMeshHealth(p["mesh"]); ok {
			updates["mesh_health"] = meshUpdate
		}
		if remoteControl, ok := telemetryRemoteControl(p["remote_control"]); ok {
			updates["remote_control"] = remoteControl
		}
	case "agent-disks", "agent-winsvc", "agent-wmi":
		key, column := "disks", "disks"
		if msg.Reply == "agent-winsvc" {
			key, column = "services", "services"
		}
		if msg.Reply == "agent-wmi" {
			key, column = "wmi", "wmi_detail"
		}
		v, exists := p[key]
		if !exists {
			return nil, errInvalidTelemetry
		}
		if key == "wmi" {
			if _, ok := v.(map[string]any); !ok {
				return nil, errInvalidTelemetry
			}
		} else {
			rows, ok := v.([]any)
			if !ok && v != nil {
				return nil, errInvalidTelemetry
			}
			if len(rows) > 4096 {
				return nil, errInvalidTelemetry
			}
			for _, row := range rows {
				item, ok := row.(map[string]any)
				if !ok {
					return nil, errInvalidTelemetry
				}
				if key == "disks" {
					for _, field := range []string{"device", "fstype", "total", "used", "free"} {
						if s, ok := item[field].(string); !ok || len(s) > 4096 {
							return nil, errInvalidTelemetry
						}
					}
					percent, ok := telemetryNumber(item["percent"])
					if !ok || percent < 0 || percent > 100 {
						return nil, errInvalidTelemetry
					}
				} else {
					if name, ok := item["name"].(string); !ok || name == "" || len(name) > 4096 {
						return nil, errInvalidTelemetry
					}
				}
			}
			if v == nil {
				v = []any{}
			}
		}
		encoded, err := json.Marshal(v)
		if err != nil {
			return nil, errInvalidTelemetry
		}
		updates[column] = string(encoded)
	}
	return updates, nil
}

func telemetryNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

// telemetryMeshHealth accepts an optional local Mesh snapshot on agent-agentinfo.
// Invalid/oversized payloads are ignored (do not fail the whole check-in).
func telemetryMeshHealth(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	mesh, ok := v.(map[string]any)
	if !ok || len(mesh) > 16 {
		return "", false
	}
	out := map[string]any{"reported_at": time.Now().UTC().Format(time.RFC3339)}
	for _, key := range []string{"exists", "stale", "service_ok"} {
		if b, ok := mesh[key].(bool); ok {
			out[key] = b
		}
	}
	if _, ok := out["exists"]; !ok {
		return "", false
	}
	for key, max := range map[string]int{
		"service": 64, "node_id": 255, "session": 32, "mesh_ver": 32,
		"sha256": 64, "expected_sha256": 64, "path": 1024,
	} {
		s, ok := mesh[key].(string)
		if !ok || s == "" || len(s) > max || strings.ContainsRune(s, 0) {
			continue
		}
		out[key] = s
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func telemetryRemoteControl(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	rc, ok := v.(map[string]any)
	if !ok || len(rc) > 12 {
		return "", false
	}
	out := map[string]any{"reported_at": time.Now().UTC().Format(time.RFC3339)}
	if available, ok := rc["available"].(bool); ok {
		out["available"] = available
	}
	for key, max := range map[string]int{
		"mode": 64, "transport": 32, "fallback": 64, "interactive_session": 32,
		// Which desktop a session would attach to, and why the better
		// backend is unavailable (a missing group input, for instance).
		"desktop_backend": 32, "desktop_issue": 256,
	} {
		s, ok := rc[key].(string)
		if !ok || s == "" || len(s) > max || strings.ContainsRune(s, 0) {
			continue
		}
		out[key] = s
	}
	if caps, ok := rc["capabilities"].([]any); ok && len(caps) <= 16 {
		values := make([]string, 0, len(caps))
		for _, cap := range caps {
			s, ok := cap.(string)
			if !ok || s == "" || len(s) > 64 || strings.ContainsRune(s, 0) {
				continue
			}
			values = append(values, s)
		}
		if len(values) > 0 {
			out["capabilities"] = values
		}
	}
	if _, ok := out["mode"]; !ok {
		return "", false
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}
