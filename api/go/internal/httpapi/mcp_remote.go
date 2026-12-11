package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	xdraw "golang.org/x/image/draw"
)

// KI-gesteuerte Fernsteuerung über MCP: der Server hält die Sitzung, das letzte Bild
// und alle Sicherheitsregeln; ein Browser ist nicht nötig, kann aber zusehen (join).

const (
	mcpRemoteActor           = "QDT-Assistent (KI)"
	mcpRemoteMaxSessions     = 8 // per user
	mcpRemoteObservationTTL  = 30 * time.Second
	mcpRemoteMaxFrameAge     = 2 * time.Second
	mcpRemoteHeldTimeout     = 15 * time.Second
	mcpRemoteIdleTimeout     = 10 * time.Minute
	mcpRemoteOperationTTL    = 5 * time.Minute
	mcpRemoteOperationLimit  = 128
	mcpRemoteObservationKeep = 64
	mcpRemoteAckTimeout      = 3 * time.Second
	mcpRemoteReplyTimeout    = 10 * time.Second
	mcpRemoteStableWindow    = 500 * time.Millisecond
	mcpRemoteFPS             = 5 // ponytail: every frame is decoded; raise only with lazy decoding
	mcpRemoteMaxTextRunes    = 2000
)

type mcpRemoteError struct{ Code, Message string }

func (e *mcpRemoteError) Error() string { return e.Code + ": " + e.Message }

func mcpRemoteFail(code, message string) error { return &mcpRemoteError{code, message} }

type mcpObservation struct {
	id       string
	seq      uint64
	epoch    int
	at       time.Time
	region   image.Rectangle // source pixels of the full picture
	source   image.Point
	width    int // returned image size
	height   int
	maxEdge  int
	print    uint64
	frameAge time.Duration
}

// point converts observation image pixels to the agent's normalised 0..1 input.
func (o *mcpObservation) point(x, y float64) (float64, float64, error) {
	if x < 0 || y < 0 || x >= float64(o.width) || y >= float64(o.height) {
		return 0, 0, mcpRemoteFail("COORDINATE_OUT_OF_RANGE", "Coordinates must lie inside the observation image.")
	}
	sx := float64(o.region.Min.X) + (x+0.5)*float64(o.region.Dx())/float64(o.width)
	sy := float64(o.region.Min.Y) + (y+0.5)*float64(o.region.Dy())/float64(o.height)
	return min(max(sx/float64(o.source.X), 0), 1), min(max(sy/float64(o.source.Y), 0), 1), nil
}

// sourceRect maps a rectangle in observation image pixels to source pixels.
func (o *mcpObservation) sourceRect(r image.Rectangle) image.Rectangle {
	scale := func(v, size, length int) int { return v * length / size }
	return image.Rect(o.region.Min.X+scale(r.Min.X, o.width, o.region.Dx()), o.region.Min.Y+scale(r.Min.Y, o.height, o.region.Dy()),
		o.region.Min.X+scale(r.Max.X, o.width, o.region.Dx()), o.region.Min.Y+scale(r.Max.Y, o.height, o.region.Dy()))
}

func (o *mcpObservation) metadata() fiber.Map {
	return fiber.Map{"observation_id": o.id, "seq": o.seq, "frame_age_ms": o.frameAge.Milliseconds(), "geometry_epoch": o.epoch,
		"image_size": fiber.Map{"w": o.width, "h": o.height}, "source_size": fiber.Map{"w": o.source.X, "h": o.source.Y},
		"region":        fiber.Map{"x": o.region.Min.X, "y": o.region.Min.Y, "w": o.region.Dx(), "h": o.region.Dy()},
		"expires_in_ms": mcpRemoteObservationTTL.Milliseconds()}
}

type mcpOperation struct {
	id, digest string
	at         time.Time
	result     fiber.Map
}

