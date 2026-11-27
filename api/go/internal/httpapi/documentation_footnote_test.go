package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestArticleFormattedFootnote(t *testing.T) {
	note := map[string]any{"type": "doc", "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Quelle", "marks": []any{map[string]any{"type": "bold"}, map[string]any{"type": "link", "attrs": map[string]any{"href": "https://example.com"}}}}}}}}
	build := func(content any) string {
		data, _ := json.Marshal(map[string]any{"type": "doc", "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "footnote", "attrs": map[string]any{"noteId": "n1", "noteText": "alter Cache", "noteContent": content}}}}}})
		return string(data)
	}
	r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: build(note)}
	if err := validateArticleContent(&r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Body, `"noteText":"Quelle"`) || !strings.Contains(r.BodyText, "Quelle") {
		t.Fatal("formatted note text was not normalized")
	}
	for _, bad := range []any{map[string]any{"type": "doc", "content": []any{map[string]any{"type": "footnote"}}}, map[string]any{"type": "doc", "attrs": map[string]any{"headerText": "x"}, "content": []any{map[string]any{"type": "paragraph"}}}, map[string]any{"type": "doc", "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "evil", "marks": []any{map[string]any{"type": "link", "attrs": map[string]any{"href": "javascript:alert(1)"}}}}}}}}, map[string]any{"type": "doc", "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": strings.Repeat("x", 4001)}}}}}} {
		r.Body = build(bad)
		if validateArticleContent(&r) == nil {
			t.Fatal("unsafe note accepted")
		}
	}
}
