package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

const (
	remoteTicketTTL       = time.Minute
	remoteSessionTTL      = time.Hour
	remoteRevalidateEvery = 30 * time.Second
	remoteMaxInputBytes   = 32 << 10
	remoteMaxFrameData    = 896 << 10 // leaves 128 KiB for MessagePack under NATS' 1 MiB default
	remoteMaxClipboard    = 64 << 10
	remoteMaxStatusLength = 1024
	remoteMaxTickets      = 4096
	remoteMaxMonitors     = 17 // virtual desktop plus 16 physical displays
	// Must stay in sync with QDT_MAX_MONITOR_COUNT in the Windows virtual display driver.
	remoteMaxVirtualDisplays = 4
)

type remoteSessionTicket struct {
	ID, AgentID, Hostname, Username, TokenDigest string
	Kind, Protocol, Capability                   string
	Port                                         int
	RDPCredentials                               rdpCredentials
	UserID                                       int64
	ExpiresAt                                    time.Time
}

const (
	remoteSessionKindDesktop = "desktop"
	remoteSessionKindProxy   = "proxy"
)

func (s *Server) newRemoteSessionTicket(agentID, hostname string, userID int64, username, tokenDigest string, now time.Time) (remoteSessionTicket, bool) {
	ticket := remoteSessionTicket{ID: uuid.NewString(), AgentID: agentID, Hostname: hostname, UserID: userID, Username: username, TokenDigest: tokenDigest, Kind: remoteSessionKindDesktop, ExpiresAt: now.Add(remoteTicketTTL)}
	return s.storeRemoteSessionTicket(ticket, now)
}

func (s *Server) newRemoteProxyTicket(agentID, hostname string, userID int64, username, tokenDigest, protocol string, port int, now time.Time) (remoteSessionTicket, bool) {
	return s.newRemoteProxyTicketWithCredentials(agentID, hostname, userID, username, tokenDigest, protocol, port, rdpCredentials{}, now)
}

func (s *Server) newRemoteProxyTicketWithCredentials(agentID, hostname string, userID int64, username, tokenDigest, protocol string, port int, credentials rdpCredentials, now time.Time) (remoteSessionTicket, bool) {
	if !validRemoteProxyTarget(protocol, port) {
		return remoteSessionTicket{}, false
	}
	ticket := remoteSessionTicket{ID: uuid.NewString(), AgentID: agentID, Hostname: hostname, UserID: userID, Username: username, TokenDigest: tokenDigest, Kind: remoteSessionKindProxy, Protocol: protocol, Port: port, Capability: uuid.NewString(), RDPCredentials: credentials, ExpiresAt: now.Add(remoteTicketTTL)}
	return s.storeRemoteSessionTicket(ticket, now)
}

func (s *Server) storeRemoteSessionTicket(ticket remoteSessionTicket, now time.Time) (remoteSessionTicket, bool) {
	s.remoteSessionsMu.Lock()
	defer s.remoteSessionsMu.Unlock()
	if s.remoteSessions == nil {
		s.remoteSessions = make(map[string]remoteSessionTicket)
	}
	userPending, agentPending := 0, 0
	for id, existing := range s.remoteSessions {
		if !existing.ExpiresAt.After(now) {
			delete(s.remoteSessions, id)
			continue
		}
		if ticket.Kind == remoteSessionKindProxy && existing.Kind == remoteSessionKindProxy {
			if existing.UserID == ticket.UserID {
				userPending++
			}
			if existing.AgentID == ticket.AgentID {
				agentPending++
			}
		}
	}
	if len(s.remoteSessions) >= remoteMaxTickets || ticket.Kind == remoteSessionKindProxy && (userPending >= 8 || agentPending >= 4) {
		return remoteSessionTicket{}, false
	}
	s.remoteSessions[ticket.ID] = ticket
	if ticket.Kind == remoteSessionKindProxy {
		id, expires := ticket.ID, ticket.ExpiresAt
		time.AfterFunc(time.Until(expires), func() {
			s.remoteSessionsMu.Lock()
			if current, ok := s.remoteSessions[id]; ok && !current.ExpiresAt.After(time.Now()) {
				delete(s.remoteSessions, id)
			}
			s.remoteSessionsMu.Unlock()
		})
	}
	return ticket, true
}

