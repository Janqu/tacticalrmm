package httpapi

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Laufende Fernsteuerungen dieses Prozesses (Vertrag Abschnitt 7): Steuerungszustand
// ai|human|paused, weitere Betrachter (join_session_id) und gehaltene Tasten/Maustasten.
// ponytail: nur prozesslokal; Beitreten klappt nur, wenn Browser-WS und Besitzer
// (Browser oder MCP) im selben Dienst laufen. Bei mehreren Diensten Zustand über NATS teilen.

const (
	remoteControlAI     = "ai"
	remoteControlHuman  = "human"
	remoteControlPaused = "paused"

	remoteKeyframeInterval = 500 * time.Millisecond
	// Joined viewers per session, the owner not counted.
	remoteMaxViewers = 4
	// Messages queued per joined viewer; a slower viewer loses pictures instead of
	// stalling the agent stream (and so the controller).
	remoteViewerQueue = 8
)

var (
	errRemoteControlPaused = errors.New("CONTROL_PAUSED")
	errRemoteControlAI     = errors.New("CONTROL_AI_ACTIVE")
)

type remoteViewer struct {
	w        *wsConn
	binary   bool
	owner    bool // the starting browser relays frames itself
	userID   int64
	username string

	// Joined viewers only: queue feeds the writer goroutine, done stops it.
	queue  chan fiber.Map
	done   chan struct{}
	stop   sync.Once
	resync bool // guarded by remoteLive.mu: a video picture was dropped, wait for a key frame
}

func (v *remoteViewer) run() {
	for {
		select {
		case <-v.done:
			return
		case frame := <-v.queue:
			if v.w.sendRemote(frame, v.binary) != nil {
				v.w.ws.Close()
				return
			}
		}
	}
}

func (v *remoteViewer) halt() {
	v.stop.Do(func() { close(v.done) })
}

// enqueue never blocks. It reports whether a key frame should be requested.
// Caller holds remoteLive.mu.
func (v *remoteViewer) enqueue(frame fiber.Map) bool {
	picture := false
	switch frame["action"] {
	case "frame", "tiles":
		picture = true
	case "video":
		picture = true
		if v.resync && frame["key"] != true {
			return false // undecodable until the next key frame
		}
		if frame["key"] == true {
			v.resync = false
		}
	}
	select {
	case v.queue <- frame:
		return false
	default:
	}
	if !picture {
		// Too far behind for a state message (ready, control_state, end): drop the viewer.
		go v.w.ws.Close()
		return false
	}
	v.resync = v.resync || frame["action"] == "video"
	return true
}

// viewOnly: viewers of a technician's session only watch. Viewers of an AI session
// keep the supervision rights of contract section 7 (pause, takeover).
func (l *remoteLive) viewOnly() bool {
	return !l.ai
}

type remoteLive struct {
	agentID, sessionID string
	ownerID            int64
	ownerName          string
	started            time.Time
	ai                 bool
	consent            string
	// send publishes a NATS func to the agent over the owner's stream.
	send func(fn string, payload map[string]string) error

	mu           sync.Mutex
	state        string
	viewers      map[*remoteViewer]struct{}
	ready        fiber.Map
	held         remoteHeld
	lastKeyframe time.Time
}

func newRemoteLive(agentID, sessionID string, ownerID int64, ai bool, send func(string, map[string]string) error) *remoteLive {
	state := remoteControlHuman
	if ai {
		state = remoteControlAI
	}
	return &remoteLive{agentID: agentID, sessionID: sessionID, ownerID: ownerID, started: time.Now(), ai: ai, consent: "off", send: send, state: state, viewers: map[*remoteViewer]struct{}{}}
}

// remoteHeld tracks keys and buttons pressed through this backend.
type remoteHeld struct {
	keys    map[string]bool
	buttons [5]bool
	// sealed: an end-to-end encrypted key event was relayed; the server cannot
	// see whether it is still pressed, so releaseHeld always fires afterwards.
	sealed bool
}

