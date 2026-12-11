package httpapi

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"regexp"

	"github.com/gofiber/fiber/v3"
)

// Stream v2 (Fernsteuerung): ausgehandelte Bildformate, Cursor, Eingabequittungen und
// UI-Automation. Alles ist optional; ältere Agents senden weiter nur "frame".

const (
	remoteMaxImageEdge    = 16384
	remoteMaxTiles        = 64
	remoteMaxCursorShape  = 128 << 10
	remoteMaxUINodes      = 500
	remoteMaxUIWindows    = 256
	remoteMaxUIText       = 512
	remoteMaxDisplayModes = 64
)

var (
	remoteVideoCodec = regexp.MustCompile(`^avc1\.[0-9A-Fa-f]{6}$`)
	remoteTokenID    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	remoteElementID  = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	remoteErrorCode  = regexp.MustCompile(`^[a-z_]{1,64}$`)
)

// remoteDisplayMode prüft eine Geräteauflösung {w, h}: 640..7680 × 480..4320.
func remoteDisplayMode(value any) (fiber.Map, bool) {
	mode, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	w, wok := remoteNumber(mode["w"], 640, 7680)
	h, hok := remoteNumber(mode["h"], 480, 4320)
	return fiber.Map{"w": w, "h": h}, wok && hok
}

func remoteSeq(value any) (uint64, bool) {
	switch v := value.(type) {
	case uint64:
		return v, true
	case int64:
		return uint64(v), v >= 0
	case float64:
		return uint64(v), v >= 0 && v <= 1<<53 && math.Trunc(v) == v
	}
	return 0, false
}

func remoteUnit(value any) (float64, bool) {
	var v float64
	switch x := value.(type) {
	case float64:
		v = x
	case int64:
		v = float64(x)
	case uint64:
		v = float64(x)
	default:
		return 0, false
	}
	return v, v >= 0 && v <= 1 && !math.IsNaN(v)
}

func remoteBase64(value any, max int) (string, bool) {
	data, ok := value.(string)
	if !ok || len(data) == 0 || len(data) > max {
		return "", false
	}
	_, err := base64.StdEncoding.DecodeString(data)
	return data, err == nil
}

func remoteImageMime(value any) (string, bool) {
	mime, ok := value.(string)
	return mime, ok && (mime == "image/jpeg" || mime == "image/png")
}

func remoteRect(value any) (fiber.Map, bool) {
	rect, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	x, xok := remoteNumber(rect["x"], -65536, 65536)
	y, yok := remoteNumber(rect["y"], -65536, 65536)
	w, wok := remoteNumber(rect["w"], 0, 65536)
	h, hok := remoteNumber(rect["h"], 0, 65536)
	return fiber.Map{"x": x, "y": y, "w": w, "h": h}, xok && yok && wok && hok
}

func remoteStreamCaps(value any) (fiber.Map, bool) {
	input, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	out := fiber.Map{}
	for _, key := range []string{"ack", "tiles", "h264", "cursor", "input_ack", "ui_tree", "display_modes"} {
		if raw, exists := input[key]; exists {
			flag, ok := raw.(bool)
			if !ok {
				return nil, false
			}
			out[key] = flag
		}
	}
	if raw, exists := input["e2e"]; exists {
		version, ok := remoteNumber(raw, 1, 255)
		if !ok {
			return nil, false
		}
		out["e2e"] = version
	}
	if raw, exists := input["codecs"]; exists {
		items, ok := raw.([]any)
		if !ok || len(items) > 8 {
			return nil, false
		}
		codecs := make([]string, 0, len(items))
		for _, item := range items {
			codec, ok := remoteSessionText(item, 16)
			if !ok || codec == "" {
				return nil, false
			}
			codecs = append(codecs, codec)
		}
		out["codecs"] = codecs
	}
	return out, true
}

