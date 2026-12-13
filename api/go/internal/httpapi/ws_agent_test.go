package httpapi

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
	"golang.org/x/net/websocket"
)

const wsTestOrigin = "https://rmm.example.test"
const wsTestAgent = "abcdefghijklmnopqrstuvwxyz"

// fakeBroker is a loopback NATS peer routing PUB to exact-subject SUBs.
// No real broker or agent is involved.
func fakeBroker(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	type sub struct {
		conn net.Conn
		mu   *sync.Mutex
		sid  string
	}
	var mu sync.Mutex
	subs := map[string][]sub{}
	var conns []net.Conn
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		for _, c := range conns {
			c.Close()
		}
		mu.Unlock()
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
			go func() {
				defer conn.Close()
				wmu := &sync.Mutex{}
				write := func(s string) { wmu.Lock(); conn.Write([]byte(s)); wmu.Unlock() }
				write("INFO {\"server_id\":\"fake\",\"version\":\"2.10.0\",\"proto\":1,\"headers\":true,\"max_payload\":1048576}\r\n")
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					f := strings.Fields(line)
					if len(f) == 0 {
						continue
					}
					switch strings.ToUpper(f[0]) {
					case "PING":
						write("PONG\r\n")
					case "SUB":
						mu.Lock()
						subs[f[1]] = append(subs[f[1]], sub{conn, wmu, f[len(f)-1]})
						mu.Unlock()
					case "PUB":
						size, _ := strconv.Atoi(f[len(f)-1])
						body := make([]byte, size+2)
						if _, err := io.ReadFull(r, body); err != nil {
							return
						}
						mu.Lock()
						targets := append([]sub(nil), subs[f[1]]...)
						for subject, entries := range subs {
							if strings.HasSuffix(subject, ".*") && strings.HasPrefix(f[1], strings.TrimSuffix(subject, "*")) && !strings.Contains(strings.TrimPrefix(f[1], strings.TrimSuffix(subject, "*")), ".") {
								targets = append(targets, entries...)
							}
						}
						mu.Unlock()
						for _, s := range targets {
							s.mu.Lock()
							if len(f) == 4 {
								fmt.Fprintf(s.conn, "MSG %s %s %s %d\r\n%s\r\n", f[1], s.sid, f[2], size, body[:size])
							} else {
								fmt.Fprintf(s.conn, "MSG %s %s %d\r\n%s\r\n", f[1], s.sid, size, body[:size])
							}
							s.mu.Unlock()
						}
					}
				}
			}()
		}
	}()
	return "nats://" + ln.Addr().String()
}

func msgpackHandle() *codec.MsgpackHandle {
	h := &codec.MsgpackHandle{}
	h.MapType = reflect.TypeOf(map[string]any{})
	h.RawToString = true
	h.WriteExt = true // emit bin for []byte like Python msgpack
	return h
}

// fakeAgent receives messages on its subject and can publish replies.
type fakeAgent struct {
	t    *testing.T
	nc   *nats.Conn
	msgs chan map[string]any
}

func newFakeAgent(t *testing.T, url string) *fakeAgent {
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	a := &fakeAgent{t: t, nc: nc, msgs: make(chan map[string]any, 16)}
	if _, err := nc.Subscribe(wsTestAgent, func(m *nats.Msg) {
		var v map[string]any
		if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&v) == nil {
			if m.Reply != "" && v["func"] == "remote_session_start" {
				payload, _ := v["payload"].(map[string]any)
				var raw []byte
				_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(map[string]any{"status": "started", "session_id": payload["session_id"]})
				_ = m.Respond(raw)
			}
			a.msgs <- v
		}
	}); err != nil {
		t.Fatal(err)
	}
	nc.Flush()
	return a
}

func (a *fakeAgent) next() map[string]any {
	a.t.Helper()
	select {
	case m := <-a.msgs:
		return m
	case <-time.After(3 * time.Second):
		a.t.Fatal("agent received nothing")
		return nil
	}
}

func (a *fakeAgent) none() {
	a.t.Helper()
	select {
	case m := <-a.msgs:
		a.t.Fatalf("unexpected agent message %v", m)
	case <-time.After(150 * time.Millisecond):
	}
}

func (a *fakeAgent) publish(subject string, v any) {
	var data []byte
	if err := codec.NewEncoderBytes(&data, msgpackHandle()).Encode(v); err != nil {
		a.t.Fatal(err)
	}
	a.nc.Publish(subject, data)
	a.nc.Flush()
}

