package mesh

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/websocket"
)

func TestWakePayloadAndAcknowledgement(t *testing.T) {
	for _, invalid := range []string{"", strings.Repeat("ab", 47), strings.Repeat("gg", 48), "node//injected"} {
		if _, err := wakePayload(invalid); err == nil {
			t.Fatal("invalid node accepted")
		}
	}
	for _, tc := range []struct {
		reply string
		ok    bool
	}{
		{"Used 3 device(s) to send wake packets", true}, {"Used 0 device(s) to send wake packets", true}, {"ok", true},
		{"No known MAC addresses for this device", false}, {"No network information for this device", false},
		{"Invalid nodeid", false}, {"Used -1 device(s) to send wake packets", false}, {"Used 1 device(s) to send wake packets junk", false},
	} {
		t.Run(tc.reply, func(t *testing.T) {
			payload, err := wakePayload(strings.Repeat("ff", 48))
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
				defer conn.Close()
				var request map[string]any
				if err := websocket.JSON.Receive(conn, &request); err != nil {
					t.Error(err)
					return
				}
				nodes, ok := request["nodeids"].([]any)
				if request["action"] != "wakedevices" || !ok || len(nodes) != 1 || nodes[0] != "node//"+strings.Repeat("$", 64) || len(request) != 3 {
					t.Error("incorrect MeshCentral WOL payload")
				}
				// Unsolicited or stale replies may not satisfy the operation.
				_ = websocket.JSON.Send(conn, map[string]any{"action": "wakedevices", "responseid": "wrong", "result": "ok"})
				_ = websocket.JSON.Send(conn, map[string]any{"action": "wakedevices", "responseid": request["responseid"], "result": tc.reply})
			}))
			defer server.Close()
			_, err = (client{strings.Replace(server.URL, "http", "ws", 1), "admin", strings.Repeat("01", 32)}).request(context.Background(), payload)
			if (err == nil) != tc.ok {
				t.Fatalf("acknowledgement accepted=%t want%t", err == nil, tc.ok)
			}
		})
	}
}