// validRemoteStreamFrame prüft die Stream-v2-Nachrichten; out enthält action bereits.
func validRemoteStreamFrame(action string, input map[string]any, out fiber.Map) bool {
	switch action {
	case "tiles":
		seq, sok := remoteSeq(input["seq"])
		width, wok := remoteNumber(input["w"], 1, remoteMaxImageEdge)
		height, hok := remoteNumber(input["h"], 1, remoteMaxImageEdge)
		items, iok := input["tiles"].([]any)
		if !sok || !wok || !hok || !iok || len(items) == 0 || len(items) > remoteMaxTiles {
			return false
		}
		tiles, total := make([]fiber.Map, 0, len(items)), 0
		for _, item := range items {
			tile, ok := item.(map[string]any)
			if !ok {
				return false
			}
			x, xok := remoteNumber(tile["x"], 0, width-1)
			y, yok := remoteNumber(tile["y"], 0, height-1)
			tw, twok := remoteNumber(tile["w"], 1, width)
			th, thok := remoteNumber(tile["h"], 1, height)
			mime, mok := remoteImageMime(tile["mime"])
			data, dok := remoteBase64(tile["data"], remoteMaxFrameData)
			if !xok || !yok || !twok || !thok || !mok || !dok || x+tw > width || y+th > height {
				return false
			}
			if total += len(data); total > remoteMaxFrameData {
				return false
			}
			tiles = append(tiles, fiber.Map{"x": x, "y": y, "w": tw, "h": th, "mime": mime, "data": data})
		}
		out["seq"], out["w"], out["h"], out["tiles"] = seq, width, height, tiles
	case "video":
		seq, sok := remoteSeq(input["seq"])
		codec, cok := input["codec"].(string)
		key, kok := input["key"].(bool)
		width, wok := remoteNumber(input["w"], 1, remoteMaxImageEdge)
		height, hok := remoteNumber(input["h"], 1, remoteMaxImageEdge)
		ts, tok := remoteNumber(input["ts"], 0, 1<<53)
		data, dok := remoteBase64(input["data"], remoteMaxFrameData)
		if !sok || !cok || !remoteVideoCodec.MatchString(codec) || !kok || !wok || !hok || !tok || !dok {
			return false
		}
		out["seq"], out["codec"], out["key"], out["w"], out["h"], out["ts"], out["data"] = seq, codec, key, width, height, ts, data
	case "cursor":
		seq, sok := remoteSeq(input["seq"])
		x, xok := remoteUnit(input["x"])
		y, yok := remoteUnit(input["y"])
		visible, vok := input["visible"].(bool)
		if !sok || !xok || !yok || !vok {
			return false
		}
		out["seq"], out["x"], out["y"], out["visible"] = seq, x, y, visible
		if raw, exists := input["shape"]; exists {
			shape, ok := raw.(map[string]any)
			if !ok || shape["mime"] != "image/png" {
				return false
			}
			data, dok := remoteBase64(shape["data"], remoteMaxCursorShape)
			w, wok := remoteNumber(shape["w"], 1, 256)
			h, hok := remoteNumber(shape["h"], 1, 256)
			hx, hxok := remoteNumber(shape["hx"], 0, w)
			hy, hyok := remoteNumber(shape["hy"], 0, h)
			if !dok || !wok || !hok || !hxok || !hyok {
				return false
			}
			out["shape"] = fiber.Map{"mime": "image/png", "data": data, "w": w, "h": h, "hx": hx, "hy": hy}
		}
	case "input_ack":
		id, iok := input["id"].(string)
		ok, okok := input["ok"].(bool)
		if !iok || !remoteTokenID.MatchString(id) || !okok {
			return false
		}
		out["id"], out["ok"] = id, ok
	case "display_modes":
		op, _ := input["op"].(string)
		ok, okok := input["ok"].(bool)
		monitor, mok := remoteNumber(input["monitor_id"], -1, 15)
		items, iok := input["modes"].([]any)
		if (op != "list" && op != "set" && op != "restore") || !okok || !mok || !iok || len(items) > remoteMaxDisplayModes {
			return false
		}
		modes, seen := make([]fiber.Map, 0, len(items)), map[[2]int64]bool{}
		for _, item := range items {
			mode, valid := remoteDisplayMode(item)
			if !valid {
				return false
			}
			key := [2]int64{mode["w"].(int64), mode["h"].(int64)}
			if seen[key] {
				return false
			}
			seen[key] = true
			modes = append(modes, mode)
		}
		out["op"], out["ok"], out["monitor_id"], out["modes"], out["restorable"] = op, ok, monitor, modes, false
		if raw, exists := input["restorable"]; exists {
			restorable, valid := raw.(bool)
			if !valid {
				return false
			}
			out["restorable"] = restorable
		}
		if raw, exists := input["current"]; exists {
			current, valid := remoteDisplayMode(raw)
			if !valid {
				return false
			}
			out["current"] = current
		} else if ok {
			return false
		}
		code, hasCode := input["error"].(string)
		if _, exists := input["error"]; exists && (!hasCode || ok || !remoteErrorCode.MatchString(code)) || !ok && !hasCode {
			return false
		}
		if hasCode {
			out["error"] = code
		}
	case "ui_tree":
		id, iok := input["id"].(string)
		items, nok := input["nodes"].([]any)
		if !iok || !remoteTokenID.MatchString(id) || !nok || len(items) > remoteMaxUINodes {
			return false
		}
		nodes := make([]fiber.Map, 0, len(items))
		for _, item := range items {
			node, ok := validRemoteUINode(item)
			if !ok {
				return false
			}
			nodes = append(nodes, node)
		}
		out["id"], out["nodes"] = id, nodes
	case "ui_result":
		id, iok := input["id"].(string)
		if !iok || !remoteTokenID.MatchString(id) {
			return false
		}
		out["id"] = id
		if raw, exists := input["op"]; exists {
			op, _ := raw.(string)
			if op != "windows" && op != "tree" && op != "act" && op != "launch" {
				return false
			}
			out["op"] = op
		}
		if raw, exists := input["ok"]; exists {
			ok, valid := raw.(bool)
			if !valid {
				return false
			}
			out["ok"] = ok
		}
		if raw, exists := input["error"]; exists {
			text, ok := remoteSessionText(raw, remoteMaxStatusLength)
			if !ok {
				return false
			}
			out["error"] = text
		}
		if raw, exists := input["windows"]; exists {
			items, ok := raw.([]any)
			if !ok || len(items) > remoteMaxUIWindows {
				return false
			}
			windows := make([]fiber.Map, 0, len(items))
			for _, item := range items {
				window, ok := validRemoteUIWindow(item)
				if !ok {
					return false
				}
				windows = append(windows, window)
			}
			out["windows"] = windows
		}
	default:
		return false
	}
	return true
}

