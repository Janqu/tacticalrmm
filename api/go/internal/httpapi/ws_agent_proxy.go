package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/net/websocket"
)

const remoteProxyChunkSize = 32 << 10

func (s *Server) registerAgentRemoteProxyWS(app *fiber.App, origins []string) {
	if !s.RemoteProxyEnabled {
		return
	}
	app.Get("/ws/agent/:agent_id/remote-proxy/:session_id/", func(c fiber.Ctx) error {
		return s.agentRemoteProxyWS(c, origins)
	})
}

func (s *Server) agentRemoteProxyWS(c fiber.Ctx, origins []string) error {
	id, sessionID, err := remoteSessionRoute(c)
	if err != nil {
		return err
	}
	parsed, err := uuid.Parse(sessionID)
	if err != nil || parsed.String() != sessionID {
		return errForbidden()
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	if !remoteOriginAllowed(c.Get("Origin"), origins) {
		return errForbidden()
	}
	ticket, ok := s.claimRemoteSessionTicketKind(sessionID, id, remoteSessionKindProxy, time.Now())
	if !ok {
		return errForbidden()
	}
	p, err := s.remoteSessionPrincipal(c.Context(), ticket, time.Now())
	if err != nil {
		return errForbidden()
	}
	username, ip := p.User.Username, strings.Clone(c.IP())
	protocol := ""
	if ticket.Protocol == "rdp" {
		protocol = "guacamole"
	}
	return wsUpgradeProtocol(c, origins, protocol, func(w *wsConn) {
		s.remoteProxySession(w, ticket, username, ip)
	})
}

func (s *Server) remoteProxySession(w *wsConn, ticket remoteSessionTicket, username, ip string) {
	if !s.reserveRemoteProxy(ticket) {
		return
	}
	defer s.releaseRemoteProxy(ticket)
	ctx, cancel := context.WithTimeout(context.Background(), remoteSessionTTL)
	defer cancel()
	auditCtx, auditCancel := context.WithTimeout(ctx, 10*time.Second)
	defer auditCancel()
	if err := audit.Write(s.DB.WithContext(auditCtx), audit.Entry{Username: username, Agent: &ticket.Hostname, AgentID: &ticket.AgentID,
		Action: "remote_proxy_session", ObjectType: "agent", Message: username + " initiated a " + ticket.Protocol + " session to " + ticket.Hostname + ".",
		DebugInfo: map[string]any{"ip": ip, "transport": "go_agent", "protocol": ticket.Protocol, "port": ticket.Port}}); err != nil {
		s.Logger.Error("remote proxy audit failed", "error_type", fmt.Sprintf("%T", err))
		return
	}
	opened := time.Now()
	var endReason atomic.Value
	endReason.Store("connection_closed")
	defer func() {
		reason := endReason.Load().(string)
		if ctx.Err() == context.DeadlineExceeded {
			reason = "session_expired"
		}
		endCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if err := audit.Write(s.DB.WithContext(endCtx), audit.Entry{Username: username, Agent: &ticket.Hostname, AgentID: &ticket.AgentID,
			Action: "remote_session_action", ObjectType: "agent", Message: username + " used session_ended during a " + ticket.Protocol + " session to " + ticket.Hostname + ".",
			AfterValue: map[string]any{"reason": reason, "duration_seconds": int64(time.Since(opened).Seconds())},
			DebugInfo:  map[string]any{"ip": ip, "transport": "go_agent", "protocol": ticket.Protocol, "port": ticket.Port, "session_id": ticket.ID}}); err != nil {
			s.Logger.Error("remote proxy end audit failed", "error_type", fmt.Sprintf("%T", err))
		}
	}()
	if ticket.Protocol == "rdp" {
		s.remoteRDPSession(ctx, w, ticket)
		return
	}
	stream, err := s.NATS.OpenStream(ctx)
	if err != nil {
		return
	}
	defer stream.Close()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			stopCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
			defer done()
			_ = s.NATS.Publish(stopCtx, ticket.AgentID, map[string]any{"func": "remote_tunnel_stop", "payload": map[string]string{"session_id": ticket.ID, "capability": ticket.Capability}}, 5*time.Second)
		})
	}
	defer stop()

	var incoming uint64
	if err := stream.Subscribe(ticket.AgentID+".remote."+ticket.ID, func(value any) {
		frame, ok := value.(map[string]any)
		if ok && frame["action"] == "tcp_closed" && frame["capability"] == ticket.Capability {
			endReason.Store("agent_closed")
			cancel()
			w.ws.Close()
			return
		}
		seq, seqOK := proxySequence(frame["seq"])
		encoded, dataOK := frame["data"].(string)
		data, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if !ok || frame["action"] != "tcp_data" || frame["capability"] != ticket.Capability || !seqOK || seq != incoming+1 || !dataOK || decodeErr != nil || len(data) == 0 || len(data) > remoteProxyChunkSize {
			cancel()
			w.ws.Close()
			return
		}
		incoming = seq
		if w.sendBinary(data) != nil {
			cancel()
		}
	}); err != nil {
		return
	}
	reply, err := s.NATS.Request(ctx, ticket.AgentID, map[string]any{"func": "remote_tunnel_start", "payload": map[string]string{"session_id": ticket.ID, "protocol": ticket.Protocol, "capability": ticket.Capability}}, 8*time.Second)
	ready, _ := reply.(map[string]any)
	if err != nil || ready["status"] != "ready" || ready["session_id"] != ticket.ID || ready["protocol"] != ticket.Protocol {
		return
	}

	go func() {
		ticker := time.NewTicker(remoteRevalidateEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				w.ws.Close()
				return
			case <-ticker.C:
				check, done := context.WithTimeout(ctx, 10*time.Second)
				err := func() error { _, err := s.remoteSessionPrincipal(check, ticket, time.Now()); return err }()
				done()
				if err != nil {
					endReason.Store("access_revoked")
					cancel()
					w.ws.Close()
					return
				}
			}
		}
	}()

	var outgoing uint64
	for {
		w.ws.PayloadType = websocket.BinaryFrame
		var data []byte
		if err := websocket.Message.Receive(w.ws, &data); err != nil {
			return
		}
		if len(data) == 0 || len(data) > remoteProxyChunkSize {
			return
		}
		outgoing++
		if err := stream.Publish(ctx, ticket.AgentID, map[string]any{"func": "remote_tunnel_data", "payload": map[string]string{
			"session_id": ticket.ID, "capability": ticket.Capability, "seq": strconv.FormatUint(outgoing, 10), "data": base64.StdEncoding.EncodeToString(data),
		}}); err != nil {
			return
		}
	}
}

