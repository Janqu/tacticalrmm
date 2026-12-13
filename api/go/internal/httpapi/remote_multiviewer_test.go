package httpapi

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/net/websocket"
)

func TestRemoteViewerCap(t *testing.T) {
	live := newRemoteLive("agent", "s", 1, false, (&sentInput{}).send)
	if _, _, ok := live.join(&remoteViewer{owner: true, userID: 1}); !ok {
		t.Fatal("owner join denied")
	}
	viewers := []*remoteViewer{}
	for i := 0; i < remoteMaxViewers; i++ {
		viewer := &remoteViewer{userID: int64(10 + i)}
		if _, _, ok := live.join(viewer); !ok {
			t.Fatalf("viewer %d denied below the cap", i)
		}
		viewers = append(viewers, viewer)
	}
	if live.joinAllowed(99) {
		t.Fatal("joinAllowed above the cap")
	}
	if _, _, ok := live.join(&remoteViewer{userID: 99}); ok {
		t.Fatal("viewer above the cap joined")
	}
	live.leave(viewers[0])
	extra := &remoteViewer{userID: 99}
	if _, _, ok := live.join(extra); !ok {
		t.Fatal("freed slot not reusable")
	}
	for _, viewer := range append(viewers[1:], extra) {
		live.leave(viewer)
	}
}

func TestRemoteSlowViewerDoesNotStallController(t *testing.T) {
	sent := &sentInput{}
	live := newRemoteLive("agent", "s", 1, false, sent.send)
	// Nobody drains this viewer's queue: it stands for a stuck browser.
	slow := &remoteViewer{userID: 2, queue: make(chan fiber.Map, 1), done: make(chan struct{})}
	live.viewers[slow] = struct{}{}
	finished := make(chan struct{})
	go func() {
		for seq := 0; seq < 50; seq++ {
			live.observe(fiber.Map{"action": "frame", "seq": uint64(seq)})
		}
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("a slow viewer blocked the agent stream")
	}
	if len(slow.queue) != 1 {
		t.Fatalf("queue %d", len(slow.queue))
	}
	keyframes := 0
	for _, call := range sent.list() {
		if call["func"] == "remote_session_keyframe" {
			keyframes++
		}
	}
	if keyframes != 1 { // rate limited
		t.Fatalf("keyframe requests %d", keyframes)
	}
	// A dropped video picture makes the viewer wait for the next key frame.
	<-slow.queue
	live.mu.Lock()
	slow.queue <- fiber.Map{"action": "video", "key": false}
	if !slow.enqueue(fiber.Map{"action": "video", "key": false}) || !slow.resync {
		t.Fatal("full queue did not drop and resync")
	}
	<-slow.queue
	if slow.enqueue(fiber.Map{"action": "video", "key": false}); len(slow.queue) != 0 {
		t.Fatal("delta queued while waiting for a key frame")
	}
	if slow.enqueue(fiber.Map{"action": "video", "key": true}); len(slow.queue) != 1 || slow.resync {
		t.Fatal("key frame not queued")
	}
	live.mu.Unlock()
}

func TestRemoteJoinChecks(t *testing.T) {
	broker := fakeBroker(t)
	s := testServer(broker)
	sent := &sentInput{}
	register := func(agentID, sessionID string, edit func(*remoteLive)) {
		live := newRemoteLive(agentID, sessionID, 1, false, sent.send)
		live.ownerName = "owner"
		if edit != nil {
			edit(live)
		}
		s.registerRemoteLive(live)
	}
	register("other-agent", "foreign", nil)
	register(wsTestAgent, "consented", func(l *remoteLive) { l.consent = "ask" })
	register(wsTestAgent, "private", func(l *remoteLive) { l.ready = fiber.Map{"action": "ready", "desktop_mode": "private"} })
	register(wsTestAgent, "open", nil)
	url, done := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "viewer-session", userID: 2, requester: "viewer",
			authorize: func(string) bool { return true }})
	})
	viewer := dialWS(t, url)
	join := func(id string) map[string]any {
		sendJSON(t, viewer, map[string]any{"action": "start", "join_session_id": id, "width": 1280, "height": 720, "dpr": 1})
		return recvJSON(t, viewer)
	}
	// The viewer's ticket is scoped to its agent; another agent's session stays out of reach.
	if reply := join("foreign"); reply["code"] != "join_unavailable" {
		t.Fatalf("foreign agent %#v", reply)
	}
	// Device consent covers only the technician the device user accepted.
	if reply := join("consented"); reply["code"] != "join_unavailable" {
		t.Fatalf("consent session %#v", reply)
	}
	if reply := join("private"); reply["code"] != "terminal_permission_required" {
		t.Fatalf("private desktop %#v", reply)
	}
	if reply := join("open"); reply["action"] != "control_state" || reply["view_only"] != true || reply["owner"] != "owner" {
		t.Fatalf("open join %#v", reply)
	}
	sendJSON(t, viewer, map[string]any{"action": "input", "event": map[string]any{"type": "key", "event": "keydown", "code": "KeyA"}})
	sendJSON(t, viewer, map[string]any{"action": "stop"})
	waitDone(t, done)
	for _, call := range sent.list() {
		if call["func"] != "remote_session_keyframe" {
			t.Fatalf("viewer reached the device: %v", call)
		}
	}
}