// serveWS runs handle behind wsUpgrade on a real listener; done closes when
// the session handler has fully returned.
func serveWS(t *testing.T, handle func(*wsConn)) (string, <-chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	app := fiber.New()
	app.Get("/ws/", func(c fiber.Ctx) error {
		return wsUpgrade(c, []string{wsTestOrigin}, func(w *wsConn) { defer close(done); handle(w) })
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
	t.Cleanup(func() { app.Shutdown() })
	return "ws://" + ln.Addr().String() + "/ws/", done
}

func dialWS(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	ws, err := websocket.Dial(url, "", wsTestOrigin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

func sendJSON(t *testing.T, ws *websocket.Conn, v any) {
	t.Helper()
	if err := websocket.JSON.Send(ws, v); err != nil {
		t.Fatal(err)
	}
}

func recvJSON(t *testing.T, ws *websocket.Conn) map[string]any {
	t.Helper()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var v map[string]any
	if err := websocket.JSON.Receive(ws, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("session did not shut down")
	}
}

func testServer(url string) *Server {
	return &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), NATS: &agentbus.Client{URL: url}}
}

func TestWSAgentRoutesRejectAnonymous(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{Origins: []string{wsTestOrigin}})
	for _, path := range []string{"/ws/agent/" + wsTestAgent + "/cmd/", "/ws/agent/" + wsTestAgent + "/terminal/0f8fad5b-d9cb-469f-a165-70867728950e/", "/ws/trmmcli/"} {
		res, err := app.Test(httptestRequest(path))
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 401 {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
}

func TestRemoteSessionTicketBoundAndSingleUse(t *testing.T) {
	s := &Server{}
	now := time.Now()
	ticket, ok := s.newRemoteSessionTicket("agent-a", "host", 7, "alice", "digest", now)
	if !ok {
		t.Fatal("ticket not created")
	}
	if ticket.UserID != 7 || ticket.TokenDigest != "digest" {
		t.Fatal("ticket lost immutable authentication binding")
	}
	if _, ok := s.claimRemoteSessionTicket(ticket.ID, "agent-b", now); ok {
		t.Fatal("ticket accepted for another agent")
	}
	if _, ok := s.claimRemoteSessionTicket(ticket.ID, "agent-a", now); ok {
		t.Fatal("failed claim did not consume ticket")
	}
	expired, _ := s.newRemoteSessionTicket("agent-a", "host", 7, "alice", "digest", now.Add(-2*remoteTicketTTL))
	if _, ok := s.claimRemoteSessionTicket(expired.ID, "agent-a", now); ok {
		t.Fatal("expired ticket accepted")
	}
	ticket, _ = s.newRemoteSessionTicket("agent-a", "host", 7, "alice", "digest", now)
	if got, ok := s.claimRemoteSessionTicket(ticket.ID, "agent-a", now); !ok || got.Hostname != "host" || got.Username != "alice" {
		t.Fatal("valid ticket rejected")
	}
	if _, ok := s.claimRemoteSessionTicket(ticket.ID, "agent-a", now); ok {
		t.Fatal("ticket reused")
	}
}

func TestRemoteProxyTicketIsBoundAndSingleUse(t *testing.T) {
	s := &Server{}
	now := time.Now()
	ticket, ok := s.newRemoteProxyTicket("agent-a", "host", 7, "alice", "digest", "vnc", 5900, now)
	if !ok || ticket.Protocol != "vnc" || ticket.Port != 5900 {
		t.Fatalf("proxy ticket not created: %#v", ticket)
	}
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindDesktop, now); ok {
		t.Fatal("proxy ticket was accepted as a desktop ticket")
	}
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindProxy, now); ok {
		t.Fatal("failed cross-kind claim did not consume ticket")
	}
	ticket, _ = s.newRemoteProxyTicket("agent-a", "host", 7, "alice", "digest", "rdp", 3389, now)
	if got, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindProxy, now); !ok || got.Protocol != "rdp" || got.Port != 3389 {
		t.Fatal("valid proxy ticket rejected")
	}
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindProxy, now); ok {
		t.Fatal("proxy ticket reused")
	}
}

func TestRemoteProxyProtocolPortValidation(t *testing.T) {
	for _, tc := range []struct {
		protocol string
		port     int
		valid    bool
	}{
		{"vnc", 5900, true},
		{"rdp", 3389, true},
		{"VNC", 5900, false},
		{"vnc", 5901, false},
		{"rdp", 5900, false},
		{"ssh", 22, false},
		{"", 0, false},
	} {
		if got := validRemoteProxyTarget(tc.protocol, tc.port); got != tc.valid {
			t.Fatalf("validRemoteProxyTarget(%q, %d)=%v want %v", tc.protocol, tc.port, got, tc.valid)
		}
	}
}