func (s *Server) remoteRDPSession(ctx context.Context, w *wsConn, ticket remoteSessionTicket) {
	control, err := s.Guacd.Dial(ctx)
	if err != nil {
		return
	}
	defer control.Close()
	stopControl := context.AfterFunc(ctx, func() {
		control.Close()
		w.ws.Close()
	})
	defer stopControl()
	peer, ok := control.RemoteAddr().(*net.TCPAddr)
	if !ok || peer.IP == nil {
		return
	}
	listener, err := newOneShotListener(s.RemoteTunnelBind, []net.IP{peer.IP}, guacamoleHandshakeTTL)
	if err != nil {
		return
	}
	defer listener.Close()
	stopListener := context.AfterFunc(ctx, func() { listener.Close() })
	defer stopListener()
	relayDone := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptOne()
		if err == nil {
			err = s.remoteAgentTCPRelay(ctx, ticket, conn)
		}
		relayDone <- err
	}()
	go func() {
		ticker := time.NewTicker(remoteRevalidateEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, err := s.remoteSessionPrincipal(check, ticket, time.Now())
				cancel()
				if err != nil {
					control.Close()
					w.ws.Close()
					return
				}
			}
		}
	}()
	address := listener.Addr().(*net.TCPAddr)
	connectionID, reader, err := guacdRDPHandshake(ctx, control, address.IP.String(), address.Port, ticket.RDPCredentials)
	ticket.RDPCredentials = rdpCredentials{}
	if err != nil {
		return
	}
	var ready strings.Builder
	if writeGuacamoleInstruction(&ready, []string{"", connectionID}) != nil || w.sendText(ready.String()) != nil {
		return
	}
	controlOutput := make(chan error, 1)
	go func() {
		buffer := make([]byte, remoteProxyChunkSize)
		for {
			n, err := reader.Read(buffer)
			if n > 0 && w.sendText(string(buffer[:n])) != nil {
				controlOutput <- io.ErrClosedPipe
				return
			}
			if err != nil {
				controlOutput <- err
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-relayDone:
			return
		case <-controlOutput:
			return
		default:
		}
		var instruction string
		if err := websocket.Message.Receive(w.ws, &instruction); err != nil || len(instruction) == 0 || len(instruction) > remoteMaxInputBytes {
			return
		}
		instructionReader := bufio.NewReader(strings.NewReader(instruction))
		parsed, err := readGuacamoleInstruction(instructionReader)
		_, trailingErr := instructionReader.ReadByte()
		if err != nil || trailingErr != io.EOF || len(parsed) == 0 || !rdpClientOpcodeAllowed(parsed[0]) {
			return
		}
		if parsed[0] == "" {
			if len(parsed) != 3 || parsed[1] != "ping" || w.sendText(instruction) != nil {
				return
			}
			continue
		}
		if !validRDPClientInstruction(parsed) {
			return
		}
		var canonical strings.Builder
		if writeGuacamoleInstruction(&canonical, parsed) != nil {
			return
		}
		if err := control.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if _, err := io.WriteString(control, canonical.String()); err != nil {
			return
		}
	}
}

func rdpClientOpcodeAllowed(opcode string) bool {
	switch opcode {
	case "", "sync", "mouse", "key", "size", "disconnect":
		return true
	default:
		return false
	}
}

