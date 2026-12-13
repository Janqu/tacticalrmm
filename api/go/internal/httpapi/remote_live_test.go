package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

type sentInput struct {
	mu    sync.Mutex
	calls []map[string]string
}

func (s *sentInput) send(fn string, payload map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := map[string]string{"func": fn}
	for k, v := range payload {
		copied[k] = v
	}
	s.calls = append(s.calls, copied)
	return nil
}

func (s *sentInput) list() []map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]string(nil), s.calls...)
}

func TestRemoteControlStateTransitions(t *testing.T) {
	cases := []struct {
		ai      bool
		actions []string
		want    string
	}{
		{true, nil, remoteControlAI},
		{true, []string{"pause"}, remoteControlPaused},
		{true, []string{"pause", "resume"}, remoteControlAI},
		{true, []string{"takeover"}, remoteControlHuman},
		{true, []string{"takeover", "return"}, remoteControlAI},
		{true, []string{"takeover", "pause", "resume"}, remoteControlAI},
		{false, nil, remoteControlHuman},
		{false, []string{"pause", "resume"}, remoteControlHuman},
		{false, []string{"takeover"}, remoteControlHuman},
		{false, []string{"return"}, remoteControlHuman},
	}
	for _, tc := range cases {
		live := newRemoteLive("agent", "s", 1, tc.ai, (&sentInput{}).send)
		for _, action := range tc.actions {
			live.control(action, "user", "tech")
		}
		if got := live.controlState(); got != tc.want {
			t.Fatalf("ai=%v %v: state %s want %s", tc.ai, tc.actions, got, tc.want)
		}
	}
}

func TestRemoteControlAdmitAndRelease(t *testing.T) {
	sent := &sentInput{}
	live := newRemoteLive("agent", "s", 1, true, sent.send)
	down := map[string]any{"type": "key", "event": "keydown", "code": "ShiftLeft"}
	if err := live.input(remoteControlHuman, down); err != errRemoteControlAI {
		t.Fatalf("human input during AI control: %v", err)
	}
	if err := live.input(remoteControlAI, down); err != nil || !live.holding() {
		t.Fatalf("AI input: %v holding=%v", err, live.holding())
	}
	if err := live.input(remoteControlAI, map[string]any{"type": "pointer", "event": "pointerdown", "x": 0.5, "y": 0.5, "button": int64(0), "buttons": int64(1)}); err != nil {
		t.Fatal(err)
	}
	// Pause releases everything the AI holds and blocks further AI input.
	live.control("pause", "user", "tech")
	calls := sent.list()
	if last := calls[len(calls)-1]; last["event"] != `{"type":"release"}` || live.holding() {
		t.Fatalf("pause did not release: %v", calls)
	}
	if err := live.input(remoteControlAI, down); err != errRemoteControlPaused {
		t.Fatalf("AI input while paused: %v", err)
	}
	if err := live.input(remoteControlHuman, down); err != errRemoteControlPaused {
		t.Fatalf("human input while paused: %v", err)
	}
	// Release is always allowed.
	if err := live.admit(remoteControlAI, map[string]any{"type": "release"}); err != nil {
		t.Fatal(err)
	}
	live.control("takeover", "user", "tech")
	if err := live.input(remoteControlHuman, down); err != nil {
		t.Fatalf("human input after takeover: %v", err)
	}
	if err := live.input(remoteControlAI, down); err != errRemoteControlPaused {
		t.Fatalf("AI input after takeover: %v", err)
	}
	before := len(sent.list())
	live.control("return", "user", "tech")
	if after := sent.list(); len(after) != before+1 || after[before]["event"] != `{"type":"release"}` {
		t.Fatalf("return did not release the human's keys: %v", after[before:])
	}
	// Nothing held: no release is sent.
	before = len(sent.list())
	live.control("pause", "user", "tech")
	if len(sent.list()) != before {
		t.Fatal("release sent without held input")
	}
}