type mcpRemoteSession struct {
	id, agentID, hostname, mode string
	userID                      int64
	username                    string
	opened                      time.Time
	live                        *remoteLive
	now                         func() time.Time
	audit                       func(action string, meta map[string]any) error
	staleWait                   time.Duration // wait for a fresh frame after asking for a key frame
	ackTimeout                  time.Duration
	shutdown                    func() // stops the agent session and transport
	onClose                     func(*mcpRemoteSession)

	opMu      sync.Mutex // one action at a time
	closeOnce sync.Once

	mu           sync.Mutex
	canvas       *image.RGBA
	seq          uint64
	frameAt      time.Time
	epoch        int
	frameSignal  chan struct{}
	monitors     []fiber.Map
	selected     int64
	caps         fiber.Map
	observations map[string]*mcpObservation
	order        []string
	operations   []*mcpOperation
	lastAction   time.Time
	lastUse      time.Time
	waiters      map[string]chan fiber.Map
	clipboard    chan string
	closed       bool
}

func newMCPRemoteSession(id, agentID, hostname, mode string, userID int64, username string, live *remoteLive, now func() time.Time) *mcpRemoteSession {
	at := now()
	return &mcpRemoteSession{id: id, agentID: agentID, hostname: hostname, mode: mode, userID: userID, username: username,
		opened: at, live: live, now: now, staleWait: 1500 * time.Millisecond, ackTimeout: mcpRemoteAckTimeout, frameSignal: make(chan struct{}),
		selected: -2, observations: map[string]*mcpObservation{}, waiters: map[string]chan fiber.Map{}, lastUse: at, lastAction: at,
		audit: func(string, map[string]any) error { return nil }, shutdown: func() {}}
}

func decodeRemoteImage(mime, data any) (image.Image, error) {
	raw, err := base64.StdEncoding.DecodeString(data.(string))
	if err != nil {
		return nil, err
	}
	if mime == "image/png" {
		return png.Decode(bytes.NewReader(raw))
	}
	return jpeg.Decode(bytes.NewReader(raw))
}

// picture marks a new complete or patched picture; callers hold m.mu.
func (m *mcpRemoteSession) picture(seq uint64) {
	m.seq, m.frameAt = seq, m.now()
	close(m.frameSignal)
	m.frameSignal = make(chan struct{})
}

// handleFrame consumes one validated agent message.
func (m *mcpRemoteSession) handleFrame(frame fiber.Map) {
	switch frame["action"] {
	case "ready":
		m.mu.Lock()
		if caps, ok := frame["stream_caps"].(fiber.Map); ok {
			m.caps = caps
		}
		if monitors, ok := frame["monitors"].([]fiber.Map); ok {
			selected, _ := frame["selected_monitor"].(int64)
			if m.monitors != nil && (selected != m.selected || !reflect.DeepEqual(monitors, m.monitors)) {
				m.epoch++ // display layout changed: old coordinates no longer apply
			}
			m.monitors, m.selected = monitors, selected
		}
		m.mu.Unlock()
	case "frame":
		img, err := decodeRemoteImage(frame["mime"], frame["data"])
		if err != nil {
			return
		}
		seq, _ := remoteSeq(frame["seq"])
		bounds := img.Bounds()
		m.mu.Lock()
		if m.canvas == nil || m.canvas.Bounds().Size() != bounds.Size() {
			if m.canvas != nil {
				m.epoch++
			}
			m.canvas = image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		}
		draw.Draw(m.canvas, m.canvas.Bounds(), img, bounds.Min, draw.Src)
		m.picture(seq)
		m.mu.Unlock()
	case "tiles":
		width, height := frame["w"].(int64), frame["h"].(int64)
		tiles := frame["tiles"].([]fiber.Map)
		images := make([]image.Image, len(tiles))
		for i, tile := range tiles {
			img, err := decodeRemoteImage(tile["mime"], tile["data"])
			if err != nil {
				return
			}
			images[i] = img
		}
		seq, _ := remoteSeq(frame["seq"])
		m.mu.Lock()
		if m.canvas == nil || m.canvas.Bounds().Dx() != int(width) || m.canvas.Bounds().Dy() != int(height) {
			m.mu.Unlock()
			m.live.keyframe(m.now()) // tiles only patch a known picture
			return
		}
		for i, tile := range tiles {
			x, y := int(tile["x"].(int64)), int(tile["y"].(int64))
			rect := image.Rect(x, y, x+int(tile["w"].(int64)), y+int(tile["h"].(int64)))
			draw.Draw(m.canvas, rect, images[i], images[i].Bounds().Min, draw.Src)
		}
		m.picture(seq)
		m.mu.Unlock()
	case "input_ack", "ui_tree", "ui_result":
		id, _ := frame["id"].(string)
		m.mu.Lock()
		waiter := m.waiters[id]
		delete(m.waiters, id)
		m.mu.Unlock()
		if waiter != nil {
			waiter <- frame
		}
	case "clipboard":
		m.mu.Lock()
		waiter := m.clipboard
		m.clipboard = nil
		m.mu.Unlock()
		if waiter != nil {
			waiter <- frame["text"].(string)
		}
	case "error":
		_ = m.live.releaseHeld()
		if frame["code"] == "consent_session_changed" {
			go m.close("consent_session_changed")
		}
	case "end":
		go m.close("agent_ended")
	}
	m.live.observe(frame)
}

