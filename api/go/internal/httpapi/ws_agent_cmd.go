package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"golang.org/x/net/websocket"
	"gorm.io/gorm"
)

// Port of agents.consumers.CommandStreamConsumer (/ws/agent/<agent_id>/cmd/).
func (s *Server) registerAgentCmdWS(app *fiber.App, origins []string) {
	app.Get("/ws/agent/:agent_id/cmd/", s.wsAuthenticate, func(c fiber.Ctx) error { return s.agentCmdWS(c, origins) })
}

const (
	wsMaxFrameBytes   = 512 << 10 // NATS' default max_payload is 1 MiB.
	wsWriteTimeout    = 10 * time.Second
	maxCmdStreams     = 4 // per connection; Django had no bound
	maxStreamCmdTimer = 3600
)

// wsAuthenticate mirrors KnoxAuthMiddleware: the Knox token comes from the
// dashboard session cookie or, deprecated, the access_token query parameter. It
// authenticates before the upgrade because the Fiber context is invalid once
// net/http owns the connection.
func (s *Server) wsAuthenticate(c fiber.Ctx) error {
	token, legacy := wsCredential(c)
	if token == "" {
		return &accounts.AuthError{Detail: "Authentication credentials were not provided."}
	}
	if legacy {
		s.logLegacyWSToken(c)
	}
	p, err := s.Auth.Authenticate(c.Context(), "Token "+token, "", true)
	if err != nil {
		return err
	}
	if p.User.BlockDashboardLogin || p.User.IsInstallerUser {
		return errForbidden()
	}
	c.Locals("principal", p)
	return c.Next()
}

// wsUpgrade applies the same exact-origin check as /ws/dashinfo/.
func wsUpgrade(c fiber.Ctx, origins []string, handle func(*wsConn)) error {
	return wsUpgradeProtocol(c, origins, "", handle)
}

func wsUpgradeProtocol(c fiber.Ctx, origins []string, protocol string, handle func(*wsConn)) error {
	handler := websocket.Server{
		Handshake: func(config *websocket.Config, r *http.Request) error {
			for _, origin := range origins {
				if origin != "" && r.Header.Get("Origin") == origin {
					if protocol != "" {
						if !strings.Contains(","+strings.ReplaceAll(r.Header.Get("Sec-WebSocket-Protocol"), " ", "")+",", ","+protocol+",") {
							return errors.New("websocket protocol is not allowed")
						}
						config.Protocol = []string{protocol}
					}
					return nil
				}
			}
			return errors.New("websocket origin is not allowed")
		},
		Handler: func(ws *websocket.Conn) {
			ws.MaxPayloadBytes = wsMaxFrameBytes
			w := &wsConn{ws: ws}
			defer w.ws.Close()
			handle(w)
		},
	}
	return adaptor.HTTPHandler(handler)(c)
}

// wsConn serializes writes from the read loop and NATS callback goroutines.
type wsConn struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func (w *wsConn) send(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return websocket.JSON.Send(w.ws, v)
}

func (w *wsConn) sendBinary(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	w.ws.PayloadType = websocket.BinaryFrame
	return websocket.Message.Send(w.ws, data)
}

func (w *wsConn) sendText(data string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	w.ws.PayloadType = websocket.TextFrame
	return websocket.Message.Send(w.ws, data)
}

// closeWith sends a close frame with an application code (Channels'
// close(code=...)); x/net/websocket's Close only sends 1000.
func (w *wsConn) closeWith(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout)) == nil {
		w.ws.PayloadType = websocket.CloseFrame
		w.ws.Write([]byte{byte(code >> 8), byte(code)})
	}
	w.ws.Close()
}

func (w *wsConn) receive() (map[string]json.RawMessage, bool, error) {
	var raw []byte
	if err := websocket.Message.Receive(w.ws, &raw); err != nil {
		return nil, false, err
	}
	var content map[string]json.RawMessage
	if json.Unmarshal(raw, &content) != nil || content == nil {
		return nil, false, nil // valid frame, not a JSON object
	}
	return content, true, nil
}

type cmdSession struct {
	agentID  string
	record   func(context.Context, streamCommand) (int64, error)
	validate func(context.Context) error
}