func TestRemoteHeldTracking(t *testing.T) {
	var held remoteHeld
	held.track(map[string]any{"type": "key", "event": "keydown", "code": "KeyA"})
	held.track(map[string]any{"type": "pointer", "event": "pointerdown", "button": float64(2)})
	held.track(map[string]any{"type": "pointer", "event": "pointermove", "button": float64(-1)})
	if !held.any() {
		t.Fatal("nothing held")
	}
	held.track(map[string]any{"type": "key", "event": "keyup", "code": "KeyA"})
	held.track(map[string]any{"type": "pointer", "event": "pointerup", "button": float64(2)})
	if held.any() {
		t.Fatalf("still held %#v", held)
	}
	held.track(map[string]any{"type": "key", "event": "keydown", "code": "KeyB"})
	held.track(map[string]any{"type": "release"})
	if held.any() {
		t.Fatal("release did not clear")
	}
}

func TestRemoteJoinAllowed(t *testing.T) {
	live := newRemoteLive("agent", "s", 7, true, (&sentInput{}).send)
	if !live.joinAllowed(8) {
		t.Fatal("join without consent policy denied")
	}
	live.consent = "ask"
	if live.joinAllowed(8) || !live.joinAllowed(7) {
		t.Fatal("with device consent only the owner may join")
	}
}