func (h *remoteHeld) track(event map[string]any) {
	kind, _ := event["type"].(string)
	name, _ := event["event"].(string)
	switch kind {
	case "key":
		code, _ := event["code"].(string)
		if code == "" {
			return
		}
		if h.keys == nil {
			h.keys = map[string]bool{}
		}
		if name == "keydown" && len(h.keys) < 256 {
			h.keys[code] = true
		} else if name == "keyup" {
			delete(h.keys, code)
		}
	case "pointer":
		if button, ok := remoteNumber(event["button"], 0, 4); ok {
			h.buttons[button] = name == "pointerdown" || h.buttons[button] && name != "pointerup"
		}
	case "enc":
		h.sealed = true
	case "release":
		*h = remoteHeld{}
	}
}

func (h *remoteHeld) any() bool {
	return len(h.keys) > 0 || h.buttons != [5]bool{} || h.sealed
}

func (s *Server) registerRemoteLive(live *remoteLive) {
	state := s.state()
	state.remoteMu.Lock()
	defer state.remoteMu.Unlock()
	if state.live == nil {
		state.live = map[string]*remoteLive{}
	}
	state.live[live.sessionID] = live
}

func (s *Server) remoteLiveSession(id string) *remoteLive {
	state := s.state()
	state.remoteMu.Lock()
	defer state.remoteMu.Unlock()
	return state.live[id]
}

// unregisterRemoteLive removes the session and ends every joined viewer.
func (s *Server) unregisterRemoteLive(live *remoteLive) {
	state := s.state()
	state.remoteMu.Lock()
	if state.live[live.sessionID] == live {
		delete(state.live, live.sessionID)
	}
	state.remoteMu.Unlock()
	live.mu.Lock()
	viewers := live.viewers
	live.viewers = map[*remoteViewer]struct{}{}
	live.mu.Unlock()
	for viewer := range viewers {
		if !viewer.owner {
			viewer.halt()
			go func(viewer *remoteViewer) {
				viewer.w.send(fiber.Map{"action": "end", "reason": "session_ended", "message": "Die steuernde Sitzung wurde beendet."})
				viewer.w.ws.Close()
			}(viewer)
		}
	}
}

// joinAllowed: with device consent only the owner may watch again; the device user
// consented to that requester, not to every technician.
func (l *remoteLive) joinAllowed(userID int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.joinAllowedLocked(userID)
}

func (l *remoteLive) joinAllowedLocked(userID int64) bool {
	return (l.consent == "off" || userID == l.ownerID) && l.viewerCountLocked() < remoteMaxViewers
}

func (l *remoteLive) viewerCountLocked() int {
	count := 0
	for viewer := range l.viewers {
		if !viewer.owner {
			count++
		}
	}
	return count
}

// remoteLiveSessions lists the sessions on agentID that userID could join.
func (s *Server) remoteLiveSessions(agentID string, userID int64) []fiber.Map {
	state := s.state()
	state.remoteMu.Lock()
	sessions := make([]*remoteLive, 0, len(state.live))
	for _, live := range state.live {
		if live.agentID == agentID {
			sessions = append(sessions, live)
		}
	}
	state.remoteMu.Unlock()
	out := []fiber.Map{}
	for _, live := range sessions {
		live.mu.Lock()
		viewers := live.viewerCountLocked()
		if live.consent == "off" || userID == live.ownerID {
			out = append(out, fiber.Map{"session_id": live.sessionID, "actor": remoteControlActor(live), "state": live.state,
				"started_by": live.ownerName, "started_at": live.started.UTC().Format(time.RFC3339), "viewers": viewers})
		}
		live.mu.Unlock()
	}
	return out
}

func (l *remoteLive) privateDesktop() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return remotePrivateDesktop(l.ready)
}

// join adds a viewer; a joined (non-owner) viewer is checked against consent and
// the viewer cap under the same lock, so concurrent joins cannot exceed it.
func (l *remoteLive) join(viewer *remoteViewer) (fiber.Map, string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !viewer.owner {
		if !l.joinAllowedLocked(viewer.userID) {
			return nil, "", false
		}
		viewer.queue, viewer.done = make(chan fiber.Map, remoteViewerQueue), make(chan struct{})
		go viewer.run()
	}
	l.viewers[viewer] = struct{}{}
	return l.ready, l.state, true
}