func TestRemoteProxyPendingTicketsAreBoundedPerAgent(t *testing.T) {
	s := &Server{}
	now := time.Now()
	for i := 0; i < 4; i++ {
		if _, ok := s.newRemoteProxyTicket("agent-a", "host", int64(i+1), "user", "digest", "vnc", 5900, now); !ok {
			t.Fatalf("ticket %d unexpectedly rejected", i)
		}
	}
	if _, ok := s.newRemoteProxyTicket("agent-a", "host", 99, "user", "digest", "vnc", 5900, now); ok {
		t.Fatal("per-agent pending ticket limit not enforced")
	}
}

func TestRemoteProxyRouteDisabledByDefault(t *testing.T) {
	path := "/agents/" + wsTestAgent + "/remote-proxy/session/"
	for _, tc := range []struct {
		enabled bool
		status  int
	}{{false, 404}, {true, 404}} {
		app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{RemoteProxyEnabled: tc.enabled})
		req := httptestRequest(path)
		req.Method = http.MethodPost
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != tc.status {
			t.Fatalf("enabled=%v: status %d want %d", tc.enabled, res.StatusCode, tc.status)
		}
	}
}

func TestRemoteSessionRouteValuesOutliveFiberRequest(t *testing.T) {
	app := fiber.New()
	type route struct{ agent, session string }
	var routes []route
	app.Get("/ws/agent/:agent_id/remote-control/:session_id/", func(c fiber.Ctx) error {
		agent, session, err := remoteSessionRoute(c)
		routes = append(routes, route{agent, session})
		return err
	})
	for _, path := range []string{
		"/ws/agent/abcdefghijklmnopqrstuvwxyz/remote-control/0f8fad5b-d9cb-469f-a165-70867728950e/",
		"/ws/agent/zyxwvutsrqponmlkjihgfedcba/remote-control/aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee/",
	} {
		res, err := app.Test(httptestRequest(path))
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: status=%d err=%v", path, res.StatusCode, err)
		}
	}
	if routes[0].agent != "abcdefghijklmnopqrstuvwxyz" || routes[0].session != "0f8fad5b-d9cb-469f-a165-70867728950e" {
		t.Fatalf("route values changed after request: agent=%q session=%q", routes[0].agent, routes[0].session)
	}
}

func TestRemoteTicketOwnsAgentID(t *testing.T) {
	for _, kind := range []string{remoteSessionKindDesktop, remoteSessionKindProxy} {
		t.Run(kind, func(t *testing.T) {
			s := &Server{tickets: newServerState()}
			buffer := []byte("original-agent")
			// Fiber route parameters borrow the request buffer, which is reused after the response.
			borrowed := unsafe.String(unsafe.SliceData(buffer), len(buffer))
			now := time.Now()
			ticket, ok := s.storeRemoteSessionTicket(remoteSessionTicket{ID: "ticket", AgentID: borrowed, Kind: kind, ExpiresAt: now.Add(time.Minute)}, now)
			if !ok {
				t.Fatal("ticket rejected")
			}
			copy(buffer, "recycled-agent")
			if ticket.AgentID != "original-agent" {
				t.Fatalf("returned ticket changed: %q", ticket.AgentID)
			}
			if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "original-agent", kind, now); !ok {
				t.Fatal("stored ticket changed after request buffer reuse")
			}
		})
	}
}

func TestRemoteReadyCaptureLimit(t *testing.T) {
	for _, value := range []any{uint64(30), int64(15), uint64(31), int64(-1), "30", nil} {
		frame, ok := validRemoteAgentFrame(map[string]any{"action": "ready", "max_fps": value})
		if !ok {
			t.Fatal("ready rejected")
		}
		_, exists := frame["max_fps"]
		if exists != (value == uint64(30) || value == int64(15)) {
			t.Fatalf("capture limit %v: %#v", value, frame)
		}
	}
}

func TestRemoteSessionTicketLimit(t *testing.T) {
	s := &Server{tickets: newServerState()}
	now := time.Now()
	for i := 0; i < remoteMaxTickets; i++ {
		id := strconv.Itoa(i)
		s.state().remote[id] = remoteSessionTicket{ID: id, ExpiresAt: now.Add(time.Minute)}
	}
	if _, ok := s.newRemoteSessionTicket("agent", "host", 7, "alice", "digest", now); ok {
		t.Fatal("ticket registry exceeded its bound")
	}
}

