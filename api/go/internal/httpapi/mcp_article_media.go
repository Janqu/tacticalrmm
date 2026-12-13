package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Documentation videos and animated SVGs through MCP. Every call goes through the same
// REST routes as the browser editor (permissions, site scope, sanitizer, encryption,
// magic bytes, virus scan, rate limit, audit); blocks are inserted, moved and removed by
// saving the article body with its current version, which also updates detached media.
// No tool returns media bytes or stream tokens.

// mcpVideoPartSize is the part size of MCP uploads: the smallest S3 part, so one tool
// call stays below mcpUploadMaxBody even base64-encoded.
const (
	mcpVideoPartSize = docVideoMinPartSize
	mcpUploadMaxBody = 8 << 20
)

var mcpArticleMediaTools = map[string]bool{
	"list_article_media": true, "add_article_svg": true, "update_article_svg": true, "start_video_upload": true,
	"upload_video_part": true, "complete_video_upload": true, "abort_video_upload": true, "set_video_edits": true,
	"move_article_media_block": true, "delete_article_media": true,
}

// mcpUploadTools may exceed the 64 KiB MCP request limit (up to mcpUploadMaxBody).
var mcpUploadTools = map[string]bool{"upload_video_part": true, "add_article_svg": true, "update_article_svg": true}

func mcpUploadCall(body []byte) bool {
	var rpc struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	return json.Unmarshal(body, &rpc) == nil && rpc.Method == "tools/call" && mcpUploadTools[rpc.Params.Name]
}

// mcpReviewArgs shortens file contents for the phone review (its limit is 32 KiB).
func mcpReviewArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for key, value := range args {
		text, ok := value.(string)
		if mcpSecretArg(key) {
			// Kennwörter (z. B. copy_backup_key) gelangen weder in Redis noch aufs Telefon;
			// die Freigabe-ID hasht weiter die vollständigen Argumente.
			value = "[gesetzt]"
		} else if ok && (key == "data_base64" || key == "svg") {
			sum := sha256.Sum256([]byte(text))
			summary := fmt.Sprintf("[%d characters, sha256 %x]", len(text), sum[:8])
			if key == "svg" && len(text) > 4000 {
				summary = text[:4000] + "… " + summary
			} else if key == "svg" {
				summary = text
			}
			value = summary
		}
		out[key] = value
	}
	return out
}

