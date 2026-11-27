package httpapi

import (
	"bytes"
	"encoding/json"
	"github.com/gofiber/fiber/v3"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func testArticlePreview(t *testing.T, s *Server, app *fiber.App, call func(string, string, string, string, int) []byte) {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "qdt-preview-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	socket := filepath.Join(directory, "render.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mode atomic.Int32
	var count atomic.Int32
	mock := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var input map[string]any
		if json.NewDecoder(r.Body).Decode(&input) != nil || input["body_format"] != "tiptap" {
			t.Error("invalid renderer request")
		}
		if _, ok := input["site_id"]; ok {
			t.Error("site metadata sent to renderer")
		}
		switch mode.Load() {
		case 1:
			w.WriteHeader(503)
		case 2:
			w.Write([]byte("invalid"))
		default:
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF-1.7\npreview-test"))
		}
	})}
	go mock.Serve(listener)
	t.Cleanup(func() { mock.Close() })
	s.ServiceDesk.DocumentPreviewSocket = socket
	app.Post("/desk-preview/", serviceReadPermission, s.serviceArticlePreview)
	var before, after int64
	s.DB.Table("go_service_record").Count(&before)
	payload := func(site int64, body string) string {
		data, _ := json.Marshal(map[string]any{"site_id": site, "title": "Seitenansicht", "body_format": "tiptap", "body": body})
		return string(data)
	}
	valid := payload(1, articleReviewFixture(t))
	pdf := call("POST", "/desk-preview/", valid, "limited", 200)
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("preview response missing")
	}
	call("POST", "/desk-preview/", valid, "readonly", 200)
	call("POST", "/desk-preview/", payload(2, articleReviewFixture(t)), "limited", 404)
	call("POST", "/desk-preview/", payload(1, `{"type":"doc","content":[{"type":"script","text":"evil"}]}`), "limited", 400)
	call("POST", "/desk-preview/", valid, "agent", 403)
	if count.Load() != 2 {
		t.Fatal("forbidden or invalid input reached renderer")
	}
	mode.Store(1)
	call("POST", "/desk-preview/", valid, "limited", 503)
	mode.Store(2)
	call("POST", "/desk-preview/", valid, "limited", 502)
	mode.Store(0)
	req, _ := http.NewRequest("POST", "http://test/desk-preview/", strings.NewReader(valid))
	req.Header.Set("Authorization", "limited")
	response, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if !strings.Contains(response.Header.Get("Cache-Control"), "no-store") {
		t.Fatal("private preview was cacheable")
	}
	s.DB.Table("go_service_record").Count(&after)
	if before != after {
		t.Fatal("preview persisted a record")
	}
}
