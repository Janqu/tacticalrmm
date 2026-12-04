package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	svgMaxBytes    = 2 << 20
	svgMaxElements = 10000
	svgMaxDepth    = 64
	svgNamespace   = "http://www.w3.org/2000/svg"
	xlinkNamespace = "http://www.w3.org/1999/xlink"
)

var errSVGRejected = errors.New("svg rejected")

// Elements kept by the sanitizer. Everything else is dropped with its whole subtree,
// in particular script, foreignObject, iframe, embed, object, a, audio, video.
var svgElements = setOf(`svg g defs symbol use title desc
	path rect circle ellipse line polyline polygon text tspan textPath
	linearGradient radialGradient stop clipPath mask pattern marker image style
	filter feBlend feColorMatrix feComponentTransfer feComposite feDropShadow feFlood
	feFuncA feFuncB feFuncG feFuncR feGaussianBlur feMerge feMergeNode feMorphology feOffset feTurbulence
	animate animateTransform animateMotion set mpath`)

// Attributes kept by the sanitizer (no event handlers, no external references).
var svgAttributes = setOf(`id class role style lang transform viewBox preserveAspectRatio width height x y x1 y1 x2 y2
	cx cy r rx ry fx fy fr d points pathLength dx dy rotate textLength lengthAdjust startOffset method spacing side
	fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin stroke-miterlimit
	stroke-dasharray stroke-dashoffset opacity color display visibility overflow clip-path clip-rule mask filter
	font-family font-size font-weight font-style font-variant letter-spacing word-spacing text-anchor
	dominant-baseline alignment-baseline baseline-shift text-decoration writing-mode direction unicode-bidi
	stop-color stop-opacity offset gradientUnits gradientTransform spreadMethod patternUnits patternContentUnits
	patternTransform clipPathUnits maskUnits maskContentUnits markerWidth markerHeight refX refY orient markerUnits
	marker-start marker-mid marker-end vector-effect shape-rendering paint-order mix-blend-mode isolation
	filterUnits primitiveUnits in in2 result stdDeviation mode values type operator k1 k2 k3 k4 flood-color
	flood-opacity tableValues slope intercept amplitude exponent radius baseFrequency numOctaves seed stitchTiles
	color-interpolation-filters
	attributeName attributeType begin dur end min max restart repeatCount repeatDur calcMode keyTimes keySplines
	keyPoints from to by additive accumulate fill path href media xml:space`)

// Animations must not rewrite references or handlers (animate href to javascript:).
var svgForbiddenAnimationTargets = regexp.MustCompile(`(?i)^(?:xlink:)?href$|^on|^style$`)
var svgRasterData = regexp.MustCompile(`^data:image/(?:png|jpeg|gif|webp);base64,[A-Za-z0-9+/=\s]+$`)
var svgCSSURL = regexp.MustCompile(`(?i)url\s*\(`)
var svgCSSInternalURL = regexp.MustCompile(`(?i)url\s*\(\s*['"]?#[A-Za-z_][\w.\-:]*['"]?\s*\)`)
var svgCSSDanger = regexp.MustCompile(`(?i)@import|@font-face|image-set|expression\s*\(|javascript:|vbscript:|data:|behavior\s*:|-moz-binding|\\|</`)
var svgInternalRef = regexp.MustCompile(`^#[A-Za-z_][\w.\-:]*$`)
var svgScriptValue = regexp.MustCompile(`(?i)script:|data:`)

func setOf(fields string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.Fields(fields) {
		out[f] = true
	}
	return out
}

// svgSafeValue accepts presentation values and internal url(#id) references only.
func svgSafeValue(value string) bool {
	if svgCSSDanger.MatchString(value) {
		return false
	}
	return len(svgCSSURL.FindAllStringIndex(value, -1)) == len(svgCSSInternalURL.FindAllStringIndex(value, -1))
}

// sanitizeSVG parses an uploaded SVG with a strict XML decoder (DOCTYPE, entities and
// processing instructions are rejected, which also stops entity-expansion bombs) and
// writes a new document from allowlisted elements and attributes only.
func sanitizeSVG(input []byte) ([]byte, error) {
	clean, _, err := sanitizeSVGReport(input)
	return clean, err
}

// svgRemovals counts what the sanitizer dropped, for feedback to the uploader.
type svgRemovals map[string]int

func (r svgRemovals) list() []string {
	out := make([]string, 0, len(r))
	for what, n := range r {
		if n > 1 {
			what = fmt.Sprintf("%s (%d×)", what, n)
		}
		out = append(out, what)
	}
	sort.Strings(out)
	return out
}

// sanitizeSVGReport is sanitizeSVG plus a sorted list of what was removed.
func sanitizeSVGReport(input []byte) ([]byte, []string, error) {
	clean, removed, err := sanitizeSVGInto(input)
	if err != nil {
		return nil, nil, err
	}
	return clean, removed.list(), nil
}

