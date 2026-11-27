package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

func remoteSessionListFixture() map[string]any {
	return map[string]any{"status": "ok", "console_session_id": uint64(2), "sessions": []any{map[string]any{"id": uint64(2), "username": "DOMAIN\\user", "station": "Console", "state": "active", "protocol": "console", "selectable": true}}}
}

func TestRemoteDesktopSessionsValidation(t *testing.T) {
	good := remoteSessionListFixture()
	frame, ok := remoteDesktopSessionsReply(good)
	if !ok || frame["action"] != "sessions" {
		t.Fatal(frame)
	}
	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["status"] = "unsupported" },
		func(m map[string]any) { m["console_session_id"] = float64(1.5) },
		func(m map[string]any) { m["sessions"] = make([]any, 129) },
		func(m map[string]any) { row := m["sessions"].([]any)[0]; m["sessions"] = []any{row, row} },
		func(m map[string]any) { m["sessions"].([]any)[0].(map[string]any)["id"] = uint64(0) },
		func(m map[string]any) { m["sessions"].([]any)[0].(map[string]any)["username"] = "bad\x00name" },
		func(m map[string]any) {
			m["sessions"].([]any)[0].(map[string]any)["username"] = strings.Repeat("a", 257)
		},
		func(m map[string]any) { m["sessions"].([]any)[0].(map[string]any)["selectable"] = "true" },
	} {
		bad := remoteSessionListFixture()
		mutate(bad)
		if _, ok := remoteDesktopSessionsReply(bad); ok {
			t.Fatal("accepted invalid sessions", bad)
		}
	}
	good["console_session_id"] = uint64(4294967295)
	good["sessions"] = []any{}
	if _, ok := remoteDesktopSessionsReply(good); !ok {
		t.Fatal("no-console sentinel rejected")
	}
}
func TestRemoteStartAcknowledgmentValidation(t *testing.T) {
	if failure := remoteStartFailure(map[string]any{"status": "started", "session_id": "test"}, "test"); failure != nil {
		t.Fatal(failure)
	}
	if failure := remoteStartFailure(map[string]any{"status": "started", "session_id": "other"}, "test"); failure == nil {
		t.Fatal("wrong session accepted")
	}
	failure := remoteStartFailure(map[string]any{"status": "error", "code": "desktop_denied", "message": "Access denied to selected session."}, "test")
	if failure["code"] != "desktop_denied" || failure["message"] != "Access denied to selected session." {
		t.Fatal(failure)
	}
	failure = remoteStartFailure(map[string]any{"status": "error", "message": strings.Repeat("secret", 1000)}, "test")
	if strings.Contains(failure["message"].(string), "secret") {
		t.Fatal("unbounded diagnostic forwarded")
	}
}