func (s *Server) agentSessionValidator(c fiber.Ctx, id, permission string) func(context.Context) error {
	token, _ := wsCredential(c)
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		p, err := s.Auth.Authenticate(ctx, "Token "+token, "", true)
		if err != nil {
			return err
		}
		if p.User.BlockDashboardLogin || p.User.IsInstallerUser || !p.Can(permission) {
			return errForbidden()
		}
		return s.hasPermOnAgentFor(ctx, p, id)
	}
}

// Idle shells must also close after a reset, without waiting for another frame.
func watchWSAuthorization(w *wsConn, validate func(context.Context) error) func() {
	if validate == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, finish := context.WithTimeout(ctx, 5*time.Second)
				err := validate(check)
				finish()
				if err != nil {
					w.ws.Close()
					return
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (s *Server) agentCmdWS(c fiber.Ctx, origins []string) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	p := principal(c)
	allowed := p.Can("can_send_cmd")
	if allowed {
		err := s.hasPermOnAgent(c, id)
		var fe *fiber.Error
		if errors.As(err, &fe) && fe.Code == 403 {
			allowed = false
		} else if err != nil {
			return err
		}
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if !allowed {
		return wsUpgrade(c, origins, func(w *wsConn) {
			if w.send(fiber.Map{"error": forbidden, "status": 403}) == nil {
				w.closeWith(4003)
			}
		})
	}
	var agent struct {
		ID                int64
		Hostname, Version string
	}
	res := s.DB.WithContext(c.Context()).Table("agents_agent").Select("id,hostname,version").Where("agent_id = ?", id).Limit(1).Scan(&agent)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return agentNotFound()
	}
	// Kommandos fragen am Gerät nicht nach: gesperrt, solange eine Einwilligung verlangt ist.
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	if ok, _ := versionAtLeast(agent.Version, []int64{2, 10, 0}); !ok {
		return wsUpgrade(c, origins, func(w *wsConn) {
			w.send(fiber.Map{"error": "The streaming feature requires agent version 2.10.0 or higher.", "status": 400})
		})
	}
	username, ip := p.User.Username, clientIP(c)
	sess := cmdSession{agentID: id, validate: s.withRemoteConsent(id, s.agentSessionValidator(c, id, "can_send_cmd")), record: func(ctx context.Context, cmd streamCommand) (int64, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var historyID int64
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			short := []rune(username)
			if len(short) > 50 {
				short = short[:50]
			}
			err := tx.Raw("INSERT INTO agents_agenthistory (agent_id,time,type,command,username,collector_all_output,save_to_agent_note) VALUES (?, ?, 'cmd_run', ?, ?, false, false) RETURNING id",
				agent.ID, time.Now().UTC(), cmd.Command, string(short)).Scan(&historyID).Error
			if err != nil {
				return err
			}
			return audit.Write(tx, audit.Entry{Username: username, Agent: &agent.Hostname, AgentID: &id,
				Action: "execute_command", ObjectType: "agent", AfterValue: cmd.Command,
				Message: username + " issued " + cmd.Shell + " command on " + agent.Hostname + ".", DebugInfo: map[string]any{"ip": ip}})
		})
		return historyID, err
	}}
	return wsUpgrade(c, origins, func(w *wsConn) { s.cmdSession(w, sess) })
}