func TestRemoteControllerEndDisconnectsViewers(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	sessionID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	var mu sync.Mutex
	audit := map[string][]map[string]any{}
	record := func(requester string) func(context.Context, string, map[string]any) error {
		return func(_ context.Context, action string, metadata map[string]any) error {
			mu.Lock()
			defer mu.Unlock()
			audit[requester] = append(audit[requester], map[string]any{"action": action, "metadata": metadata})
			return nil
		}
	}
	ownerURL, ownerDone := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: sessionID, userID: 1, requester: "owner", recordAction: record("owner"),
			authorize: func(string) bool { return true }})
	})
	owner := dialWS(t, ownerURL)
	sendJSON(t, owner, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1})
	agent.next()
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "ready"})
	if ready := recvJSON(t, owner); ready["action"] != "ready" {
		t.Fatalf("ready %#v", ready)
	}
	time.Sleep(50 * time.Millisecond) // observe stores ready right after relaying it
	viewers := []*websocket.Conn{}
	dones := []<-chan struct{}{}
	for i, name := range []string{"viewer-a", "viewer-b"} {
		url, done := serveWS(t, func(w *wsConn) {
			s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: name, userID: int64(2 + i), requester: name, recordAction: record(name),
				authorize: func(string) bool { return true }})
		})
		viewer := dialWS(t, url)
		sendJSON(t, viewer, map[string]any{"action": "start", "join_session_id": sessionID, "width": 1280, "height": 720, "dpr": 1})
		if ready := recvJSON(t, viewer); ready["action"] != "ready" {
			t.Fatalf("%s ready %#v", name, ready)
		}
		if state := recvJSON(t, viewer); state["action"] != "control_state" {
			t.Fatalf("%s state %#v", name, state)
		}
		viewers, dones = append(viewers, viewer), append(dones, done)
	}
	// One viewer leaving leaves the controller and the other viewer alone.
	sendJSON(t, viewers[1], map[string]any{"action": "stop"})
	waitDone(t, dones[1])
	time.Sleep(remoteKeyframeInterval)
	for len(agent.msgs) > 0 { // join key frame requests
		<-agent.msgs
	}
	agent.publish(wsTestAgent+".remote."+sessionID, map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": uint64(1)})
	if frame := recvJSON(t, owner); frame["action"] != "frame" {
		t.Fatalf("owner frame after viewer left %#v", frame)
	}
	if frame := recvJSON(t, viewers[0]); frame["action"] != "frame" {
		t.Fatalf("remaining viewer frame %#v", frame)
	}
	// The controller ends the session: the remaining viewer is told and disconnected.
	sendJSON(t, owner, map[string]any{"action": "stop"})
	if stop := agent.next(); stop["func"] != "remote_session_stop" {
		t.Fatalf("stop %#v", stop)
	}
	waitDone(t, ownerDone)
	if end := recvJSON(t, viewers[0]); end["action"] != "end" || end["reason"] != "session_ended" {
		t.Fatalf("viewer end %#v", end)
	}
	waitDone(t, dones[0])
	mu.Lock()
	defer mu.Unlock()
	for _, name := range []string{"viewer-a", "viewer-b"} {
		actions := []string{}
		for _, entry := range audit[name] {
			actions = append(actions, entry["action"].(string))
		}
		if len(actions) != 2 || actions[0] != "session_joined" || actions[1] != "session_left" {
			t.Fatalf("%s audit %v", name, actions)
		}
		if left := audit[name][1]["metadata"].(map[string]any); left["joined_session_id"] != sessionID {
			t.Fatalf("%s leave audit %v", name, left)
		}
	}
	if last := audit["owner"][len(audit["owner"])-1]; last["action"] != "session_ended" {
		t.Fatalf("owner audit %v", audit["owner"])
	}
}
