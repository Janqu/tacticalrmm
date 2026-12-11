package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpTestClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *mcpTestClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *mcpTestClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type mcpTestRig struct {
	t      *testing.T
	m      *mcpRemoteSession
	clock  *mcpTestClock
	sent   *sentInput
	audits []string
	seq    uint64
	onSend func(fn string, payload map[string]string)
}

func newMCPTestRig(t *testing.T, mode string) *mcpTestRig {
	rig := &mcpTestRig{t: t, clock: &mcpTestClock{t: time.Unix(1_700_000_000, 0)}, sent: &sentInput{}}
	live := newRemoteLive("agent-1", "session-1", 1, true, func(fn string, payload map[string]string) error {
		_ = rig.sent.send(fn, payload)
		if rig.onSend != nil {
			rig.onSend(fn, payload)
		}
		return nil
	})
	rig.m = newMCPRemoteSession("session-1", "agent-1", "host", mode, 1, "tech", live, rig.clock.now)
	rig.m.staleWait, rig.m.ackTimeout = 20*time.Millisecond, 50*time.Millisecond
	var mu sync.Mutex
	rig.m.audit = func(action string, _ map[string]any) error {
		mu.Lock()
		defer mu.Unlock()
		rig.audits = append(rig.audits, action)
		return nil
	}
	return rig
}

func testJPEG(t *testing.T, w, h int, c color.Color) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{c}, image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

func tilePNG(t *testing.T, w, h int, c color.Color) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{c}, image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

// frame feeds a validated full picture through the same path as NATS messages.
func (r *mcpTestRig) frame(w, h int, c color.Color) {
	r.t.Helper()
	r.seq++
	frame, ok := validRemoteAgentFrame(map[string]any{"action": "frame", "mime": "image/jpeg", "data": testJPEG(r.t, w, h, c), "seq": r.seq})
	if !ok {
		r.t.Fatal("test frame invalid")
	}
	r.m.handleFrame(frame)
}

func (r *mcpTestRig) shot(maxEdge int) *mcpObservation {
	r.t.Helper()
	data, obs, err := r.m.screenshot(image.Rectangle{}, maxEdge)
	if err != nil || len(data) == 0 {
		r.t.Fatalf("screenshot: %v", err)
	}
	return obs
}

func (r *mcpTestRig) act(args map[string]any) (fiber.Map, error) {
	result, _, err := r.m.act(context.Background(), args)
	return result, err
}

func (r *mcpTestRig) inputs() []map[string]any {
	var out []map[string]any
	for _, call := range r.sent.list() {
		if call["func"] == "remote_session_input" {
			var event map[string]any
			if err := json.Unmarshal([]byte(call["event"]), &event); err != nil {
				r.t.Fatal(err)
			}
			out = append(out, event)
		}
	}
	return out
}

func (r *mcpTestRig) sentFunc(fn string) int {
	n := 0
	for _, call := range r.sent.list() {
		if call["func"] == fn {
			n++
		}
	}
	return n
}

func mcpCode(err error) string {
	var coded *mcpRemoteError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}

func click(obs *mcpObservation, op string, x, y float64) map[string]any {
	return map[string]any{"session_id": "session-1", "observation_id": obs.id, "operation_id": op, "action": "click", "x": x, "y": y}
}