func TestRemoteSessionForeignOriginDoesNotConsumeTicket(t *testing.T) {
	s := testServer("nats://127.0.0.1:1")
	now := time.Now()
	ticket, _ := s.newRemoteSessionTicket(wsTestAgent, "host", 7, "alice", "digest", now)
	app := fiber.New()
	app.Get("/ws/agent/:agent_id/remote-control/:session_id/", func(c fiber.Ctx) error {
		return s.agentRemoteWS(c, []string{wsTestOrigin})
	})
	req := httptestRequest("/ws/agent/" + wsTestAgent + "/remote-control/" + ticket.ID + "/")
	req.Header.Set("Origin", "https://evil.example")
	res, err := app.Test(req)
	if err != nil || res.StatusCode != 403 {
		t.Fatalf("status=%d err=%v", res.StatusCode, err)
	}
	if _, ok := s.claimRemoteSessionTicket(ticket.ID, wsTestAgent, now); !ok {
		t.Fatal("foreign origin consumed ticket")
	}
}

func TestValidRemoteAgentFrameBounds(t *testing.T) {
	valid := []map[string]any{
		{"action": "ready"},
		{"action": "ready", "monitors": []any{
			map[string]any{"id": int64(-1), "name": "All displays", "width": uint64(3840), "height": float64(1080), "primary": false},
			map[string]any{"id": uint64(0), "name": "Display 1", "width": int64(1920), "height": int64(1080), "primary": true},
		}, "selected_monitor": int64(-1)},
		{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": uint64(1)},
		{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": float64(2)},
		{"action": "frame", "mime": "image/jpeg", "data": strings.Repeat("A", remoteMaxFrameData), "seq": uint64(3)},
		{"action": "status", "state": "capturing", "message": "ready"},
		{"action": "clipboard", "text": "line 1\nline 2\t✓"},
		{"action": "error", "code": "unsupported", "message": "no desktop"},
		{"action": "end", "reason": "stopped"},
	}
	for _, frame := range valid {
		if _, ok := validRemoteAgentFrame(frame); !ok {
			t.Fatalf("valid frame rejected: %#v", frame)
		}
	}
	invalid := []any{
		"frame",
		map[string]any{"action": "frame", "mime": "text/html", "data": "x", "seq": int64(1)},
		map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": 1.5},
		map[string]any{"action": "frame", "mime": "image/png", "data": strings.Repeat("x", remoteMaxFrameData+1), "seq": int64(1)},
		map[string]any{"action": "status", "state": ""},
		map[string]any{"action": "clipboard", "text": "secret\x00"},
		map[string]any{"action": "clipboard", "text": strings.Repeat("x", remoteMaxClipboard+1)},
		map[string]any{"action": "other"},
		map[string]any{"action": "ready", "monitors": []any{}, "selected_monitor": int64(-1)},
		map[string]any{"action": "ready", "monitors": []any{map[string]any{"id": int64(0), "name": "Display 1", "width": int64(1920), "height": int64(1080), "primary": true}}, "selected_monitor": int64(1)},
		map[string]any{"action": "ready", "monitors": []any{map[string]any{"id": int64(16), "name": "Display 17", "width": int64(1920), "height": int64(1080), "primary": false}}, "selected_monitor": int64(16)},
	}
	for _, frame := range invalid {
		if _, ok := validRemoteAgentFrame(frame); ok {
			t.Fatalf("invalid frame accepted: %#v", frame)
		}
	}
}

func TestRemoteSessionRelay(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	audits := 0
	var actions []string
	sessionID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: sessionID, record: func(context.Context) error {
			audits++
			return nil
		}, recordAction: func(_ context.Context, action string, metadata map[string]any) error {
			actions = append(actions, action+":"+fmt.Sprint(metadata))
			return nil
		}})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1920, "height": 1080, "dpr": 1.5, "displays": remoteMaxVirtualDisplays + 1})
	if rejected := recvJSON(t, ws); rejected["action"] != "error" || rejected["code"] != "invalid_display" || audits != 0 {
		t.Fatalf("rejected=%#v audits=%d", rejected, audits)
	}
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1920, "height": 1080, "dpr": 1.5})
	start := agent.next()
	if start["func"] != "remote_session_start" || audits != 1 {
		t.Fatalf("start=%#v audits=%d", start, audits)
	}
	payload := start["payload"].(map[string]any)
	if payload["session_id"] != sessionID || payload["mode"] != "control" {
		t.Fatalf("payload %#v", payload)
	}
	if payload["width"] != "1920" || payload["height"] != "1080" || payload["dpr"] != "1.5" || payload["displays"] != "1" {
		t.Fatalf("agent string payload %#v", payload)
	}
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "ready", "monitors": []any{
		map[string]any{"id": int64(-1), "name": "All displays", "width": int64(3840), "height": int64(1080), "primary": false},
		map[string]any{"id": int64(0), "name": "Display 1", "width": int64(1920), "height": int64(1080), "primary": true},
	}, "selected_monitor": int64(-1)})
	ready := recvJSON(t, ws)
	if ready["action"] != "ready" || ready["selected_monitor"] != float64(-1) || len(ready["monitors"].([]any)) != 2 {
		t.Fatalf("ready %#v", ready)
	}
	sendJSON(t, ws, map[string]any{"action": "display", "monitor_id": 0, "width": 1920, "height": 1080, "dpr": 1.5})
	display := agent.next()
	if display["func"] != "remote_session_display" || display["payload"].(map[string]any)["monitor_id"] != "0" {
		t.Fatalf("display %#v", display)
	}
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "clipboard", "text": "unsolicited"})
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": int64(1)})
	frame := recvJSON(t, ws)
	if frame["action"] != "frame" || frame["data"] != "YWJj" {
		t.Fatalf("frame %#v", frame)
	}
	sendJSON(t, ws, map[string]any{"action": "input", "event": map[string]any{"type": "key", "key": "A"}})
	input := agent.next()
	if input["func"] != "remote_session_input" {
		t.Fatalf("input %#v", input)
	}
	if input["payload"].(map[string]any)["event"] != `{"key":"A","type":"key"}` {
		t.Fatalf("input payload %#v", input["payload"])
	}
	sendJSON(t, ws, map[string]any{"action": "shortcut", "name": "paste"})
	sendJSON(t, ws, map[string]any{"action": "shortcut", "name": "ctrl_shift_escape"})
	if shortcut := agent.next(); shortcut["func"] != "remote_session_shortcut" || shortcut["payload"].(map[string]any)["name"] != "ctrl_shift_escape" {
		t.Fatalf("shortcut %#v", shortcut)
	}
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "push", "text": "secret\x00"})
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "push", "text": "hello\nworld"})
	if clipboard := agent.next(); clipboard["func"] != "remote_session_clipboard_set" || clipboard["payload"].(map[string]any)["text"] != "hello\nworld" {
		t.Fatalf("clipboard push %#v", clipboard)
	}
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "pull", "text": "must be absent"})
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "pull"})
	if clipboard := agent.next(); clipboard["func"] != "remote_session_clipboard_get" {
		t.Fatalf("clipboard pull %#v", clipboard)
	}
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "clipboard", "text": "remote text"})
	if clipboard := recvJSON(t, ws); clipboard["action"] != "clipboard" || clipboard["text"] != "remote text" {
		t.Fatalf("clipboard response %#v", clipboard)
	}
	if len(actions) != 3 || !strings.HasPrefix(actions[0], "shortcut:") || !strings.Contains(actions[1], "bytes:11") || !strings.HasPrefix(actions[2], "clipboard_pull:") {
		t.Fatalf("action audits %#v", actions)
	}
	sendJSON(t, ws, map[string]any{"action": "stop"})
	if stop := agent.next(); stop["func"] != "remote_session_stop" {
		t.Fatalf("stop %#v", stop)
	}
	waitDone(t, done)
}

