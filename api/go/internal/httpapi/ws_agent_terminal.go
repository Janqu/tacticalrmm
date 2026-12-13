package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Port of agents.consumers.TerminalStreamConsumer
// (/ws/agent/<agent_id>/terminal/<session_id>/). Anders als Django protokolliert es
// Beginn und Ende jeder Shell (ohne Ein- und Ausgaben) und startet nicht, solange für
// das Gerät eine Einwilligung vorgeschrieben ist.
func (s *Server) registerAgentTerminalWS(app *fiber.App, origins []string) {
	app.Post("/agents/:agent_id/terminal/session/", s.tokenAuthentication, require("can_use_terminal"), s.startTerminalSession)
	app.Get("/ws/agent/:agent_id/terminal/:session_id/", s.terminalWSAuthenticate(origins), func(c fiber.Ctx) error { return s.agentTerminalWS(c, origins) })
}

// validators.uuid
var terminalSessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type terminalSession struct {
	agentID, sessionID, plat, defaultShell string
	validate                               func(context.Context) error
	record                                 func(context.Context, string, map[string]any) error
}

func (s *Server) agentTerminalWS(c fiber.Ctx, origins []string) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	sessionID := c.Params("session_id")
	if !terminalSessionID.MatchString(sessionID) || !principal(c).Can("can_use_terminal") {
		return errForbidden() // Django closes before accepting: handshake 403.
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	var agent struct{ Hostname, Plat, DefaultShell, DefaultShellCustom string }
	db := s.DB.WithContext(c.Context())
	if err := db.Table("agents_agent").Select("hostname,plat,default_shell,default_shell_custom").Where("agent_id = ?", id).Take(&agent).Error; err != nil {
		return lookupError(err, "Agent")
	}
	var core terminalCore
	err = db.Table("core_coresettings").Select("id,terminal_mode,default_shell_windows,default_shell_windows_custom,default_shell_linux,default_shell_linux_custom,default_shell_darwin,default_shell_darwin_custom").Order("id").Take(&core).Error
	defaults := &core
	if errors.Is(err, gorm.ErrRecordNotFound) {
		defaults = nil
	} else if err != nil {
		return err
	}
	shell := effectiveTerminalShell(agent.Plat, agent.DefaultShell, agent.DefaultShellCustom, defaults)
	if agent.Plat != "windows" && agent.Plat != "linux" && agent.Plat != "darwin" {
		shell = "cmd" // _resolve_default_shell
	}
	validate := s.agentSessionValidator(c, id, "can_use_terminal")
	if ticket, ok := c.Locals(terminalTicketLocal).(remoteSessionTicket); ok {
		validate = func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_, err := s.terminalTicketPrincipal(ctx, ticket, time.Now())
			return err
		}
	} else {
		// access_token-Weg: agentSessionValidator teilt sich das Kommando-WS und prüft
		// keine Einwilligung; das Terminal sperrt eine nachträglich verlangte trotzdem.
		authorized := validate
		validate = func(ctx context.Context) error {
			if err := authorized(ctx); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			return s.requireNoRemoteConsent(ctx, id)
		}
	}
	t := terminalSession{agentID: id, sessionID: strings.Clone(sessionID), plat: agent.Plat, defaultShell: shell, validate: validate,
		record: s.terminalAuditor(principal(c).User.Username, agent.Hostname, id, strings.Clone(sessionID), strings.Clone(c.IP()))}
	return wsUpgrade(c, origins, func(w *wsConn) { s.terminalSession(w, t) })
}

// explicitTerminalShell is _resolve_explicit_shell.
func explicitTerminalShell(plat, shell string) (string, error) {
	lc := strings.ToLower(shell)
	switch plat {
	case "windows":
		if lc == "cmd" || lc == "powershell" {
			return lc, nil
		}
		if terminalPathValid(plat, shell) {
			return shell, nil
		}
		return "", errors.New("Invalid shell. Use 'cmd', 'powershell', or an absolute Windows .exe path.")
	case "linux", "darwin":
		if lc == "bash" {
			return lc, nil
		}
		if terminalPathValid(plat, shell) {
			return shell, nil
		}
		if plat == "linux" {
			return "", errors.New("Invalid shell. Use a supported shell (e.g. bash) or an absolute POSIX path.")
		}
		return "", errors.New("Invalid shell. Use a supported shell (e.g. zsh, bash) or an absolute POSIX path.")
	}
	return "", errors.New("Unsupported agent platform.")
}