func TestMCPRemoteObservationExpiryAndGeometry(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	rig.frame(320, 200, color.White)
	obs := rig.shot(1280)
	if _, err := rig.act(click(obs, "op1", 10, 10)); err != nil {
		t.Fatalf("fresh observation rejected: %v", err)
	}
	rig.clock.advance(31 * time.Second)
	rig.frame(320, 200, color.White) // the picture is fresh, the observation is not
	if _, err := rig.act(click(obs, "op2", 10, 10)); mcpCode(err) != "OBSERVATION_EXPIRED" {
		t.Fatalf("expired observation: %v", err)
	}
	obs = rig.shot(1280)
	rig.frame(640, 400, color.White) // resolution change
	if _, err := rig.act(click(obs, "op3", 10, 10)); mcpCode(err) != "OBSERVATION_STALE" {
		t.Fatalf("resolution change: %v", err)
	}
	monitors := func(selected int64) fiber.Map {
		frame, ok := validRemoteAgentFrame(map[string]any{"action": "ready", "selected_monitor": selected, "monitors": []any{
			map[string]any{"id": int64(0), "name": "A", "width": int64(640), "height": int64(400), "primary": true},
			map[string]any{"id": int64(1), "name": "B", "width": int64(640), "height": int64(400), "primary": false}}})
		if !ok {
			t.Fatal("ready invalid")
		}
		return frame
	}
	rig.m.handleFrame(monitors(0))
	obs = rig.shot(1280)
	rig.m.handleFrame(monitors(0)) // unchanged layout keeps observations
	if _, err := rig.act(click(obs, "op4", 10, 10)); err != nil {
		t.Fatalf("unchanged ready invalidated: %v", err)
	}
	obs = rig.shot(1280)
	rig.m.handleFrame(monitors(1))
	if _, err := rig.act(click(obs, "op5", 10, 10)); mcpCode(err) != "OBSERVATION_STALE" {
		t.Fatalf("display change: %v", err)
	}
	if _, err := rig.act(map[string]any{"observation_id": "nope", "operation_id": "op6", "action": "click", "x": 1.0, "y": 1.0}); mcpCode(err) != "OBSERVATION_UNKNOWN" {
		t.Fatalf("unknown observation: %v", err)
	}
}

func TestMCPRemoteRejectsStaleFrame(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	rig.frame(320, 200, color.White)
	obs := rig.shot(1280)
	rig.clock.advance(2100 * time.Millisecond)
	if _, err := rig.act(click(obs, "op1", 10, 10)); mcpCode(err) != "FRAME_STALE" {
		t.Fatalf("stale frame: %v", err)
	}
	if len(rig.inputs()) != 0 || rig.sentFunc("remote_session_keyframe") != 1 {
		t.Fatalf("stale frame sent input or skipped key frame request: %v", rig.sent.list())
	}
	// A static screen answers the key frame request; then input goes through.
	rig.onSend = func(fn string, _ map[string]string) {
		if fn == "remote_session_keyframe" {
			go rig.frame(320, 200, color.White)
		}
	}
	rig.clock.advance(remoteKeyframeInterval) // keyframe rate limit uses the session clock
	if _, err := rig.act(click(obs, "op2", 10, 10)); err != nil {
		t.Fatalf("fresh key frame not used: %v", err)
	}
}

func TestMCPRemoteCoordinates(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	rig.frame(1920, 1080, color.White)
	obs := rig.shot(1280)
	if obs.width != 1280 || obs.height != 720 {
		t.Fatalf("scaled size %dx%d", obs.width, obs.height)
	}
	cases := []struct {
		x, y, wantX, wantY float64
	}{
		{0, 0, 0.5 * 1.5 / 1920, 0.5 * 1.5 / 1080},
		{640, 360, 640.5 * 1.5 / 1920, 360.5 * 1.5 / 1080},
		{1279, 719, 1279.5 * 1.5 / 1920, 719.5 * 1.5 / 1080},
	}
	for _, tc := range cases {
		x, y, err := obs.point(tc.x, tc.y)
		if err != nil || math.Abs(x-tc.wantX) > 1e-9 || math.Abs(y-tc.wantY) > 1e-9 {
			t.Fatalf("point(%v,%v)=%v,%v err=%v", tc.x, tc.y, x, y, err)
		}
	}
	for _, p := range [][2]float64{{-1, 0}, {1280, 0}, {0, 720}} {
		if _, _, err := obs.point(p[0], p[1]); mcpCode(err) != "COORDINATE_OUT_OF_RANGE" {
			t.Fatalf("outside point %v: %v", p, err)
		}
	}
	// A cropped region keeps its offset in the source picture.
	_, crop, err := rig.m.screenshot(image.Rect(960, 540, 1920, 1080), 1280)
	if err != nil || crop.width != 960 || crop.height != 540 {
		t.Fatalf("crop %v %+v", err, crop)
	}
	if x, y, _ := crop.point(0, 0); math.Abs(x-960.5/1920) > 1e-9 || math.Abs(y-540.5/1080) > 1e-9 {
		t.Fatalf("crop point %v,%v", x, y)
	}
	if _, err := rig.act(click(obs, "op1", 640, 360)); err != nil {
		t.Fatal(err)
	}
	events := rig.inputs()
	if len(events) != 3 || events[1]["event"] != "pointerdown" || math.Abs(events[1]["x"].(float64)-640.5*1.5/1920) > 1e-9 {
		t.Fatalf("click events %v", events)
	}
	if _, _, err := rig.m.screenshot(image.Rect(1900, 0, 2000, 10), 1280); mcpCode(err) != "REGION_OUT_OF_BOUNDS" {
		t.Fatalf("region outside: %v", err)
	}
}

