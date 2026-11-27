package httpapi

import (
	"context"
	"errors"
	"github.com/gofiber/fiber/v3"
	"strings"
	"testing"
)

func TestRemoteSessionEndAudit(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	audits := make(chan map[string]any, 1)
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "audit-test", recordAction: func(_ context.Context, action string, metadata map[string]any) error {
			if action == "session_ended" {
				audits <- metadata
			}
			return nil
		}})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	if agent.next()["func"] != "remote_session_start" {
		t.Fatal("missing start")
	}
	sendJSON(t, ws, map[string]any{"action": "stop"})
	if agent.next()["func"] != "remote_session_stop" {
		t.Fatal("missing stop")
	}
	waitDone(t, done)
	select {
	case audit := <-audits:
		if audit["reason"] != "user_stopped" || audit["duration_seconds"].(int64) < 0 {
			t.Fatal(audit)
		}
	default:
		t.Fatal("missing session end audit")
	}
}

func preflightFixture() map[string]any {
	return map[string]any{"version": "2.0", "platform": "linux", "secret": "hidden", "remote_control": map[string]any{"available": true, "desktop_backend": "x11_private", "session_modes": []any{"auto", "private"}, "active_sessions": uint64(1)}}
}
func TestRemotePreflightValidation(t *testing.T) {
	good := preflightFixture()
	out := remotePreflightResponse(good, nil)
	if out["ready"] != true || out["reachable"] != true || out["secret"] != nil || len(out["issues"].([]fiber.Map)) != 1 {
		t.Fatal(out)
	}
	if !remotePreflightAllowsMode(good, "private") || remotePreflightAllowsMode(good, "user") {
		t.Fatal("mode gate failed")
	}
	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["version"] = strings.Repeat("x", 129) },
		func(m map[string]any) { m["remote_control"].(map[string]any)["available"] = "yes" },
		func(m map[string]any) { m["remote_control"].(map[string]any)["session_modes"] = []any{"bad\x00mode"} },
		func(m map[string]any) { m["remote_control"].(map[string]any)["active_sessions"] = float64(1.5) },
	} {
		bad := preflightFixture()
		mutate(bad)
		if got := remotePreflightResponse(bad, nil); got["ready"] != false {
			t.Fatal(got)
		}
	}
	if out := remotePreflightResponse(nil, errors.New("timeout")); out["reachable"] != false {
		t.Fatal(out)
	}
	if out := remotePreflightResponse("unsupported", nil); out["reachable"] != true || out["ready"] != false {
		t.Fatal(out)
	}
}

func TestRemoteReadyDesktopMetadata(t *testing.T) {
	frame, ok := validRemoteAgentFrame(map[string]any{"action": "ready", "desktop_mode": "private", "desktop_backend": "x11_private"})
	if !ok || frame["desktop_mode"] != "private" || frame["desktop_backend"] != "x11_private" {
		t.Fatal(frame)
	}
	if _, ok := validRemoteAgentFrame(map[string]any{"action": "ready", "desktop_mode": "bad\x00value"}); ok {
		t.Fatal("invalid mode accepted")
	}
}

func TestLegacyWindowsPreflight(t *testing.T) {
	fixture := func() map[string]any {
		return map[string]any{"platform": "windows", "version": "2.11.1-qdt15", "remote_control": map[string]any{"available": true, "capabilities": []any{"session_lifecycle", "desktop_frames", "desktop_input", "windows_sessions"}}}
	}
	if !legacyWindowsPreflight(fixture(), "auto") || legacyWindowsPreflight(fixture(), "private") || legacyWindowsPreflight(fixture(), "user") {
		t.Fatal("legacy fallback accepted an unsupported desktop mode")
	}
	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["platform"] = "linux" },
		func(m map[string]any) { m["version"] = strings.Repeat("x", 129) },
		func(m map[string]any) { m["remote_control"].(map[string]any)["available"] = false },
		func(m map[string]any) { m["remote_control"].(map[string]any)["capabilities"] = []any{"desktop_frames"} },
		func(m map[string]any) { m["remote_control"].(map[string]any)["capabilities"] = "desktop_frames" },
	} {
		bad := fixture()
		mutate(bad)
		if legacyWindowsPreflight(bad, "auto") {
			t.Fatal("unsafe legacy fallback", bad)
		}
	}
	if legacyWindowsPreflight(nil, "auto") {
		t.Fatal("missing health accepted")
	}
}
