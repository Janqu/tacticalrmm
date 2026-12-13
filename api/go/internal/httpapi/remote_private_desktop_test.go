package httpapi

import (
	"testing"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/net/websocket"
)

func TestRemotePrivateDesktopFrame(t *testing.T) {
	for _, frame := range []fiber.Map{
		{"action": "ready", "desktop_mode": "private"},
		{"action": "ready", "desktop_mode": "user", "desktop_backend": "x11_private"},
	} {
		if !remotePrivateDesktop(frame) {
			t.Fatalf("%#v not detected as private desktop", frame)
		}
	}
	for _, frame := range []fiber.Map{nil, {"action": "ready", "desktop_mode": "user", "desktop_backend": "wayland_attach"}, {"action": "frame", "desktop_mode": "private"}} {
		if remotePrivateDesktop(frame) {
			t.Fatalf("%#v detected as private desktop", frame)
		}
	}
}

// The private Linux desktop runs a root xterm: without can_use_terminal the
// session must end before anything of it reaches the browser, also when mode
// auto falls back to it on the agent.
func TestRemoteSessionPrivateDesktopRequiresTerminalPermission(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	sessionID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	open := func(allow bool) *websocket.Conn {
		url, _ := serveWS(t, func(w *wsConn) {
			s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: sessionID, userID: 1, requester: "tech",
				authorize: func(string) bool { return true }, allowPrivateDesktop: allow})
		})
		return dialWS(t, url)
	}

	explicit := open(false)
	sendJSON(t, explicit, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1, "desktop_mode": "private"})
	if got := recvJSON(t, explicit); got["code"] != "terminal_permission_required" {
		t.Fatalf("explicit private mode: %#v", got)
	}

	fallback := open(false)
	sendJSON(t, fallback, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	agent.next()
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "ready", "desktop_mode": "private", "desktop_backend": "x11_private"})
	if got := recvJSON(t, fallback); got["code"] != "terminal_permission_required" {
		t.Fatalf("auto fallback to private desktop: %#v", got)
	}
	if stop := agent.next(); stop["func"] != "remote_session_stop" {
		t.Fatalf("session not stopped on the agent: %#v", stop)
	}

	allowed := open(true)
	sendJSON(t, allowed, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	agent.next()
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "ready", "desktop_mode": "private", "desktop_backend": "x11_private"})
	if got := recvJSON(t, allowed); got["action"] != "ready" {
		t.Fatalf("terminal user: %#v", got)
	}
}
