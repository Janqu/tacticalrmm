package httpapi

import (
	"bytes"
	"errors"
	"strings"

	"github.com/go-pdf/fpdf"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/net/html"
)

// Historical HTML may contain arbitrary template CSS. Export its text without
// executing scripts or fetching resources; native artifacts retain exact PDFs.
func legacyHistoryPDF(raw string) ([]byte, error) {
	if len(raw) > 16<<20 {
		return nil, errors.New("legacy history is too large")
	}
	root, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var text strings.Builder
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.ElementNode && (node.Data == "script" || node.Data == "style" || node.Data == "head") {
			return
		}
		if node.Type == html.TextNode {
			text.WriteString(node.Data)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
		if node.Type == html.ElementNode {
			switch node.Data {
			case "p", "div", "tr", "h1", "h2", "h3", "li", "br":
				text.WriteByte('\n')
			case "td", "th":
				text.WriteString(" | ")
			}
		}
	}
	visit(root)
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddUTF8FontFromBytes("Go", "", goregular.TTF)
	pdf.SetMargins(15, 15, 15)
	pdf.SetAutoPageBreak(true, 15)
	pdf.AddPage()
	pdf.SetFont("Go", "", 10)
	for _, line := range strings.Split(text.String(), "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			pdf.MultiCell(180, 5, line, "", "L", false)
		}
	}
	var out bytes.Buffer
	err = pdf.Output(&out)
	return out.Bytes(), err
}