func validRemoteUINode(value any) (fiber.Map, bool) {
	node, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	eid, eok := node["eid"].(string)
	role, rok := remoteSessionText(node["role"], 64)
	name, nok := remoteSessionText(node["name"], remoteMaxUIText)
	rect, rectOK := remoteRect(node["rect"])
	enabled, enok := node["enabled"].(bool)
	focused, fok := node["focused"].(bool)
	children, cok := node["children"].([]any)
	if !eok || !remoteElementID.MatchString(eid) || !rok || !nok || !rectOK || !enok || !fok || !cok || len(children) > remoteMaxUINodes {
		return nil, false
	}
	out := fiber.Map{"eid": eid, "role": role, "name": name, "rect": rect, "enabled": enabled, "focused": focused}
	if raw, exists := node["value"]; exists {
		text, ok := remoteSessionText(raw, remoteMaxUIText)
		if !ok {
			return nil, false
		}
		out["value"] = text
	}
	ids := make([]string, 0, len(children))
	for _, child := range children {
		id, ok := child.(string)
		if !ok || !remoteElementID.MatchString(id) {
			return nil, false
		}
		ids = append(ids, id)
	}
	out["children"] = ids
	return out, true
}

func validRemoteUIWindow(value any) (fiber.Map, bool) {
	window, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	var handle any
	if number, ok := remoteNumber(window["handle"], 0, 1<<53); ok {
		handle = number
	} else if text, ok := window["handle"].(string); ok && remoteElementID.MatchString(text) {
		handle = text
	} else {
		return nil, false
	}
	title, tok := remoteSessionText(window["title"], remoteMaxUIText)
	process, pok := remoteSessionText(window["process"], 260)
	pid, pidOK := remoteNumber(window["pid"], 0, math.MaxUint32)
	rect, rok := remoteRect(window["rect"])
	focused, fok := window["focused"].(bool)
	return fiber.Map{"handle": handle, "title": title, "process": process, "pid": pid, "rect": rect, "focused": focused}, tok && pok && pidOK && rok && fok
}

// remoteBinaryFrame kodiert frame, tiles und video für Browser mit binary:true
// (Vertrag Abschnitt 5): [4 Byte Headerlänge][JSON-Header][Nutzdaten].
func remoteBinaryFrame(frame fiber.Map) ([]byte, bool) {
	header := fiber.Map{}
	for key, value := range frame {
		if key != "data" && key != "tiles" {
			header[key] = value
		}
	}
	var payload []byte
	switch frame["action"] {
	case "frame", "video":
		data, err := base64.StdEncoding.DecodeString(frame["data"].(string))
		if err != nil {
			return nil, false
		}
		payload = data
	case "tiles":
		tiles := frame["tiles"].([]fiber.Map)
		out := make([]fiber.Map, 0, len(tiles))
		for _, tile := range tiles {
			data, err := base64.StdEncoding.DecodeString(tile["data"].(string))
			if err != nil {
				return nil, false
			}
			out = append(out, fiber.Map{"x": tile["x"], "y": tile["y"], "w": tile["w"], "h": tile["h"], "mime": tile["mime"], "off": len(payload), "len": len(data)})
			payload = append(payload, data...)
		}
		header["tiles"] = out
	default:
		return nil, false
	}
	head, err := json.Marshal(header)
	if err != nil {
		return nil, false
	}
	message := make([]byte, 4, 4+len(head)+len(payload))
	binary.BigEndian.PutUint32(message, uint32(len(head)))
	return append(append(message, head...), payload...), true
}

// sendRemote schickt Bilddaten an binäre Betrachter als Binärnachricht, alles andere als JSON.
func (w *wsConn) sendRemote(frame fiber.Map, binary bool) error {
	if binary {
		if message, ok := remoteBinaryFrame(frame); ok {
			return w.sendBinary(message)
		}
	}
	return w.send(frame)
}
