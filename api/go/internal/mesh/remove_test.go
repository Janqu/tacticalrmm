package mesh

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/websocket"
)

func TestRemoveDevice(t *testing.T) {
	if err := RemoveDevice(context.Background(), "http://insecure", "u", strings.Repeat("01", 32), strings.Repeat("ff", 48)); err == nil {
		t.Fatal("non-https site accepted")
	}
	if err := RemoveDevice(context.Background(), "https://mesh.example", "u", strings.Repeat("01", 32), ""); err == nil {
		t.Fatal("empty node accepted")
	}
	node, _ := NodeID(strings.Repeat("ab", 48))
	for _, result := range []string{"ok", "Access denied"} {
		requests := 0
		server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
			defer conn.Close()
			var request map[string]any
			if websocket.JSON.Receive(conn, &request) != nil {
				return
			}
			requests++
			ids, _ := request["nodeids"].([]any)
			if request["action"] != "removedevices" || len(ids) != 1 || ids[0] != node {
				t.Errorf("payload %v", request)
			}
			_ = websocket.JSON.Send(conn, map[string]any{"action": "removedevices", "responseid": "other", "result": "ok"})
			_ = websocket.JSON.Send(conn, map[string]any{"action": "removedevices", "responseid": request["responseid"], "result": result})
		}))
		c := client{strings.Replace(server.URL, "http", "ws", 1), "admin", strings.Repeat("01", 32)}
		_, err := c.request(context.Background(), map[string]any{"action": "removedevices", "nodeids": []string{node}})
		server.Close()
		if (err == nil) != (result == "ok") || requests != 1 {
			t.Fatalf("%s: err=%v requests=%d", result, err, requests)
		}
	}
}