func (s *Server) claimRemoteSessionTicket(id, agentID string, now time.Time) (remoteSessionTicket, bool) {
	return s.claimRemoteSessionTicketKind(id, agentID, remoteSessionKindDesktop, now)
}

func (s *Server) claimRemoteSessionTicketKind(id, agentID, kind string, now time.Time) (remoteSessionTicket, bool) {
	s.remoteSessionsMu.Lock()
	defer s.remoteSessionsMu.Unlock()
	ticket, ok := s.remoteSessions[id]
	if ok {
		delete(s.remoteSessions, id) // every ticket is single-use, including failed claims
	}
	if !ok || !ticket.ExpiresAt.After(now) || ticket.AgentID != agentID || ticket.Kind != kind {
		return remoteSessionTicket{}, false
	}
	return ticket, true
}

func (s *Server) registerAgentRemoteWS(app *fiber.App, origins []string) {
	app.Get("/ws/agent/:agent_id/remote-control/:session_id/", func(c fiber.Ctx) error {
		return s.agentRemoteWS(c, origins)
	})
}

func (s *Server) agentRemoteWS(c fiber.Ctx, origins []string) error {
	id, sessionID, err := remoteSessionRoute(c)
	if err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if !remoteOriginAllowed(c.Get("Origin"), origins) {
		return errForbidden()
	}
	ticket, ok := s.claimRemoteSessionTicket(sessionID, id, time.Now())
	if !ok {
		return errForbidden()
	}
	p, err := s.remoteSessionPrincipal(c.Context(), ticket, time.Now())
	if err != nil {
		return errForbidden()
	}
	ip := strings.Clone(c.IP())
	return wsUpgrade(c, origins, func(w *wsConn) {
		username := p.User.Username
		s.remoteSession(w, remoteSession{
			agentID: id, sessionID: ticket.ID,
			validate: func(ctx context.Context) error {
				_, err := s.remoteSessionPrincipal(ctx, ticket, time.Now())
				return err
			},
			record: func(ctx context.Context) error {
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &ticket.Hostname, AgentID: &id,
					Action: "remote_session", ObjectType: "agent", Message: username + " initiated a remote session to " + ticket.Hostname + ".",
					DebugInfo: map[string]any{"ip": ip, "transport": "go_agent"}})
			},
			recordAction: func(ctx context.Context, action string, metadata map[string]any) error {
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &ticket.Hostname, AgentID: &id,
					Action: "remote_session_action", ObjectType: "agent", Message: username + " used " + action + " during a remote session to " + ticket.Hostname + ".",
					AfterValue: metadata, DebugInfo: map[string]any{"ip": ip, "transport": "go_agent"}})
			},
		})
	})
}

func remoteOriginAllowed(origin string, origins []string) bool {
	if origin == "" {
		return false
	}
	for _, allowed := range origins {
		if allowed != "" && origin == allowed {
			return true
		}
	}
	return false
}

func (s *Server) remoteSessionPrincipal(ctx context.Context, ticket remoteSessionTicket, now time.Time) (*accounts.Principal, error) {
	db := s.DB.WithContext(ctx)
	p := &accounts.Principal{}
	if ticket.UserID <= 0 || ticket.TokenDigest == "" {
		return nil, errForbidden()
	}
	var token accounts.Token
	if err := db.Where("digest = ? AND user_id = ? AND (expiry IS NULL OR expiry > ?)", ticket.TokenDigest, ticket.UserID, now.UTC()).First(&token).Error; err != nil {
		return nil, err
	}
	p.Token = &token
	if err := db.First(&p.User, ticket.UserID).Error; err != nil {
		return nil, err
	}
	if !p.User.IsActive || p.User.BlockDashboardLogin || p.User.IsInstallerUser {
		return nil, errForbidden()
	}
	if p.User.RoleID != nil {
		p.Role = &accounts.Role{}
		if err := db.First(p.Role, *p.User.RoleID).Error; err != nil {
			return nil, err
		}
	}
	if !p.Can("can_use_mesh") {
		return nil, errForbidden()
	}
	if err := s.hasPermOnAgentFor(ctx, p, ticket.AgentID); err != nil {
		return nil, err
	}
	return p, nil
}

