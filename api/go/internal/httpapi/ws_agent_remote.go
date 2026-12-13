package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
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
	// End-to-end values (contract: Ende-zu-Ende-Verschlüsselung) are base64 of
	// 12-byte nonce || ciphertext || 16-byte GCM tag; the server never decrypts them.
	remoteE2EOverhead     = 12 + 16
	remoteMaxClipboardEnc = (remoteMaxClipboard + remoteE2EOverhead + 2) / 3 * 4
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

// Unclaimed tickets (valid for remoteTicketTTL) per user and per agent. A desktop
// viewer claims its ticket within seconds, one per window or reconnect, so 16 per
// user and 8 per agent leave room for several monitors/windows and reconnect bursts.
var remotePendingLimits = map[string]struct{ user, agent int }{
	remoteSessionKindDesktop:  {16, 8},
	remoteSessionKindProxy:    {8, 4},
	remoteSessionKindTerminal: {8, 4},
}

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
	// Tickets outlive Fiber's borrowed route parameter storage.
	ticket.AgentID = strings.Clone(ticket.AgentID)
	state := s.state()
	state.remoteMu.Lock()
	defer state.remoteMu.Unlock()
	userPending, agentPending := 0, 0
	for id, existing := range state.remote {
		if !existing.ExpiresAt.After(now) {
			delete(state.remote, id)
			continue
		}
		if existing.Kind == ticket.Kind {
			if existing.UserID == ticket.UserID {
				userPending++
			}
			if existing.AgentID == ticket.AgentID {
				agentPending++
			}
		}
	}
	limit := remotePendingLimits[ticket.Kind]
	if len(state.remote) >= remoteMaxTickets || userPending >= limit.user || agentPending >= limit.agent {
		return remoteSessionTicket{}, false
	}
	state.remote[ticket.ID] = ticket
	if ticket.Kind == remoteSessionKindProxy {
		id, expires := ticket.ID, ticket.ExpiresAt
		time.AfterFunc(time.Until(expires), func() {
			state.remoteMu.Lock()
			if current, ok := state.remote[id]; ok && !current.ExpiresAt.After(time.Now()) {
				delete(state.remote, id)
			}
			state.remoteMu.Unlock()
		})
	}
	return ticket, true
}

func (s *Server) claimRemoteSessionTicket(id, agentID string, now time.Time) (remoteSessionTicket, bool) {
	return s.claimRemoteSessionTicketKind(id, agentID, remoteSessionKindDesktop, now)
}