func (m *mcpRemoteSession) touch() {
	m.mu.Lock()
	m.lastUse = m.now()
	m.mu.Unlock()
}

// tick releases inputs held 15 s after the last action and reports idle sessions.
func (m *mcpRemoteSession) tick(now time.Time) bool {
	m.mu.Lock()
	idle := now.Sub(m.lastUse) >= mcpRemoteIdleTimeout || now.Sub(m.opened) >= remoteSessionTTL
	release := now.Sub(m.lastAction) >= mcpRemoteHeldTimeout
	m.mu.Unlock()
	if release && m.live.holding() && m.opMu.TryLock() {
		if m.live.releaseHeld() == nil {
			_ = m.audit("auto_release", map[string]any{"after_seconds": int(mcpRemoteHeldTimeout.Seconds())})
		}
		m.opMu.Unlock()
	}
	return idle
}

func (m *mcpRemoteSession) close(reason string) {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		_ = m.live.releaseHeld()
		m.shutdown()
		if m.onClose != nil {
			m.onClose(m)
		}
		_ = m.audit("session_ended", map[string]any{"reason": reason, "duration_seconds": int64(m.now().Sub(m.opened).Seconds())})
	})
}

func (m *mcpRemoteSession) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// fingerprint summarises a region as quantised 16x16 cell averages, so JPEG noise
// does not count as a change.
func fingerprint(img *image.RGBA, r image.Rectangle) uint64 {
	const grid = 16
	hash := fnv.New64a()
	var cell [3]byte
	for gy := 0; gy < grid; gy++ {
		y0, y1 := r.Min.Y+gy*r.Dy()/grid, r.Min.Y+(gy+1)*r.Dy()/grid
		for gx := 0; gx < grid; gx++ {
			x0, x1 := r.Min.X+gx*r.Dx()/grid, r.Min.X+(gx+1)*r.Dx()/grid
			var sum [3]int
			n := 0
			for y := y0; y < max(y1, y0+1) && y < r.Max.Y; y++ {
				row := img.Pix[img.PixOffset(x0, y):]
				for x := 0; x < max(x1-x0, 1) && x0+x < r.Max.X; x++ {
					sum[0] += int(row[4*x])
					sum[1] += int(row[4*x+1])
					sum[2] += int(row[4*x+2])
					n++
				}
			}
			for i := range cell {
				if n > 0 {
					cell[i] = byte(sum[i]/n) >> 4
				}
			}
			hash.Write(cell[:])
		}
	}
	return hash.Sum64()
}

// regionPrint fingerprints a region of the current picture; 0 means geometry changed.
func (m *mcpRemoteSession) regionPrint(r image.Rectangle) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.canvas == nil || !r.In(m.canvas.Bounds()) || r.Empty() {
		return 0
	}
	return fingerprint(m.canvas, r)
}

