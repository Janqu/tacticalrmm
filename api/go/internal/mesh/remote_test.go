package mesh

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/websocket"
)

func TestNodeID(t *testing.T) {
	for _, bad := range []string{"", "zz", strings.Repeat("ab", 47)} {
		if _, err := NodeID(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if got, _ := NodeID(strings.Repeat("ff", 48)); got != "node//"+strings.Repeat("$", 64) {
		t.Fatal(got)
	}
	if err := RunCommands(context.Background(), "http://insecure", "u", strings.Repeat("01", 32), strings.Repeat("ff", 48), "x", 3); err == nil {
		t.Fatal("non-https site accepted")
	}
	if _, err := Cookie(context.Background(), "https://mesh.example", "u", strings.Repeat("01", 32), "bad", 1); err == nil {
		t.Fatal("bad node accepted")
	}
}

// Exercises reply matching through the unexported client over a local ws://
// fixture; a stale reply with a foreign responseid must never satisfy a call.
func TestRunCommandsAndCookieReplies(t *testing.T) {
	node, _ := NodeID(strings.Repeat("ab", 48))
	for _, tc := range []struct {
		name, action string
		reply        map[string]any
		ok           bool
	}{
		{"run ok", "runcommands", map[string]any{"result": "OK"}, true},
		{"run offline", "runcommands", map[string]any{"result": "Agent not connected"}, false},
		{"cookie", "getcookie", map[string]any{"cookie": "c00kie"}, true},
		{"cookie empty", "getcookie", map[string]any{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
				defer conn.Close()
				var request map[string]any
				if websocket.JSON.Receive(conn, &request) != nil {
					return
				}
				payload := map[string]any{"action": tc.action, "responseid": request["responseid"]}
				for k, v := range tc.reply {
					payload[k] = v
				}
				_ = websocket.JSON.Send(conn, map[string]any{"action": tc.action, "responseid": "other", "result": "OK", "cookie": "stale"})
				_ = websocket.JSON.Send(conn, payload)
			}))
			defer server.Close()
			c := client{strings.Replace(server.URL, "http", "ws", 1), "admin", strings.Repeat("01", 32)}
			payload := map[string]any{"action": "getcookie", "nodeid": node, "tag": "novnc", "tcpport": 5900}
			if tc.action == "runcommands" {
				payload = map[string]any{"action": "runcommands", "cmds": "x", "nodeids": []string{node}, "type": 3, "reply": false}
			}
			res, err := c.request(context.Background(), payload)
			if (err == nil) != tc.ok {
				t.Fatalf("err=%v", err)
			}
			if tc.ok && tc.action == "getcookie" && res.Cookie != "c00kie" {
				t.Fatal("stale cookie accepted", res.Cookie)
			}
		})
	}
}