func (s *Server) terminalSession(w *wsConn, t terminalSession) {
	stop := watchWSAuthorization(w, t.validate)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wireID := uuid.NewString()
	var (
		stream    *agentbus.Stream
		started   atomic.Bool
		killed    bool
		messageID int64 // NATS delivers one subscription's messages sequentially
		startedAt time.Time
		shells    []string
	)
	record := func(event string, metadata map[string]any) error {
		if t.record == nil {
			return nil
		}
		err := t.record(context.Background(), event, metadata)
		if err != nil {
			s.Logger.Error("terminal audit failed", "agent_id", t.agentID, "event", event, "error", err)
		}
		return err
	}
	defer func() {
		if !startedAt.IsZero() {
			record("end", map[string]any{"duration_seconds": int64(time.Since(startedAt).Seconds()), "shells": shells})
		}
	}()
	publish := func(fn string, payload map[string]any, extra map[string]any) error {
		pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
		defer pcancel()
		payload["session_id"] = wireID
		msg := map[string]any{"func": fn, "payload": payload}
		for k, v := range extra {
			msg[k] = v
		}
		return stream.Publish(pctx, t.agentID, msg)
	}
	defer func() {
		if stream == nil {
			return
		}
		if !killed {
			// The session context is still live here; the stream closes afterwards.
			publish("terminal_kill", map[string]any{}, nil)
		}
		stream.Close()
	}()
	terminalError := func(message, code string) error {
		return w.send(fiber.Map{"action": "terminal_error", "error": message, "code": code})
	}
	onOutput := func(v any) {
		out, hasOut, done := "", false, false
		var exitCode any
		switch x := v.(type) {
		case map[string]any:
			out, hasOut = x["output"].(string)
			if done = x["done"] == true; done {
				started.Store(false)
			}
			exitCode = x["exit_code"]
			if done && pyEqualsOne(exitCode) && hasOut && strings.HasPrefix(out, "[ERROR] ") {
				if terminalError(strings.TrimSpace(strings.TrimPrefix(out, "[ERROR] ")), "terminal_start_failed") != nil {
					w.ws.Close()
				}
				return
			}
			if hasOut && strings.HasPrefix(out, "[INFO] ") {
				if w.send(fiber.Map{"action": "terminal_info", "message": strings.TrimSpace(strings.TrimPrefix(out, "[INFO] ")), "code": "terminal_fallback"}) != nil {
					w.ws.Close()
				}
				return
			}
		case string:
			out = x
		default:
			out = fmt.Sprint(x)
		}
		messageID++
		frame := fiber.Map{"action": "trmmcli.output", "data": fiber.Map{"output": out, "session_id": t.sessionID,
			"exit_code": exitCode, "done": done, "messageId": strconv.FormatInt(messageID, 10)}}
		if w.send(frame) != nil {
			w.ws.Close() // ends the read loop, which cleans up
		}
	}
	for {
		content, ok, err := w.receive()
		if err != nil || !ok {
			return
		}
		if t.validate != nil && t.validate(ctx) != nil {
			return
		}
		var action any
		json.Unmarshal(content["action"], &action)
		switch action {
		case "start":
			if !started.CompareAndSwap(false, true) {
				continue
			}
			shell := t.defaultShell
			var requested any
			json.Unmarshal(content["shell"], &requested)
			text, isText := requested.(string)
			if requested != nil && requested != false && !isText {
				err = errors.New("non-string shell")
			} else if text = strings.TrimSpace(text); text != "" {
				shell, err = explicitTerminalShell(t.plat, text)
				if err != nil {
					started.Store(false)
					if terminalError(err.Error(), "invalid_shell") != nil {
						return
					}
					continue
				}
			}
			if err == nil && stream == nil {
				stream, err = s.NATS.OpenStream(ctx)
				if err == nil {
					err = stream.Subscribe(t.agentID+".terminal."+wireID, onOutput)
				}
			}
			runAsUser := t.plat == "windows" && pyTruthy(jsonValue(content["run_as_user"]))
			if err == nil {
				err = publish("terminal_start", map[string]any{"shell": shell}, map[string]any{"run_as_user": runAsUser})
			}
			if err == nil && record("start", map[string]any{"shell": shell, "run_as_user": runAsUser}) != nil {
				// Ohne Start-Audit läuft keine Shell: sofort beenden und dem Client melden.
				publish("terminal_kill", map[string]any{}, nil)
				started.Store(false)
				if terminalError("Terminal session could not be audited.", "terminal_audit_failed") != nil {
					return
				}
				continue
			}
			if err == nil {
				if startedAt.IsZero() {
					startedAt = time.Now()
				}
				shells = append(shells, shell)
			}
			if err != nil {
				s.Logger.Error("terminal start failed", "agent_id", t.agentID, "error", err)
				started.Store(false)
				if terminalError("Failed to start terminal session.", "terminal_start_failed") != nil {
					return
				}
			}
		case "input":
			var data string
			if !started.Load() || json.Unmarshal(content["data"], &data) != nil || data == "" {
				continue
			}
			if publish("terminal_input", map[string]any{"data": data}, nil) != nil {
				return // Django's consumer fails on publish errors.
			}
		case "resize":
			rows, rok := terminalDimension(content["rows"])
			cols, cok := terminalDimension(content["cols"])
			if !started.Load() || !rok || !cok {
				continue
			}
			if publish("terminal_resize", map[string]any{"rows": rows, "cols": cols}, nil) != nil {
				return
			}
		case "kill":
			killed = true
			if stream != nil {
				publish("terminal_kill", map[string]any{}, nil)
			}
		default:
			label := "None"
			if text, ok := action.(string); ok {
				label = text
			} else if action != nil {
				label = string(content["action"])
			}
			if w.send(fiber.Map{"error": "Unknown action: " + label}) != nil {
				return
			}
		}
	}
}

// terminalDimension is str() of a truthy JSON number or string.
func terminalDimension(raw json.RawMessage) (string, bool) {
	if !pyTruthy(jsonValue(raw)) {
		return "", false
	}
	switch jsonType(raw) {
	case "str":
		var text string
		return text, json.Unmarshal(raw, &text) == nil
	case "int", "float":
		return string(raw), true
	}
	return "", false
}

func pyEqualsOne(v any) bool {
	switch x := v.(type) {
	case int64:
		return x == 1
	case uint64:
		return x == 1
	case float64:
		return x == 1
	case bool:
		return x
	}
	return false
}