// screenshot crops region (zero = full picture), scales to max edge and records an observation.
func (m *mcpRemoteSession) screenshot(region image.Rectangle, maxEdge int) ([]byte, *mcpObservation, error) {
	m.mu.Lock()
	if m.canvas == nil {
		m.mu.Unlock()
		return nil, nil, mcpRemoteFail("NO_FRAME", "No picture received yet; retry in a moment.")
	}
	bounds := m.canvas.Bounds()
	if region.Empty() {
		region = bounds
	}
	if !region.In(bounds) {
		m.mu.Unlock()
		return nil, nil, mcpRemoteFail("REGION_OUT_OF_BOUNDS", "The region must lie inside the source picture.")
	}
	crop := image.NewRGBA(image.Rect(0, 0, region.Dx(), region.Dy()))
	draw.Draw(crop, crop.Bounds(), m.canvas, region.Min, draw.Src)
	now := m.now()
	obs := &mcpObservation{id: uuid.NewString(), seq: m.seq, epoch: m.epoch, at: now, region: region, source: bounds.Size(),
		maxEdge: maxEdge, print: fingerprint(crop, crop.Bounds()), frameAge: now.Sub(m.frameAt)}
	m.mu.Unlock()
	out := image.Image(crop)
	if edge := max(region.Dx(), region.Dy()); edge > maxEdge {
		scaled := image.NewRGBA(image.Rect(0, 0, max(1, region.Dx()*maxEdge/edge), max(1, region.Dy()*maxEdge/edge)))
		xdraw.BiLinear.Scale(scaled, scaled.Bounds(), crop, crop.Bounds(), xdraw.Src, nil)
		out = scaled
	}
	obs.width, obs.height = out.Bounds().Dx(), out.Bounds().Dy()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, out, &jpeg.Options{Quality: 80}); err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	m.observations[obs.id] = obs
	m.order = append(m.order, obs.id)
	if len(m.order) > mcpRemoteObservationKeep {
		delete(m.observations, m.order[0])
		m.order = m.order[1:]
	}
	m.mu.Unlock()
	return encoded.Bytes(), obs, nil
}

// observation returns a still valid observation: younger than 30 s and taken
// before no display or resolution change.
func (m *mcpRemoteSession) observation(id string) (*mcpObservation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	obs := m.observations[id]
	switch {
	case obs == nil:
		return nil, mcpRemoteFail("OBSERVATION_UNKNOWN", "Unknown observation; take a new screenshot.")
	case m.now().Sub(obs.at) > mcpRemoteObservationTTL:
		return nil, mcpRemoteFail("OBSERVATION_EXPIRED", "The observation is older than 30 s; take a new screenshot.")
	case obs.epoch != m.epoch:
		return nil, mcpRemoteFail("OBSERVATION_STALE", "The display or resolution changed; take a new screenshot.")
	}
	return obs, nil
}

func (m *mcpRemoteSession) hasObservation(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.observations[id] != nil
}

// requireFreshFrame rejects input when the newest picture is older than 2 s. A static
// screen may simply send nothing, so it asks once for a key frame first.
func (m *mcpRemoteSession) requireFreshFrame(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		m.mu.Lock()
		fresh, signal := m.canvas != nil && m.now().Sub(m.frameAt) <= mcpRemoteMaxFrameAge, m.frameSignal
		m.mu.Unlock()
		if fresh {
			return nil
		}
		if attempt > 0 {
			return mcpRemoteFail("FRAME_STALE", "The newest picture is older than 2 s; input was not sent.")
		}
		m.live.keyframe(m.now())
		timer := time.NewTimer(m.staleWait)
		select {
		case <-signal:
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
}

// waitFrame waits for the next picture after the current one.
func (m *mcpRemoteSession) waitFrame(ctx context.Context, timeout time.Duration) bool {
	m.mu.Lock()
	signal := m.frameSignal
	m.mu.Unlock()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-signal:
		return true
	case <-timer.C:
	case <-ctx.Done():
	}
	return false
}

// waitScreen waits until region differs from base ("changed") or holds still ("stable").
func (m *mcpRemoteSession) waitScreen(ctx context.Context, region image.Rectangle, base uint64, until string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	last, since := m.regionPrint(region), time.Now()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		print := m.regionPrint(region)
		switch {
		case until == "changed" && print != base:
			return true
		case until == "stable" && print != last:
			last, since = print, time.Now()
		case until == "stable" && time.Since(since) >= mcpRemoteStableWindow:
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return false
		}
	}
}