func TestRemoteClipboardAndShortcutValidation(t *testing.T) {
	for _, name := range []string{"ctrl_shift_escape", "alt_tab", "alt_f4", "win_d", "win_r", "win_e", "win_l", "ctrl_alt_end", "ctrl_alt_delete", "ctrl_c", "ctrl_v", "ctrl_x", "ctrl_a", "ctrl_z", "ctrl_y", "ctrl_s", "ctrl_f", "ctrl_p", "ctrl_tab", "ctrl_shift_tab", "alt_shift_tab"} {
		if !remoteShortcutAllowed(name) {
			t.Fatalf("allowed shortcut rejected: %s", name)
		}
	}
	for _, name := range []string{"", "ctrl_alt_delete_extra", "CTRL_ALT_END", "paste"} {
		if remoteShortcutAllowed(name) {
			t.Fatalf("shortcut accepted: %q", name)
		}
	}
	for _, text := range []string{"", "text", "line\ntext\t✓", strings.Repeat("x", remoteMaxClipboard)} {
		if !validRemoteClipboard(text) {
			t.Fatalf("clipboard rejected: %d bytes", len(text))
		}
	}
	for _, text := range []string{"nul\x00", "del\x7f", "control\u0085", strings.Repeat("x", remoteMaxClipboard+1)} {
		if validRemoteClipboard(text) {
			t.Fatalf("clipboard accepted: %d bytes", len(text))
		}
	}
	if _, ok := remoteClipboardJSON(json.RawMessage{'"', 0xff, '"'}); ok {
		t.Fatal("invalid UTF-8 clipboard accepted")
	}
}