func (s *Server) cmdSession(w *wsConn, sess cmdSession) {
	stop := watchWSAuthorization(w, sess.validate)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() {
		cancel()
		w.ws.Close() // unblocks callbacks waiting on a write
		wg.Wait()
	}()
	slots := make(chan struct{}, maxCmdStreams)
	for {
		content, ok, err := w.receive()
		if err != nil || !ok {
			return // Channels drops the connection on undecodable JSON.
		}
		if sess.validate != nil && sess.validate(ctx) != nil {
			return
		}
		cmd, err := parseStreamCommand(content)
		if err != nil {
			if w.send(fiber.Map{"error": "Invalid command payload"}) != nil {
				return
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			if w.send(fiber.Map{"error": "Too many concurrent commands."}) != nil {
				return
			}
			continue
		}
		if w.send(fiber.Map{"cmd_id": cmd.ID}) != nil {
			return
		}
		historyID, err := sess.record(ctx, cmd)
		if err != nil {
			s.Logger.Error("stream command record failed", "error_type", fmt.Sprintf("%T", err))
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.streamCommand(ctx, w, sess.agentID, cmd, historyID)
		}()
	}
}

// streamCommand is Agent.nats_stream_cmd. Unlike Django it subscribes before
// publishing (no lost early output) and stops at done instead of the timeout.
func (s *Server) streamCommand(ctx context.Context, w *wsConn, agentID string, cmd streamCommand, historyID int64) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cmd.Timeout+2)*time.Second)
	defer cancel()
	send := func(frame fiber.Map) {
		frame["cmd_id"] = cmd.ID
		if w.send(frame) != nil {
			cancel()
		}
	}
	stream, err := s.NATS.OpenStream(ctx)
	if err != nil {
		send(fiber.Map{"output": "[ERROR] Could not connect to NATS: " + err.Error()})
		return
	}
	defer stream.Close()
	err = stream.Subscribe(agentID+".cmdoutput."+cmd.ID, func(v any) {
		frame := fiber.Map{}
		switch x := v.(type) {
		case string:
			frame["output"] = x
		case map[string]any:
			if line, ok := x["line"].(string); ok {
				frame["output"] = line
			}
			if x["done"] == true {
				frame["done"] = true
				defer cancel()
			}
			if code, ok := x["exit_code"]; ok {
				frame["exit_code"] = code
			}
		default:
			frame["output"] = fmt.Sprint(x)
		}
		send(frame)
	})
	if err == nil {
		err = stream.Publish(ctx, agentID, map[string]any{
			"func": "rawcmd", "timeout": cmd.Timeout, "stream": true,
			"payload":     map[string]any{"command": cmd.Command, "shell": cmd.Shell, "cmd_id": cmd.ID},
			"run_as_user": cmd.RunAsUser, "id": historyID,
		})
	}
	if err != nil {
		send(fiber.Map{"output": "[ERROR] NATS publish/subscribe failed: " + err.Error()})
		return
	}
	<-ctx.Done()
}

type streamCommand struct {
	ID, Command, Shell string
	Timeout            int64
	RunAsUser          bool
}

// cmd_id becomes a NATS subject token; reject wildcards and separators.
var streamCmdID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// parseStreamCommand follows CommandStreamConsumer.receive_json's coercions
// (shell defaults to cmd, bool() for run_as_user, int() for timeout) but
// requires strings and bounds the timeout to the UI's 1..3600 seconds.
func parseStreamCommand(content map[string]json.RawMessage) (streamCommand, error) {
	invalid := errors.New("invalid command payload")
	var cmd streamCommand
	if json.Unmarshal(content["cmd"], &cmd.Command) != nil || jsonType(content["cmd"]) != "str" {
		return cmd, invalid
	}
	optional := func(key string) (string, bool) {
		if !pyTruthy(jsonValue(content[key])) {
			return "", true
		}
		var v string
		return v, json.Unmarshal(content[key], &v) == nil
	}
	shell, ok := optional("shell")
	if !ok {
		return cmd, invalid
	}
	if shell == "" {
		shell = "cmd"
	}
	if shell == "custom" {
		custom, ok := optional("custom_shell")
		if !ok {
			return cmd, invalid
		}
		if custom != "" {
			shell = custom
		}
	}
	cmd.Shell = shell
	cmd.RunAsUser = pyTruthy(jsonValue(content["run_as_user"]))
	cmd.Timeout = 30
	if raw, ok := content["timeout"]; ok {
		timeout, ok := pyInt(jsonValue(raw))
		if !ok {
			return cmd, invalid
		}
		cmd.Timeout = timeout
	}
	if cmd.Timeout < 1 || cmd.Timeout > maxStreamCmdTimer {
		return cmd, invalid
	}
	cmd.ID, ok = optional("cmd_id")
	if !ok || (cmd.ID != "" && !streamCmdID.MatchString(cmd.ID)) {
		return cmd, invalid
	}
	if cmd.ID == "" {
		var b [16]byte
		rand.Read(b[:])
		cmd.ID = hex.EncodeToString(b[:])
	}
	return cmd, nil
}

// jsonValue decodes for pyTruthy/pyInt (agents_wmi.go); absent or invalid is nil.
func jsonValue(raw json.RawMessage) any {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if len(raw) == 0 || dec.Decode(&v) != nil {
		return nil
	}
	return v
}