func TestMCPRemoteHeldInputAutoRelease(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	rig.frame(320, 200, color.White)
	obs := rig.shot(1280)
	if _, err := rig.act(map[string]any{"observation_id": obs.id, "operation_id": "down", "action": "key_down", "key": "shift"}); err != nil {
		t.Fatal(err)
	}
	if !rig.m.live.holding() {
		t.Fatal("key_down not tracked")
	}
	rig.m.tick(rig.clock.now().Add(14 * time.Second))
	if !rig.m.live.holding() {
		t.Fatal("released before 15 s")
	}
	rig.m.tick(rig.clock.now().Add(15 * time.Second))
	events := rig.inputs()
	if rig.m.live.holding() || events[len(events)-1]["type"] != "release" || !strings.Contains(strings.Join(rig.audits, ","), "auto_release") {
		t.Fatalf("auto release missing: %v %v", events, rig.audits)
	}
	if idle := rig.m.tick(rig.clock.now().Add(mcpRemoteIdleTimeout)); !idle {
		t.Fatal("idle session not reported")
	}
}

func TestMCPRemoteReleaseOnPauseErrorAndClose(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	shutdowns := 0
	rig.m.shutdown = func() { shutdowns++ }
	press := func(op string) {
		t.Helper()
		rig.frame(320, 200, color.White)
		obs := rig.shot(1280)
		if _, err := rig.act(map[string]any{"observation_id": obs.id, "operation_id": op, "action": "mouse_down", "x": 5.0, "y": 5.0}); err != nil {
			t.Fatal(err)
		}
	}
	lastIsRelease := func(when string) {
		t.Helper()
		events := rig.inputs()
		if rig.m.live.holding() || events[len(events)-1]["type"] != "release" {
			t.Fatalf("%s: no release %v", when, events)
		}
	}
	press("a")
	rig.m.live.control("pause", "user", "tech")
	lastIsRelease("pause")
	obs := rig.shot(1280)
	if _, err := rig.act(click(obs, "paused", 5, 5)); mcpCode(err) != "CONTROL_PAUSED" {
		t.Fatalf("input while paused: %v", err)
	}
	rig.m.live.control("resume", "user", "tech")
	press("b")
	rig.m.handleFrame(fiber.Map{"action": "error", "code": "input_failed", "message": "x"})
	lastIsRelease("agent error")
	press("c")
	rig.m.close("mcp_closed")
	rig.m.close("again")
	lastIsRelease("close")
	if shutdowns != 1 || !strings.HasSuffix(strings.Join(rig.audits, ","), "session_ended") {
		t.Fatalf("close shutdowns=%d audits=%v", shutdowns, rig.audits)
	}
}