func sanitizeSVGInto(input []byte) ([]byte, svgRemovals, error) {
	removed := svgRemovals{}
	if len(input) == 0 || len(input) > svgMaxBytes || !utf8.Valid(input) {
		return nil, nil, errSVGRejected
	}
	dec := xml.NewDecoder(bytes.NewReader(input))
	dec.Strict = true
	dec.Entity = map[string]string{} // only the five XML entities
	var out bytes.Buffer
	depth, elements, skip, rootSeen, closed := 0, 0, 0, false, false
	var stack []string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, errSVGRejected
		}
		switch t := tok.(type) {
		case xml.Directive: // <!DOCTYPE …>, <!ENTITY …>
			return nil, nil, errSVGRejected
		case xml.ProcInst:
			if t.Target != "xml" || rootSeen {
				return nil, nil, errSVGRejected // xml-stylesheet and friends
			}
		case xml.Comment:
			removed["comment"]++
		case xml.StartElement:
			depth++
			elements++
			if depth > svgMaxDepth || elements > svgMaxElements || closed {
				return nil, nil, errSVGRejected
			}
			if !rootSeen {
				if t.Name.Local != "svg" || (t.Name.Space != svgNamespace && t.Name.Space != "") {
					return nil, nil, errSVGRejected
				}
				rootSeen = true
			}
			if skip > 0 {
				skip++
				continue
			}
			if (t.Name.Space != svgNamespace && t.Name.Space != "") || !svgElements[t.Name.Local] {
				removed["element <"+t.Name.Local+"> with its content"]++
				skip++
				continue
			}
			attrs, ok := svgCleanAttributes(t, removed)
			if !ok {
				skip++
				continue
			}
			out.WriteByte('<')
			out.WriteString(t.Name.Local)
			if depth == 1 {
				out.WriteString(` xmlns="` + svgNamespace + `"`)
			}
			for _, a := range attrs {
				out.WriteString(" " + a[0] + `="`)
				_ = xml.EscapeText(&out, []byte(a[1]))
				out.WriteByte('"')
			}
			out.WriteByte('>')
			stack = append(stack, t.Name.Local)
		case xml.EndElement:
			depth--
			if depth == 0 {
				closed = true
			}
			if skip > 0 {
				skip--
				continue
			}
			name := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			out.WriteString("</" + name + ">")
		case xml.CharData:
			if skip > 0 || len(stack) == 0 {
				if len(stack) == 0 && strings.TrimSpace(string(t)) != "" {
					return nil, nil, errSVGRejected
				}
				continue
			}
			if stack[len(stack)-1] == "style" && !svgSafeValue(string(t)) {
				return nil, nil, errSVGRejected
			}
			_ = xml.EscapeText(&out, t)
		}
	}
	if !closed || out.Len() > svgMaxBytes {
		return nil, nil, errSVGRejected
	}
	return out.Bytes(), removed, nil
}

// svgCleanAttributes drops unknown attributes; ok=false drops the element (an animation
// aimed at a reference or handler, or an image without an embedded raster picture).
func svgCleanAttributes(t xml.StartElement, removed svgRemovals) ([][2]string, bool) {
	el := "<" + t.Name.Local + ">"
	var out [][2]string
	seen := map[string]bool{}
	for _, a := range t.Attr {
		name := a.Name.Local
		switch {
		case a.Name.Space == "xmlns" || (a.Name.Space == "" && name == "xmlns"):
			continue
		case a.Name.Space == xlinkNamespace && name == "href":
		case a.Name.Space == "xml" || a.Name.Space == "http://www.w3.org/XML/1998/namespace":
			if name != "space" {
				continue
			}
			name = "xml:space"
		case a.Name.Space != "":
			removed["attribute "+a.Name.Local+" (foreign namespace)"]++
			continue
		}
		value := strings.TrimSpace(a.Value)
		if seen[name] {
			continue
		}
		if !svgAttributes[name] || strings.HasPrefix(strings.ToLower(name), "on") {
			removed["attribute "+name+" on "+el]++
			continue
		}
		switch name {
		case "href":
			if t.Name.Local == "image" {
				if !svgRasterData.MatchString(value) || !svgRasterDecodes(value) {
					removed["<image> without an embedded PNG/JPEG/GIF/WebP picture"]++
					return nil, false
				}
			} else if !svgInternalRef.MatchString(value) {
				removed["external or script href on "+el]++
				continue
			}
		case "attributeName":
			if svgForbiddenAnimationTargets.MatchString(value) {
				removed["animation of "+value+" on "+el]++
				return nil, false
			}
		default:
			if !svgSafeValue(value) || strings.ContainsAny(value, "\x00") {
				removed["unsafe value of "+name+" on "+el+" (external url(), data:, script or @import)"]++
				continue
			}
		}
		seen[name] = true
		out = append(out, [2]string{name, value})
	}
	if t.Name.Local == "image" && !seen["href"] {
		removed["<image> without an embedded PNG/JPEG/GIF/WebP picture"]++
		return nil, false
	}
	// A value list on an animation could otherwise smuggle a script URL into any attribute.
	if strings.HasPrefix(t.Name.Local, "animate") || t.Name.Local == "set" {
		for _, a := range out {
			if (a[0] == "values" || a[0] == "from" || a[0] == "to" || a[0] == "by") && svgScriptValue.MatchString(a[1]) {
				removed["animation with a script or data: value on "+el]++
				return nil, false
			}
		}
	}
	return out, true
}

func svgRasterDecodes(value string) bool {
	payload := value[strings.IndexByte(value, ',')+1:]
	data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload), ""))
	return err == nil && len(data) > 0
}