func remoteSessionRoute(c fiber.Ctx) (string, string, error) {
	id, err := agentID(c)
	if err != nil {
		return "", "", err
	}
	return strings.Clone(id), strings.Clone(c.Params("session_id")), nil
}

type remoteSession struct {
	agentID, sessionID string
	record             func(context.Context) error
	recordAction       func(context.Context, string, map[string]any) error
	validate           func(context.Context) error
	revalidateEvery    time.Duration
}

func (s *Server) remoteSession(w *wsConn, session remoteSession) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteSessionTTL)
	defer cancel()
	go func() {
		if session.validate == nil {
			<-ctx.Done()
			w.ws.Close()
			return
		}
		interval := session.revalidateEvery
		if interval <= 0 {
			interval = remoteRevalidateEvery
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				w.ws.Close()
				return
			case <-ticker.C:
				check, done := context.WithTimeout(ctx, 10*time.Second)
				err := session.validate(check)
				done()
				if err != nil {
					cancel()
					w.ws.Close()
					return
				}
			}
		}
	}()
	stream, err := s.NATS.OpenStream(ctx)
	if err != nil {
		w.send(fiber.Map{"action": "error", "code": "transport_unavailable", "message": "Remote control transport is unavailable."})
		return
	}
	defer stream.Close()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer pcancel()
			// Authorization cancellation closes the stream before the stop command.
			_ = s.NATS.Publish(pctx, session.agentID, map[string]any{"func": "remote_session_stop", "payload": map[string]string{"session_id": session.sessionID}}, 5*time.Second)
		})
	}
	defer stop()

	var clipboardPull atomic.Bool
	err = stream.Subscribe(session.agentID+".remote."+session.sessionID, func(value any) {
		frame, ok := validRemoteAgentFrame(value)
		if !ok {
			return
		}
		if frame["action"] == "clipboard" && !clipboardPull.CompareAndSwap(true, false) {
			return // Clipboard crosses the trust boundary only after an explicit pull.
		}
		if w.send(frame) != nil || frame["action"] == "end" {
			w.ws.Close()
		}
	})
	if err != nil {
		w.send(fiber.Map{"action": "error", "code": "transport_unavailable", "message": "Remote control transport is unavailable."})
		return
	}

	started := false
	for {
		content, ok, err := w.receive()
		if err != nil || !ok {
			return
		}
		action := jsonString(content["action"])
		payload := map[string]string{"session_id": session.sessionID}
		fn := ""
		switch action {
		case "start":
			if started {
				continue
			}
			width, height, dpr, valid := remoteDisplay(content)
			if !valid {
				w.send(fiber.Map{"action": "error", "code": "invalid_display", "message": "Invalid remote display dimensions."})
				continue
			}
			// Virtual displays are only created on agents without a usable monitor; the agent
			// clamps the count to what its driver supports.
			displays := int64(1)
			if raw, exists := content["displays"]; exists {
				requested, valid := remoteInteger(raw, 1, remoteMaxVirtualDisplays)
				if !valid {
					w.send(fiber.Map{"action": "error", "code": "invalid_display", "message": "Invalid virtual display count."})
					continue
				}
				displays = requested
			}
			if session.record != nil {
				if err := session.record(ctx); err != nil {
					s.Logger.Error("remote session audit failed", "error_type", fmt.Sprintf("%T", err))
					return
				}
			}
			started = true
			fn = "remote_session_start"
			payload["mode"] = "control"
			payload["width"] = strconv.FormatInt(width, 10)
			payload["height"] = strconv.FormatInt(height, 10)
			payload["dpr"] = strconv.FormatFloat(dpr, 'f', -1, 64)
			payload["displays"] = strconv.FormatInt(displays, 10)
		case "input":
			if !started || len(content["event"]) == 0 || len(content["event"]) > remoteMaxInputBytes || jsonType(content["event"]) != "dict" {
				continue
			}
			var event map[string]any
			if json.Unmarshal(content["event"], &event) != nil || len(event) == 0 {
				continue
			}
			encoded, err := json.Marshal(event)
			if err != nil {
				continue
			}
			fn, payload["event"] = "remote_session_input", string(encoded)
		case "resize":
			if !started {
				continue
			}
			width, height, dpr, valid := remoteDisplay(content)
			if !valid {
				continue
			}
			fn = "remote_session_resize"
			payload["width"] = strconv.FormatInt(width, 10)
			payload["height"] = strconv.FormatInt(height, 10)
			payload["dpr"] = strconv.FormatFloat(dpr, 'f', -1, 64)
		case "display":
			if !started {
				continue
			}
			monitorID, valid := remoteInteger(content["monitor_id"], -1, 15)
			if !valid {
				continue
			}
			fn = "remote_session_display"
			payload["monitor_id"] = strconv.FormatInt(monitorID, 10)
		case "shortcut":
			if !started {
				continue
			}
			name := jsonString(content["name"])
			if !remoteShortcutAllowed(name) {
				continue
			}
			if !s.recordRemoteAction(ctx, session, "shortcut", map[string]any{"name": name}) {
				return
			}
			fn = "remote_session_shortcut"
			payload["name"] = name
		case "clipboard":
			if !started {
				continue
			}
			operation := jsonString(content["operation"])
			switch operation {
			case "push":
				text, valid := remoteClipboardJSON(content["text"])
				if !valid {
					continue
				}
				if !s.recordRemoteAction(ctx, session, "clipboard_push", map[string]any{"bytes": len(text)}) {
					return
				}
				fn, payload["text"] = "remote_session_clipboard_set", text
			case "pull":
				if _, exists := content["text"]; exists {
					continue
				}
				if !clipboardPull.CompareAndSwap(false, true) {
					continue
				}
				if !s.recordRemoteAction(ctx, session, "clipboard_pull", nil) {
					clipboardPull.Store(false)
					return
				}
				fn = "remote_session_clipboard_get"
			default:
				continue
			}
		case "stop":
			stop()
			return
		default:
			w.send(fiber.Map{"action": "error", "code": "unknown_action", "message": "Unknown remote control action."})
			continue
		}
		pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
		err = stream.Publish(pctx, session.agentID, map[string]any{"func": fn, "payload": payload})
		pcancel()
		if err != nil {
			if fn == "remote_session_clipboard_get" {
				clipboardPull.Store(false)
			}
			return
		}
	}
}

