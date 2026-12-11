package httpapi

import "testing"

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