func TestRemoteSessionRevocationStopsAgent(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	sessionID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	checks := 0
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{
			agentID: wsTestAgent, sessionID: sessionID, revalidateEvery: 50 * time.Millisecond,
			validate: func(context.Context) error {
				checks++
				if checks == 1 {
					return nil
				}
				return fmt.Errorf("revoked")
			},
		})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1920, "height": 1080, "dpr": 1})
	if start := agent.next(); start["func"] != "remote_session_start" {
		t.Fatalf("start=%#v", start)
	}
	if stop := agent.next(); stop["func"] != "remote_session_stop" {
		t.Fatalf("stop=%#v", stop)
	}
	waitDone(t, done)
}

func httptestRequest(path string) *http.Request {
	req, _ := http.NewRequest("GET", path, nil)
	req.Header.Set("Origin", wsTestOrigin)
	return req
}

func TestWSOriginRejected(t *testing.T) {
	url, _ := serveWS(t, func(*wsConn) {})
	if _, err := websocket.Dial(url, "", "https://evil.example"); err == nil {
		t.Fatal("foreign origin accepted")
	}
}

func TestParseStreamCommand(t *testing.T) {
	parse := func(body string) (streamCommand, error) {
		var content map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &content); err != nil {
			t.Fatal(err)
		}
		return parseStreamCommand(content)
	}
	cmd, err := parse(`{"cmd":"dir","shell":"","run_as_user":0,"cmd_id":"a-1"}`)
	if err != nil || cmd.Shell != "cmd" || cmd.Timeout != 30 || cmd.RunAsUser || cmd.ID != "a-1" {
		t.Fatalf("%+v %v", cmd, err)
	}
	cmd, err = parse(`{"cmd":"x","shell":"custom","custom_shell":null,"timeout":12.9,"run_as_user":"yes"}`)
	if err != nil || cmd.Shell != "custom" || cmd.Timeout != 12 || !cmd.RunAsUser || len(cmd.ID) != 32 {
		t.Fatalf("%+v %v", cmd, err)
	}
	for _, body := range []string{`{}`, `{"cmd":1}`, `{"cmd":"x","timeout":null}`, `{"cmd":"x","timeout":"abc"}`, `{"cmd":"x","timeout":0}`,
		`{"cmd":"x","timeout":3601}`, `{"cmd":"x","cmd_id":">"}`, `{"cmd":"x","cmd_id":"a.b"}`, `{"cmd":"x","shell":5}`} {
		if _, err := parse(body); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}

func TestCmdStreamSession(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	var recorded []streamCommand
	var mu sync.Mutex
	url, done := serveWS(t, func(w *wsConn) {
		s.cmdSession(w, cmdSession{agentID: wsTestAgent, record: func(_ context.Context, c streamCommand) (int64, error) {
			mu.Lock()
			recorded = append(recorded, c)
			mu.Unlock()
			return 77, nil
		}})
	})
	ws := dialWS(t, url)

	sendJSON(t, ws, map[string]any{"cmd": 1})
	if got := recvJSON(t, ws); got["error"] != "Invalid command payload" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"cmd": "hostname", "shell": "custom", "custom_shell": "/bin/zsh", "timeout": "10", "run_as_user": 1, "cmd_id": "abc-1"})
	if got := recvJSON(t, ws); !reflect.DeepEqual(got, map[string]any{"cmd_id": "abc-1"}) {
		t.Fatal(got)
	}
	want := map[string]any{"func": "rawcmd", "timeout": uint64(10), "stream": true, "run_as_user": true, "id": uint64(77),
		"payload": map[string]any{"command": "hostname", "shell": "/bin/zsh", "cmd_id": "abc-1"}}
	if got := agent.next(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("agent got %v", got)
	}
	subject := wsTestAgent + ".cmdoutput.abc-1"
	agent.publish(subject, "line1")
	agent.publish(subject, map[string]any{"line": "line2\xff"})
	agent.publish(subject, map[string]any{"done": true, "exit_code": 3})
	for _, want := range []map[string]any{
		{"cmd_id": "abc-1", "output": "line1"},
		{"cmd_id": "abc-1", "output": "line2"},
		{"cmd_id": "abc-1", "done": true, "exit_code": float64(3)},
	} {
		if got := recvJSON(t, ws); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	// A second, still-running stream is cancelled by the disconnect.
	sendJSON(t, ws, map[string]any{"cmd": "sleep 60", "timeout": 60, "cmd_id": "abc-2"})
	recvJSON(t, ws)
	agent.next()
	ws.Close()
	waitDone(t, done)
	mu.Lock()
	defer mu.Unlock()
	if len(recorded) != 2 || recorded[0].Shell != "/bin/zsh" || recorded[1].Shell != "cmd" {
		t.Fatalf("%+v", recorded)
	}
}

