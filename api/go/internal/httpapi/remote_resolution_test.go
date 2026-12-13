package httpapi

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestRemoteResolutionAction(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	allowed := true
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "0f8fad5b-d9cb-469f-a165-70867728950e", authorize: func(string) bool { return allowed }})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	agent.next()
	sendJSON(t, ws, map[string]any{"action": "resolution", "monitor_id": 0, "mode": "1920x1080; rm"})
	if reply := recvJSON(t, ws); reply["code"] != "invalid_resolution" {
		t.Fatalf("invalid mode %v", reply)
	}
	sendJSON(t, ws, map[string]any{"action": "resolution", "monitor_id": 0, "mode": "1920x1080"})
	if reply := recvJSON(t, ws); reply["code"] != "resolution_unsupported" {
		t.Fatalf("unsupported %v", reply)
	}
	agent.none()
	allowed = false
	sendJSON(t, ws, map[string]any{"action": "resolution", "monitor_id": 0, "mode": "1920x1080"})
	if reply := recvJSON(t, ws); reply["code"] != "permission_denied" {
		t.Fatalf("without input permission %v", reply)
	}
	waitDone(t, done)
}

func TestRemoteDisplayModeRelay(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	sessionID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	var mu sync.Mutex
	var audited []map[string]any
	record := func(_ context.Context, action string, details map[string]any) error {
		mu.Lock()
		defer mu.Unlock()
		if action == "display_mode" {
			audited = append(audited, details)
		}
		return nil
	}
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: sessionID, userID: 1, requester: "owner", recordAction: record, authorize: func(string) bool { return true }})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	agent.next()
	// Without the agent capability nothing is sent.
	sendJSON(t, ws, map[string]any{"action": "display_modes"})
	if reply := recvJSON(t, ws); reply["code"] != "resolution_unsupported" {
		t.Fatalf("no cap %v", reply)
	}
	agent.none()
	subject := wsTestAgent + ".remote." + sessionID
	agent.publish(subject, map[string]any{"action": "ready", "stream_caps": map[string]any{"display_modes": true}})
	if ready := recvJSON(t, ws); ready["stream_caps"].(map[string]any)["display_modes"] != true {
		t.Fatalf("ready %v", ready)
	}
	sendJSON(t, ws, map[string]any{"action": "display_modes"})
	if m := agent.next(); m["func"] != "remote_session_display_mode" || m["payload"].(map[string]any)["op"] != "list" {
		t.Fatalf("list %v", m)
	}
	for _, bad := range []map[string]any{{"width": 320, "height": 200}, {"width": 1920}, {"width": "1920", "height": 1080}, {"width": 8000, "height": 1080}, {"restore": "yes"}} {
		bad["action"] = "display_mode"
		sendJSON(t, ws, bad)
		if reply := recvJSON(t, ws); reply["code"] != "invalid_resolution" {
			t.Fatalf("%v: %v", bad, reply)
		}
	}
	agent.none()
	sendJSON(t, ws, map[string]any{"action": "display_mode", "width": 1920, "height": 1080})
	if p := agent.next()["payload"].(map[string]any); p["op"] != "set" || p["width"] != "1920" || p["height"] != "1080" || p["session_id"] != sessionID {
		t.Fatalf("set %v", p)
	}
	sendJSON(t, ws, map[string]any{"action": "display_mode", "restore": true})
	if p := agent.next()["payload"].(map[string]any); p["op"] != "restore" || p["width"] != nil {
		t.Fatalf("restore %v", p)
	}
	mu.Lock()
	if len(audited) != 2 || audited[0]["width"] != int64(1920) || audited[1]["op"] != "restore" {
		t.Fatalf("audit %v", audited)
	}
	mu.Unlock()
	agent.publish(subject, map[string]any{"action": "display_modes", "op": "set", "ok": true, "monitor_id": int64(0), "modes": []any{map[string]any{"w": int64(1920), "h": int64(1080)}}, "current": map[string]any{"w": int64(1920), "h": int64(1080)}, "restorable": true})
	if reply := recvJSON(t, ws); reply["action"] != "display_modes" || reply["restorable"] != true || len(reply["modes"].([]any)) != 1 {
		t.Fatalf("result %v", reply)
	}
	// A paused session does not change the device.
	sendJSON(t, ws, map[string]any{"action": "control", "state": "pause"})
	recvJSON(t, ws)
	sendJSON(t, ws, map[string]any{"action": "display_mode", "width": 1920, "height": 1080})
	if reply := recvJSON(t, ws); reply["code"] != "control_paused" {
		t.Fatalf("paused %v", reply)
	}
	agent.none()

	// A viewer who joined gets neither the controls nor the answers.
	viewerURL, viewerDone := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "11111111-d9cb-469f-a165-70867728950e", userID: 2, requester: "viewer", authorize: func(string) bool { return true }})
	})
	viewer := dialWS(t, viewerURL)
	time.Sleep(remoteKeyframeInterval)
	sendJSON(t, viewer, map[string]any{"action": "start", "join_session_id": sessionID, "width": 1280, "height": 720, "dpr": 1})
	recvJSON(t, viewer) // ready
	recvJSON(t, viewer) // control_state
	agent.next()        // join key frame
	sendJSON(t, viewer, map[string]any{"action": "display_mode", "width": 1920, "height": 1080})
	sendJSON(t, viewer, map[string]any{"action": "display_modes"})
	agent.none()
	agent.publish(subject, map[string]any{"action": "display_modes", "op": "list", "ok": false, "error": "monitor_required", "monitor_id": int64(-1), "modes": []any{}})
	if reply := recvJSON(t, ws); reply["error"] != "monitor_required" {
		t.Fatalf("owner answer %v", reply)
	}
	viewer.Close()
	waitDone(t, viewerDone)
	ws.Close()
	waitDone(t, done)
}
