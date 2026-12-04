package httpapi

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
)

// mediaS3 is an in-memory S3 with multipart uploads, Range reads and ListObjectsV2.
type mediaS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte
	modified map[string]time.Time
	uploads  map[string]map[int][]byte
	partSSE  int // UploadPart requests that carried an SSE header (must stay 0)
	ranges   []string
}

func newMediaS3(t *testing.T) (*mediaS3, *AttachmentStore) {
	t.Helper()
	f := &mediaS3{objects: map[string][]byte{}, modified: map[string]time.Time{}, uploads: map[string]map[int][]byte{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	k := make([]byte, 32)
	rand.Read(k)
	keys, _ := attachcrypt.NewKeyring(k)
	return f, &AttachmentStore{Endpoint: srv.URL, Region: "nbg1", Bucket: "rmm-tickets", Prefix: "attachments", AccessKey: "AK", SecretKey: "SK", SSE: "AES256", PathStyle: true, Keys: keys, Client: srv.Client()}
}

func etagOf(b []byte) string { sum := md5.Sum(b); return `"` + hex.EncodeToString(sum[:]) + `"` }

func (f *mediaS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK/") {
		w.WriteHeader(403)
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/rmm-tickets/")
	q := r.URL.Query()
	body, _ := io.ReadAll(r.Body)
	switch {
	case !ok && !(r.Method == "GET" && q.Get("list-type") == "2"):
		w.WriteHeader(404)
	case r.Method == "GET" && q.Get("list-type") == "2":
		keys := []string{}
		for k := range f.objects {
			if strings.HasPrefix(k, q.Get("prefix")) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated>`)
		for _, k := range keys {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>%s</LastModified></Contents>`, k, f.modified[k].UTC().Format(time.RFC3339))
		}
		fmt.Fprint(w, `</ListBucketResult>`)
	case r.Method == "POST" && q.Has("uploads"):
		id := fmt.Sprintf("upload-%d", len(f.uploads)+1)
		f.uploads[id] = map[int][]byte{}
		fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, id)
	case r.Method == "PUT" && q.Has("partNumber"):
		parts, ok := f.uploads[q.Get("uploadId")]
		n, _ := strconv.Atoi(q.Get("partNumber"))
		if !ok || n < 1 {
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("X-Amz-Server-Side-Encryption") != "" {
			f.partSSE++
		}
		parts[n] = body
		w.Header().Set("ETag", etagOf(body))
	case r.Method == "POST" && q.Has("uploadId"):
		parts, ok := f.uploads[q.Get("uploadId")]
		var done struct {
			Parts []struct {
				N    int    `xml:"PartNumber"`
				ETag string `xml:"ETag"`
			} `xml:"Part"`
		}
		if !ok || xml.Unmarshal(body, &done) != nil {
			fmt.Fprint(w, `<Error><Code>NoSuchUpload</Code></Error>`) // S3 may answer 200 with an error
			return
		}
		var object []byte
		for i, p := range done.Parts {
			if p.N != i+1 || etagOf(parts[p.N]) != p.ETag || (i < len(done.Parts)-1 && len(parts[p.N]) < 5<<20) {
				fmt.Fprint(w, `<Error><Code>InvalidPart</Code></Error>`)
				return
			}
			object = append(object, parts[p.N]...)
		}
		f.objects[key], f.modified[key] = object, time.Now()
		delete(f.uploads, q.Get("uploadId"))
		fmt.Fprint(w, `<CompleteMultipartUploadResult/>`)
	case r.Method == "DELETE" && q.Has("uploadId"):
		delete(f.uploads, q.Get("uploadId"))
		w.WriteHeader(204)
	case r.Method == "PUT":
		f.objects[key], f.modified[key] = body, time.Now()
	case r.Method == "GET":
		object, ok := f.objects[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" {
			f.ranges = append(f.ranges, rng)
			var a, b int
			fmt.Sscanf(rng, "bytes=%d-%d", &a, &b)
			b = min(b, len(object)-1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(object)))
			w.WriteHeader(206)
			w.Write(object[a : b+1])
			return
		}
		w.Write(object)
	case r.Method == "DELETE":
		delete(f.objects, key)
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}

func (f *mediaS3) with(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func testVideo(size int) []byte {
	data := make([]byte, size)
	rand.Read(data)
	copy(data, []byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomiso2"))
	return data
}

// uploadParts mimics the handlers: one stream, header in part 1, whole chunks per part.
func uploadParts(t *testing.T, store *AttachmentStore, m *articleMedia, plain []byte) {
	t.Helper()
	ctx := context.Background()
	st, keyID, wrapped, header, err := store.Keys.NewStream(mediaContext(m.ObjectKey, m.ID), int64(len(plain)))
	if err != nil {
		t.Fatal(err)
	}
	m.KeyID, m.EncKey, m.EncHeader, m.Size = keyID, wrapped, header, int64(len(plain))
	upload, err := store.CreateMultipart(ctx, m.ObjectKey)
	if err != nil {
		t.Fatal(err)
	}
	var etags []string
	for off, n := 0, 1; off < len(plain); off, n = off+docVideoPartSize, n+1 {
		var buf []byte
		if n == 1 {
			buf = st.Header()
		}
		buf, err = st.SealChunks(buf, int64(off/attachcrypt.ChunkSize), plain[off:min(off+docVideoPartSize, len(plain))])
		if err != nil {
			t.Fatal(err)
		}
		etag, err := store.UploadPart(ctx, m.ObjectKey, upload, n, buf)
		if err != nil {
			t.Fatal(err)
		}
		etags = append(etags, etag)
	}
	if err := store.CompleteMultipart(ctx, m.ObjectKey, upload, etags); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentationVideoMultipartAndRange(t *testing.T) {
	fake, store := newMediaS3(t)
	plain := testVideo(2*docVideoPartSize + 3*attachcrypt.ChunkSize + 77)
	m := articleMedia{ID: 9, ObjectKey: store.mediaDir() + strings.Repeat("ab", 16)}
	uploadParts(t, store, &m, plain)
	if fake.partSSE != 0 {
		t.Fatal("SSE header sent with UploadPart")
	}
	var object []byte
	fake.with(func() { object = bytes.Clone(fake.objects[m.ObjectKey]) })
	if bytes.Contains(object, plain[100:200]) {
		t.Fatal("plaintext reached S3")
	}
	// The whole object opens with the ordinary reader (same format as Seal).
	r, err := store.Keys.Open(bytes.NewReader(object), m.KeyID, m.EncKey, mediaContext(m.ObjectKey, m.ID))
	if err != nil {
		t.Fatal(err)
	}
	if all, err := io.ReadAll(r); err != nil || !bytes.Equal(all, plain) {
		t.Fatalf("full read: %v", err)
	}
	size := int64(len(plain))
	for _, rg := range [][2]int64{{0, 1}, {attachcrypt.ChunkSize - 3, attachcrypt.ChunkSize + 3}, {docVideoPartSize - 10, docVideoPartSize + 10}, {size - 5, size - 1}, {12345, 12345 + 3<<20}} {
		fake.with(func() { fake.ranges = nil })
		got, err := store.readMedia(context.Background(), m, rg[0], rg[1])
		if err != nil || !bytes.Equal(got, plain[rg[0]:rg[1]+1]) {
			t.Fatalf("range %v: %v", rg, err)
		}
		// Only the covering chunks are fetched.
		var a, b int64
		fake.with(func() { fmt.Sscanf(fake.ranges[0], "bytes=%d-%d", &a, &b) })
		if chunks := (b - a + 1 + attachcrypt.ChunkSize + 15) / (attachcrypt.ChunkSize + 16); chunks > (rg[1]-rg[0])/attachcrypt.ChunkSize+2 {
			t.Fatalf("range %v fetched %d chunks", rg, chunks)
		}
	}
	// Tampering with one ciphertext byte fails exactly the chunk that covers it.
	fake.with(func() { fake.objects[m.ObjectKey][attachcrypt.HeaderSize+attachcrypt.ChunkSize+16+5] ^= 1 })
	if _, err := store.readMedia(context.Background(), m, attachcrypt.ChunkSize, attachcrypt.ChunkSize+10); !errors.Is(err, attachcrypt.ErrAuth) {
		t.Fatalf("tampered chunk: %v", err)
	}
	if _, err := store.readMedia(context.Background(), m, 0, 100); err != nil {
		t.Fatalf("untouched chunk: %v", err)
	}
	// Wrong row id in the context, or a truncated object, never decrypt.
	other := m
	other.ID = 10
	if _, err := store.readMedia(context.Background(), other, 0, 10); !errors.Is(err, attachcrypt.ErrAuth) {
		t.Fatalf("other row: %v", err)
	}
	fake.with(func() { fake.objects[m.ObjectKey] = fake.objects[m.ObjectKey][:len(object)-20] })
	if _, err := store.readMedia(context.Background(), m, size-3, size-1); err == nil {
		t.Fatal("truncated object accepted")
	}
	// A failed completion reported with status 200 is an error.
	if err := store.CompleteMultipart(context.Background(), m.ObjectKey, "missing", []string{`"x"`}); err == nil {
		t.Fatal("200-with-error completion accepted")
	}
}

func TestDocumentationMediaHelpers(t *testing.T) {
	for _, tc := range []struct {
		head string
		mime string
	}{
		{"\x00\x00\x00\x18ftypisom\x00\x00\x02\x00", "video/mp4"},
		{"\x00\x00\x00\x14ftypqt  \x00\x00\x02\x00", "video/quicktime"},
		{"\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01\x42\x82\x84webm", "video/webm"},
		{"\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01\x42\x82\x88matroska", ""},
		{"MZ\x90\x00\x03\x00\x00\x00\x04\x00\x00\x00", ""},
		{"<svg onload=alert(1)>", ""},
	} {
		if mime, _ := sniffVideo([]byte(tc.head)); mime != tc.mime {
			t.Errorf("sniff %q: %q want %q", tc.head, mime, tc.mime)
		}
	}
	for _, tc := range []struct {
		header     string
		start, end int64
		ok         bool
	}{
		{"bytes=0-1", 0, 1, true}, {"bytes=0-", 0, docStreamWindow - 1, true}, {"bytes=100-99999999999", 100, 20<<20 - 1, true},
		{"bytes=-10", 20<<20 - 10, 20<<20 - 1, true}, {"bytes=20971520-", 0, 0, false}, {"bytes=5-1", 0, 0, false}, {"bytes=0-1,4-5", 0, 0, false}, {"items=0-1", 0, 0, false},
	} {
		start, end, ok := parseRange(tc.header, 20<<20)
		if ok != tc.ok || (ok && (start != tc.start || end != tc.end)) {
			t.Errorf("range %q: %d-%d %v", tc.header, start, end, ok)
		}
	}
	for path, want := range map[string]bool{"/service_desk/articles/4/videos/7/parts/1/": true, "/service_desk/articles/4/videos/7/parts/x/": false, "/service_desk/tickets/4/videos/7/parts/1/": false, "/service_desk/articles/4/videos/7/parts/1/extra": false} {
		if docVideoPartUpload("PUT", path) != want || docVideoPartUpload("POST", path) {
			t.Errorf("part upload path %s", path)
		}
	}
	good := `{"version":1,"duration":60,"segments":[{"start":0,"end":10},{"start":20,"end":60}],"chapters":[{"time":25,"title":" Einleitung "}],"poster":12}`
	if clean, err := validEditList([]byte(good)); err != nil || !strings.Contains(string(clean), `"title":"Einleitung"`) {
		t.Fatalf("valid edit list: %v %s", err, clean)
	}
	for _, bad := range []string{
		`{"version":1,"duration":60,"segments":[{"start":20,"end":60},{"start":0,"end":10}]}`, // unsorted
		`{"version":1,"duration":60,"segments":[{"start":0,"end":30},{"start":20,"end":60}]}`, // overlap
		`{"version":1,"duration":60,"segments":[{"start":0,"end":10}],"chapters":[{"time":30,"title":"cut away"}]}`,
		`{"version":1,"duration":60,"segments":[]}`,
		`{"version":2,"duration":60,"segments":[{"start":0,"end":10}]}`,
		`{"version":1,"duration":60,"segments":[{"start":0,"end":10}],"script":"x"}`,
		`{"version":1,"duration":60,"segments":[{"start":0,"end":10}],"chapters":[{"time":5,"title":"a\u0000b"}]}`,
		`{"version":1,"duration":1e999,"segments":[{"start":0,"end":10}]}`,
	} {
		if _, err := validEditList([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	_, store := newMediaS3(t)
	s := &Server{Attachments: store}
	now := time.Now()
	token := s.streamToken(5, true, now.Add(time.Minute))
	if contact, ok := s.checkStreamToken(token, 5, now); !ok || !contact {
		t.Fatal("valid token refused")
	}
	if _, ok := s.checkStreamToken(token, 6, now); ok {
		t.Fatal("token for another video accepted")
	}
	if _, ok := s.checkStreamToken(token, 5, now.Add(2*time.Minute)); ok {
		t.Fatal("expired token accepted")
	}
	forged := strings.Replace(token, token[:4], "djEu", 1)
	if _, ok := s.checkStreamToken(forged+"x", 5, now); ok {
		t.Fatal("forged token accepted")
	}
	staff := s.streamToken(5, false, now.Add(time.Minute))
	if contact, ok := s.checkStreamToken(staff, 5, now); !ok || contact {
		t.Fatal("staff token audience lost")
	}
}

// maliciousSVGs mirrors tests/fixtures/maliciousSvg.mjs in the web repository: every
// sample must be rejected or come out without the dangerous part.
var maliciousSVGs = []string{
	`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="1" height="1"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><rect onclick="alert(1)" onmouseover="alert(2)" width="5" height="5"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><a xlink:href="javascript:alert(1)"><text>x</text></a></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="https://evil.example/s.svg#x"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><use href="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=#x"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><iframe xmlns="http://www.w3.org/1999/xhtml" src="javascript:alert(1)"></iframe></foreignObject></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.example/x.css);</style></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{fill:url(https://evil.example/track.png)}</style></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><rect style="fill:url(//evil.example/a)" width="1" height="1"/></svg>`,
	`<!DOCTYPE svg [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;">]><svg xmlns="http://www.w3.org/2000/svg"><text>&b;</text></svg>`,
	`<?xml version="1.0"?><!DOCTYPE svg SYSTEM "http://evil.example/x.dtd"><svg xmlns="http://www.w3.org/2000/svg"/>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><text>&xxe;</text></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><a id="l"><text>x</text></a><animate xlink:href="#l" attributeName="href" values="javascript:alert(1)"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><set attributeName="onmouseover" to="alert(1)"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"><set attributeName="fill" to="url(https://evil.example/x)"/></rect></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><image href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg=="/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><image href="https://evil.example/pixel.png"/></svg>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><embed src="x"/><object data="x"/><iframe src="x"/></svg>`,
	`<?xml-stylesheet href="https://evil.example/x.xsl"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><style>rect{background:\75rl(https://evil.example)}</style></svg>`,
	`<html><svg xmlns="http://www.w3.org/2000/svg"/></html>`,
	`<svg xmlns="http://www.w3.org/2000/svg"><rect width="1"/></svg><script>alert(1)</script>`,
}

var svgDangerous = []string{"<script", "onload", "onclick", "onmouseover", "javascript:", "foreignObject", "iframe", "embed", "object", "@import", "evil.example", "data:text", "data:image/svg", "<a"}

func TestSanitizeSVGRejectsMaliciousSamples(t *testing.T) {
	for i, sample := range maliciousSVGs {
		clean, err := sanitizeSVG([]byte(sample))
		if err != nil {
			continue
		}
		for _, bad := range svgDangerous {
			if strings.Contains(string(clean), bad) {
				t.Errorf("sample %d kept %q: %s", i, bad, clean)
			}
		}
	}
	// Billion laughs never expands: DOCTYPE is refused before any entity is read.
	if _, err := sanitizeSVG([]byte(maliciousSVGs[10])); err == nil {
		t.Fatal("DOCTYPE accepted")
	}
	big := `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat(`<g/>`, svgMaxElements+1) + `</svg>`
	if _, err := sanitizeSVG([]byte(big)); err == nil {
		t.Fatal("element limit not enforced")
	}
	if _, err := sanitizeSVG(bytes.Repeat([]byte(" "), svgMaxBytes+1)); err == nil {
		t.Fatal("size limit not enforced")
	}
	deep := `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat("<g>", svgMaxDepth+1) + strings.Repeat("</g>", svgMaxDepth+1) + `</svg>`
	if _, err := sanitizeSVG([]byte(deep)); err == nil {
		t.Fatal("depth limit not enforced")
	}
}

func TestSanitizeSVGKeepsAnimations(t *testing.T) {
	smil := `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 100 50">
 <defs><linearGradient id="g"><stop offset="0" stop-color="#0af"/></linearGradient><path id="p" d="M0 0 L100 0"/></defs>
 <style>@keyframes pulse { from { opacity: .2 } to { opacity: 1 } } .dot { animation: pulse 1s infinite alternate; fill: url(#g) }</style>
 <rect width="10" height="10" fill="url(#g)"><animate attributeName="x" from="0" to="90" dur="2s" repeatCount="indefinite"/></rect>
 <circle class="dot" r="4" cx="5" cy="40"><animateMotion dur="3s" repeatCount="indefinite"><mpath xlink:href="#p"/></animateMotion></circle>
 <g><animateTransform attributeName="transform" type="rotate" from="0 50 25" to="360 50 25" dur="4s" repeatCount="indefinite"/><set attributeName="opacity" to="0.5" begin="1s"/></g>
 <image width="2" height="2" href="data:image/png;base64,iVBORw0KGgo="/>
 <text x="5" y="20">Schritt 1 &amp; 2</text>
</svg>`
	clean, err := sanitizeSVG([]byte(smil))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<animate attributeName="x"`, "<animateMotion", `<mpath href="#p">`, "<animateTransform", "<set ", "@keyframes pulse", `fill="url(#g)"`, "data:image/png;base64", "Schritt 1 &amp; 2", `xmlns="http://www.w3.org/2000/svg"`} {
		if !strings.Contains(string(clean), want) {
			t.Errorf("missing %q in %s", want, clean)
		}
	}
	// The output is itself accepted (idempotent sanitizing).
	again, err := sanitizeSVG(clean)
	if err != nil || !bytes.Equal(again, clean) {
		t.Fatalf("sanitizer not idempotent: %v\n%s\n%s", err, clean, again)
	}
}

func TestDocMediaRefs(t *testing.T) {
	var root articleNode
	json.Unmarshal([]byte(`{"type":"doc","content":[{"type":"articleVideo","attrs":{"videoId":3,"caption":"x"}},{"type":"paragraph"},{"type":"articleSvg","attrs":{"svgId":7}}]}`), &root)
	if refs := docMediaRefs(&root); len(refs) != 2 || refs[0] != 3 || refs[1] != 7 {
		t.Fatal(refs)
	}
	r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: `{"type":"doc","content":[{"type":"articleVideo","attrs":{"videoId":3,"caption":"Ablauf"}},{"type":"callout","attrs":{"tone":"warning"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Vorsicht"}]}]}]}`}
	if err := validateArticleContent(&r); err != nil || len(r.mediaRefs) != 1 || !strings.Contains(r.BodyText, "Ablauf") {
		t.Fatalf("video block refused: %v %v", err, r.mediaRefs)
	}
	for _, bad := range []string{
		`{"type":"doc","content":[{"type":"articleVideo","attrs":{"videoId":"3"}}]}`,
		`{"type":"doc","content":[{"type":"articleVideo","attrs":{"svgId":3}}]}`,
		`{"type":"doc","content":[{"type":"articleSvg","attrs":{"svgId":3,"src":"https://x"}}]}`,
		`{"type":"doc","content":[{"type":"callout","attrs":{"tone":"danger"},"content":[{"type":"paragraph"}]}]}`,
		`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"articleVideo","attrs":{"videoId":1}}]}]}`,
	} {
		r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: bad}
		if validateArticleContent(&r) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// The web client's fixture set (tests/fixtures/maliciousSvg.mjs, exported to testdata)
// must be refused or neutralised by the server sanitizer as well.
func TestSanitizeSVGWebFixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/malicious_svg.json")
	if err != nil {
		t.Fatal(err)
	}
	var samples []struct{ Name, SVG string }
	if err := json.Unmarshal(data, &samples); err != nil || len(samples) < 20 {
		t.Fatalf("fixtures: %v (%d)", err, len(samples))
	}
	for _, sample := range samples {
		clean, err := sanitizeSVG([]byte(sample.SVG))
		if err != nil {
			continue
		}
		lower := strings.ToLower(string(clean))
		for _, bad := range append(svgDangerous, "vbscript:", "&#", "url(http", "url(//", "<img", "<p") {
			if strings.Contains(lower, strings.ToLower(bad)) {
				t.Errorf("%s kept %q: %s", sample.Name, bad, clean)
			}
		}
	}
}