func TestMCPRemoteIdempotency(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	rig.frame(320, 200, color.White)
	obs := rig.shot(1280)
	args := click(obs, "same", 10, 10)
	first, err := rig.act(args)
	if err != nil || first["outcome"] != "ok" {
		t.Fatalf("first %v %v", first, err)
	}
	sent := len(rig.inputs())
	again, err := rig.act(click(obs, "same", 10, 10))
	if err != nil || again["replayed"] != true || len(rig.inputs()) != sent {
		t.Fatalf("replay %v %v sent=%d", again, err, len(rig.inputs())-sent)
	}
	if _, err := rig.act(click(obs, "same", 11, 10)); mcpCode(err) != "OPERATION_CONFLICT" {
		t.Fatalf("conflict: %v", err)
	}
	// Rejected requests are not cached: the id stays usable with a new observation.
	if _, err := rig.act(click(&mcpObservation{id: "unknown"}, "retry", 1, 1)); mcpCode(err) != "OBSERVATION_UNKNOWN" {
		t.Fatal(err)
	}
	if _, err := rig.act(click(obs, "retry", 1, 1)); err != nil {
		t.Fatalf("id of a rejected request not reusable: %v", err)
	}
	// After 5 minutes the id may carry new arguments.
	rig.clock.advance(mcpRemoteOperationTTL)
	rig.frame(320, 200, color.White)
	obs = rig.shot(1280)
	if _, err := rig.act(click(obs, "same", 20, 20)); err != nil {
		t.Fatalf("expired id not reusable: %v", err)
	}
	// Only the last 128 operations are kept.
	for i := 0; i < mcpRemoteOperationLimit+1; i++ {
		rig.m.remember(&mcpOperation{id: "bulk" + string(rune('A'+i%26)) + strings.Repeat("x", i/26), digest: "d", at: rig.clock.now()})
	}
	if op, _ := rig.m.operation("bulkA", "other"); op != nil || len(rig.m.operations) != mcpRemoteOperationLimit {
		t.Fatalf("oldest operation kept: %v len=%d", op, len(rig.m.operations))
	}
	if _, err := rig.m.operation("bulkB", "other"); mcpCode(err) != "OPERATION_CONFLICT" {
		t.Fatalf("recent operation dropped: %v", err)
	}
}

func TestMCPRemoteOutcomeUnknownIsNotReplayed(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	ready, _ := validRemoteAgentFrame(map[string]any{"action": "ready", "stream_caps": map[string]any{"input_ack": true}})
	rig.m.handleFrame(ready)
	rig.frame(320, 200, color.White)
	obs := rig.shot(1280)
	result, err := rig.act(click(obs, "lost", 10, 10))
	if err != nil || result["outcome"] != "outcome_unknown" || result["acknowledged"] != false {
		t.Fatalf("missing ack: %v %v", result, err)
	}
	sent := len(rig.inputs())
	result, err = rig.act(click(obs, "lost", 10, 10))
	if err != nil || result["outcome"] != "outcome_unknown" || result["replayed"] != true || len(rig.inputs()) != sent {
		t.Fatalf("outcome_unknown replayed: %v %v", result, err)
	}
	// The agent's ack reports success or rejection.
	for _, tc := range []struct {
		ok   bool
		want string
	}{{true, "ok"}, {false, "rejected"}} {
		rig.onSend = func(fn string, payload map[string]string) {
			var event map[string]any
			_ = json.Unmarshal([]byte(payload["event"]), &event)
			if id, ok := event["id"].(string); ok {
				ack, _ := validRemoteAgentFrame(map[string]any{"action": "input_ack", "id": id, "ok": tc.ok})
				go rig.m.handleFrame(ack)
			}
		}
		result, err := rig.act(click(obs, "ack-"+tc.want, 10, 10))
		if err != nil || result["outcome"] != tc.want || result["acknowledged"] != true {
			t.Fatalf("ack %v: %v %v", tc.ok, result, err)
		}
		if events := rig.inputs(); events[len(events)-1]["id"] == nil || events[len(events)-2]["id"] != nil {
			t.Fatal("only the last event carries the ack id")
		}
	}
}

func TestMCPRemoteModeAndControlState(t *testing.T) {
	view := newMCPTestRig(t, "view")
	view.frame(320, 200, color.White)
	obs := view.shot(1280)
	if _, err := view.act(click(obs, "v", 1, 1)); mcpCode(err) != "VIEW_ONLY" {
		t.Fatalf("view mode input: %v", err)
	}
	rig := newMCPTestRig(t, "control")
	rig.frame(320, 200, color.White)
	obs = rig.shot(1280)
	rig.m.live.control("takeover", "user", "tech")
	if _, err := rig.act(click(obs, "t", 1, 1)); mcpCode(err) != "CONTROL_PAUSED" || len(rig.inputs()) != 0 {
		t.Fatalf("input after takeover: %v", err)
	}
	rig.m.live.control("return", "user", "tech")
	if _, err := rig.act(click(obs, "t", 1, 1)); err != nil {
		t.Fatalf("input after return: %v", err)
	}
}

