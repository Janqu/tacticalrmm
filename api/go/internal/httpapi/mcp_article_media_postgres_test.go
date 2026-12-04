package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// testMCPArticleMediaPostgres drives the MCP media tools through the real REST handlers
// (inside TestServiceDeskPostgres: site 1 visible to role, site 2 hidden from it).
func testMCPArticleMediaPostgres(t *testing.T, db *gorm.DB, role accounts.Role) {
	t.Helper()
	_, store := newMediaS3(t)
	s := &Server{DB: db, Attachments: store, Scanner: fakeClamd(t)}
	doc := `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Intro"}]},{"type":"paragraph","content":[{"type":"text","text":"Ende"}]}]}`
	var ids []int64
	if err := db.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,body_format,body_text,author,status,priority,portal_visible,portal_client_ids,article_draft,version) VALUES
		('articles',1,'MCP media','` + doc + `','tiptap','Intro Ende','t','open','normal',false,'[]',true,1),
		('articles',2,'MCP hidden','` + doc + `','tiptap','Intro Ende','t','open','normal',false,'[]',false,1),
		('articles',1,'MCP markdown','# x','markdown','x','t','open','normal',false,'[]',false,1)
		RETURNING id`).Scan(&ids).Error; err != nil || len(ids) != 3 {
		t.Fatalf("articles: %v %v", err, ids)
	}
	visible, hidden, markdown := ids[0], ids[1], ids[2]

	app := fiber.New(fiber.Config{ErrorHandler: s.handleError, BodyLimit: 32 << 20})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{Username: "mcp-user"}, Role: &role}
		if c.Get("X-API-KEY") == "readonly" {
			p.Role = &accounts.Role{CanListSites: true}
		}
		c.Locals("principal", p)
		return c.Next()
	})
	base := "/service_desk/:kind/:pk/"
	video := base + "videos/:media/"
	app.Get(base, serviceRecordReadPermission, s.serviceDetail)
	app.Put(base, serviceRecordWritePermission, s.serviceSave)
	app.Get(base+"media/", serviceRecordReadPermission, s.articleMediaList)
	app.Post(base+"videos/", serviceRecordWritePermission, s.articleVideoCreate)
	app.Put(video+"parts/:part/", serviceRecordWritePermission, s.articleVideoPart)
	app.Post(video+"complete/", serviceRecordWritePermission, s.articleVideoComplete)
	app.Put(video+"edit/", serviceRecordWritePermission, s.articleVideoEdit)
	app.Delete(video, serviceRecordWritePermission, s.articleMediaDelete)
	app.Post(base+"svgs/", serviceRecordWritePermission, s.articleSVGUpload)
	app.Put(base+"svgs/:media/", serviceRecordWritePermission, s.articleSVGReplace)
	api := mcpInternalAPI(app)
	tool := func(key, name string, args map[string]any) (map[string]any, error) {
		t.Helper()
		value, err := executeMCPTool(name, args, func(method, path string, query url.Values, data any) (any, error) {
			return mcpAPI(context.Background(), api, key, method, path, query, data)
		})
		out, _ := value.(map[string]any)
		return out, err
	}
	must := func(name string, args map[string]any) map[string]any {
		t.Helper()
		out, err := tool("scoped", name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	fails := func(key, name string, args map[string]any, want string) {
		t.Helper()
		if _, err := tool(key, name, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v, want %q", name, err, want)
		}
	}
	body := func() map[string]any {
		t.Helper()
		var r struct {
			Body         string
			ArticleDraft bool
			Version      int
		}
		db.Table("go_service_record").Where("id=?", visible).Select("body, article_draft, version").Take(&r)
		var d map[string]any
		json.Unmarshal([]byte(r.Body), &d)
		if !r.ArticleDraft {
			t.Fatal("a media change published the draft")
		}
		return d
	}
	blockTypes := func() string {
		var types []string
		for _, n := range body()["content"].([]any) {
			types = append(types, n.(map[string]any)["type"].(string))
		}
		return strings.Join(types, ",")
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><script>alert(1)</script><rect width="5" height="5" onclick="x()"><animate attributeName="x" from="0" to="5" dur="1s" repeatCount="indefinite"/></rect></svg>`

	// Role, scope and article format come from the REST API.
	fails("readonly", "add_article_svg", map[string]any{"article_id": visible, "svg": svg}, "returned 403")
	fails("scoped", "list_article_media", map[string]any{"article_id": hidden}, "returned 404")
	fails("scoped", "add_article_svg", map[string]any{"article_id": hidden, "svg": svg}, "returned 404")
	fails("scoped", "start_video_upload", map[string]any{"article_id": markdown, "filename": "a.mp4", "size": 10, "mime": "video/mp4"}, "body_format tiptap")
	fails("scoped", "add_article_svg", map[string]any{"article_id": visible, "svg": "<!DOCTYPE svg><svg/>"}, "returned 422: Die SVG-Datei ist ungültig")

	// SVG: sanitizer feedback, block inserted, audience unchanged (draft stays draft).
	added := must("add_article_svg", map[string]any{"article_id": visible, "svg": svg, "caption": "Ablauf\nin Kürze", "position": 1})
	removed := fmt.Sprint(added["removed"])
	if !strings.Contains(removed, "element <script> with its content") || !strings.Contains(removed, "attribute onclick on <rect>") || added["block_position"] != 1 {
		t.Fatalf("svg feedback: %v", added)
	}
	svgID := mcpInt(added["id"])
	if blockTypes() != "paragraph,articleSvg,paragraph" {
		t.Fatalf("svg block: %s", blockTypes())
	}
	replaced := must("update_article_svg", map[string]any{"article_id": visible, "media_id": svgID, "svg": `<svg xmlns="http://www.w3.org/2000/svg"><circle r="2"/></svg>`, "caption": "Neu"})
	if fmt.Sprint(replaced["removed"]) != "[]" || mcpInt(replaced["id"]) != svgID {
		t.Fatalf("svg replace: %v", replaced)
	}

	// Video in two 5 MiB parts: order and size checks, then completion with a block.
	plain := testVideo(mcpVideoPartSize + 1234)
	started := must("start_video_upload", map[string]any{"article_id": visible, "filename": "Anleitung.mp4", "size": len(plain), "mime": "video/mp4"})
	upload := started["upload_id"].(string)
	if mcpInt(started["part_size"]) != mcpVideoPartSize || mcpInt(started["parts_total"]) != 2 || started["stream_url"] != nil {
		t.Fatalf("start: %v", started)
	}
	part := func(n int, data []byte) map[string]any {
		return map[string]any{"upload_id": upload, "part_number": n, "data_base64": base64.StdEncoding.EncodeToString(data)}
	}
	fails("scoped", "upload_video_part", part(2, plain[mcpVideoPartSize:]), "Als Nächstes wird Teil 1 erwartet")
	fails("scoped", "upload_video_part", part(1, plain[:100]), "Teilgröße")
	fails("scoped", "complete_video_upload", map[string]any{"upload_id": upload}, "Es fehlen noch Teile")
	if got := must("upload_video_part", part(1, plain[:mcpVideoPartSize])); mcpInt(got["next_part"]) != 2 {
		t.Fatalf("part 1: %v", got)
	}
	must("upload_video_part", part(2, plain[mcpVideoPartSize:]))
	done := must("complete_video_upload", map[string]any{"upload_id": upload, "caption": "So geht es", "position": 0})
	videoID := mcpInt(done["id"])
	if done["status"] != "ready" || done["mime"] != "video/mp4" || done["stream_url"] != nil || done["block_position"] != 0 || blockTypes() != "articleVideo,paragraph,articleSvg,paragraph" {
		t.Fatalf("complete: %v %s", done, blockTypes())
	}

	// Edit list: validated like the editor save.
	edit := map[string]any{"article_id": visible, "media_id": videoID, "segments": []any{map[string]any{"start": 0, "end": 4}, map[string]any{"start": 3, "end": 6}}}
	fails("scoped", "set_video_edits", edit, "Pass duration")
	edit["duration"] = 10
	fails("scoped", "set_video_edits", edit, "Ungültige Schnittliste: Abschnitte")
	edit["segments"] = []any{map[string]any{"start": 0, "end": 4}, map[string]any{"start": 6, "end": 10}}
	edit["chapters"] = []any{map[string]any{"time": 5, "title": "Lücke"}}
	fails("scoped", "set_video_edits", edit, "Kapitel muss in einem behaltenen Abschnitt")
	edit["chapters"], edit["poster_time"] = []any{map[string]any{"time": 6.5, "title": "Einstellungen"}}, 2
	cut := must("set_video_edits", edit)
	if cut["duration"] != float64(10) || len(cut["edit_list"].(map[string]any)["chapters"].([]any)) != 1 {
		t.Fatalf("edit: %v", cut)
	}
	delete(edit, "duration")
	edit["chapters"] = nil
	if again := must("set_video_edits", edit); again["duration"] != float64(10) {
		t.Fatalf("stored duration not reused: %v", again)
	}

	// Move, list, delete.
	must("move_article_media_block", map[string]any{"article_id": visible, "media_id": videoID, "position": 3})
	if blockTypes() != "paragraph,articleSvg,paragraph,articleVideo" {
		t.Fatalf("move: %s", blockTypes())
	}
	list := must("list_article_media", map[string]any{"article_id": visible})
	for _, m := range list["media"].([]map[string]any) {
		if m["stream_url"] != nil {
			t.Fatal("stream token leaked to MCP")
		}
		want := map[int64][2]any{videoID: {3, "So geht es"}, svgID: {1, "Neu"}}[mcpInt(m["id"])]
		if m["block_position"] != want[0] || m["caption"] != want[1] || m["scan_status"] == nil {
			t.Fatalf("list entry: %v", m)
		}
	}
	gone := must("delete_article_media", map[string]any{"article_id": visible, "media_id": svgID})
	var detached int64
	db.Table(articleMediaTable).Where("id=? AND detached_at IS NOT NULL", svgID).Count(&detached)
	if gone["removed_blocks"] != 1 || detached != 1 || blockTypes() != "paragraph,paragraph,articleVideo" {
		t.Fatalf("delete: %v %d %s", gone, detached, blockTypes())
	}

	// Abort removes an unfinished upload, but never a finished video.
	open := must("start_video_upload", map[string]any{"article_id": visible, "filename": "b.webm", "size": 10, "mime": "video/webm"})
	must("abort_video_upload", map[string]any{"upload_id": open["upload_id"]})
	var left int64
	db.Table(articleMediaTable).Where("id=?", mcpInt(open["id"])).Count(&left)
	fails("scoped", "abort_video_upload", map[string]any{"upload_id": upload}, "already complete")
	var audits int64
	db.Table("logs_auditlog").Where("message IN ('Article SVG uploaded','Article SVG replaced','Article video uploaded','Article video edit list saved','Article media deleted')").Count(&audits)
	if left != 0 || audits < 6 {
		t.Fatalf("abort or audit: rows=%d audits=%d", left, audits)
	}
}