func TestRemoteSessionSelectionQualityReleaseAndPing(t *testing.T) {
	broker := fakeBroker(t)
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	calls := make(chan map[string]any, 16)
	starts, lists := 0, 0
	pendingProbe := make(chan *nats.Msg, 1)
	_, err = nc.Subscribe(wsTestAgent, func(m *nats.Msg) {
		var call map[string]any
		if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&call) != nil {
			return
		}
		calls <- call
		var reply any
		switch call["func"] {
		case "ping":
			pendingProbe <- m
		case "remote_desktop_sessions":
			lists++
			if lists == 2 {
				reply = map[string]any{"status": "error"}
			} else {
				reply = remoteSessionListFixture()
			}
		case "remote_session_start":
			starts++
			if starts == 1 {
				reply = map[string]any{"status": "error", "code": "session_locked", "message": "Selected session cannot start."}
			} else {
				reply = map[string]any{"status": "started", "session_id": call["payload"].(map[string]any)["session_id"]}
			}
		}
		if m.Reply != "" && reply != nil {
			var raw []byte
			_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(reply)
			_ = m.Respond(raw)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = nc.Flush(); err != nil {
		t.Fatal(err)
	}
	next := func() map[string]any {
		t.Helper()
		select {
		case call := <-calls:
			return call
		case <-time.After(3 * time.Second):
			t.Fatal("agent did not receive RPC")
			return nil
		}
	}
	s := testServer(broker)
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "session", record: func(context.Context) error { return nil }})
	})
	ws := dialWS(t, url)
	unchecked := map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1, "windows_session_id": 2}
	sendJSON(t, ws, unchecked)
	if reply := recvJSON(t, ws); reply["code"] != "invalid_session" {
		t.Fatal("unlisted target accepted", reply)
	}
	sendJSON(t, ws, map[string]any{"action": "sessions"})
	if list := recvJSON(t, ws); list["action"] != "sessions" || len(list["sessions"].([]any)) != 1 {
		t.Fatal(list)
	}
	if next()["func"] != "remote_desktop_sessions" {
		t.Fatal("wrong sessions RPC")
	}
	sendJSON(t, ws, map[string]any{"action": "sessions"})
	if reply := recvJSON(t, ws); reply["code"] != "sessions_unavailable" {
		t.Fatal(reply)
	}
	if next()["func"] != "remote_desktop_sessions" {
		t.Fatal("missing refresh")
	}
	sendJSON(t, ws, unchecked)
	if reply := recvJSON(t, ws); reply["code"] != "invalid_session" {
		t.Fatal("stale list survived refresh failure", reply)
	}
	sendJSON(t, ws, map[string]any{"action": "sessions"})
	if reply := recvJSON(t, ws); reply["action"] != "sessions" {
		t.Fatal(reply)
	}
	if next()["func"] != "remote_desktop_sessions" {
		t.Fatal("missing fresh list")
	}
	start := map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1, "windows_session_id": 2.5}
	sendJSON(t, ws, start)
	if reply := recvJSON(t, ws); reply["code"] != "invalid_session" {
		t.Fatal(reply)
	}
	start["windows_session_id"] = 2
	sendJSON(t, ws, start)
	if reply := recvJSON(t, ws); reply["code"] != "session_locked" {
		t.Fatal(reply)
	}
	if next()["payload"].(map[string]any)["windows_session_id"] != "2" {
		t.Fatal("session selection lost")
	}
	sendJSON(t, ws, start)
	if next()["func"] != "remote_session_start" {
		t.Fatal("failed startup cannot retry")
	}
	sendJSON(t, ws, map[string]any{"action": "ping", "nonce": 42})
	if next()["func"] != "ping" {
		t.Fatal("missing agent ping")
	}
	sendJSON(t, ws, map[string]any{"action": "ping", "nonce": 43})
	sendJSON(t, ws, map[string]any{"action": "quality", "width": 1280, "height": 720, "dpr": 1, "fps": 31})
	sendJSON(t, ws, map[string]any{"action": "quality", "width": 1280, "height": 720, "dpr": 1, "fps": 30})
	quality := next()
	if quality["func"] != "remote_session_resize" || quality["payload"].(map[string]any)["fps"] != "30" {
		t.Fatal(quality)
	}
	sendJSON(t, ws, map[string]any{"action": "input", "event": map[string]any{"type": "release"}})
	release := next()
	var event map[string]any
	_ = json.Unmarshal([]byte(release["payload"].(map[string]any)["event"].(string)), &event)
	if event["type"] != "release" {
		t.Fatal(release)
	}
	// A slow agent probe must not block quality or key-release traffic.
	probe := <-pendingProbe
	var pong []byte
	_ = codec.NewEncoderBytes(&pong, msgpackHandle()).Encode("pong")
	if err := probe.Respond(pong); err != nil {
		t.Fatal(err)
	}
	if reply := recvJSON(t, ws); reply["action"] != "pong" || reply["nonce"] != float64(42) {
		t.Fatal(reply)
	}
	sendJSON(t, ws, map[string]any{"action": "stop"})
	if next()["func"] != "remote_session_stop" {
		t.Fatal("missing stop")
	}
	waitDone(t, done)
}