func validRDPClientInstruction(elements []string) bool {
	if len(elements) == 0 || !rdpClientOpcodeAllowed(elements[0]) {
		return false
	}
	unsigned := func(value string, maximum uint64) bool {
		n, err := strconv.ParseUint(value, 10, 64)
		return err == nil && n <= maximum
	}
	switch elements[0] {
	case "":
		return len(elements) == 3 && elements[1] == "ping" && unsigned(elements[2], 1<<63-1)
	case "sync":
		return len(elements) == 2 && unsigned(elements[1], 1<<63-1)
	case "mouse":
		return len(elements) == 4 && unsigned(elements[1], 7680) && unsigned(elements[2], 4320) && unsigned(elements[3], 31)
	case "key":
		return len(elements) == 3 && unsigned(elements[1], 1<<32-1) && (elements[2] == "0" || elements[2] == "1")
	case "size":
		return len(elements) == 3 && positiveBounded(elements[1], 7680) && positiveBounded(elements[2], 4320)
	case "disconnect":
		return len(elements) == 1
	default:
		return false
	}
}

func positiveBounded(value string, maximum uint64) bool {
	n, err := strconv.ParseUint(value, 10, 64)
	return err == nil && n > 0 && n <= maximum
}

func (s *Server) reserveRemoteProxy(ticket remoteSessionTicket) bool {
	state := s.state()
	state.proxyMu.Lock()
	defer state.proxyMu.Unlock()
	if state.proxyTotal >= 64 || state.proxyUser[ticket.UserID] >= 4 || state.proxyAgent[ticket.AgentID] >= 4 {
		return false
	}
	state.proxyTotal++
	state.proxyUser[ticket.UserID]++
	state.proxyAgent[ticket.AgentID]++
	return true
}

func (s *Server) releaseRemoteProxy(ticket remoteSessionTicket) {
	state := s.state()
	state.proxyMu.Lock()
	defer state.proxyMu.Unlock()
	if state.proxyTotal > 0 {
		state.proxyTotal--
	}
	if state.proxyUser[ticket.UserID] > 1 {
		state.proxyUser[ticket.UserID]--
	} else {
		delete(state.proxyUser, ticket.UserID)
	}
	if state.proxyAgent[ticket.AgentID] > 1 {
		state.proxyAgent[ticket.AgentID]--
	} else {
		delete(state.proxyAgent, ticket.AgentID)
	}
}

func (s *Server) remoteAgentTCPRelay(ctx context.Context, ticket remoteSessionTicket, conn net.Conn) error {
	defer conn.Close()
	stopConn := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopConn()
	stream, err := s.NATS.OpenStream(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.NATS.Publish(stopCtx, ticket.AgentID, map[string]any{"func": "remote_tunnel_stop", "payload": map[string]string{"session_id": ticket.ID, "capability": ticket.Capability}}, 5*time.Second)
	}()
	var incoming uint64
	writeFailed := make(chan struct{}, 1)
	if err := stream.Subscribe(ticket.AgentID+".remote."+ticket.ID, func(value any) {
		frame, ok := value.(map[string]any)
		seq, seqOK := proxySequence(frame["seq"])
		encoded, dataOK := frame["data"].(string)
		data, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if !ok || frame["action"] != "tcp_data" || frame["capability"] != ticket.Capability || !seqOK || seq != incoming+1 || !dataOK || decodeErr != nil || len(data) == 0 || len(data) > remoteProxyChunkSize {
			select {
			case writeFailed <- struct{}{}:
			default:
			}
			conn.Close()
			return
		}
		incoming = seq
		if err := conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if _, err := io.CopyN(conn, bytes.NewReader(data), int64(len(data))); err != nil {
			select {
			case writeFailed <- struct{}{}:
			default:
			}
		}
	}); err != nil {
		return err
	}
	reply, err := s.NATS.Request(ctx, ticket.AgentID, map[string]any{"func": "remote_tunnel_start", "payload": map[string]string{"session_id": ticket.ID, "protocol": "rdp", "capability": ticket.Capability}}, 8*time.Second)
	ready, _ := reply.(map[string]any)
	if err != nil || ready["status"] != "ready" || ready["session_id"] != ticket.ID || ready["protocol"] != "rdp" {
		return errors.New("agent tunnel unavailable")
	}
	buffer := make([]byte, remoteProxyChunkSize)
	var outgoing uint64
	for {
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Minute))
		n, err := conn.Read(buffer)
		if n > 0 {
			outgoing++
			if publishErr := stream.Publish(ctx, ticket.AgentID, map[string]any{"func": "remote_tunnel_data", "payload": map[string]string{"session_id": ticket.ID, "capability": ticket.Capability, "seq": strconv.FormatUint(outgoing, 10), "data": base64.StdEncoding.EncodeToString(buffer[:n])}}); publishErr != nil {
				return publishErr
			}
		}
		if err != nil {
			return err
		}
		select {
		case <-writeFailed:
			return io.ErrClosedPipe
		default:
		}
	}
}

func proxySequence(value any) (uint64, bool) {
	switch n := value.(type) {
	case uint64:
		return n, n > 0
	case int64:
		return uint64(n), n > 0
	default:
		return 0, false
	}
}