func (s *Server) recordRemoteAction(ctx context.Context, session remoteSession, action string, metadata map[string]any) bool {
	if session.recordAction == nil {
		return true
	}
	if err := session.recordAction(ctx, action, metadata); err != nil {
		s.Logger.Error("remote session action audit failed", "error_type", fmt.Sprintf("%T", err))
		return false
	}
	return true
}

func remoteShortcutAllowed(name string) bool {
	switch name {
	case "ctrl_shift_escape", "alt_tab", "alt_f4", "win_d", "win_r", "win_e", "win_l",
		"ctrl_alt_end", "ctrl_alt_delete", "ctrl_c", "ctrl_v", "ctrl_x", "ctrl_a",
		"ctrl_z", "ctrl_y", "ctrl_s":
		return true
	default:
		return false
	}
}

func remoteClipboardJSON(raw json.RawMessage) (string, bool) {
	var text string
	if !utf8.Valid(raw) || json.Unmarshal(raw, &text) != nil {
		return "", false
	}
	return text, validRemoteClipboard(text)
}

func validRemoteClipboard(text string) bool {
	if len(text) > remoteMaxClipboard || !utf8.ValidString(text) {
		return false
	}
	for _, char := range text {
		if unicode.IsControl(char) && char != '\t' && char != '\n' && char != '\r' {
			return false
		}
	}
	return true
}

func remoteDisplay(content map[string]json.RawMessage) (int64, int64, float64, bool) {
	var width, height int64
	var dpr float64
	if json.Unmarshal(content["width"], &width) != nil || json.Unmarshal(content["height"], &height) != nil || json.Unmarshal(content["dpr"], &dpr) != nil {
		return 0, 0, 0, false
	}
	return width, height, dpr, width >= 1 && width <= 7680 && height >= 1 && height <= 4320 && dpr >= .5 && dpr <= 4
}

func jsonString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func remoteInteger(raw json.RawMessage, min, max int64) (int64, bool) {
	var value int64
	if json.Unmarshal(raw, &value) != nil || value < min || value > max {
		return 0, false
	}
	return value, true
}