func TestCmdStreamNATSUnavailable(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	s := testServer("nats://" + addr)
	url, done := serveWS(t, func(w *wsConn) {
		s.cmdSession(w, cmdSession{agentID: wsTestAgent, record: func(context.Context, streamCommand) (int64, error) { return 1, nil }})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"cmd": "x", "cmd_id": "c1"})
	recvJSON(t, ws)
	if got := recvJSON(t, ws); !strings.HasPrefix(fmt.Sprint(got["output"]), "[ERROR] Could not connect to NATS: ") || got["cmd_id"] != "c1" {
		t.Fatal(got)
	}
	ws.Close()
	waitDone(t, done)
}

// rawCloseCode performs a bare handshake and returns the first close code.
func rawCloseCode(t *testing.T, url string) (frames []string, code int) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimSuffix(strings.TrimPrefix(url, "ws://"), "/ws/"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "GET /ws/ HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nOrigin: %s\r\n\r\n", wsTestOrigin)
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	for {
		head := make([]byte, 2)
		if _, err := io.ReadFull(r, head); err != nil {
			t.Fatal(err)
		}
		size := int(head[1] & 0x7f)
		if size == 126 {
			ext := make([]byte, 2)
			io.ReadFull(r, ext)
			size = int(binary.BigEndian.Uint16(ext))
		}
		body := make([]byte, size)
		io.ReadFull(r, body)
		if head[0]&0x0f == 8 {
			return frames, int(binary.BigEndian.Uint16(body))
		}
		frames = append(frames, string(body))
	}
}

func TestWSForbiddenFrameAndCloseCode(t *testing.T) {
	url, _ := serveWS(t, func(w *wsConn) {
		if w.send(fiber.Map{"error": forbidden, "status": 403}) == nil {
			w.closeWith(4003)
		}
	})
	frames, code := rawCloseCode(t, url)
	if code != 4003 || len(frames) != 1 || !strings.Contains(frames[0], `"status":403`) {
		t.Fatal(frames, code)
	}
}

func TestExplicitTerminalShell(t *testing.T) {
	for _, tc := range []struct{ plat, in, want string }{
		{"windows", "PowerShell", "powershell"}, {"windows", `C:\pwsh.exe`, `C:\pwsh.exe`}, {"windows", "bash", ""},
		{"linux", "BASH", "bash"}, {"linux", "/bin/zsh", "/bin/zsh"}, {"linux", "zsh", ""}, {"darwin", "/bin/sh;id", ""}, {"other", "bash", ""},
	} {
		got, err := explicitTerminalShell(tc.plat, tc.in)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Fatalf("%+v got %q %v", tc, got, err)
		}
	}
}

func TestTerminalSession(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	const sid = "0f8fad5b-d9cb-469f-a165-70867728950e"
	url, done := serveWS(t, func(w *wsConn) {
		s.terminalSession(w, terminalSession{agentID: wsTestAgent, sessionID: sid, plat: "linux", defaultShell: "bash"})
	})
	ws := dialWS(t, url)
	out := wsTestAgent + ".terminal." + sid

	sendJSON(t, ws, map[string]any{"action": "input", "data": "ignored before start"})
	sendJSON(t, ws, map[string]any{"action": "start", "shell": "/bin/sh;id"})
	if got := recvJSON(t, ws); got["action"] != "terminal_error" || got["code"] != "invalid_shell" {
		t.Fatal(got)
	}
	agent.none()
	sendJSON(t, ws, map[string]any{"action": "start", "run_as_user": true})
	got := agent.next()
	payload := got["payload"].(map[string]any)
	wireID, _ := payload["session_id"].(string)
	if got["func"] != "terminal_start" || got["run_as_user"] != false || payload["shell"] != "bash" || !terminalSessionID.MatchString(wireID) || wireID == sid {
		t.Fatal(got)
	}
	out = wsTestAgent + ".terminal." + wireID
	sendJSON(t, ws, map[string]any{"action": "start"}) // already started: ignored
	sendJSON(t, ws, map[string]any{"action": "input", "data": "ls\r"})
	if got := agent.next(); fmt.Sprint(got["payload"]) != fmt.Sprint(map[string]any{"session_id": wireID, "data": "ls\r"}) || got["func"] != "terminal_input" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"action": "resize", "rows": 24, "cols": "80"})
	if got := agent.next(); fmt.Sprint(got["payload"]) != fmt.Sprint(map[string]any{"session_id": wireID, "rows": "24", "cols": "80"}) {
		t.Fatal(got)
	}
	agent.publish(out, map[string]any{"output": []byte("hi\xff")})
	if got := recvJSON(t, ws); fmt.Sprint(got) != fmt.Sprint(map[string]any{"action": "trmmcli.output", "data": map[string]any{"output": "hi", "session_id": sid, "exit_code": nil, "done": false, "messageId": "1"}}) {
		t.Fatal(got)
	}
	agent.publish(out, map[string]any{"output": "[INFO] fell back"})
	if got := recvJSON(t, ws); got["action"] != "terminal_info" || got["message"] != "fell back" || got["code"] != "terminal_fallback" {
		t.Fatal(got)
	}
	agent.publish(out, map[string]any{"output": "[ERROR] no shell", "done": true, "exit_code": 1})
	if got := recvJSON(t, ws); got["action"] != "terminal_error" || got["error"] != "no shell" || got["code"] != "terminal_start_failed" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"action": "input", "data": "after done"}) // not started anymore
	sendJSON(t, ws, map[string]any{"data": 1})
	if got := recvJSON(t, ws); got["error"] != "Unknown action: None" {
		t.Fatal(got)
	}
	agent.none()
	ws.Close()
	waitDone(t, done)
	if got := agent.next(); got["func"] != "terminal_kill" || fmt.Sprint(got["payload"]) != fmt.Sprint(map[string]any{"session_id": wireID}) { // kill on disconnect
		t.Fatal(got)
	}
}