func TestMCPRemoteSessionLimit(t *testing.T) {
	manager := newMCPRemoteManager()
	for i := 0; i < mcpRemoteMaxSessions; i++ {
		if !manager.reserve(1) {
			t.Fatalf("reservation %d refused", i)
		}
	}
	if manager.reserve(1) {
		t.Fatal("ninth session allowed")
	}
	if !manager.reserve(2) {
		t.Fatal("other user limited")
	}
	rig := newMCPTestRig(t, "view")
	manager.add(rig.m) // turns one reservation of user 1 into a session
	if manager.reserve(1) {
		t.Fatal("running session not counted")
	}
	rig.m.close("test")
	if !manager.reserve(1) {
		t.Fatal("closed session still counted")
	}
	if manager.get("session-1", 2) != nil {
		t.Fatal("foreign user sees session")
	}
}

func TestMCPRemoteTilesComposite(t *testing.T) {
	rig := newMCPTestRig(t, "view")
	rig.frame(64, 64, color.RGBA{255, 0, 0, 255})
	tiles, ok := validRemoteAgentFrame(map[string]any{"action": "tiles", "seq": uint64(10), "w": int64(64), "h": int64(64), "tiles": []any{
		map[string]any{"x": int64(32), "y": int64(32), "w": int64(32), "h": int64(32), "mime": "image/png", "data": tilePNG(t, 32, 32, color.RGBA{0, 0, 255, 255})}}})
	if !ok {
		t.Fatal("tiles invalid")
	}
	rig.m.handleFrame(tiles)
	rig.m.mu.Lock()
	patched, kept, seq := rig.m.canvas.RGBAAt(40, 40), rig.m.canvas.RGBAAt(5, 5), rig.m.seq
	rig.m.mu.Unlock()
	if patched.B < 200 || patched.R > 50 || kept.R < 200 || seq != 10 {
		t.Fatalf("composite patched=%v kept=%v seq=%d", patched, kept, seq)
	}
	wrong, _ := validRemoteAgentFrame(map[string]any{"action": "tiles", "seq": uint64(11), "w": int64(32), "h": int64(32), "tiles": []any{
		map[string]any{"x": int64(0), "y": int64(0), "w": int64(1), "h": int64(1), "mime": "image/png", "data": tilePNG(t, 1, 1, color.Black)}}})
	rig.m.handleFrame(wrong)
	if rig.sentFunc("remote_session_keyframe") != 1 {
		t.Fatal("tiles of another size must request a key frame")
	}
}

