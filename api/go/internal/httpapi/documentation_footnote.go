package httpapi

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

func articleNoteText(n articleNode) string {
	if n.Type == "text" {
		return n.Text
	}
	if n.Type == "hardBreak" {
		return "\n"
	}
	parts := make([]string, 0, len(n.Content))
	for _, c := range n.Content {
		parts = append(parts, articleNoteText(c))
	}
	sep := ""
	switch n.Type {
	case "doc", "bulletList", "orderedList", "listItem":
		sep = "\n"
	}
	value := strings.Join(parts, sep)
	for strings.Contains(value, "\n\n\n") {
		value = strings.ReplaceAll(value, "\n\n\n", "\n\n")
	}
	return value
}

// Footnotes use a bounded subset of the article schema. Reject nested notes,
// images and document metadata before reusing the common mark/attribute checks.
func normalizeArticleNote(value any) (any, string, bool) {
	data, err := json.Marshal(value)
	if err != nil || len(data) > 100000 {
		return nil, "", false
	}
	var root articleNode
	if json.Unmarshal(data, &root) != nil || root.Type != "doc" || len(root.Attrs) > 0 {
		return nil, "", false
	}
	count := 0
	var check func(articleNode, int) bool
	check = func(n articleNode, depth int) bool {
		count++
		if count > 2000 || depth > 8 {
			return false
		}
		switch n.Type {
		case "doc":
			if depth != 0 {
				return false
			}
		case "paragraph", "bulletList", "orderedList", "listItem", "text", "hardBreak":
		default:
			return false
		}
		for _, m := range n.Marks {
			if m.Type == "articleComment" {
				return false
			}
		}
		for _, c := range n.Content {
			if !check(c, depth+1) {
				return false
			}
		}
		return true
	}
	if !check(root, 0) {
		return nil, "", false
	}
	text := strings.TrimSpace(articleNoteText(root))
	if text == "" || utf8.RuneCountInString(text) > 4000 {
		return nil, "", false
	}
	r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: string(data)}
	if validateArticleContent(&r) != nil {
		return nil, "", false
	}
	var clean any
	if json.Unmarshal([]byte(r.Body), &clean) != nil {
		return nil, "", false
	}
	return clean, text, true
}
