package mesh

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestDeviceGroupID(t *testing.T) {
	server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
		defer conn.Close()
		var request map[string]any
		if websocket.JSON.Receive(conn, &request) != nil || request["action"] != "meshes" {
			return
		}
		_ = websocket.JSON.Send(conn, map[string]any{"action": "event"})
		// MeshCentral may omit responseid; the first matching name wins.
		_ = websocket.JSON.Send(conn, map[string]any{"action": "meshes", "meshes": []any{
			map[string]any{"_id": "mesh//other", "name": "Other"},
			map[string]any{"_id": "mesh//abc$def", "name": "TacticalRMM"},
			map[string]any{"_id": "mesh//second", "name": "TacticalRMM"},
		}})
	}))
	defer server.Close()
	base := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := strings.Repeat("01", 32)
	if id, err := DeviceGroupID(ctx, base, "Admin", key, "TacticalRMM"); err != nil || id != "abc$def" {
		t.Fatalf("got %q %v", id, err)
	}
	if _, err := DeviceGroupID(ctx, base, "Admin", key, "missing"); err == nil {
		t.Fatal("missing device group must fail")
	}
}