func TestMCPRemoteEvents(t *testing.T) {
	obs := &mcpObservation{width: 100, height: 100, region: image.Rect(0, 0, 100, 100), source: image.Pt(100, 100)}
	summary := func(events []map[string]any) string {
		parts := make([]string, 0, len(events))
		for _, e := range events {
			text := e["type"].(string)
			if kind, ok := e["event"].(string); ok {
				text += ":" + kind
			}
			if code, ok := e["code"].(string); ok {
				text += ":" + code
			}
			if key, ok := e["key"].(string); ok && e["type"] == "text" {
				text += ":" + key
			}
			parts = append(parts, text)
		}
		return strings.Join(parts, " ")
	}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "hotkey", "keys": []any{"ctrl", "shift", "esc"}}, "key:keydown:ControlLeft key:keydown:ShiftLeft key:keydown:Escape key:keyup:Escape key:keyup:ShiftLeft key:keyup:ControlLeft"},
		{map[string]any{"action": "key_press", "key": "a", "modifiers": []any{"ctrl"}}, "key:keydown:ControlLeft key:keydown:KeyA key:keyup:KeyA key:keyup:ControlLeft"},
		{map[string]any{"action": "type_text", "text": "Hä\n"}, "text:H text:ä key:keydown:Enter key:keyup:Enter"},
		{map[string]any{"action": "click", "x": 1.0, "y": 1.0, "button": "right"}, "pointer:pointermove pointer:pointerdown pointer:pointerup"},
		{map[string]any{"action": "scroll", "x": 1.0, "y": 1.0, "scroll_y": -3.0}, "pointer:pointermove wheel"},
		{map[string]any{"action": "key_press", "key": "F5"}, "key:keydown:F5 key:keyup:F5"},
		{map[string]any{"action": "key_press", "key": "BracketLeft"}, "key:keydown:BracketLeft key:keyup:BracketLeft"},
		{map[string]any{"action": "sequence", "steps": []any{map[string]any{"action": "key_down", "key": "alt"}, map[string]any{"action": "key_up", "key": "alt"}}}, "key:keydown:AltLeft key:keyup:AltLeft"},
	}
	for _, tc := range cases {
		events, err := mcpRemoteEvents(tc.args, obs, true)
		if err != nil || summary(events) != tc.want {
			t.Fatalf("%v: %q err=%v", tc.args, summary(events), err)
		}
	}
	drag, _ := mcpRemoteEvents(map[string]any{"action": "drag", "x": 0.0, "y": 0.0, "x2": 99.0, "y2": 99.0}, obs, true)
	if len(drag) != 11 || drag[1]["event"] != "pointerdown" || drag[5]["buttons"] != int64(1) || drag[10]["event"] != "pointerup" {
		t.Fatalf("drag %v", drag)
	}
	for _, args := range []map[string]any{
		{"action": "sequence", "steps": []any{map[string]any{"action": "sequence", "steps": []any{}}}},
		{"action": "sequence", "steps": make([]any, 9)},
		{"action": "scroll", "x": 1.0, "y": 1.0, "scroll_y": 51.0},
		{"action": "type_text", "text": "bell\a"},
		{"action": "type_text", "text": strings.Repeat("x", mcpRemoteMaxTextRunes+1)},
		{"action": "key_press", "key": "rm -rf"},
		{"action": "click", "x": 1.0},
		{"action": "click", "x": 1.0, "y": 1.0, "modifiers": []any{"hyper"}},
		{"action": "explode"},
	} {
		if _, err := mcpRemoteEvents(args, obs, true); mcpCode(err) != "INVALID_ARGUMENT" {
			t.Fatalf("%v accepted: %v", args, err)
		}
	}
}

func TestMCPRemoteStartPayload(t *testing.T) {
	payload := mcpRemoteStartPayload("id", remoteConsent{Mode: "off"})
	if payload["stream"] != "tiles" || payload["consent"] != "" || payload["session_id"] != "id" {
		t.Fatalf("payload %v", payload)
	}
	payload = mcpRemoteStartPayload("id", remoteConsent{Mode: "ask", OnTimeout: "deny", OnNoUser: "allow", TimeoutSeconds: 30})
	if payload["consent"] != "ask" || payload["consent_requester"] != "QDT-Assistent (KI)" || payload["stream"] == "h264" {
		t.Fatalf("consent payload %v", payload)
	}
}