func (s *Server) claimRemoteSessionTicketKind(id, agentID, kind string, now time.Time) (remoteSessionTicket, bool) {
	state := s.state()
	state.remoteMu.Lock()
	defer state.remoteMu.Unlock()
	ticket, ok := state.remote[id]
	if ok {
		delete(state.remote, id) // every ticket is single-use, including failed claims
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
	ip := clientIP(c)
	return wsUpgrade(c, origins, func(w *wsConn) {
		username := p.User.Username
		canInput, canClipboard := p.Can("can_remote_input"), p.Can("can_remote_clipboard")
		s.remoteSession(w, remoteSession{
			agentID: id, sessionID: ticket.ID, requester: username, userID: p.User.ID,
			allowPrivateDesktop: p.Can("can_use_terminal"),
			consent:             func(ctx context.Context) (remoteConsent, error) { return s.remoteConsentFor(ctx, id) },
			authorize: func(permission string) bool {
				return permission == "can_remote_input" && canInput || permission == "can_remote_clipboard" && canClipboard
			},
			validate: func(ctx context.Context) error {
				current, err := s.remoteSessionPrincipal(ctx, ticket, time.Now())
				if err == nil && (canInput && !current.Can("can_remote_input") || canClipboard && !current.Can("can_remote_clipboard")) {
					return errForbidden()
				}
				return err
			},
			record: func(ctx context.Context) error {
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &ticket.Hostname, AgentID: &id,
					Action: "remote_session", ObjectType: "agent", Message: username + " initiated a remote session to " + ticket.Hostname + ".",
					DebugInfo: map[string]any{"ip": ip, "transport": "go_agent", "session_id": ticket.ID}})
			},
			recordAction: func(ctx context.Context, action string, metadata map[string]any) error {
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				return audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &ticket.Hostname, AgentID: &id,
					Action: "remote_session_action", ObjectType: "agent", Message: username + " used " + action + " during a remote session to " + ticket.Hostname + ".",
					AfterValue: metadata, DebugInfo: map[string]any{"ip": ip, "transport": "go_agent", "session_id": ticket.ID}})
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
	if err := db.Where("digest = ? AND user_id = ? AND NOT setup_only AND (expiry IS NULL OR expiry > ?)", ticket.TokenDigest, ticket.UserID, now.UTC()).First(&token).Error; err != nil {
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
	if ticket.Kind == remoteSessionKindProxy && !remoteProxyPermissions(p, ticket.Protocol) {
		return nil, errForbidden()
	}
	if err := s.hasPermOnAgentFor(ctx, p, ticket.AgentID); err != nil {
		return nil, err
	}
	if ticket.Kind == remoteSessionKindProxy {
		if err := s.requireNoRemoteConsent(ctx, ticket.AgentID); err != nil {
			return nil, err
		}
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
	authorize          func(string) bool
	// allowPrivateDesktop: the requester holds can_use_terminal.
	allowPrivateDesktop bool
	consent             func(context.Context) (remoteConsent, error)
	requester           string
	userID              int64
	revalidateEvery     time.Duration
}

func (s *Server) remoteSession(w *wsConn, session remoteSession) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteSessionTTL)
	defer cancel()
	opened := time.Now()
	var endReason atomic.Value
	endReason.Store("connection_closed")
	started := false
	var joined *remoteLive // set when this browser watches another session
	defer func() {
		if !started {
			return
		}
		reason := endReason.Load().(string)
		if ctx.Err() == context.DeadlineExceeded {
			reason = "session_expired"
		}
		auditCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		details := map[string]any{"reason": reason, "duration_seconds": int64(time.Since(opened).Seconds())}
		if joined != nil {
			// A viewer leaving is its own audit event; the watched session goes on.
			details["joined_session_id"] = joined.sessionID
			s.recordRemoteAction(auditCtx, session, "session_left", details)
			return
		}
		s.recordRemoteAction(auditCtx, session, "session_ended", details)
	}()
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
					endReason.Store("authorization_revoked")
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

	live := newRemoteLive(session.agentID, session.sessionID, session.userID, false, func(fn string, payload map[string]string) error {
		pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
		defer pcancel()
		return stream.Publish(pctx, session.agentID, map[string]any{"func": fn, "payload": payload})
	})
	live.ownerName = session.requester
	var stopOnce sync.Once
	stop := func() {
		if joined != nil {
			return // a viewer leaving must not end the shared session
		}
		stopOnce.Do(func() {
			pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer pcancel()
			// Authorization cancellation closes the stream before the stop command.
			_ = s.NATS.Publish(pctx, session.agentID, map[string]any{"func": "remote_session_stop", "payload": map[string]string{"session_id": session.sessionID}}, 5*time.Second)
		})
	}
	defer stop()

	// Vor bestätigter Einwilligung verlässt nichts vom Agent den Server.
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	var clipboardPull, binaryMode atomic.Bool
	var lastPicture atomic.Uint64
	err = stream.Subscribe(session.agentID+".remote."+session.sessionID, func(value any) {
		frame, ok := validRemoteAgentFrame(value)
		if !ok {
			return
		}
		select {
		case <-released:
		case <-ctx.Done():
			return
		}
		if remotePrivateDesktop(frame) && !session.allowPrivateDesktop {
			// Mode auto may fall back to the private desktop on the agent.
			endReason.Store("terminal_permission_required")
			_ = w.send(fiber.Map{"action": "error", "code": "terminal_permission_required", "message": remoteTerminalRequiredMessage})
			w.ws.Close()
			return
		}
		if frame["action"] == "clipboard" && !clipboardPull.CompareAndSwap(true, false) {
			return // Clipboard crosses the trust boundary only after an explicit pull.
		}
		if frame["action"] == "end" {
			endReason.CompareAndSwap("connection_closed", "agent_ended")
		}
		if frame["code"] == "consent_session_changed" {
			endReason.Store("consent_session_changed")
		}
		switch frame["action"] {
		case "frame", "tiles", "video":
			seq, _ := remoteSeq(frame["seq"])
			lastPicture.Store(seq)
		}
		if w.sendRemote(frame, binaryMode.Load()) != nil || frame["action"] == "end" {
			w.ws.Close()
		}
		live.observe(frame)
	})
	if err != nil {
		w.send(fiber.Map{"action": "error", "code": "transport_unavailable", "message": "Remote control transport is unavailable."})
		return
	}

	policy := remoteConsent{Mode: "off"}
	var pingPending atomic.Bool
	selectableSessions := map[int64]bool{}
	ackNegotiated, lastAck, lastAckAt := false, uint64(0), time.Time{}
	defer func() {
		if joined != nil {
			return
		}
		_ = live.releaseHeld()
		s.unregisterRemoteLive(live)
	}()
	for {
		content, ok, err := w.receive()
		if err != nil || !ok {
			return
		}
		action := jsonString(content["action"])
		if joined != nil && joined.viewOnly() && !remoteViewerAction(action) {
			// Watching a technician's session: nothing but liveness, key frames and leaving
			// reaches the device, whatever the viewer's role would otherwise allow.
			continue
		}
		permission := remoteActionPermission(action)
		if action == "input" && remoteReleaseInput(content["event"]) {
			// Releasing held keys remains safe after input permission is revoked.
			permission = ""
			content["event"] = json.RawMessage(`{"type":"release"}`)
		}
		if permission != "" && session.authorize != nil && !session.authorize(permission) {
			endReason.Store("action_denied")
			s.recordRemoteAction(ctx, session, "action_denied", map[string]any{"action": action})
			w.send(fiber.Map{"action": "error", "code": "permission_denied", "message": "Your role does not allow this remote action."})
			return
		}
		payload := map[string]string{"session_id": session.sessionID}
		fn := ""
		switch action {
		case "ping":
			nonce, valid := remoteInteger(content["nonce"], 0, 1<<53)
			if valid && pingPending.CompareAndSwap(false, true) {
				go func(nonce int64) {
					defer pingPending.Store(false)
					probeCtx, done := context.WithTimeout(ctx, 5*time.Second)
					defer done()
					reply, probeErr := s.NATS.Request(probeCtx, session.agentID, map[string]any{"func": "ping"}, 5*time.Second)
					if ctx.Err() != nil {
						return
					}
					response := fiber.Map{"action": "pong", "nonce": nonce}
					if probeErr != nil || reply != "pong" {
						response["error"] = "agent_timeout"
					}
					w.send(response)
				}(nonce)
			}
			continue
		case "sessions":
			if started {
				continue
			}
			selectableSessions = map[int64]bool{}
			if !s.recordRemoteAction(ctx, session, "sessions", nil) {
				return
			}
			requestCtx, done := context.WithTimeout(ctx, 10*time.Second)
			reply, requestErr := s.NATS.Request(requestCtx, session.agentID, map[string]any{"func": "remote_desktop_sessions"}, 10*time.Second)
			done()
			if requestErr != nil {
				w.send(fiber.Map{"action": "error", "code": "sessions_unavailable", "message": "Windows session enumeration is unavailable; the agent may be offline or require an update."})
				continue
			}
			frame, valid := remoteDesktopSessionsReply(reply)
			if !valid {
				w.send(fiber.Map{"action": "error", "code": "sessions_unavailable", "message": "The agent did not return a valid Windows session list."})
				continue
			}
			for _, row := range frame["sessions"].([]fiber.Map) {
				selectableSessions[row["id"].(int64)] = row["selectable"].(bool)
			}
			w.send(frame)
			continue
		case "start":
			if started {
				continue
			}
			v2, valid := remoteStartOptions(content)
			if !valid {
				w.send(fiber.Map{"action": "error", "code": "invalid_stream", "message": "Invalid remote stream options."})
				continue
			}
			binaryMode.Store(v2.binary)
			if raw, exists := content["join_session_id"]; exists {
				target := s.remoteLiveSession(jsonString(raw))
				if target == nil || target.agentID != session.agentID || target.sessionID == session.sessionID || !target.joinAllowed(session.userID) {
					w.send(fiber.Map{"action": "error", "code": "join_unavailable", "message": "The remote session cannot be joined."})
					continue
				}
				if target.privateDesktop() && !session.allowPrivateDesktop {
					w.send(fiber.Map{"action": "error", "code": "terminal_permission_required", "message": remoteTerminalRequiredMessage})
					continue
				}
				if !s.recordRemoteAction(ctx, session, "session_joined", map[string]any{"joined_session_id": target.sessionID}) {
					return
				}
				viewer := &remoteViewer{w: w, binary: v2.binary, userID: session.userID, username: session.requester}
				ready, state, ok := target.join(viewer)
				if !ok { // the cap filled up since the check above
					w.send(fiber.Map{"action": "error", "code": "join_unavailable", "message": "The remote session cannot be joined."})
					return
				}
				defer target.leave(viewer)
				joined, started = target, true
				if ready != nil {
					w.send(ready)
				}
				w.send(fiber.Map{"action": "control_state", "state": state, "actor": remoteControlActor(target), "by": "", "owner": target.ownerName, "view_only": target.viewOnly()})
				target.keyframe(time.Now())
				continue
			}
			if raw, exists := content["desktop_mode"]; exists {
				mode := jsonString(raw)
				if !validRemoteDesktopMode(mode) {
					w.send(fiber.Map{"action": "error", "code": "invalid_desktop_mode", "message": "Invalid desktop mode."})
					continue
				}
				if mode == "private" && !session.allowPrivateDesktop {
					w.send(fiber.Map{"action": "error", "code": "terminal_permission_required", "message": remoteTerminalRequiredMessage})
					continue
				}
				if mode != "auto" {
					check, done := context.WithTimeout(ctx, 5*time.Second)
					reply, err := s.NATS.Request(check, session.agentID, map[string]any{"func": "remote_preflight", "payload": map[string]string{"desktop_mode": mode}}, 5*time.Second)
					done()
					if err != nil || !remotePreflightAllowsMode(reply, mode) {
						w.send(fiber.Map{"action": "error", "code": "desktop_mode_unavailable", "message": "The selected desktop mode is unavailable; refresh the connection check or update the agent."})
						continue
					}
				}
				payload["desktop_mode"] = mode
			}
			width, height, dpr, valid := remoteDisplay(content)
			if !valid {
				w.send(fiber.Map{"action": "error", "code": "invalid_display", "message": "Invalid remote display dimensions."})
				continue
			}
			if raw, exists := content["e2e_pub"]; exists {
				key := jsonString(raw)
				if !validRemoteE2EKey(key) {
					w.send(fiber.Map{"action": "error", "code": "invalid_e2e_key", "message": "Invalid end-to-end key."})
					continue
				}
				payload["e2e_pub"] = key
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
			if raw, exists := content["windows_session_id"]; exists {
				selected, valid := remoteInteger(raw, 1, 4294967294)
				if !valid || !selectableSessions[selected] {
					w.send(fiber.Map{"action": "error", "code": "invalid_session", "message": "Invalid Windows session selection."})
					continue
				}
				if !s.recordRemoteAction(ctx, session, "start_session", map[string]any{"windows_session_id": selected}) {
					return
				}
				payload["windows_session_id"] = strconv.FormatInt(selected, 10)
			}
			var permitted bool
			if policy, permitted = s.checkRemoteConsent(ctx, w.send, session); !permitted {
				return
			}
			if policy.Mode == "off" {
				if !s.recordRemoteStart(ctx, session) {
					return
				}
				release()
			} else {
				policy.apply(payload, session.requester)
			}
			fn = "remote_session_start"
			payload["mode"] = "control"
			payload["width"] = strconv.FormatInt(width, 10)
			payload["height"] = strconv.FormatInt(height, 10)
			payload["dpr"] = strconv.FormatFloat(dpr, 'f', -1, 64)
			payload["displays"] = strconv.FormatInt(displays, 10)
			if v2.stream != "" {
				payload["stream"] = v2.stream
			}
			if v2.ackSet {
				payload["ack"] = "0"
				if v2.ack {
					payload["ack"] = "1"
				}
			}
			ackNegotiated = v2.ack
			live.consent = policy.Mode
		case "input":
			if !started || len(content["event"]) == 0 || len(content["event"]) > remoteMaxInputBytes || jsonType(content["event"]) != "dict" {
				continue
			}
			var event map[string]any
			if json.Unmarshal(content["event"], &event) != nil || len(event) == 0 {
				continue
			}
			if raw, exists := event["id"]; exists {
				if id, ok := raw.(string); !ok || !remoteTokenID.MatchString(id) {
					continue
				}
			}
			if event["type"] == "enc" {
				// End-to-end keyboard event: shape only, the agent decrypts it.
				if sealed, ok := event["d"].(string); !ok || len(event) != 2 || !validRemoteSealed(sealed, remoteMaxInputBytes) {
					continue
				}
			}
			if joined != nil {
				if err := joined.input(remoteControlHuman, event); err != nil {
					w.send(remoteControlError(err))
				}
				continue
			}
			if err := live.admit(remoteControlHuman, event); err != nil {
				w.send(remoteControlError(err))
				continue
			}
			encoded, err := json.Marshal(event)
			if err != nil {
				continue
			}
			fn, payload["event"] = "remote_session_input", string(encoded)
		case "resize", "quality":
			if !started || joined != nil {
				continue
			}
			width, height, dpr, valid := remoteDisplay(content)
			if !valid {
				continue
			}
			if action == "quality" {
				fps, valid := remoteInteger(content["fps"], 1, 30)
				if !valid {
					continue
				}
				payload["fps"] = strconv.FormatInt(fps, 10)
			}
			fn = "remote_session_resize"
			payload["width"] = strconv.FormatInt(width, 10)
			payload["height"] = strconv.FormatInt(height, 10)
			payload["dpr"] = strconv.FormatFloat(dpr, 'f', -1, 64)
		case "display":
			if !started || joined != nil {
				continue
			}
			monitorID, valid := remoteInteger(content["monitor_id"], -1, 15)
			if !valid {
				continue
			}
			fn = "remote_session_display"
			payload["monitor_id"] = strconv.FormatInt(monitorID, 10)
		case "shortcut":
			if !started || joined != nil {
				continue
			}
			name := jsonString(content["name"])
			if !remoteShortcutAllowed(name) {
				continue
			}
			if strings.HasPrefix(name, "windows_") {
				requestID := jsonString(content["request_id"])
				if _, err := uuid.Parse(requestID); err != nil {
					continue
				}
				payload["request_id"] = requestID
			}
			if !s.recordRemoteAction(ctx, session, "shortcut", map[string]any{"name": name}) {
				return
			}
			fn = "remote_session_shortcut"
			payload["name"] = name
		case "clipboard":
			if !started || joined != nil {
				continue
			}
			operation := jsonString(content["operation"])
			switch operation {
			case "push":
				if raw, exists := content["text_enc"]; exists {
					// Relayed opaque; GCM adds no padding, so the audit still gets the exact size.
					sealed := jsonString(raw)
					if _, plain := content["text"]; plain || !validRemoteSealed(sealed, remoteMaxClipboardEnc) {
						continue
					}
					if !s.recordRemoteAction(ctx, session, "clipboard_push", map[string]any{"bytes": remoteSealedSize(sealed), "e2e": true}) {
						return
					}
					fn, payload["text_enc"] = "remote_session_clipboard_set", sealed
					break
				}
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
		case "resolution":
			if !started || joined != nil {
				continue
			}
			if _, valid := remoteInteger(content["monitor_id"], -1, 15); !valid || !remoteDisplayModePattern.MatchString(jsonString(content["mode"])) {
				w.send(fiber.Map{"action": "error", "code": "invalid_resolution", "message": "Ungültige Auflösung."})
				continue
			}
			// The agent offers no RPC to change the display mode yet (remote_session_display
			// only switches monitors); nothing is sent, so nothing is audited.
			w.send(fiber.Map{"action": "error", "code": "resolution_unsupported", "message": "Der Agent kann die Bildschirmauflösung noch nicht ändern; bitte den Agent aktualisieren."})
			continue
		case "display_modes", "display_mode":
			// Only the controlling browser of its own session; viewers who joined never change the device.
			if !started || joined != nil {
				continue
			}
			if !live.capability("display_modes") {
				w.send(fiber.Map{"action": "error", "code": "resolution_unsupported", "message": "Der Agent kann die Bildschirmauflösung noch nicht ändern; bitte den Agent aktualisieren."})
				continue
			}
			payload["op"] = "list"
			if action == "display_mode" {
				details := map[string]any{"op": "restore"}
				if string(content["restore"]) == "true" {
					payload["op"] = "restore"
				} else {
					width, wok := remoteInteger(content["width"], 640, 7680)
					height, hok := remoteInteger(content["height"], 480, 4320)
					if !wok || !hok {
						w.send(fiber.Map{"action": "error", "code": "invalid_resolution", "message": "Ungültige Auflösung."})
						continue
					}
					payload["op"], payload["width"], payload["height"] = "set", strconv.FormatInt(width, 10), strconv.FormatInt(height, 10)
					details = map[string]any{"op": "set", "width": width, "height": height}
				}
				switch live.controlState() {
				case remoteControlHuman:
				case remoteControlAI:
					w.send(remoteControlError(errRemoteControlAI))
					continue
				default:
					w.send(remoteControlError(errRemoteControlPaused))
					continue
				}
				if !s.recordRemoteAction(ctx, session, "display_mode", details) {
					return
				}
			}
			fn = "remote_session_display_mode"
		case "ack":
			if !started || !ackNegotiated || joined != nil {
				continue
			}
			seq, valid := remoteInteger(content["seq"], 0, 1<<53)
			now := time.Now()
			// Acks must move forward, name a picture already sent, and stay under 100/s.
			if !valid || uint64(seq) <= lastAck || uint64(seq) > lastPicture.Load() || now.Sub(lastAckAt) < 10*time.Millisecond {
				continue
			}
			lastAck, lastAckAt = uint64(seq), now
			fn, payload["seq"] = "remote_session_ack", strconv.FormatInt(seq, 10)
		case "keyframe":
			if !started {
				continue
			}
			target := live
			if joined != nil {
				target = joined
			}
			target.keyframe(time.Now())
			continue
		case "control":
			if !started {
				continue
			}
			target := live
			if joined != nil {
				target = joined
			}
			state := jsonString(content["state"])
			if state != "pause" && state != "resume" && state != "takeover" && state != "return" {
				continue
			}
			// Pausing is a safety stop for every viewer; handing control on needs input rights.
			if state != "pause" && session.authorize != nil && !session.authorize("can_remote_input") {
				w.send(fiber.Map{"action": "error", "code": "permission_denied", "message": "Your role does not allow this remote action."})
				continue
			}
			if !s.recordRemoteAction(ctx, session, "control_"+state, map[string]any{"session_id": target.sessionID}) {
				return
			}
			target.control(state, "user", session.requester)
			continue
		case "stop":
			endReason.Store("user_stopped")
			if joined == nil {
				_ = live.releaseHeld()
			}
			stop()
			return
		default:
			w.send(fiber.Map{"action": "error", "code": "unknown_action", "message": "Unknown remote control action."})
			continue
		}
		if fn == "remote_session_start" {
			wait := 45 * time.Second
			if policy.Mode != "off" {
				wait += time.Duration(policy.TimeoutSeconds) * time.Second
				w.send(fiber.Map{"action": "status", "state": "consent_pending", "timeout_seconds": policy.TimeoutSeconds, "message": "Warte auf die Einwilligung am Gerät …"})
			}
			requestCtx, done := context.WithTimeout(ctx, wait)
			reply, requestErr := s.NATS.Request(requestCtx, session.agentID, map[string]any{"func": fn, "payload": payload}, wait)
			done()
			if policy.Mode != "off" && requestErr != nil {
				s.recordRemoteAction(ctx, session, "consent_unconfirmed", nil)
			}
			if requestErr != nil {
				w.send(fiber.Map{"action": "error", "code": "start_unavailable", "message": "Agent startup was not acknowledged. Check agent connectivity and desktop-helper availability."})
				return // uncertain startup must be stopped before another attempt
			}
			failure := remoteStartFailure(reply, session.sessionID)
			if policy.Mode != "off" {
				result, allowed := policy.result(reply)
				if failure != nil && result == "unconfirmed" {
					w.send(failure) // Scheiterte schon vor der Abfrage, z. B. Sitzung bereits aktiv.
					continue
				}
				if !s.recordRemoteAction(ctx, session, "consent_"+result, map[string]any{"requester": session.requester, "timeout_seconds": policy.TimeoutSeconds}) {
					return
				}
				if !allowed {
					w.send(remoteConsentFailure(result))
					return // stop() beendet eine trotzdem gestartete Sitzung
				}
				if failure == nil {
					if !s.recordRemoteStart(ctx, session) {
						return
					}
					w.send(fiber.Map{"action": "status", "state": "consent_" + result, "message": remoteConsentGranted(result)})
					release()
				}
			}
			if failure != nil {
				w.send(failure)
				continue
			}
			started = true
			live.join(&remoteViewer{w: w, binary: binaryMode.Load(), owner: true, userID: session.userID, username: session.requester})
			s.registerRemoteLive(live)
			continue
		}
		pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
		err = stream.Publish(pctx, session.agentID, map[string]any{"func": fn, "payload": payload})
		pcancel()
		if err != nil {
			endReason.Store("transport_unavailable")
			if fn == "remote_session_clipboard_get" {
				clipboardPull.Store(false)
			}
			return
		}
	}
}

func (s *Server) recordRemoteStart(ctx context.Context, session remoteSession) bool {
	if session.record == nil {
		return true
	}
	if err := session.record(ctx); err != nil {
		s.Logger.Error("remote session audit failed", "error_type", fmt.Sprintf("%T", err))
		return false
	}
	return true
}

// remoteViewerAction lists what a view-only viewer may send.
func remoteViewerAction(action string) bool {
	return action == "ping" || action == "keyframe" || action == "stop"
}

func remoteActionPermission(action string) string {
	switch action {
	case "input", "shortcut", "resolution", "display_modes", "display_mode":
		return "can_remote_input"
	case "clipboard":
		return "can_remote_clipboard"
	default:
		return ""
	}
}

func remoteReleaseInput(raw json.RawMessage) bool {
	var event struct {
		Type string `json:"type"`
	}
	return len(raw) <= remoteMaxInputBytes && json.Unmarshal(raw, &event) == nil && event.Type == "release"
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
		"ctrl_z", "ctrl_y", "ctrl_s", "ctrl_f", "ctrl_p", "ctrl_tab", "ctrl_shift_tab", "alt_shift_tab",
		"windows_task_manager", "windows_control_panel", "windows_registry_editor", "windows_device_manager",
		"windows_event_viewer", "windows_services", "windows_computer_management", "windows_disk_management",
		"windows_system_information", "windows_system_properties", "windows_network_connections",
		"windows_programs_features", "windows_settings", "windows_file_explorer", "windows_resource_monitor":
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

// validRemoteE2EKey accepts a base64 uncompressed P-256 point (65 bytes, 0x04 prefix);
// the endpoints check that it lies on the curve.
func validRemoteE2EKey(key string) bool {
	raw, err := base64.StdEncoding.DecodeString(key)
	return err == nil && len(raw) == 65 && raw[0] == 4
}

// validRemoteSealed checks only the shape of an end-to-end value, never its content.
func validRemoteSealed(sealed string, max int) bool {
	if len(sealed) > max {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(sealed)
	return err == nil && len(raw) >= remoteE2EOverhead
}

func remoteSealedSize(sealed string) int {
	return base64.StdEncoding.DecodedLen(len(sealed)) - strings.Count(sealed, "=") - remoteE2EOverhead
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
	if action == "status" || action == "error" {
		if raw, exists := input["request_id"]; exists {
			id, ok := raw.(string)
			if _, err := uuid.Parse(id); !ok || err != nil {
				return nil, false
			}
			out["request_id"] = id
		}
	}
	switch action {
	case "ready":
		for _, key := range []string{"desktop_mode", "desktop_backend"} {
			if value, exists := input[key]; exists {
				text, valid := remoteSessionText(value, 64)
				if !valid {
					return nil, false
				}
				out[key] = text
			}
		}
		if supported, ok := input["text_input"].(bool); ok && supported {
			out["text_input"] = true
		}
		if supported, ok := input["windows_tools"].(bool); ok && supported {
			out["windows_tools"] = true
		}
		if raw, exists := input["e2e_pub"]; exists {
			key, ok := raw.(string)
			if !ok || !validRemoteE2EKey(key) {
				return nil, false
			}
			out["e2e_pub"] = key
		}
		if fps, valid := remoteNumber(input["max_fps"], 1, 30); valid {
			out["max_fps"] = fps
		}
		monitors, selected, exists, valid := validRemoteMonitors(input)
		if !valid {
			return nil, false
		}
		if exists {
			out["monitors"], out["selected_monitor"] = monitors, selected
		}
		if raw, exists := input["stream_caps"]; exists {
			caps, valid := remoteStreamCaps(raw)
			if !valid {
				return nil, false
			}
			out["stream_caps"] = caps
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
		for _, key := range []string{"w", "h"} {
			if raw, exists := input[key]; exists {
				size, valid := remoteNumber(raw, 1, remoteMaxImageEdge)
				if !valid {
					return nil, false
				}
				out[key] = size
			}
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
		if sealed, ok := input["text_enc"].(string); ok {
			if _, plain := input["text"]; plain || !validRemoteSealed(sealed, remoteMaxClipboardEnc) {
				return nil, false
			}
			out["text_enc"] = sealed
			break
		}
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
		if !validRemoteStreamFrame(action, input, out) {
			return nil, false
		}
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

// Return only bounded, typed fields across the agent-to-browser trust boundary.
func remoteDesktopSessionsReply(reply any) (fiber.Map, bool) {
	input, ok := reply.(map[string]any)
	if !ok || input["status"] != "ok" {
		return nil, false
	}
	items, ok := input["sessions"].([]any)
	if !ok || len(items) > 128 {
		return nil, false
	}
	console, ok := remoteNumber(input["console_session_id"], 0, 4294967295)
	if !ok {
		return nil, false
	}
	rows := make([]fiber.Map, 0, len(items))
	seen := map[int64]bool{}
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		id, idOK := remoteNumber(row["id"], 0, 4294967294)
		user, userOK := remoteSessionText(row["username"], 256)
		station, stationOK := remoteSessionText(row["station"], 256)
		state, stateOK := remoteSessionText(row["state"], 64)
		protocol, protocolOK := remoteSessionText(row["protocol"], 64)
		selectable, selectableOK := row["selectable"].(bool)
		if !idOK || seen[id] || !userOK || !stationOK || !stateOK || !protocolOK || !selectableOK || (id == 0 && selectable) {
			return nil, false
		}
		seen[id] = true
		rows = append(rows, fiber.Map{"id": id, "username": user, "station": station, "state": state, "protocol": protocol, "selectable": selectable})
	}
	return fiber.Map{"action": "sessions", "status": "ok", "sessions": rows, "console_session_id": console}, true
}
func remoteSessionText(raw any, max int) (string, bool) {
	value, ok := raw.(string)
	return value, ok && len(value) <= max && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}
func remoteStartFailure(reply any, sessionID string) fiber.Map {
	row, ok := reply.(map[string]any)
	if ok && row["status"] == "started" && row["session_id"] == sessionID {
		return nil
	}
	code, message := "agent_start_failed", "The agent rejected remote desktop startup."
	if ok {
		if text, valid := remoteSessionText(row["message"], remoteMaxStatusLength); valid && strings.TrimSpace(text) != "" {
			message = text
		}
		if text, valid := remoteSessionText(row["code"], 64); valid && strings.TrimSpace(text) != "" {
			code = text
		}
		if row["status"] == "unsupported" {
			code = "unsupported"
			message = "Remote desktop is not supported by this agent."
		}
	}
	return fiber.Map{"action": "error", "code": code, "message": message}
}

var remoteDisplayModePattern = regexp.MustCompile(`^[1-9][0-9]{2,4}x[1-9][0-9]{2,4}$`)

type remoteStartV2 struct {
	stream      string
	ack, ackSet bool
	binary      bool
}

// remoteStartOptions reads the optional stream v2 fields of a start request.
func remoteStartOptions(content map[string]json.RawMessage) (remoteStartV2, bool) {
	var out remoteStartV2
	if raw, exists := content["stream"]; exists {
		out.stream = jsonString(raw)
		if out.stream != "jpeg" && out.stream != "tiles" && out.stream != "h264" {
			return out, false
		}
	}
	if raw, exists := content["ack"]; exists {
		if json.Unmarshal(raw, &out.ack) != nil {
			return out, false
		}
		out.ackSet = true
	}
	if raw, exists := content["binary"]; exists && json.Unmarshal(raw, &out.binary) != nil {
		return out, false
	}
	return out, true
}

func remoteControlActor(live *remoteLive) string {
	if live.ai {
		return "mcp"
	}
	return "user"
}

func remoteControlError(err error) fiber.Map {
	if errors.Is(err, errRemoteControlAI) {
		return fiber.Map{"action": "error", "code": "control_ai_active", "message": "Der QDT-Assistent steuert gerade; zuerst übernehmen."}
	}
	return fiber.Map{"action": "error", "code": "control_paused", "message": "Die Steuerung ist pausiert."}
}