func recvWS(t *testing.T, ws *websocket.Conn) (map[string]any, []byte) {
	t.Helper()
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var raw []byte
	if err := websocket.Message.Receive(ws, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) > 0 && raw[0] != '{' { // binary frames start with a big-endian header length
		return decodeRemoteBinary(t, raw)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v, nil
}

func TestRemoteSessionStreamV2AndJoin(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	sessionID := "0f8fad5b-d9cb-469f-a165-70867728950e"
	var mu sync.Mutex
	var actions []string
	record := func(_ context.Context, action string, _ map[string]any) error {
		mu.Lock()
		defer mu.Unlock()
		actions = append(actions, action)
		return nil
	}
	ownerURL, ownerDone := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: sessionID, userID: 1, requester: "owner", recordAction: record,
			authorize: func(string) bool { return true }})
	})
	owner := dialWS(t, ownerURL)
	sendJSON(t, owner, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1, "stream": "tiles", "ack": true, "binary": true})
	payload := agent.next()["payload"].(map[string]any)
	if payload["stream"] != "tiles" || payload["ack"] != "1" || payload["binary"] != nil {
		t.Fatalf("start payload %#v", payload)
	}
	subject := wsTestAgent + ".remote." + sessionID
	agent.publish(subject, map[string]any{"action": "ready", "stream_caps": map[string]any{"tiles": true, "ack": true}})
	if ready, _ := recvWS(t, owner); ready["action"] != "ready" || ready["stream_caps"].(map[string]any)["tiles"] != true {
		t.Fatalf("ready %#v", ready)
	}
	agent.publish(subject, map[string]any{"action": "frame", "mime": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("pic")), "seq": uint64(3)})
	header, data := recvWS(t, owner)
	if header["action"] != "frame" || string(data) != "pic" {
		t.Fatalf("binary frame %#v %q", header, data)
	}
	// Acks must name a sent picture and move forward.
	sendJSON(t, owner, map[string]any{"action": "ack", "seq": 9})
	sendJSON(t, owner, map[string]any{"action": "ack", "seq": 3})
	if ack := agent.next(); ack["func"] != "remote_session_ack" || ack["payload"].(map[string]any)["seq"] != "3" {
		t.Fatalf("ack %#v", ack)
	}
	sendJSON(t, owner, map[string]any{"action": "ack", "seq": 3})
	sendJSON(t, owner, map[string]any{"action": "keyframe"})
	if keyframe := agent.next(); keyframe["func"] != "remote_session_keyframe" {
		t.Fatalf("keyframe %#v (duplicate ack forwarded?)", keyframe)
	}
	sendJSON(t, owner, map[string]any{"action": "keyframe"}) // rate limited
	agent.none()
	sendJSON(t, owner, map[string]any{"action": "input", "event": map[string]any{"type": "key", "event": "keydown", "code": "KeyA", "id": "bad id"}})
	agent.none()

	// A second browser joins the running session as viewer.
	viewerURL, viewerDone := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: "11111111-d9cb-469f-a165-70867728950e", userID: 2, requester: "viewer", recordAction: record,
			authorize: func(string) bool { return true }})
	})
	viewer := dialWS(t, viewerURL)
	sendJSON(t, viewer, map[string]any{"action": "start", "join_session_id": "unknown", "width": 1280, "height": 720, "dpr": 1})
	if failure := recvJSON(t, viewer); failure["code"] != "join_unavailable" {
		t.Fatalf("unknown join %#v", failure)
	}
	time.Sleep(remoteKeyframeInterval) // let the join's key frame request pass the rate limit
	sendJSON(t, viewer, map[string]any{"action": "start", "join_session_id": sessionID, "width": 1280, "height": 720, "dpr": 1})
	if ready := recvJSON(t, viewer); ready["action"] != "ready" {
		t.Fatalf("join ready replay %#v", ready)
	}
	if state := recvJSON(t, viewer); state["action"] != "control_state" || state["state"] != remoteControlHuman || state["actor"] != "user" || state["owner"] != "owner" || state["view_only"] != true {
		t.Fatalf("join state %#v", state)
	}
	if keyframe := agent.next(); keyframe["func"] != "remote_session_keyframe" || keyframe["payload"].(map[string]any)["session_id"] != sessionID {
		t.Fatalf("join keyframe %#v", keyframe)
	}
	agent.publish(subject, map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": uint64(4)})
	if frame := recvJSON(t, viewer); frame["action"] != "frame" || frame["data"] != "YWJj" {
		t.Fatalf("viewer frame %#v", frame)
	}
	if header, _ := recvWS(t, owner); header["seq"] != float64(4) {
		t.Fatalf("owner frame %#v", header)
	}
	// A viewer of a technician's session only watches: input, clipboard, shortcuts,
	// display changes and control actions never reach the device.
	for _, message := range []map[string]any{
		{"action": "input", "event": map[string]any{"type": "key", "event": "keydown", "code": "ShiftLeft"}},
		{"action": "input", "event": map[string]any{"type": "release"}},
		{"action": "clipboard", "operation": "push", "text": "secret"},
		{"action": "clipboard", "operation": "pull"},
		{"action": "shortcut", "name": "ctrl_alt_delete"},
		{"action": "display", "monitor_id": 1},
		{"action": "resize", "width": 800, "height": 600, "dpr": 1},
		{"action": "control", "state": "pause"},
		{"action": "control", "state": "takeover"},
	} {
		sendJSON(t, viewer, message)
	}
	agent.none()
	// The owner still controls: pausing reaches both browsers.
	sendJSON(t, owner, map[string]any{"action": "control", "state": "pause"})
	if state := recvJSON(t, viewer); state["state"] != remoteControlPaused || state["by"] != "owner" {
		t.Fatalf("viewer control_state %#v", state)
	}
	if state, _ := recvWS(t, owner); state["action"] != "control_state" || state["state"] != remoteControlPaused {
		t.Fatalf("owner control_state %#v", state)
	}
	sendJSON(t, owner, map[string]any{"action": "input", "event": map[string]any{"type": "key", "event": "keydown", "code": "KeyA"}})
	if failure, _ := recvWS(t, owner); failure["code"] != "control_paused" {
		t.Fatalf("paused input %#v", failure)
	}
	// The viewer leaving does not stop the agent session.
	sendJSON(t, viewer, map[string]any{"action": "stop"})
	waitDone(t, viewerDone)
	agent.none()
	sendJSON(t, owner, map[string]any{"action": "stop"})
	if stop := agent.next(); stop["func"] != "remote_session_stop" || stop["payload"].(map[string]any)["session_id"] != sessionID {
		t.Fatalf("stop %#v", stop)
	}
	waitDone(t, ownerDone)
	mu.Lock()
	defer mu.Unlock()
	if joined := strings.Join(actions, ","); !strings.Contains(joined, "session_joined") || !strings.Contains(joined, "session_left") || !strings.Contains(joined, "control_pause") {
		t.Fatalf("audit %s", joined)
	}
}