func (m *mcpRemoteSession) capability(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	enabled, _ := m.caps[name].(bool)
	return enabled
}

func mcpRemoteToken() string {
	var raw [9]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// request publishes fn and waits for the agent's answer carrying the same id.
func (m *mcpRemoteSession) request(ctx context.Context, id, fn string, payload map[string]string, timeout time.Duration) (fiber.Map, error) {
	waiter := make(chan fiber.Map, 1)
	m.mu.Lock()
	m.waiters[id] = waiter
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.waiters, id)
		m.mu.Unlock()
	}()
	if err := m.live.send(fn, payload); err != nil {
		return nil, mcpRemoteFail("TRANSPORT_UNAVAILABLE", "The agent could not be reached.")
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case reply := <-waiter:
		return reply, nil
	case <-timer.C:
	case <-ctx.Done():
	}
	return nil, mcpRemoteFail("OUTCOME_UNKNOWN", "The agent did not answer in time; the request may or may not have been carried out.")
}

// operation looks up operation_id in the idempotency cache (last 128, 5 min).
func (m *mcpRemoteSession) operation(id, digest string) (*mcpOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	kept := make([]*mcpOperation, 0, len(m.operations))
	for _, op := range m.operations {
		if now.Sub(op.at) < mcpRemoteOperationTTL {
			kept = append(kept, op)
		}
	}
	m.operations = kept
	for _, op := range kept {
		if op.id == id {
			if op.digest != digest {
				return nil, mcpRemoteFail("OPERATION_CONFLICT", "This operation_id was already used with different arguments.")
			}
			return op, nil
		}
	}
	return nil, nil
}

func (m *mcpRemoteSession) remember(op *mcpOperation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.operations = append(m.operations, op)
	if len(m.operations) > mcpRemoteOperationLimit {
		m.operations = m.operations[len(m.operations)-mcpRemoteOperationLimit:]
	}
}

