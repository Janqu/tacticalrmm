package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

type articleNode struct {
	Type    string         `json:"type"`
	Text    string         `json:"text,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []articleNode  `json:"content,omitempty"`
	Marks   []articleMark  `json:"marks,omitempty"`
}
type articleMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

var articleColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
var articleSize = regexp.MustCompile(`^([0-9]{1,2}(?:\.5)?)(px|pt)$`)

func articleNumber(v any, min, max float64) bool {
	f, ok := v.(float64)
	return ok && f >= min && f <= max && f == float64(int(f))
}
func articleHref(value string) bool {
	u, e := url.Parse(value)
	return e == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && !strings.ContainsAny(value, "\x00\r\n")
}

// Rich articles are a closed document schema, never arbitrary executable HTML.
func validateArticleContent(r *serviceRecord) error {
	if r.BodyFormat == "" {
		r.BodyFormat = "markdown"
	}
	if r.BodyFormat == "markdown" {
		r.BodyText = ""
		return nil
	}
	invalid := func() error {
		return fiber.NewError(400, "Der Artikel enthält ungültige Formatierungen oder ist zu groß.")
	}
	if r.Kind != "articles" || r.BodyFormat != "tiptap" || len(r.Body) > 2*1024*1024 {
		return invalid()
	}
	var root articleNode
	if json.Unmarshal([]byte(r.Body), &root) != nil || root.Type != "doc" {
		return invalid()
	}
	count, images, media := 0, 0, 0
	var text strings.Builder
	var walk func(*articleNode, int) bool
	walk = func(n *articleNode, depth int) bool {
		count++
		if count > 30000 || depth > 48 {
			return false
		}
		allowed := map[string]string{"doc": "paragraph heading bulletList orderedList blockquote codeBlock horizontalRule table image", "paragraph": "text hardBreak", "heading": "text hardBreak", "bulletList": "listItem", "orderedList": "listItem", "listItem": "paragraph bulletList orderedList blockquote codeBlock image", "blockquote": "paragraph heading bulletList orderedList codeBlock", "codeBlock": "text", "table": "tableRow", "tableRow": "tableCell tableHeader", "tableCell": "paragraph heading bulletList orderedList blockquote codeBlock image", "tableHeader": "paragraph heading bulletList orderedList blockquote codeBlock image", "text": "", "hardBreak": "", "horizontalRule": "", "image": ""}
		allowed["sectionBreak"] = ""
		allowed["footnote"] = ""
		allowed["columnBreak"] = ""
		allowed["doc"] += " sectionBreak"
		allowed["paragraph"] += " footnote columnBreak"
		allowed["heading"] += " footnote columnBreak"
		allowed["pageBreak"] = ""
		for _, parent := range []string{"doc", "listItem", "blockquote", "tableCell", "tableHeader"} {
			allowed[parent] += " pageBreak"
		}
		// Embedded media (migration 108) and callout boxes.
		allowed["doc"] += " articleVideo articleSvg callout"
		allowed["articleVideo"], allowed["articleSvg"] = "", ""
		allowed["callout"] = "paragraph bulletList orderedList codeBlock"
		children, ok := allowed[n.Type]
		if !ok || (depth > 0 && n.Type == "doc") {
			return false
		}
		if n.Type == "text" {
			if n.Text == "" {
				return false
			}
			text.WriteString(n.Text)
		} else if n.Text != "" {
			return false
		}
		if n.Type == "footnote" && n.Attrs["noteContent"] != nil {
			clean, noteText, ok := normalizeArticleNote(n.Attrs["noteContent"])
			if !ok {
				return false
			}
			n.Attrs["noteContent"] = clean
			n.Attrs["noteText"] = noteText
		}
		for key, value := range n.Attrs {
			if value == nil {
				delete(n.Attrs, key)
				continue
			}
			str, _ := value.(string)
			switch key {
			case "comments", "paperSize", "marginTop", "marginBottom", "marginLeft", "marginRight", "columns", "columnGap", "breakType", "noteId", "noteText", "noteContent":
				if !articleReviewAttribute(n, key, value) {
					return false
				}
			case "headerText", "footerText":
				if _, ok := value.(string); !ok || (n.Type != "doc" && n.Type != "sectionBreak") || utf8.RuneCountInString(str) > 200 || strings.ContainsAny(str, "\x00\r\n") {
					return false
				}
			case "pageNumbers", "exportTitle":
				if _, ok := value.(bool); !ok || (n.Type != "doc" && (n.Type != "sectionBreak" || key == "exportTitle")) {
					return false
				}
			case "pageOrientation":
				if (n.Type != "doc" && n.Type != "sectionBreak") || (str != "portrait" && str != "landscape") {
					return false
				}
			case "pageMargins":
				if (n.Type != "doc" && n.Type != "sectionBreak") || (str != "normal" && str != "narrow" && str != "wide") {
					return false
				}
			case "paragraphLineHeight":
				if (n.Type != "paragraph" && n.Type != "heading") || (str != "1" && str != "1.15" && str != "1.5" && str != "2") {
					return false
				}
			case "spaceBefore", "spaceAfter":
				if (n.Type != "paragraph" && n.Type != "heading") || !articleNumber(value, 0, 48) {
					return false
				}
			case "indent":
				if (n.Type != "paragraph" && n.Type != "heading") || !articleNumber(value, 0, 6) {
					return false
				}
			case "cellBackground":
				if (n.Type != "tableCell" && n.Type != "tableHeader") || !articleColor.MatchString(str) {
					return false
				}
			case "align":
				if (n.Type != "tableCell" && n.Type != "tableHeader") || (str != "left" && str != "center" && str != "right") {
					return false
				}
			case "textAlign":
				if (n.Type != "paragraph" && n.Type != "heading") || !strings.Contains("|left|center|right|justify|", "|"+str+"|") {
					return false
				}
			case "level":
				if n.Type != "heading" || !articleNumber(value, 1, 3) {
					return false
				}
			case "start":
				if n.Type != "orderedList" || !articleNumber(value, 1, 1000000) {
					return false
				}
			case "language":
				if n.Type != "codeBlock" || len(str) > 40 {
					return false
				}
			case "colspan", "rowspan":
				if (n.Type != "tableCell" && n.Type != "tableHeader") || !articleNumber(value, 1, 30) {
					return false
				}
			case "colwidth":
				values, ok := value.([]any)
				if !ok || len(values) > 30 {
					return false
				}
				for _, v := range values {
					if !articleNumber(v, 10, 2000) {
						return false
					}
				}
			case "src":
				if n.Type != "image" || len(str) > 700000 {
					return false
				}
				parts := strings.SplitN(str, ",", 2)
				if len(parts) != 2 {
					return false
				}
				mime := strings.TrimSuffix(strings.TrimPrefix(parts[0], "data:"), ";base64")
				if parts[0] != "data:"+mime+";base64" || (mime != "image/png" && mime != "image/jpeg") {
					return false
				}
				data, e := base64.StdEncoding.DecodeString(parts[1])
				if e != nil || http.DetectContentType(data) != mime {
					return false
				}
				images++
			case "videoId", "svgId":
				if (key == "videoId") != (n.Type == "articleVideo") || (key == "svgId") != (n.Type == "articleSvg") || !articleNumber(value, 1, 1<<52) {
					return false
				}
				media++
			case "caption":
				if (n.Type != "articleVideo" && n.Type != "articleSvg") || utf8.RuneCountInString(str) > 300 || strings.ContainsAny(str, "\x00\r\n") {
					return false
				}
				if _, ok := value.(string); !ok {
					return false
				}
				text.WriteString(str)
			case "tone":
				if n.Type != "callout" || (str != "info" && str != "warning" && str != "tip") {
					return false
				}
			case "alt", "title":
				if n.Type != "image" || utf8.RuneCountInString(str) > 300 {
					return false
				}
			case "width", "height":
				if n.Type != "image" || !articleNumber(value, 1, 2000) {
					return false
				}
			default:
				return false
			}
		}
		if n.Type == "image" && n.Attrs["src"] == nil {
			return false
		}
		if (n.Type == "articleVideo" && n.Attrs["videoId"] == nil) || (n.Type == "articleSvg" && n.Attrs["svgId"] == nil) || (n.Type == "callout" && len(n.Content) == 0) {
			return false
		}
		if n.Type == "heading" && n.Attrs["level"] == nil {
			return false
		}
		if len(n.Marks) > 210 || (len(n.Marks) > 0 && n.Type != "text") {
			return false
		}
		for i := range n.Marks {
			m := &n.Marks[i]
			switch m.Type {
			case "articleComment":
				id, ok := m.Attrs["commentId"].(string)
				if !ok || len(m.Attrs) != 1 || !articleReferenceID.MatchString(id) {
					return false
				}
			case "bold", "italic", "underline", "strike", "code", "subscript", "superscript":
				if len(m.Attrs) > 0 {
					return false
				}
			case "link":
				href, ok := m.Attrs["href"].(string)
				if !ok || len(href) > 2000 || !articleHref(href) {
					return false
				}
				m.Attrs = map[string]any{"href": href, "target": "_blank", "rel": "noopener noreferrer nofollow"}
			case "textStyle":
				for key, v := range m.Attrs {
					if v == nil {
						delete(m.Attrs, key)
						continue
					}
					s, ok := v.(string)
					if !ok {
						return false
					}
					switch key {
					case "color", "backgroundColor":
						if !articleColor.MatchString(s) {
							return false
						}
					case "fontFamily":
						if !strings.Contains("|Arial|Calibri|Aptos|Times New Roman|Courier New|Georgia|", "|"+s+"|") {
							return false
						}
					case "fontSize":
						matches := articleSize.FindStringSubmatch(s)
						if len(matches) != 3 {
							return false
						}
						v, _ := strconv.ParseFloat(matches[1], 64)
						if v < 8 || v > 96 {
							return false
						}
					case "lineHeight":
						if s != "1" && s != "1.15" && s != "1.5" && s != "2" {
							return false
						}
					default:
						return false
					}
				}
			default:
				return false
			}
		}
		if len(n.Content) > 0 && children == "" {
			return false
		}
		for i := range n.Content {
			if !strings.Contains(" "+children+" ", " "+n.Content[i].Type+" ") || !walk(&n.Content[i], depth+1) {
				return false
			}
		}
		if n.Type == "footnote" {
			value, _ := n.Attrs["noteText"].(string)
			text.WriteString(value)
		}
		if n.Type != "text" {
			text.WriteByte('\n')
		}
		return true
	}
	if !walk(&root, 0) || !validateArticleReview(&root) || utf8.RuneCountInString(text.String()) > 100000 || (strings.TrimSpace(text.String()) == "" && images == 0 && media == 0) {
		return invalid()
	}
	clean, e := json.Marshal(root)
	if e != nil {
		return invalid()
	}
	r.Body = string(clean)
	r.BodyText = text.String()
	r.mediaRefs = docMediaRefs(&root)
	return nil
}