func mcpSecretArg(key string) bool {
	key = strings.ToLower(key)
	for _, part := range []string{"password", "passphrase", "secret", "community"} {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

var mcpMediaDetailPath = regexp.MustCompile(`^/service_desk/articles/[0-9]+/((videos|svgs)/.*)?$`)

// mcpMediaDetail passes the API's German validation message to the client for media
// writes and article saves (part order, sizes, sanitizer, edit list, stale version).
func mcpMediaDetail(method, path string, code int, body []byte) string {
	switch code {
	case 400, 409, 413, 415, 422, 429:
	default:
		return ""
	}
	if method == "GET" || !mcpMediaDetailPath.MatchString(path) {
		return ""
	}
	var detail struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &detail) != nil || detail.Detail == "" {
		return ""
	}
	return ": " + mcpBackupText(detail.Detail, 600)
}

func mcpInt(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

// mcpUploadID is "<article>:<video>", so part calls need no other argument.
func mcpUploadID(v any) (article, video string, err error) {
	article, video, ok := strings.Cut(fmt.Sprint(v), ":")
	if _, e1 := strconv.ParseInt(article, 10, 64); !ok || e1 != nil {
		return "", "", fmt.Errorf("Invalid upload_id")
	}
	if _, e2 := strconv.ParseInt(video, 10, 64); e2 != nil {
		return "", "", fmt.Errorf("Invalid upload_id")
	}
	return article, video, nil
}

func mcpString(v any) string {
	text, _ := v.(string)
	return text
}

func mcpRemoved(value any) any {
	if m, ok := value.(map[string]any); ok && m["removed"] != nil {
		return m["removed"]
	}
	return []any{}
}

func mcpCaption(v any) string {
	text, _ := v.(string)
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > 300 {
		text = string(runes[:300])
	}
	return text
}

// mcpMediaOut drops the stream token: MCP clients never get media bytes.
func mcpMediaOut(view any) map[string]any {
	m, _ := view.(map[string]any)
	out := map[string]any{}
	for key, value := range m {
		if key != "stream_url" {
			out[key] = value
		}
	}
	if list, ok := out["edit_list"].(map[string]any); ok {
		out["duration"] = list["duration"]
	} else {
		out["duration"] = nil
	}
	return out
}

// mcpArticleDoc is an article loaded for a body change.
type mcpArticleDoc struct {
	path   string
	record map[string]any
	doc    map[string]any
}

func mcpLoadArticleDoc(call mcpAPICall, articleID any) (*mcpArticleDoc, error) {
	path := "/service_desk/articles/" + url.PathEscape(fmt.Sprint(articleID)) + "/"
	value, err := call("GET", path, nil, nil)
	if err != nil {
		return nil, err
	}
	response, _ := value.(map[string]any)
	record, ok := response["record"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Invalid article response")
	}
	if record["body_format"] != "tiptap" {
		return nil, fmt.Errorf("Media blocks need a rich-text article (body_format tiptap). This article uses %v; convert it with update_article first.", record["body_format"])
	}
	var doc map[string]any
	body, _ := record["body"].(string)
	if json.Unmarshal([]byte(body), &doc) != nil || doc["type"] != "doc" {
		return nil, fmt.Errorf("Invalid article body")
	}
	if _, ok := doc["content"].([]any); !ok {
		doc["content"] = []any{}
	}
	return &mcpArticleDoc{path: path, record: record, doc: doc}, nil
}

func (a *mcpArticleDoc) blocks() []any { return a.doc["content"].([]any) }

func mediaNodeType(kind string) (string, string) {
	if kind == "video" {
		return "articleVideo", "videoId"
	}
	return "articleSvg", "svgId"
}

func mcpRefersTo(node any, kind string, id int64) bool {
	n, _ := node.(map[string]any)
	typ, attr := mediaNodeType(kind)
	attrs, _ := n["attrs"].(map[string]any)
	return n["type"] == typ && attrs != nil && mcpInt(attrs[attr]) == id
}

// position returns the top-level block index that contains the media node, or -1.
func (a *mcpArticleDoc) position(kind string, id int64) (int, map[string]any) {
	var find func(node any) map[string]any
	find = func(node any) map[string]any {
		if mcpRefersTo(node, kind, id) {
			return node.(map[string]any)
		}
		n, _ := node.(map[string]any)
		children, _ := n["content"].([]any)
		for _, child := range children {
			if found := find(child); found != nil {
				return found
			}
		}
		return nil
	}
	for i, block := range a.blocks() {
		if node := find(block); node != nil {
			return i, node
		}
	}
	return -1, nil
}

// remove deletes every node that refers to the media and containers left empty.
func (a *mcpArticleDoc) remove(kind string, id int64) int {
	removed := 0
	var prune func(nodes []any) []any
	prune = func(nodes []any) []any {
		out := nodes[:0:0]
		for _, node := range nodes {
			if mcpRefersTo(node, kind, id) {
				removed++
				continue
			}
			if n, ok := node.(map[string]any); ok {
				if children, ok := n["content"].([]any); ok && len(children) > 0 {
					n["content"] = prune(children)
					if len(n["content"].([]any)) == 0 {
						continue
					}
				}
			}
			out = append(out, node)
		}
		return out
	}
	a.doc["content"] = prune(a.blocks())
	return removed
}

// insert places a media block at a top-level index (clamped; nil appends).
func (a *mcpArticleDoc) insert(kind string, id int64, caption string, position any) int {
	typ, attr := mediaNodeType(kind)
	node := map[string]any{"type": typ, "attrs": map[string]any{attr: id, "caption": caption}}
	blocks := a.blocks()
	at := len(blocks)
	if position != nil {
		at = int(max(0, min(mcpInt(position), int64(len(blocks)))))
	}
	blocks = append(blocks[:at:at], append([]any{node}, blocks[at:]...)...)
	a.doc["content"] = blocks
	return at
}

// save stores the changed body with the version that was loaded; the REST API rejects
// the change if somebody else saved in between.
func (a *mcpArticleDoc) save(call mcpAPICall) (any, error) {
	encoded, err := json.Marshal(a.doc)
	if err != nil {
		return nil, err
	}
	return mcpArticlePut(call, a.path, a.record, map[string]any{"body": string(encoded)}, a.record["version"])
}

// mcpArticlePut keeps every article field absent from changes (the PUT replaces them).
func mcpArticlePut(call mcpAPICall, path string, record, changes map[string]any, version any) (any, error) {
	body := mcpFields(record, "site_id title body body_format category tags portal_visible portal_client_ids portal_site_ids portal_agent_ids article_software_name status priority article_draft agent_id")
	for key, value := range changes {
		body[key] = value
	}
	body["expected_version"] = version
	return call("PUT", path, nil, body)
}

func mcpFindMedia(call mcpAPICall, articleID any, mediaID int64) (map[string]any, error) {
	value, err := call("GET", "/service_desk/articles/"+url.PathEscape(fmt.Sprint(articleID))+"/media/", nil, nil)
	if err != nil {
		return nil, err
	}
	lists, _ := value.(map[string]any)
	for _, key := range []string{"videos", "svgs"} {
		for _, row := range mcpRows(lists[key]) {
			if mcpInt(row["id"]) == mediaID {
				return row, nil
			}
		}
	}
	return nil, fmt.Errorf("Media %d not found in article %v", mediaID, articleID)
}

// mcpAttach inserts the new media block and saves the article.
func mcpAttach(call mcpAPICall, article *mcpArticleDoc, view any, kind string, caption, position any) (map[string]any, error) {
	out := mcpMediaOut(view)
	id := mcpInt(out["id"])
	at := article.insert(kind, id, mcpCaption(caption), position)
	if _, err := article.save(call); err != nil {
		return nil, fmt.Errorf("Media %d was stored but the article could not be saved (%v). Retry with move_article_media_block, or it is deleted after 24 hours.", id, err)
	}
	out["block_position"] = at
	return out, nil
}

func executeMCPArticleMedia(name string, a map[string]any, call mcpAPICall) (any, error) {
	article := "/service_desk/articles/" + url.PathEscape(fmt.Sprint(a["article_id"])) + "/"
	switch name {
	case "list_article_media":
		value, err := call("GET", article+"media/", nil, nil)
		if err != nil {
			return nil, err
		}
		lists, _ := value.(map[string]any)
		var doc *mcpArticleDoc
		if loaded, err := mcpLoadArticleDoc(call, a["article_id"]); err == nil {
			doc = loaded
		}
		media := []map[string]any{}
		for _, key := range []string{"videos", "svgs"} {
			for _, row := range mcpRows(lists[key]) {
				out := mcpMediaOut(row)
				out["block_position"], out["caption"] = nil, nil
				if doc != nil {
					if at, node := doc.position(fmt.Sprint(row["kind"]), mcpInt(row["id"])); at >= 0 {
						out["block_position"], out["caption"] = at, node["attrs"].(map[string]any)["caption"]
					}
				}
				media = append(media, out)
			}
		}
		result := map[string]any{"media": media, "max_video_bytes": lists["max_video_bytes"], "mcp_part_size": mcpVideoPartSize}
		if doc != nil {
			result["blocks"], result["article_version"] = len(doc.blocks()), doc.record["version"]
		}
		return result, nil
	case "add_article_svg":
		doc, err := mcpLoadArticleDoc(call, a["article_id"])
		if err != nil {
			return nil, err
		}
		filename, _ := a["filename"].(string)
		if filename == "" {
			filename = "animation.svg"
		}
		value, err := call("POST", article+"svgs/", nil, mcpRawBody{Type: "image/svg+xml", Name: filename, Data: []byte(mcpString(a["svg"]))})
		if err != nil {
			return nil, err
		}
		out, err := mcpAttach(call, doc, value, "svg", a["caption"], a["position"])
		if err != nil {
			return nil, err
		}
		out["removed"] = mcpRemoved(value)
		return out, nil
	case "update_article_svg":
		id := mcpInt(a["media_id"])
		value, err := call("PUT", article+"svgs/"+strconv.FormatInt(id, 10)+"/", nil, mcpRawBody{Type: "image/svg+xml", Data: []byte(mcpString(a["svg"]))})
		if err != nil {
			return nil, err
		}
		out := mcpMediaOut(value)
		out["removed"] = mcpRemoved(value)
		if a["caption"] != nil {
			doc, err := mcpLoadArticleDoc(call, a["article_id"])
			if err != nil {
				return nil, err
			}
			changed := false
			var walk func(nodes []any)
			walk = func(nodes []any) {
				for _, node := range nodes {
					n, _ := node.(map[string]any)
					if mcpRefersTo(node, "svg", id) {
						n["attrs"].(map[string]any)["caption"] = mcpCaption(a["caption"])
						changed = true
					}
					if children, ok := n["content"].([]any); ok {
						walk(children)
					}
				}
			}
			walk(doc.blocks())
			if !changed {
				return nil, fmt.Errorf("The SVG was replaced, but it is not embedded in the article, so the caption was not set")
			}
			if _, err := doc.save(call); err != nil {
				return nil, err
			}
		}
		return out, nil
	case "start_video_upload":
		if _, err := mcpLoadArticleDoc(call, a["article_id"]); err != nil {
			return nil, err
		}
		value, err := call("POST", article+"videos/", nil, map[string]any{"name": a["filename"], "size": a["size"], "part_size": mcpVideoPartSize})
		if err != nil {
			return nil, err
		}
		out := mcpMediaOut(value)
		out["upload_id"] = fmt.Sprintf("%v:%v", a["article_id"], out["id"])
		out["next_part"] = 1
		out["hint"] = "Send parts 1..parts_total in order with upload_video_part; every part is exactly part_size bytes before base64, the last one the rest. Then call complete_video_upload."
		return out, nil
	case "upload_video_part", "complete_video_upload", "abort_video_upload":
		articleID, videoID, err := mcpUploadID(a["upload_id"])
		if err != nil {
			return nil, err
		}
		video := "/service_desk/articles/" + articleID + "/videos/" + videoID + "/"
		switch name {
		case "upload_video_part":
			data, err := base64.StdEncoding.DecodeString(mcpString(a["data_base64"]))
			if err != nil {
				return nil, fmt.Errorf("data_base64 is not valid standard base64")
			}
			if len(data) > mcpVideoPartSize {
				return nil, fmt.Errorf("A part holds at most %d bytes", mcpVideoPartSize)
			}
			value, err := call("PUT", video+"parts/"+strconv.FormatInt(mcpInt(a["part_number"]), 10)+"/", nil, mcpRawBody{Type: "application/octet-stream", Data: data})
			if err != nil {
				return nil, err
			}
			out, _ := value.(map[string]any)
			if out == nil {
				out = map[string]any{"parts_done": a["part_number"]}
			}
			out["next_part"] = mcpInt(out["parts_done"]) + 1
			return out, nil
		case "complete_video_upload":
			doc, err := mcpLoadArticleDoc(call, articleID)
			if err != nil {
				return nil, err
			}
			value, err := call("POST", video+"complete/", nil, map[string]any{})
			if err != nil {
				return nil, err
			}
			return mcpAttach(call, doc, value, "video", a["caption"], a["position"])
		default:
			id, _ := strconv.ParseInt(videoID, 10, 64)
			row, err := mcpFindMedia(call, articleID, id)
			if err != nil {
				return nil, err
			}
			if row["status"] != "uploading" {
				return nil, fmt.Errorf("The upload is already complete; use delete_article_media to remove the video")
			}
			return call("DELETE", video, nil, nil)
		}
	case "set_video_edits":
		id := mcpInt(a["media_id"])
		row, err := mcpFindMedia(call, a["article_id"], id)
		if err != nil {
			return nil, err
		}
		if row["kind"] != "video" {
			return nil, fmt.Errorf("Media %d is not a video", id)
		}
		duration := a["duration"]
		if previous, ok := row["edit_list"].(map[string]any); ok && duration == nil {
			duration = previous["duration"]
		}
		if duration == nil {
			return nil, fmt.Errorf("Pass duration (the video length in seconds); the server does not decode videos")
		}
		chapters := a["chapters"]
		if chapters == nil {
			chapters = []any{}
		}
		list := map[string]any{"version": 1, "duration": duration, "segments": a["segments"], "chapters": chapters, "poster": a["poster_time"]}
		value, err := call("PUT", article+"videos/"+strconv.FormatInt(id, 10)+"/edit/", nil, list)
		if err != nil {
			return nil, err
		}
		return mcpMediaOut(value), nil
	case "move_article_media_block", "delete_article_media":
		id := mcpInt(a["media_id"])
		row, err := mcpFindMedia(call, a["article_id"], id)
		if err != nil {
			return nil, err
		}
		kind := fmt.Sprint(row["kind"])
		doc, err := mcpLoadArticleDoc(call, a["article_id"])
		if err != nil {
			return nil, err
		}
		_, node := doc.position(kind, id)
		removed := doc.remove(kind, id)
		if name == "delete_article_media" {
			if removed > 0 {
				if _, err := doc.save(call); err != nil {
					return nil, err
				}
			}
			return map[string]any{"media_id": id, "removed_blocks": removed, "note": "The file is deleted automatically 24 hours after it was last embedded; restoring an older article revision within that time brings it back."}, nil
		}
		caption := ""
		if node != nil {
			caption, _ = node["attrs"].(map[string]any)["caption"].(string)
		} else if row["status"] != "ready" {
			return nil, fmt.Errorf("Media %d is not uploaded completely", id)
		}
		at := doc.insert(kind, id, caption, a["position"])
		if _, err := doc.save(call); err != nil {
			return nil, err
		}
		return map[string]any{"media_id": id, "block_position": at}, nil
	}
	return nil, fmt.Errorf("Unknown MCP article media tool")
}