func TestTerminalExplicitKillNotRepeated(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	url, done := serveWS(t, func(w *wsConn) {
		s.terminalSession(w, terminalSession{agentID: wsTestAgent, sessionID: "s", plat: "windows", defaultShell: "cmd"})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "shell": "PowerShell", "run_as_user": true})
	got := agent.next()
	payload := got["payload"].(map[string]any)
	wireID, _ := payload["session_id"].(string)
	if got["run_as_user"] != true || payload["shell"] != "powershell" || !terminalSessionID.MatchString(wireID) || wireID == "s" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"action": "kill"})
	if got := agent.next(); got["func"] != "terminal_kill" || fmt.Sprint(got["payload"]) != fmt.Sprint(map[string]any{"session_id": wireID}) {
		t.Fatal(got)
	}
	ws.Close()
	waitDone(t, done)
	agent.none()
}

func TestTrmmCLIDisabledByEnvironment(t *testing.T) {
	t.Setenv("TRMM_DISABLE_WEB_TERMINAL", "true")
	s := testServer("")
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Get("/ws/trmmcli/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: true}})
		return c.Next()
	}, s.trmmCLIWS)
	res, err := app.Test(httptestRequest("/ws/trmmcli/"))
	if err != nil || res.StatusCode != 404 {
		t.Fatal(res.StatusCode, err)
	}
}

func TestRemoteTextCapability(t *testing.T) {
	for _, value := range []any{true, false, "true", 1, nil} {
		frame, ok := validRemoteAgentFrame(map[string]any{"action": "ready", "text_input": value})
		if !ok {
			t.Fatal("ready rejected")
		}
		_, exists := frame["text_input"]
		if exists != (value == true) {
			t.Fatalf("invalid text capability %v: %v", value, frame)
		}
	}
}

func TestRemoteDesktopPendingTicketsAreBounded(t *testing.T) {
	s := &Server{}
	now := time.Now()
	for i := range 8 {
		if _, ok := s.newRemoteSessionTicket("agent-a", "host", int64(i%2+1), "user", "digest", now); !ok {
			t.Fatalf("ticket %d unexpectedly rejected", i)
		}
	}
	if _, ok := s.newRemoteSessionTicket("agent-a", "host", 3, "user", "digest", now); ok {
		t.Fatal("per-agent pending desktop limit not enforced")
	}
	// Proxy tickets have their own budget.
	if _, ok := s.newRemoteProxyTicket("agent-a", "host", 3, "user", "digest", "vnc", 5900, now); !ok {
		t.Fatal("desktop tickets consumed the proxy budget")
	}
	for i := range 8 {
		if _, ok := s.newRemoteSessionTicket(fmt.Sprint("agent-", i), "host", 1, "user", "digest", now); !ok {
			t.Fatalf("user ticket %d unexpectedly rejected", i)
		}
	}
	// User 1 now holds 4 + 8 = 12; four more fit, then the user limit applies.
	for i := range 4 {
		if _, ok := s.newRemoteSessionTicket(fmt.Sprint("agent-x", i), "host", 1, "user", "digest", now); !ok {
			t.Fatalf("user ticket %d unexpectedly rejected", 8+i)
		}
	}
	if _, ok := s.newRemoteSessionTicket("agent-y", "host", 1, "user", "digest", now); ok {
		t.Fatal("per-user pending desktop limit not enforced")
	}
	// Expired tickets do not count.
	if _, ok := s.newRemoteSessionTicket("agent-a", "host", 2, "user", "digest", now.Add(remoteTicketTTL)); !ok {
		t.Fatal("expired tickets still counted")
	}
}