func mcpRemoteDigest(args map[string]any) string {
	raw, _ := json.Marshal(args) // map keys are sorted
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// act runs remote_action. The returned image is nil for replayed operations.
func (m *mcpRemoteSession) act(ctx context.Context, args map[string]any) (fiber.Map, []byte, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.touch()
	opID, _ := args["operation_id"].(string)
	if !remoteTokenID.MatchString(opID) {
		return nil, nil, mcpRemoteFail("INVALID_ARGUMENT", "operation_id must be 1-64 characters [A-Za-z0-9_-].")
	}
	digest := mcpRemoteDigest(args)
	cached, err := m.operation(opID, digest)
	if err != nil {
		return nil, nil, err
	}
	if cached != nil {
		result := fiber.Map{"replayed": true}
		for key, value := range cached.result {
			result[key] = value
		}
		return result, nil, nil // never sent twice, also not after outcome_unknown
	}
	if m.mode != "control" {
		return nil, nil, mcpRemoteFail("VIEW_ONLY", "This session was opened in view mode.")
	}
	observationID, _ := args["observation_id"].(string)
	obs, err := m.observation(observationID)
	if err != nil {
		return nil, nil, err
	}
	if state := m.live.controlState(); state != remoteControlAI {
		return nil, nil, mcpRemoteFail("CONTROL_PAUSED", "A person paused or took over the session (state "+state+").")
	}
	events, err := mcpRemoteEvents(args, obs, true)
	if err != nil {
		return nil, nil, err
	}
	if err := m.requireFreshFrame(ctx); err != nil {
		return nil, nil, err
	}
	op := &mcpOperation{id: opID, digest: digest, at: m.now()}
	m.remember(op)
	base := m.regionPrint(obs.region)
	outcome, acknowledged := "ok", false
	ackID := ""
	var ack chan fiber.Map
	if m.capability("input_ack") {
		ackID = "a" + mcpRemoteToken()
		ack = make(chan fiber.Map, 1)
		events[len(events)-1]["id"] = ackID
		m.mu.Lock()
		m.waiters[ackID] = ack
		m.mu.Unlock()
		defer func() {
			m.mu.Lock()
			delete(m.waiters, ackID)
			m.mu.Unlock()
		}()
	}
	for i, event := range events {
		if err := m.live.input(remoteControlAI, event); err != nil {
			_ = m.live.releaseHeld()
			if i == 0 && err == errRemoteControlPaused {
				m.forget(op)
				return nil, nil, mcpRemoteFail("CONTROL_PAUSED", "A person paused or took over the session.")
			}
			outcome = "outcome_unknown"
			break
		}
	}
	if outcome == "ok" && ack != nil {
		timer := time.NewTimer(m.ackTimeout)
		select {
		case reply := <-ack:
			acknowledged = true
			if ok, _ := reply["ok"].(bool); !ok {
				outcome = "rejected"
			}
		case <-timer.C:
			outcome = "outcome_unknown"
		case <-ctx.Done():
			outcome = "outcome_unknown"
		}
		timer.Stop()
	}
	m.mu.Lock()
	m.lastAction = m.now()
	m.mu.Unlock()
	result := fiber.Map{"operation_id": opID, "outcome": outcome, "acknowledged": acknowledged, "events": len(events), "inputs_held": m.live.holding()}
	if outcome == "outcome_unknown" {
		result["hint"] = "The input may or may not have reached the device. It is not repeated; take a screenshot and decide with a new operation_id."
	}
	op.result = result
	if until, _ := args["wait"].(string); until != "" && outcome != "outcome_unknown" {
		waitMS, _ := args["wait_ms"].(float64)
		result["wait_met"] = m.waitScreen(ctx, obs.region, base, until, time.Duration(min(max(waitMS, 0), 5000))*time.Millisecond)
	}
	if m.regionPrint(obs.region) == 0 {
		return result, nil, nil // geometry changed meanwhile
	}
	image, next, err := m.screenshot(obs.region, obs.maxEdge)
	if err != nil {
		return result, nil, nil
	}
	shot := fiber.Map{}
	for key, value := range result {
		shot[key] = value
	}
	shot["observation"] = next.metadata()
	return shot, image, nil
}

func (m *mcpRemoteSession) forget(op *mcpOperation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, existing := range m.operations {
		if existing == op {
			m.operations = append(m.operations[:i], m.operations[i+1:]...)
			return
		}
	}
}

// Input event builders. Pointer coordinates are normalised 0..1 of the full picture.

var mcpRemoteButtons = map[string][2]int64{"left": {0, 1}, "right": {2, 2}, "middle": {1, 4}}

var mcpRemoteKeyNames = map[string][2]string{
	"ctrl": {"ControlLeft", "Control"}, "control": {"ControlLeft", "Control"}, "shift": {"ShiftLeft", "Shift"},
	"alt": {"AltLeft", "Alt"}, "meta": {"MetaLeft", "Meta"}, "win": {"MetaLeft", "Meta"}, "windows": {"MetaLeft", "Meta"}, "cmd": {"MetaLeft", "Meta"},
	"enter": {"Enter", "Enter"}, "return": {"Enter", "Enter"}, "tab": {"Tab", "Tab"}, "escape": {"Escape", "Escape"}, "esc": {"Escape", "Escape"},
	"backspace": {"Backspace", "Backspace"}, "delete": {"Delete", "Delete"}, "del": {"Delete", "Delete"}, "insert": {"Insert", "Insert"},
	"space": {"Space", " "}, "home": {"Home", "Home"}, "end": {"End", "End"}, "pageup": {"PageUp", "PageUp"}, "pagedown": {"PageDown", "PageDown"},
	"up": {"ArrowUp", "ArrowUp"}, "down": {"ArrowDown", "ArrowDown"}, "left": {"ArrowLeft", "ArrowLeft"}, "right": {"ArrowRight", "ArrowRight"},
	"capslock": {"CapsLock", "CapsLock"}, "printscreen": {"PrintScreen", "PrintScreen"}, "menu": {"ContextMenu", "ContextMenu"},
}

var mcpRemoteModifiers = map[string]bool{"ctrl": true, "shift": true, "alt": true, "meta": true}

// mcpRemoteKey maps a friendly name, a single character or a DOM KeyboardEvent.code.
func mcpRemoteKey(name string) (map[string]any, bool) {
	lower := strings.ToLower(name)
	if known, ok := mcpRemoteKeyNames[lower]; ok {
		return map[string]any{"type": "key", "code": known[0], "key": known[1]}, true
	}
	if len(name) == 1 {
		switch c := name[0]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			return map[string]any{"type": "key", "code": "Key" + strings.ToUpper(name), "key": lower}, true
		case c >= '0' && c <= '9':
			return map[string]any{"type": "key", "code": "Digit" + name, "key": name}, true
		}
	}
	if len(lower) >= 2 && len(lower) <= 3 && lower[0] == 'f' {
		var n int
		for _, c := range lower[1:] {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = n*10 + int(c-'0')
		}
		if n >= 1 && n <= 24 {
			return map[string]any{"type": "key", "code": strings.ToUpper(lower), "key": strings.ToUpper(lower)}, true
		}
	}
	if len(name) >= 2 && len(name) <= 32 && name[0] >= 'A' && name[0] <= 'Z' && remoteTokenID.MatchString(name) && !strings.ContainsAny(name, "_-") {
		return map[string]any{"type": "key", "code": name}, true // DOM code such as BracketLeft or Numpad5
	}
	return nil, false
}

