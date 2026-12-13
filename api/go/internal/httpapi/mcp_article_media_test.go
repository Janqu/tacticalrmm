package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPArticleMediaDocument(t *testing.T) {
	doc := &mcpArticleDoc{doc: map[string]any{"type": "doc", "content": []any{
		map[string]any{"type": "paragraph"},
		map[string]any{"type": "callout", "content": []any{map[string]any{"type": "articleVideo", "attrs": map[string]any{"videoId": float64(4), "caption": "A"}}}},
		map[string]any{"type": "articleSvg", "attrs": map[string]any{"svgId": float64(4)}},
	}}}
	if at, node := doc.position("video", 4); at != 1 || node["attrs"].(map[string]any)["caption"] != "A" {
		t.Fatalf("nested video position %d", at)
	}
	if at, _ := doc.position("svg", 4); at != 2 {
		t.Fatalf("svg with the same id but other kind: %d", at)
	}
	// Removing the only child of a callout drops the empty callout (the schema rejects it).
	if doc.remove("video", 4) != 1 || len(doc.blocks()) != 2 {
		t.Fatalf("remove: %v", doc.blocks())
	}
	if at := doc.insert("video", 4, "B", float64(99)); at != 2 {
		t.Fatalf("clamped insert at %d", at)
	}
	if at := doc.insert("svg", 5, "", nil); at != 3 || !mcpRefersTo(doc.blocks()[3], "svg", 5) {
		t.Fatal("append")
	}
	if mcpCaption("  zwei\nZeilen \t ") != "zwei Zeilen" || len([]rune(mcpCaption(strings.Repeat("ä", 400)))) != 300 {
		t.Fatal("caption cleanup")
	}
	for _, bad := range []any{"7", "a:1", "1:b", nil, "1:"} {
		if _, _, err := mcpUploadID(bad); err == nil {
			t.Fatalf("upload id %v accepted", bad)
		}
	}
}

func TestMCPArticleMediaLimits(t *testing.T) {
	call := func(name string, args map[string]any) []byte {
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		return body
	}
	if !mcpUploadCall(call("upload_video_part", nil)) || !mcpUploadCall(call("add_article_svg", nil)) || mcpUploadCall(call("run_command", nil)) ||
		mcpUploadCall([]byte(`[{"method":"tools/call","params":{"name":"upload_video_part"}}]`)) || mcpUploadCall([]byte(`{"method":"tools/list","params":{"name":"upload_video_part"}}`)) {
		t.Fatal("upload exemption too wide or missing")
	}
	review := mcpReviewArgs(map[string]any{"upload_id": "1:2", "data_base64": strings.Repeat("A", 1<<20), "svg": strings.Repeat("<g/>", 2000)})
	if review["upload_id"] != "1:2" || !strings.HasPrefix(review["data_base64"].(string), "[1048576 characters, sha256 ") || len(review["svg"].(string)) > 4100 {
		t.Fatalf("phone review summary: %.200v", review)
	}
	detail := mcpMediaDetail("PUT", "/service_desk/articles/1/videos/2/parts/3/", 409, []byte(`{"detail":"Als Nächstes wird Teil 2 erwartet."}`))
	if detail != ": Als Nächstes wird Teil 2 erwartet." || mcpMediaDetail("GET", "/service_desk/articles/1/media/", 409, []byte(`{"detail":"x"}`)) != "" ||
		mcpMediaDetail("PUT", "/service_desk/tickets/1/", 400, []byte(`{"detail":"x"}`)) != "" || mcpMediaDetail("PUT", "/service_desk/articles/1/", 500, []byte(`{"detail":"x"}`)) != "" {
		t.Fatalf("detail: %q", detail)
	}
	if !largeUpload("POST", "/mcp") || largeUpload("GET", "/mcp") {
		t.Fatal("main API body guard must let MCP uploads reach the MCP limit")
	}
}

// A full 5 MiB part passes the MCP transport and reaches the REST route as raw bytes.
func TestMCPVideoPartTransport(t *testing.T) {
	t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", "upload_video_part")
	part := bytes.Repeat([]byte{7}, mcpVideoPartSize)
	handler := newMCPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if r.Method != "PUT" || r.URL.Path != "/service_desk/articles/3/videos/9/parts/1/" || r.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(data, part) {
			t.Errorf("part arrived as %s %s %s (%d bytes)", r.Method, r.URL.Path, r.Header.Get("Content-Type"), len(data))
		}
		w.Write([]byte(`{"parts_done":1}`))
	}), allowMCPTest)
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "upload_video_part",
		"arguments": map[string]any{"upload_id": "3:9", "part_number": 1, "data_base64": base64.StdEncoding.EncodeToString(part)}}})
	if len(body) > mcpUploadMaxBody || !mcpUploadCall(body) {
		t.Fatalf("a full part needs %d bytes", len(body))
	}
	req := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-API-KEY", "scoped-key")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != 200 || !strings.Contains(out.Body.String(), `next_part`) || strings.Contains(out.Body.String(), `"isError":true`) {
		t.Fatalf("status=%d body=%.300s", out.Code, out.Body.String())
	}
}

// The review summary shortens SVGs; the approval must still bind the full call.
func TestMCPApprovalBindsFullArguments(t *testing.T) {
	prefix := strings.Repeat("<g/>", 1000)
	first := map[string]any{"article_id": float64(1), "svg": prefix + strings.Repeat("a", 500)}
	second := map[string]any{"article_id": float64(1), "svg": prefix + strings.Repeat("b", 500)}
	shown, _ := json.Marshal(mcpReviewArgs(first))
	other, _ := json.Marshal(mcpReviewArgs(second))
	if !strings.HasPrefix(string(shown), string(other)[:4000]) {
		t.Fatal("fixture must share the displayed prefix")
	}
	a, errA := mcpApprovalID("grant", "add_article_svg", first)
	b, errB := mcpApprovalID("grant", "add_article_svg", second)
	if errA != nil || errB != nil || a == b || len(a) != 64 {
		t.Fatalf("approval IDs collide or are short: %s %s", a, b)
	}
	if again, _ := mcpApprovalID("grant", "add_article_svg", map[string]any{"svg": first["svg"], "article_id": float64(1)}); again != a {
		t.Fatal("approval ID depends on key order")
	}
}

func TestMCPReviewMasksSecrets(t *testing.T) {
	args := map[string]any{"run_id": "r1", "target_agent": "A2", "password": "Sehr-Geheim-1", "key_passphrase": "pp", "client_secret": "cs", "community": "public"}
	review := mcpReviewArgs(args)
	raw, _ := json.Marshal(review)
	for _, secret := range []string{"Sehr-Geheim-1", "\"pp\"", "\"cs\"", "public"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret %s reached the phone review: %s", secret, raw)
		}
	}
	if review["password"] != "[gesetzt]" || review["run_id"] != "r1" || review["target_agent"] != "A2" {
		t.Fatalf("review: %s", raw)
	}
	other := map[string]any{"run_id": "r1", "target_agent": "A2", "password": "anders", "key_passphrase": "pp", "client_secret": "cs", "community": "public"}
	a, _ := mcpApprovalID("grant", "copy_backup_key", args)
	b, _ := mcpApprovalID("grant", "copy_backup_key", other)
	if a == b {
		t.Fatal("approval ID must bind the full password")
	}
}
