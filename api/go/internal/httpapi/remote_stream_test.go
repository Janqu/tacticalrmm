package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestValidRemoteStreamFrames(t *testing.T) {
	tile := func(x, y, w, h int64, data string) map[string]any {
		return map[string]any{"x": x, "y": y, "w": w, "h": h, "mime": "image/jpeg", "data": data}
	}
	node := map[string]any{"eid": "e1", "role": "button", "name": "OK", "rect": map[string]any{"x": int64(1), "y": int64(2), "w": int64(30), "h": int64(20)}, "enabled": true, "focused": false, "children": []any{"e2"}}
	window := map[string]any{"handle": uint64(1234), "title": "Editor", "process": "notepad.exe", "pid": int64(42), "rect": map[string]any{"x": int64(-8), "y": int64(0), "w": int64(800), "h": int64(600)}, "focused": true}
	manyTiles := make([]any, remoteMaxTiles+1)
	for i := range manyTiles {
		manyTiles[i] = tile(0, 0, 1, 1, "YQ==")
	}
	manyModes := make([]any, remoteMaxDisplayModes+1)
	for i := range manyModes {
		manyModes[i] = map[string]any{"w": int64(640 + i), "h": int64(480)}
	}
	cases := []struct {
		name  string
		frame map[string]any
		valid bool
	}{
		{"ready caps", map[string]any{"action": "ready", "stream_caps": map[string]any{"ack": true, "tiles": true, "h264": false, "codecs": []any{"jpeg", "h264"}}}, true},
		{"ready caps non-bool", map[string]any{"action": "ready", "stream_caps": map[string]any{"ack": "yes"}}, false},
		{"ready caps too many codecs", map[string]any{"action": "ready", "stream_caps": map[string]any{"codecs": []any{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}}, false},
		{"frame size", map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": uint64(1), "w": int64(1920), "h": int64(1080)}, true},
		{"frame size zero", map[string]any{"action": "frame", "mime": "image/jpeg", "data": "YWJj", "seq": uint64(1), "w": int64(0), "h": int64(1080)}, false},
		{"tiles", map[string]any{"action": "tiles", "seq": uint64(4), "w": int64(100), "h": int64(50), "tiles": []any{tile(0, 0, 50, 50, "YWJj"), tile(50, 0, 50, 50, "YWJj")}}, true},
		{"tiles outside picture", map[string]any{"action": "tiles", "seq": uint64(4), "w": int64(100), "h": int64(50), "tiles": []any{tile(60, 0, 50, 50, "YWJj")}}, false},
		{"tiles empty", map[string]any{"action": "tiles", "seq": uint64(4), "w": int64(100), "h": int64(50), "tiles": []any{}}, false},
		{"tiles too many", map[string]any{"action": "tiles", "seq": uint64(4), "w": int64(100), "h": int64(50), "tiles": manyTiles}, false},
		{"tiles bad base64", map[string]any{"action": "tiles", "seq": uint64(4), "w": int64(100), "h": int64(50), "tiles": []any{tile(0, 0, 1, 1, "!!")}}, false},
		{"tiles total too large", map[string]any{"action": "tiles", "seq": uint64(4), "w": int64(100), "h": int64(50), "tiles": []any{tile(0, 0, 1, 1, strings.Repeat("A", remoteMaxFrameData)), tile(1, 0, 1, 1, "YQ==")}}, false},
		{"tiles missing seq", map[string]any{"action": "tiles", "w": int64(100), "h": int64(50), "tiles": []any{tile(0, 0, 1, 1, "YQ==")}}, false},
		{"video", map[string]any{"action": "video", "seq": uint64(5), "codec": "avc1.42E01F", "key": true, "w": int64(1920), "h": int64(1080), "ts": int64(33000), "data": "AAAAAQ=="}, true},
		{"video codec", map[string]any{"action": "video", "seq": uint64(5), "codec": "vp9", "key": true, "w": int64(1920), "h": int64(1080), "ts": int64(0), "data": "AAAAAQ=="}, false},
		{"video key type", map[string]any{"action": "video", "seq": uint64(5), "codec": "avc1.42E01F", "key": "1", "w": int64(1920), "h": int64(1080), "ts": int64(0), "data": "AAAAAQ=="}, false},
		{"cursor", map[string]any{"action": "cursor", "seq": uint64(1), "x": 0.5, "y": int64(1), "visible": true, "shape": map[string]any{"mime": "image/png", "data": "YWJj", "hx": int64(0), "hy": int64(3), "w": int64(32), "h": int64(32)}}, true},
		{"cursor outside", map[string]any{"action": "cursor", "seq": uint64(1), "x": 1.5, "y": 0.1, "visible": true}, false},
		{"cursor hotspot outside", map[string]any{"action": "cursor", "seq": uint64(1), "x": 0.5, "y": 0.1, "visible": true, "shape": map[string]any{"mime": "image/png", "data": "YWJj", "hx": int64(40), "hy": int64(3), "w": int64(32), "h": int64(32)}}, false},
		{"cursor shape svg", map[string]any{"action": "cursor", "seq": uint64(1), "x": 0.5, "y": 0.1, "visible": true, "shape": map[string]any{"mime": "image/svg+xml", "data": "YWJj", "hx": int64(0), "hy": int64(0), "w": int64(32), "h": int64(32)}}, false},
		{"input ack", map[string]any{"action": "input_ack", "id": "op-1_x", "ok": true}, true},
		{"input ack id", map[string]any{"action": "input_ack", "id": "bad id", "ok": true}, false},
		{"input ack long id", map[string]any{"action": "input_ack", "id": strings.Repeat("a", 65), "ok": true}, false},
		{"ui tree", map[string]any{"action": "ui_tree", "id": "u1", "nodes": []any{node}}, true},
		{"ui tree control char", map[string]any{"action": "ui_tree", "id": "u1", "nodes": []any{map[string]any{"eid": "e1", "role": "button", "name": "O\x07K", "rect": node["rect"], "enabled": true, "focused": false, "children": []any{}}}}, false},
		{"ui tree long name", map[string]any{"action": "ui_tree", "id": "u1", "nodes": []any{map[string]any{"eid": "e1", "role": "button", "name": strings.Repeat("x", remoteMaxUIText+1), "rect": node["rect"], "enabled": true, "focused": false, "children": []any{}}}}, false},
		{"ready caps display modes", map[string]any{"action": "ready", "stream_caps": map[string]any{"display_modes": true}}, true},
		{"display modes", map[string]any{"action": "display_modes", "op": "set", "ok": true, "monitor_id": int64(0), "modes": []any{map[string]any{"w": int64(1920), "h": int64(1080)}}, "current": map[string]any{"w": int64(1920), "h": int64(1080)}, "restorable": true}, true},
		{"display modes error", map[string]any{"action": "display_modes", "op": "list", "ok": false, "error": "monitor_required", "monitor_id": int64(-1), "modes": []any{}}, true},
		{"display modes no current", map[string]any{"action": "display_modes", "op": "list", "ok": true, "monitor_id": int64(0), "modes": []any{}}, false},
		{"display modes tiny", map[string]any{"action": "display_modes", "op": "list", "ok": true, "monitor_id": int64(0), "modes": []any{map[string]any{"w": int64(320), "h": int64(200)}}, "current": map[string]any{"w": int64(1920), "h": int64(1080)}}, false},
		{"display modes duplicate", map[string]any{"action": "display_modes", "op": "list", "ok": true, "monitor_id": int64(0), "modes": []any{map[string]any{"w": int64(1920), "h": int64(1080)}, map[string]any{"w": int64(1920), "h": int64(1080)}}, "current": map[string]any{"w": int64(1920), "h": int64(1080)}}, false},
		{"display modes too many", map[string]any{"action": "display_modes", "op": "list", "ok": true, "monitor_id": int64(0), "modes": manyModes, "current": map[string]any{"w": int64(1920), "h": int64(1080)}}, false},
		{"display modes op", map[string]any{"action": "display_modes", "op": "apply", "ok": true, "monitor_id": int64(0), "modes": []any{}, "current": map[string]any{"w": int64(1920), "h": int64(1080)}}, false},
		{"display modes error text", map[string]any{"action": "display_modes", "op": "set", "ok": false, "error": "Bad <b>", "monitor_id": int64(0), "modes": []any{}}, false},
		{"display modes silent failure", map[string]any{"action": "display_modes", "op": "set", "ok": false, "monitor_id": int64(0), "modes": []any{}}, false},
		{"display modes ok with error", map[string]any{"action": "display_modes", "op": "set", "ok": true, "error": "change_failed", "monitor_id": int64(0), "modes": []any{}, "current": map[string]any{"w": int64(1920), "h": int64(1080)}}, false},
		{"ui result windows", map[string]any{"action": "ui_result", "id": "u2", "op": "windows", "windows": []any{window}}, true},
		{"ui result act", map[string]any{"action": "ui_result", "id": "u3", "op": "act", "ok": false, "error": "not found"}, true},
		{"ui result op", map[string]any{"action": "ui_result", "id": "u3", "op": "shell"}, false},
		{"ui result pid", map[string]any{"action": "ui_result", "id": "u2", "windows": []any{map[string]any{"handle": int64(1), "title": "", "process": "", "pid": int64(-1), "rect": window["rect"], "focused": false}}}, false},
	}
	for _, tc := range cases {
		out, ok := validRemoteAgentFrame(tc.frame)
		if ok != tc.valid {
			t.Fatalf("%s: valid=%v want %v (%#v)", tc.name, ok, tc.valid, out)
		}
	}
	// Unknown fields never cross the trust boundary.
	out, _ := validRemoteAgentFrame(map[string]any{"action": "input_ack", "id": "x", "ok": true, "secret": "leak"})
	if _, leaked := out["secret"]; leaked {
		t.Fatal("unknown field relayed")
	}
}

func decodeRemoteBinary(t *testing.T, message []byte) (map[string]any, []byte) {
	t.Helper()
	if len(message) < 4 {
		t.Fatal("short binary frame")
	}
	n := binary.BigEndian.Uint32(message)
	var header map[string]any
	if err := json.Unmarshal(message[4:4+n], &header); err != nil {
		t.Fatal(err)
	}
	return header, message[4+n:]
}

func TestRemoteBinaryFrame(t *testing.T) {
	frame, _ := validRemoteAgentFrame(map[string]any{"action": "frame", "mime": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("jpegdata")), "seq": uint64(7)})
	message, ok := remoteBinaryFrame(frame)
	if !ok {
		t.Fatal("frame not encoded")
	}
	header, payload := decodeRemoteBinary(t, message)
	if header["action"] != "frame" || header["seq"] != float64(7) || header["data"] != nil || string(payload) != "jpegdata" {
		t.Fatalf("header=%v payload=%q", header, payload)
	}
	tiles, _ := validRemoteAgentFrame(map[string]any{"action": "tiles", "seq": uint64(8), "w": int64(10), "h": int64(10), "tiles": []any{
		map[string]any{"x": int64(0), "y": int64(0), "w": int64(5), "h": int64(5), "mime": "image/jpeg", "data": base64.StdEncoding.EncodeToString([]byte("first"))},
		map[string]any{"x": int64(5), "y": int64(5), "w": int64(5), "h": int64(5), "mime": "image/png", "data": base64.StdEncoding.EncodeToString([]byte("second!"))},
	}})
	message, ok = remoteBinaryFrame(tiles)
	if !ok {
		t.Fatal("tiles not encoded")
	}
	header, payload = decodeRemoteBinary(t, message)
	list := header["tiles"].([]any)
	second := list[1].(map[string]any)
	if string(payload) != "firstsecond!" || second["off"] != float64(5) || second["len"] != float64(7) || second["data"] != nil || second["mime"] != "image/png" {
		t.Fatalf("tiles header=%v payload=%q", header, payload)
	}
	video, _ := validRemoteAgentFrame(map[string]any{"action": "video", "seq": uint64(9), "codec": "avc1.42E01F", "key": true, "w": int64(2), "h": int64(2), "ts": int64(1), "data": base64.StdEncoding.EncodeToString([]byte{0, 0, 0, 1, 0x67})})
	message, _ = remoteBinaryFrame(video)
	header, payload = decodeRemoteBinary(t, message)
	if header["codec"] != "avc1.42E01F" || header["key"] != true || !bytes.Equal(payload, []byte{0, 0, 0, 1, 0x67}) {
		t.Fatalf("video header=%v", header)
	}
	if _, ok := remoteBinaryFrame(fiber.Map{"action": "status", "state": "x"}); ok {
		t.Fatal("status must stay JSON")
	}
}

func TestRemoteStartOptions(t *testing.T) {
	parse := func(raw string) (remoteStartV2, bool) {
		var content map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &content); err != nil {
			t.Fatal(err)
		}
		return remoteStartOptions(content)
	}
	if v, ok := parse(`{"action":"start"}`); !ok || v != (remoteStartV2{}) {
		t.Fatalf("legacy start %#v", v)
	}
	if v, ok := parse(`{"stream":"tiles","ack":true,"binary":true}`); !ok || v.stream != "tiles" || !v.ack || !v.ackSet || !v.binary {
		t.Fatalf("v2 start %#v", v)
	}
	for _, raw := range []string{`{"stream":"vp9"}`, `{"ack":"yes"}`, `{"binary":1}`} {
		if _, ok := parse(raw); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
}