func mcpKeyEvent(key map[string]any, kind string) map[string]any {
	event := map[string]any{"event": kind}
	for k, v := range key {
		event[k] = v
	}
	return event
}

func mcpPointer(kind string, x, y float64, button, buttons int64) map[string]any {
	return map[string]any{"type": "pointer", "event": kind, "x": x, "y": y, "button": button, "buttons": buttons}
}

// mcpRemoteEvents translates one remote_action (or sequence) into agent input events.
func mcpRemoteEvents(args map[string]any, obs *mcpObservation, allowSequence bool) ([]map[string]any, error) {
	invalid := func(message string) ([]map[string]any, error) {
		return nil, mcpRemoteFail("INVALID_ARGUMENT", message)
	}
	action, _ := args["action"].(string)
	point := func(xKey, yKey string) (float64, float64, error) {
		x, xok := args[xKey].(float64)
		y, yok := args[yKey].(float64)
		if !xok || !yok {
			return 0, 0, mcpRemoteFail("INVALID_ARGUMENT", action+" needs "+xKey+" and "+yKey+".")
		}
		return obs.point(x, y)
	}
	var mods []map[string]any
	if raw, ok := args["modifiers"].([]any); ok {
		for _, item := range raw {
			name, _ := item.(string)
			if !mcpRemoteModifiers[name] {
				return invalid("Modifiers are ctrl, shift, alt and meta.")
			}
			key, _ := mcpRemoteKey(name)
			mods = append(mods, key)
		}
	}
	wrap := func(events []map[string]any) []map[string]any {
		out := make([]map[string]any, 0, len(events)+2*len(mods))
		for _, mod := range mods {
			out = append(out, mcpKeyEvent(mod, "keydown"))
		}
		out = append(out, events...)
		for i := len(mods) - 1; i >= 0; i-- {
			out = append(out, mcpKeyEvent(mods[i], "keyup"))
		}
		return out
	}
	buttonName, _ := args["button"].(string)
	if buttonName == "" {
		buttonName = "left"
	}
	button, ok := mcpRemoteButtons[buttonName]
	if !ok {
		return invalid("button must be left, right or middle.")
	}
	switch action {
	case "move", "click", "double_click", "mouse_down", "mouse_up":
		x, y, err := point("x", "y")
		if err != nil {
			return nil, err
		}
		events := []map[string]any{mcpPointer("pointermove", x, y, -1, 0)}
		clicks := map[string]int{"click": 1, "double_click": 2}[action]
		for i := 0; i < clicks; i++ {
			events = append(events, mcpPointer("pointerdown", x, y, button[0], button[1]), mcpPointer("pointerup", x, y, button[0], 0))
		}
		if action == "mouse_down" {
			events = append(events, mcpPointer("pointerdown", x, y, button[0], button[1]))
		}
		if action == "mouse_up" {
			events = append(events, mcpPointer("pointerup", x, y, button[0], 0))
		}
		if action == "move" || action == "mouse_down" || action == "mouse_up" {
			return events, nil // modifiers only wrap complete gestures
		}
		return wrap(events), nil
	case "drag":
		x, y, err := point("x", "y")
		if err != nil {
			return nil, err
		}
		x2, y2, err := point("x2", "y2")
		if err != nil {
			return nil, err
		}
		events := []map[string]any{mcpPointer("pointermove", x, y, -1, 0), mcpPointer("pointerdown", x, y, button[0], button[1])}
		for step := 1; step <= 8; step++ {
			f := float64(step) / 8
			events = append(events, mcpPointer("pointermove", x+(x2-x)*f, y+(y2-y)*f, -1, button[1]))
		}
		return wrap(append(events, mcpPointer("pointerup", x2, y2, button[0], 0))), nil
	case "scroll":
		x, y, err := point("x", "y")
		if err != nil {
			return nil, err
		}
		dx, _ := args["scroll_x"].(float64)
		dy, _ := args["scroll_y"].(float64)
		if dx == 0 && dy == 0 || dx < -50 || dx > 50 || dy < -50 || dy > 50 {
			return invalid("scroll needs scroll_x or scroll_y between -50 and 50 lines.")
		}
		return wrap([]map[string]any{mcpPointer("pointermove", x, y, -1, 0), {"type": "wheel", "deltaX": dx, "deltaY": dy, "deltaMode": 1}}), nil
	case "key_press", "key_down", "key_up":
		name, _ := args["key"].(string)
		key, ok := mcpRemoteKey(name)
		if !ok {
			return invalid("Unknown key " + name + ".")
		}
		switch action {
		case "key_down":
			return []map[string]any{mcpKeyEvent(key, "keydown")}, nil
		case "key_up":
			return []map[string]any{mcpKeyEvent(key, "keyup")}, nil
		}
		return wrap([]map[string]any{mcpKeyEvent(key, "keydown"), mcpKeyEvent(key, "keyup")}), nil
	case "hotkey":
		raw, _ := args["keys"].([]any)
		if len(raw) < 1 || len(raw) > 5 {
			return invalid("hotkey needs 1 to 5 keys.")
		}
		keys := make([]map[string]any, 0, len(raw))
		for _, item := range raw {
			name, _ := item.(string)
			key, ok := mcpRemoteKey(name)
			if !ok {
				return invalid("Unknown key " + name + ".")
			}
			keys = append(keys, key)
		}
		events := make([]map[string]any, 0, 2*len(keys))
		for _, key := range keys {
			events = append(events, mcpKeyEvent(key, "keydown"))
		}
		for i := len(keys) - 1; i >= 0; i-- {
			events = append(events, mcpKeyEvent(keys[i], "keyup"))
		}
		return events, nil
	case "type_text":
		text, _ := args["text"].(string)
		runes := []rune(text)
		if len(runes) == 0 || len(runes) > mcpRemoteMaxTextRunes {
			return invalid("type_text needs 1 to 2000 characters.")
		}
		events := make([]map[string]any, 0, len(runes))
		for _, r := range runes {
			switch r {
			case '\n', '\t':
				key, _ := mcpRemoteKey(map[rune]string{'\n': "enter", '\t': "tab"}[r])
				events = append(events, mcpKeyEvent(key, "keydown"), mcpKeyEvent(key, "keyup"))
			case '\r':
			default:
				if !unicode.IsPrint(r) {
					return invalid("type_text contains a control character.")
				}
				events = append(events, map[string]any{"type": "text", "key": string(r)})
			}
		}
		if len(events) == 0 {
			return invalid("type_text needs printable text.")
		}
		return events, nil
	case "sequence":
		steps, _ := args["steps"].([]any)
		if !allowSequence || len(steps) < 1 || len(steps) > 8 {
			return invalid("sequence needs 1 to 8 steps and cannot be nested.")
		}
		var events []map[string]any
		for _, raw := range steps {
			step, ok := raw.(map[string]any)
			if !ok {
				return invalid("Each step must be an object.")
			}
			part, err := mcpRemoteEvents(step, obs, false)
			if err != nil {
				return nil, err
			}
			events = append(events, part...)
		}
		return events, nil
	}
	return invalid("Unknown action " + action + ".")
}