func validRemoteAgentFrame(value any) (fiber.Map, bool) {
	input, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	action, ok := input["action"].(string)
	if !ok {
		return nil, false
	}
	out := fiber.Map{"action": action}
	switch action {
	case "ready":
		monitors, selected, exists, valid := validRemoteMonitors(input)
		if !valid {
			return nil, false
		}
		if exists {
			out["monitors"], out["selected_monitor"] = monitors, selected
		}
		return out, true
	case "frame":
		mime, mok := input["mime"].(string)
		data, dok := input["data"].(string)
		if !mok || !dok || (mime != "image/jpeg" && mime != "image/png") || len(data) == 0 || len(data) > remoteMaxFrameData {
			return nil, false
		}
		if _, err := base64.StdEncoding.DecodeString(data); err != nil {
			return nil, false
		}
		out["mime"], out["data"] = mime, data
		if seq, ok := input["seq"].(uint64); ok {
			out["seq"] = seq
		} else if seq, ok := input["seq"].(int64); ok && seq >= 0 {
			out["seq"] = seq
		} else if seq, ok := input["seq"].(float64); ok && seq >= 0 && seq <= 1<<53 && math.Trunc(seq) == seq {
			// The Windows helper relays newline-delimited JSON before MsgPack.
			out["seq"] = uint64(seq)
		} else {
			return nil, false
		}
	case "status":
		state, ok := boundedRemoteText(input["state"])
		if !ok {
			return nil, false
		}
		out["state"] = state
		if message, exists := input["message"]; exists {
			text, ok := boundedRemoteText(message)
			if !ok {
				return nil, false
			}
			out["message"] = text
		}
	case "clipboard":
		text, ok := input["text"].(string)
		if !ok || !validRemoteClipboard(text) {
			return nil, false
		}
		out["text"] = text
	case "error":
		code, cok := boundedRemoteText(input["code"])
		message, mok := boundedRemoteText(input["message"])
		if !cok || !mok {
			return nil, false
		}
		out["code"], out["message"] = code, message
	case "end":
		if reason, exists := input["reason"]; exists {
			text, ok := boundedRemoteText(reason)
			if !ok {
				return nil, false
			}
			out["reason"] = text
		}
	default:
		return nil, false
	}
	return out, true
}

func validRemoteMonitors(input map[string]any) ([]fiber.Map, int64, bool, bool) {
	raw, exists := input["monitors"]
	if !exists {
		return nil, 0, false, true // older JPEG agents only sent action=ready
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 || len(items) > remoteMaxMonitors {
		return nil, 0, true, false
	}
	selected, ok := remoteNumber(input["selected_monitor"], -1, 15)
	if !ok {
		return nil, 0, true, false
	}
	out := make([]fiber.Map, 0, len(items))
	found := false
	seen := make(map[int64]struct{}, len(items))
	for _, item := range items {
		monitor, ok := item.(map[string]any)
		if !ok {
			return nil, 0, true, false
		}
		id, iok := remoteNumber(monitor["id"], -1, 15)
		width, wok := remoteNumber(monitor["width"], 1, 16384)
		height, hok := remoteNumber(monitor["height"], 1, 16384)
		name, nok := boundedRemoteText(monitor["name"])
		primary, pok := monitor["primary"].(bool)
		if !iok || !wok || !hok || !nok || len(name) > 64 || !pok {
			return nil, 0, true, false
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, 0, true, false
		}
		seen[id] = struct{}{}
		found = found || id == selected
		out = append(out, fiber.Map{"id": id, "name": name, "width": width, "height": height, "primary": primary})
	}
	return out, selected, true, found
}

func remoteNumber(value any, min, max int64) (int64, bool) {
	var number int64
	switch value := value.(type) {
	case int64:
		number = value
	case uint64:
		if value > uint64(max) {
			return 0, false
		}
		number = int64(value)
	case float64:
		if math.Trunc(value) != value || value < float64(min) || value > float64(max) {
			return 0, false
		}
		number = int64(value)
	default:
		return 0, false
	}
	return number, number >= min && number <= max
}

func boundedRemoteText(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok && strings.TrimSpace(text) != "" && len(text) <= remoteMaxStatusLength
}
