package httpapi

import (
	"html"
	"strings"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	nethtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// plainServiceText keeps text from customers and channels plain: a leading
// rich marker would make clients render the rest as HTML. Only the staff
// editor paths store rich text, and those run normalizeTicketComment.
func plainServiceText(body string) string {
	for strings.HasPrefix(strings.TrimSpace(body), servicemail.RichPrefix) {
		body = strings.TrimPrefix(strings.TrimSpace(body), servicemail.RichPrefix)
	}
	return body
}

func normalizeTicketComment(body string) (string, error) {
	if !strings.HasPrefix(body, servicemail.RichPrefix) {
		return body, validateServiceComment(body)
	}
	markup := strings.TrimPrefix(body, servicemail.RichPrefix)
	if len(markup) > 40000 || strings.ContainsRune(markup, 0) {
		return "", fiber.NewError(400, "Formatierter Beitrag ist zu groß oder ungültig.")
	}
	nodes, err := nethtml.ParseFragment(strings.NewReader(markup), &nethtml.Node{Type: nethtml.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return "", fiber.NewError(400, "Formatierter Beitrag ist ungültig.")
	}
	var clean, plain strings.Builder
	var walk func(*nethtml.Node) bool
	walk = func(n *nethtml.Node) bool {
		switch n.Type {
		case nethtml.TextNode:
			plain.WriteString(n.Data)
			clean.WriteString(html.EscapeString(n.Data))
			return true
		case nethtml.ElementNode:
			allowed := "|p|br|strong|em|s|ul|ol|li|blockquote|h3|code|pre|a|"
			if !strings.Contains(allowed, "|"+n.Data+"|") {
				return false
			}
			if n.Data == "a" {
				if len(n.Attr) != 1 || n.Attr[0].Key != "href" || !articleHref(n.Attr[0].Val) {
					return false
				}
				clean.WriteString(`<a href="` + html.EscapeString(n.Attr[0].Val) + `" rel="noopener noreferrer">`)
			} else {
				if len(n.Attr) != 0 {
					return false
				}
				clean.WriteString("<" + n.Data + ">")
			}
			if n.Data == "br" {
				plain.WriteByte('\n')
			}
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				if !walk(child) {
					return false
				}
			}
			if n.Data != "br" {
				clean.WriteString("</" + n.Data + ">")
			}
			if n.Data == "p" || n.Data == "li" || n.Data == "h3" || n.Data == "blockquote" {
				plain.WriteByte('\n')
			}
			return true
		default:
			return false
		}
	}
	for _, node := range nodes {
		if !walk(node) {
			return "", fiber.NewError(400, "Nicht erlaubte Formatierung im Beitrag.")
		}
	}
	if strings.TrimSpace(plain.String()) == "" || utf8.RuneCountInString(plain.String()) > 10000 {
		return "", fiber.NewError(400, "Beitrag benötigt 1–10000 Textzeichen.")
	}
	return servicemail.RichPrefix + clean.String(), nil
}