func TestMCPRemoteToolAuditAndPermissions(t *testing.T) {
	rig := newMCPTestRig(t, "control")
	rig.frame(320, 200, color.White)
	rig.m.audit = func(string, map[string]any) error { return errors.New("db down") }
	if _, err := rig.m.tool(context.Background(), "remote_release_inputs", map[string]any{}); mcpCode(err) != "AUDIT_UNAVAILABLE" {
		t.Fatalf("unaudited action ran: %v", err)
	}
	if _, err := rig.m.tool(context.Background(), "remote_screenshot", map[string]any{}); err != nil {
		t.Fatalf("screenshot needs no audit row: %v", err)
	}
	var meta map[string]any
	rig.m.audit = func(_ string, m map[string]any) error { meta = m; return nil }
	obs := rig.shot(1280)
	if _, err := rig.m.tool(context.Background(), "remote_action", map[string]any{"observation_id": obs.id, "operation_id": "t", "action": "type_text", "text": "secret"}); err != nil {
		t.Fatal(err)
	}
	if meta["text"] != nil || meta["text_bytes"] != 6 || meta["action"] != "type_text" {
		t.Fatalf("audit metadata %v", meta)
	}
	s := &Server{}
	plain := &accounts.Principal{Role: &accounts.Role{}}
	for _, tool := range []string{"remote_action", "remote_ui_action", "remote_clipboard_get", "remote_clipboard_set"} {
		if _, err := s.mcpRemoteTool(context.Background(), plain, tool, map[string]any{}); err == nil || mcpCode(err) != "" {
			t.Fatalf("%s without permission: %v", tool, err)
		}
	}
	if _, err := s.mcpRemoteTool(context.Background(), plain, "remote_open", map[string]any{"agent_id": "a", "mode": "control"}); err == nil || mcpCode(err) != "" {
		t.Fatalf("control session without input permission: %v", err)
	}
	if _, err := s.mcpRemoteTool(context.Background(), plain, "remote_list_sessions", map[string]any{}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := s.mcpRemoteTool(context.Background(), plain, "remote_screenshot", map[string]any{"session_id": "x"}); mcpCode(err) != "SESSION_NOT_FOUND" {
		t.Fatalf("foreign session: %v", err)
	}
}

func TestMCPRemoteCatalogAndResult(t *testing.T) {
	var catalog []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &catalog); err != nil {
		t.Fatal(err)
	}
	readOnly := map[string]bool{"remote_list_sessions": true, "remote_screenshot": true, "remote_wait": true, "remote_ui_tree": true}
	found := 0
	for _, def := range catalog {
		if !mcpRemoteTools[def.Name] {
			continue
		}
		found++
		if def.ReadOnly != readOnly[def.Name] {
			t.Fatalf("%s readOnly=%v", def.Name, def.ReadOnly)
		}
		if _, err := def.InputSchema.Resolve(nil); err != nil {
			t.Fatalf("%s schema: %v", def.Name, err)
		}
	}
	if found != len(mcpRemoteTools) {
		t.Fatalf("catalog has %d of %d remote tools", found, len(mcpRemoteTools))
	}
	result := mcpRemoteResult(map[string]any{"image": base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8}), "observation_id": "o"})
	image, ok := result.Content[1].(*mcp.ImageContent)
	if result.IsError || !ok || !bytes.Equal(image.Data, []byte{0xff, 0xd8}) || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, `"observation_id":"o"`) {
		t.Fatalf("image result %#v", result)
	}
	failure := mcpRemoteResult(map[string]any{"error": map[string]any{"code": "CONTROL_PAUSED", "message": "paused"}})
	if !failure.IsError || failure.Content[0].(*mcp.TextContent).Text != "CONTROL_PAUSED: paused" {
		t.Fatalf("error result %#v", failure)
	}
}

func TestMCPRemoteHandlerRoundTrip(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		io.WriteString(w, `{"observation_id":"o1","image":"`+base64.StdEncoding.EncodeToString([]byte("jpg"))+`"}`)
	})
	handler := newMCPHandler(api, allowMCPTest)
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "remote_screenshot", "arguments": map[string]any{"session_id": "0f8fad5b-d9cb-469f-a165-70867728950e"}}})
	req := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-API-KEY", "caller-key")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	var response struct {
		Result struct {
			IsError bool             `json:"isError"`
			Content []map[string]any `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/remote-control/ai/remote_screenshot/" || gotBody["max_edge"] != float64(1280) {
		t.Fatalf("dispatch %s %v", gotPath, gotBody)
	}
	content := response.Result.Content
	if response.Result.IsError || len(content) != 2 || content[1]["type"] != "image" || content[1]["data"] != base64.StdEncoding.EncodeToString([]byte("jpg")) {
		t.Fatalf("result %s", out.Body.String())
	}
}

func TestMCPRemoteRouteIsInternalOnly(t *testing.T) {
	app := fiber.New()
	app.Post("/remote-control/ai/:tool/", mcpInternalOnly, func(c fiber.Ctx) error { return c.SendString("ok") })
	res, err := app.Test(httptest.NewRequest("POST", "/remote-control/ai/remote_open/", nil))
	if err != nil || res.StatusCode != 404 {
		t.Fatalf("public request reached the MCP bridge: %v %v", res, err)
	}
	out := httptest.NewRecorder()
	mcpInternalAPI(app).ServeHTTP(out, httptest.NewRequest("POST", "/remote-control/ai/remote_open/", nil))
	if out.Code != 200 {
		t.Fatalf("internal request blocked: %d", out.Code)
	}
}
