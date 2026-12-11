package httpapi

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// End-to-end values are opaque to the server: it checks shape and control state only.
func TestRemoteE2ERelay(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	sessionID := "5d1c2b3a-d9cb-469f-a165-70867728950e"
	var mu sync.Mutex
	var actions []string
	url, _ := serveWS(t, func(w *wsConn) {
		s.remoteSession(w, remoteSession{agentID: wsTestAgent, sessionID: sessionID, userID: 1, requester: "owner", authorize: func(string) bool { return true },
			recordAction: func(_ context.Context, action string, metadata map[string]any) error {
				mu.Lock()
				defer mu.Unlock()
				actions = append(actions, action+":"+fmt.Sprint(metadata))
				return nil
			}})
	})
	ws := dialWS(t, url)
	point := base64.StdEncoding.EncodeToString(append([]byte{4}, make([]byte, 64)...))
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1, "e2e_pub": "AAAA"})
	if failure := recvJSON(t, ws); failure["code"] != "invalid_e2e_key" {
		t.Fatalf("invalid key %#v", failure)
	}
	sendJSON(t, ws, map[string]any{"action": "start", "width": 1280, "height": 720, "dpr": 1, "e2e_pub": point})
	if start := agent.next(); start["payload"].(map[string]any)["e2e_pub"] != point {
		t.Fatalf("start must relay the browser key %#v", start)
	}
	subject := wsTestAgent + ".remote." + sessionID
	agent.publish(subject, map[string]any{"action": "ready", "e2e_pub": point, "stream_caps": map[string]any{"ack": true, "e2e": int64(1)}})
	if ready := recvJSON(t, ws); ready["e2e_pub"] != point || ready["stream_caps"].(map[string]any)["e2e"] != float64(1) {
		t.Fatalf("ready %#v", ready)
	}

	sealed := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("c", 40))) // 12 nonce + 12 text + 16 tag
	sendJSON(t, ws, map[string]any{"action": "input", "event": map[string]any{"type": "enc", "d": "not base64!"}})
	sendJSON(t, ws, map[string]any{"action": "input", "event": map[string]any{"type": "enc", "d": sealed, "code": "KeyA"}})
	sendJSON(t, ws, map[string]any{"action": "input", "event": map[string]any{"type": "enc", "d": sealed}})
	if input := agent.next(); input["payload"].(map[string]any)["event"] != `{"d":"`+sealed+`","type":"enc"}` {
		t.Fatalf("enc input %#v", input)
	}

	// Clipboard both ways: ciphertext passes untouched, plaintext and ciphertext never mix.
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "push", "text_enc": sealed, "text": "leak"})
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "push", "text_enc": strings.Repeat("A", remoteMaxClipboardEnc+4)})
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "push", "text_enc": sealed})
	if push := agent.next(); push["func"] != "remote_session_clipboard_set" || push["payload"].(map[string]any)["text_enc"] != sealed || push["payload"].(map[string]any)["text"] != nil {
		t.Fatalf("clipboard push %#v", push)
	}
	sendJSON(t, ws, map[string]any{"action": "clipboard", "operation": "pull"})
	agent.next()
	agent.publish(subject, map[string]any{"action": "clipboard", "text_enc": sealed})
	if reply := recvJSON(t, ws); reply["text_enc"] != sealed || reply["text"] != nil {
		t.Fatalf("clipboard reply %#v", reply)
	}
	mu.Lock()
	if len(actions) != 2 || actions[0] != "clipboard_push:map[bytes:12 e2e:true]" {
		t.Fatalf("audits %#v", actions)
	}
	mu.Unlock()
}

func TestRemoteE2EAdmitAndRelease(t *testing.T) {
	sent := &sentInput{}
	live := newRemoteLive("agent", "s", 1, true, sent.send)
	enc := map[string]any{"type": "enc", "d": "AAAA"}
	if err := live.input(remoteControlHuman, enc); err != errRemoteControlAI {
		t.Fatalf("human enc input during AI control: %v", err)
	}
	live.control("takeover", "user", "tech")
	if err := live.input(remoteControlHuman, enc); err != nil || !live.holding() {
		t.Fatalf("enc input after takeover: %v holding=%v", err, live.holding())
	}
	live.control("pause", "user", "tech")
	calls := sent.list()
	if last := calls[len(calls)-1]; last["event"] != `{"type":"release"}` {
		t.Fatalf("pause after an encrypted key must release: %#v", calls)
	}
	if err := live.input(remoteControlHuman, enc); err != errRemoteControlPaused || live.holding() {
		t.Fatalf("paused enc input: %v holding=%v", err, live.holding())
	}
}