func (l *remoteLive) leave(viewer *remoteViewer) {
	l.mu.Lock()
	delete(l.viewers, viewer)
	l.mu.Unlock()
	if !viewer.owner {
		viewer.halt()
	}
}

// capability reports a stream_caps flag of the agent's last ready message.
func (l *remoteLive) capability(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	caps, _ := l.ready["stream_caps"].(fiber.Map)
	flag, _ := caps[key].(bool)
	return flag
}

func (l *remoteLive) controlState() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// observe remembers ready for late viewers and fans pictures out to joined viewers.
func (l *remoteLive) observe(frame fiber.Map) {
	switch frame["action"] {
	case "clipboard", "input_ack", "ui_tree", "ui_result", "display_modes":
		return // answers belong to whoever asked
	}
	l.mu.Lock()
	if frame["action"] == "ready" {
		l.ready = frame
	}
	behind := false
	for viewer := range l.viewers {
		if !viewer.owner && viewer.enqueue(frame) {
			behind = true
		}
	}
	l.mu.Unlock()
	if behind {
		l.keyframe(time.Now()) // rate limited; repaints what the slow viewer missed
	}
}

// admit checks an input event against the controller state and tracks held input.
// Releasing is always allowed.
func (l *remoteLive) admit(origin string, event map[string]any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if event["type"] != "release" {
		switch {
		case l.state == remoteControlPaused:
			return errRemoteControlPaused
		case origin == remoteControlAI && l.state != remoteControlAI:
			return errRemoteControlPaused
		case origin != remoteControlAI && l.state == remoteControlAI:
			return errRemoteControlAI
		}
	}
	l.held.track(event)
	return nil
}

// input admits and publishes one event to the agent.
func (l *remoteLive) input(origin string, event map[string]any) error {
	if err := l.admit(origin, event); err != nil {
		return err
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return l.send("remote_session_input", map[string]string{"session_id": l.sessionID, "event": string(encoded)})
}

func (l *remoteLive) holding() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held.any()
}

// releaseHeld lets the agent release everything it pressed for this session.
func (l *remoteLive) releaseHeld() error {
	l.mu.Lock()
	held := l.held.any()
	l.held = remoteHeld{}
	l.mu.Unlock()
	if !held {
		return nil
	}
	return l.send("remote_session_input", map[string]string{"session_id": l.sessionID, "event": `{"type":"release"}`})
}

// keyframe asks the agent for a complete picture, at most twice per second.
func (l *remoteLive) keyframe(now time.Time) {
	l.mu.Lock()
	if now.Sub(l.lastKeyframe) < remoteKeyframeInterval {
		l.mu.Unlock()
		return
	}
	l.lastKeyframe = now
	l.mu.Unlock()
	_ = l.send("remote_session_keyframe", map[string]string{"session_id": l.sessionID})
}

// control applies pause|resume|takeover|return and broadcasts a change.
func (l *remoteLive) control(action, actor, by string) (string, bool) {
	l.mu.Lock()
	previous, next := l.state, l.state
	switch action {
	case "pause":
		next = remoteControlPaused
	case "resume":
		if l.state == remoteControlPaused {
			next = remoteControlHuman
			if l.ai {
				next = remoteControlAI
			}
		}
	case "takeover":
		if l.ai {
			next = remoteControlHuman
		}
	case "return":
		if !l.ai {
			l.mu.Unlock()
			return previous, false
		}
		next = remoteControlAI
	default:
		l.mu.Unlock()
		return previous, false
	}
	l.state = next
	var owners []*remoteViewer
	message := fiber.Map{"action": "control_state", "state": next, "actor": actor, "by": by}
	for viewer := range l.viewers {
		if viewer.owner {
			owners = append(owners, viewer)
		} else if next != previous {
			viewer.enqueue(message)
		}
	}
	l.mu.Unlock()
	if next == previous {
		return next, true
	}
	// Whoever loses control must not leave keys or buttons pressed.
	_ = l.releaseHeld()
	for _, viewer := range owners {
		viewer.w.send(message)
	}
	return next, true
}
