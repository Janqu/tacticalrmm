package httpapi

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var articleReferenceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func articleReviewAttribute(n *articleNode, key string, value any) bool {
	layout := n.Type == "doc" || n.Type == "sectionBreak"
	s, _ := value.(string)
	switch key {
	case "comments":
		values, ok := value.([]any)
		if !ok || n.Type != "doc" || len(values) > 200 {
			return false
		}
		ids := map[string]bool{}
		parents := map[string]string{}
		for _, v := range values {
			c, ok := v.(map[string]any)
			if !ok {
				return false
			}
			id, _ := c["id"].(string)
			if !articleReferenceID.MatchString(id) || ids[id] {
				return false
			}
			ids[id] = true
			for k, v := range c {
				switch k {
				case "id":
				case "text", "author":
					t, ok := v.(string)
					limit := 4000
					if k == "author" {
						limit = 100
					}
					if !ok || strings.TrimSpace(t) == "" || utf8.RuneCountInString(t) > limit || strings.ContainsRune(t, '\x00') {
						return false
					}
				case "date":
					t, ok := v.(string)
					if !ok {
						return false
					}
					if t != "" {
						if _, err := time.Parse(time.RFC3339, t); err != nil {
							return false
						}
					}
				case "resolved":
					if _, ok := v.(bool); !ok {
						return false
					}
				case "parentId":
					t, ok := v.(string)
					if !ok || !articleReferenceID.MatchString(t) || t == id {
						return false
					}
					parents[id] = t
				default:
					return false
				}
			}
			for _, required := range []string{"text", "author", "date", "resolved"} {
				if _, ok := c[required]; !ok {
					return false
				}
			}
		}
		for _, parent := range parents {
			if !ids[parent] || parents[parent] != "" {
				return false
			}
		}
		return true
	case "paperSize":
		return layout && (s == "A3" || s == "A4" || s == "A5" || s == "Letter" || s == "Legal")
	case "marginTop", "marginBottom", "marginLeft", "marginRight":
		return layout && articleNumber(value, 0, 5760)
	case "columns":
		return layout && articleNumber(value, 1, 3)
	case "columnGap":
		return layout && articleNumber(value, 0, 2880)
	case "breakType":
		return layout && (s == "nextPage" || s == "continuous" || s == "evenPage" || s == "oddPage")
	case "noteContent":
		_, ok := value.(map[string]any)
		return n.Type == "footnote" && ok
	case "noteId":
		return n.Type == "footnote" && articleReferenceID.MatchString(s)
	case "noteText":
		return n.Type == "footnote" && strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= 4000 && !strings.ContainsRune(s, '\x00')
	}
	return false
}
func validateArticleReview(root *articleNode) bool {
	comments := map[string]bool{}
	if values, ok := root.Attrs["comments"].([]any); ok {
		for _, v := range values {
			c := v.(map[string]any)
			_, reply := c["parentId"]
			comments[c["id"].(string)] = !reply
		}
	}
	notes := map[string]string{}
	sections := 0
	layout := map[string]any{"paperSize": "A4", "pageOrientation": "portrait", "pageMargins": "normal", "columns": float64(1), "columnGap": float64(720)}
	for k, v := range root.Attrs {
		layout[k] = v
	}
	validLayout := func() bool {
		size := map[string][2]float64{"A3": {16838, 23811}, "A4": {11906, 16838}, "A5": {8391, 11906}, "Letter": {12240, 15840}, "Legal": {12240, 20160}}[layout["paperSize"].(string)]
		w, h := size[0], size[1]
		if layout["pageOrientation"] == "landscape" {
			w, h = h, w
		}
		margins := map[string]float64{}
		preset := map[string]float64{"normal": 1134, "narrow": 567, "wide": 1701}[layout["pageMargins"].(string)]
		for _, side := range []string{"Top", "Bottom", "Left", "Right"} {
			margins[side] = preset
			if v, ok := layout["margin"+side].(float64); ok {
				margins[side] = v
			}
		}
		cols := layout["columns"].(float64)
		gap := layout["columnGap"].(float64)
		return h-margins["Top"]-margins["Bottom"] >= 1440 && (w-margins["Left"]-margins["Right"]-(cols-1)*gap)/cols >= 720
	}
	if !validLayout() {
		return false
	}
	var walk func(*articleNode) bool
	walk = func(n *articleNode) bool {
		if n.Type == "sectionBreak" {
			sections++
			if sections > 49 {
				return false
			}
			layout = map[string]any{"paperSize": "A4", "pageOrientation": "portrait", "pageMargins": "normal", "columns": float64(1), "columnGap": float64(720)}
			for k, v := range n.Attrs {
				layout[k] = v
			}
			if !validLayout() {
				return false
			}
		}
		if n.Type == "footnote" {
			id, _ := n.Attrs["noteId"].(string)
			text, _ := n.Attrs["noteText"].(string)
			if id == "" || strings.TrimSpace(text) == "" {
				return false
			}
			if content := n.Attrs["noteContent"]; content != nil {
				encoded, _ := json.Marshal(content)
				text += "\x00" + string(encoded)
			}
			if old, ok := notes[id]; ok && old != text {
				return false
			}
			notes[id] = text
			if len(notes) > 200 {
				return false
			}
		}
		for _, m := range n.Marks {
			if m.Type == "articleComment" {
				id, _ := m.Attrs["commentId"].(string)
				if !comments[id] {
					return false
				}
			}
		}
		for i := range n.Content {
			if !walk(&n.Content[i]) {
				return false
			}
		}
		return true
	}
	return walk(root)
}
