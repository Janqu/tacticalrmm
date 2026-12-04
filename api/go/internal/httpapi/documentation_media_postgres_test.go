package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// testDocumentationMediaPostgres runs inside TestServiceDeskPostgres (site 1 of client 1,
// migration 108 applied) against the multipart fake S3 and the fake clamd.
func testDocumentationMediaPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	fake, store := newMediaS3(t)
	scanner := fakeClamd(t)
	scanner.MaxBytes = 1 << 20
	s := &Server{DB: db, Attachments: store, Scanner: scanner}
	var ids []int64
	if err := db.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,body_text,author,status,priority,portal_visible,portal_client_ids,article_draft) VALUES
		('articles',1,'Media public','x','x','t','open','normal',true,'[1]',false),
		('articles',1,'Media internal','x','x','t','open','normal',false,'[1]',false),
		('articles',1,'Media draft','x','x','t','open','normal',true,'[1]',true)
		RETURNING id`).Scan(&ids).Error; err != nil || len(ids) != 3 {
		t.Fatalf("articles: %v %v", err, ids)
	}
	public, internal, draft := ids[0], ids[1], ids[2]

	app := fiber.New(fiber.Config{ErrorHandler: s.handleError, BodyLimit: 32 << 20})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "tester", IsSuperuser: true}})
		return c.Next()
	})
	base := "/service_desk/:kind/:pk/"
	video := base + "videos/:media/"
	app.Get(base+"media/", serviceRecordReadPermission, s.articleMediaList)
	app.Post(base+"videos/", serviceRecordWritePermission, s.articleVideoCreate)
	app.Put(video+"parts/:part/", serviceRecordWritePermission, s.articleVideoPart)
	app.Post(video+"complete/", serviceRecordWritePermission, s.articleVideoComplete)
	app.Put(video+"edit/", serviceRecordWritePermission, s.articleVideoEdit)
	app.Delete(video, serviceRecordWritePermission, s.articleMediaDelete)
	app.Post(base+"svgs/", serviceRecordWritePermission, s.articleSVGUpload)
	app.Get(base+"svgs/:media/", serviceRecordReadPermission, s.articleSVGServe)
	app.Delete(base+"svgs/:media/", serviceRecordWritePermission, s.articleMediaDelete)
	app.Get("/service_desk/media/videos/:media/stream/", s.articleVideoStream)
	agent := int64(1)
	for _, reader := range []struct {
		prefix  string
		contact serviceContact
	}{{"/portal", serviceContact{ClientID: 1, SiteID: 1}}, {"/device", serviceContact{ClientID: 1, SiteID: 1, AgentID: &agent}}, {"/stranger", serviceContact{ClientID: 99, SiteID: 99}}} {
		contact := reader.contact
		group := app.Group(reader.prefix, func(c fiber.Ctx) error { c.Locals("service_contact", contact); return c.Next() })
		group.Get("/articles/:pk/media/", s.articleMediaList)
		group.Get("/articles/:pk/svgs/:media/", s.articleSVGServe)
	}
	call := func(method, path string, body []byte, headers map[string]string, want int) ([]byte, map[string]string) {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 20 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d: %.300s", method, path, res.StatusCode, want, data)
		}
		out := map[string]string{}
		for k := range res.Header {
			out[k] = res.Header.Get(k)
		}
		return data, out
	}
	article := func(id int64) string { return fmt.Sprintf("/service_desk/articles/%d/", id) }

	// Size and type limits.
	call("POST", article(public)+"videos/", []byte(fmt.Sprintf(`{"name":"x.mp4","size":%d}`, docVideoMaxBytes()+1)), nil, 413)
	call("POST", "/service_desk/tickets/1/videos/", []byte(`{"name":"x.mp4","size":10}`), nil, 404)
	plain := testVideo(3<<20 + 4321)
	var v articleMediaView
	data, _ := call("POST", article(public)+"videos/", []byte(fmt.Sprintf(`{"name":"Anleitung.mp4","size":%d}`, len(plain))), nil, 201)
	json.Unmarshal(data, &v)
	if v.Status != "uploading" || v.PartsTotal != 1 || v.PartSize != docVideoPartSize || v.StreamURL != nil {
		t.Fatalf("session: %+v", v)
	}
	parts := fmt.Sprintf(article(public)+"videos/%d/parts/", v.ID)
	call("PUT", parts+"2/", plain, nil, 409)       // out of order
	call("PUT", parts+"1/", plain[:100], nil, 400) // wrong length
	program := append([]byte("MZ\x90\x00\x03\x00\x00\x00\x04\x00\x00\x00"), plain[12:]...)
	call("PUT", parts+"1/", program, nil, 415) // a renamed program
	call("POST", fmt.Sprintf(article(public)+"videos/%d/complete/", v.ID), nil, nil, 409)
	call("PUT", parts+"1/", plain, nil, 200)
	call("PUT", parts+"1/", plain, nil, 200) // retry of the same part
	data, _ = call("POST", fmt.Sprintf(article(public)+"videos/%d/complete/", v.ID), nil, nil, 200)
	json.Unmarshal(data, &v)
	if v.Status != "ready" || v.MIME != "video/mp4" || v.StreamURL == nil || v.ScanStatus != "pending" {
		t.Fatalf("completed: %+v", v)
	}
	// Staff stream (pending scan allowed), Range across a chunk boundary.
	body, headers := call("GET", *v.StreamURL, nil, map[string]string{"Range": "bytes=65530-65545"}, 206)
	if !bytes.Equal(body, plain[65530:65546]) || headers["Content-Range"] != fmt.Sprintf("bytes 65530-65545/%d", len(plain)) || headers["Accept-Ranges"] != "bytes" {
		t.Fatalf("range answer: %v %v", len(body), headers)
	}
	body, _ = call("GET", *v.StreamURL, nil, nil, 200)
	if !bytes.Equal(body, plain) {
		t.Fatal("full stream differs")
	}
	call("GET", *v.StreamURL, nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-", len(plain))}, 416)
	call("GET", strings.Replace(*v.StreamURL, "?t=", "?t=x", 1), nil, nil, 403)
	call("GET", fmt.Sprintf("/service_desk/media/videos/%d/stream/?t=%s", v.ID+1, s.streamToken(v.ID, false, time.Now().Add(time.Minute))), nil, nil, 403)

	// Scanning: 3 MiB with a 1 MiB clamd limit scans head and tail, never claims "full".
	if err := s.scanArticleMedia(context.Background(), v.ID); err != nil {
		t.Fatal(err)
	}
	var scanned articleMedia
	db.Table(articleMediaTable).Where("id=?", v.ID).Take(&scanned)
	if scanned.ScanStatus != "clean" || scanned.ScanScope != "head_tail" {
		t.Fatalf("scan: %s %s", scanned.ScanStatus, scanned.ScanScope)
	}
	// A virus in the tail window is found; infected videos are never streamed.
	bad := testVideo(2<<20 + 99)
	copy(bad[len(bad)-200:], testEICAR())
	data, _ = call("POST", article(public)+"videos/", []byte(fmt.Sprintf(`{"name":"bad.webm","size":%d}`, len(bad))), nil, 201)
	var infected articleMediaView
	json.Unmarshal(data, &infected)
	call("PUT", fmt.Sprintf(article(public)+"videos/%d/parts/1/", infected.ID), bad, nil, 200)
	data, _ = call("POST", fmt.Sprintf(article(public)+"videos/%d/complete/", infected.ID), nil, nil, 200)
	json.Unmarshal(data, &infected)
	if err := s.scanArticleMedia(context.Background(), infected.ID); err != nil {
		t.Fatal(err)
	}
	call("GET", *infected.StreamURL, nil, nil, 403)

	// Edit list.
	call("PUT", fmt.Sprintf(article(public)+"videos/%d/edit/", v.ID), []byte(`{"version":1,"duration":30,"segments":[{"start":2,"end":9}],"chapters":[{"time":3,"title":"Start"}],"poster":4}`), nil, 200)
	call("PUT", fmt.Sprintf(article(public)+"videos/%d/edit/", v.ID), []byte(`{"version":1,"duration":30,"segments":[]}`), nil, 400)

	// SVG: sanitized on upload, served inert, unsafe files refused.
	call("POST", article(public)+"svgs/", []byte(maliciousSVGs[10]), map[string]string{"X-File-Name": "laughs.svg"}, 422)
	data, _ = call("POST", article(public)+"svgs/", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="4" height="4"><animate attributeName="x" to="9" dur="1s"/></rect><script>alert(2)</script></svg>`), map[string]string{"X-File-Name": "Schritt%C3%BC.svg"}, 201)
	var svg articleMediaView
	json.Unmarshal(data, &svg)
	if svg.Name != "Schrittü.svg" || svg.ScanStatus != "clean" {
		t.Fatalf("svg: %+v", svg)
	}
	body, headers = call("GET", fmt.Sprintf(article(public)+"svgs/%d/", svg.ID), nil, nil, 200)
	if strings.Contains(string(body), "script") || strings.Contains(string(body), "onload") || !strings.Contains(string(body), "<animate") ||
		headers["Content-Type"] != "image/svg+xml" || headers["X-Content-Type-Options"] != "nosniff" || headers["Content-Disposition"] != "inline" ||
		headers["Content-Security-Policy"] != "default-src 'none'; style-src 'unsafe-inline'; img-src data:" {
		t.Fatalf("svg answer: %s %v", body, headers)
	}

	// Embedding clears detached_at; contacts see only embedded, clean media of visible articles.
	if err := markArticleMedia(db, serviceRecord{ID: public, Kind: "articles", mediaRefs: []int64{v.ID, svg.ID}}); err != nil {
		t.Fatal(err)
	}
	type mediaList struct {
		Videos []articleMediaView `json:"videos"`
		SVGs   []articleMediaView `json:"svgs"`
	}
	for _, prefix := range []string{"/portal", "/device"} {
		var list mediaList
		data, _ = call("GET", fmt.Sprintf("%s/articles/%d/media/", prefix, public), nil, nil, 200)
		json.Unmarshal(data, &list)
		if len(list.Videos) != 1 || list.Videos[0].ID != v.ID || len(list.SVGs) != 1 || list.Videos[0].StreamURL == nil {
			t.Fatalf("%s media: %s", prefix, data)
		}
		call("GET", *list.Videos[0].StreamURL, nil, map[string]string{"Range": "bytes=0-9"}, 206)
		call("GET", fmt.Sprintf("%s/articles/%d/svgs/%d/", prefix, public, svg.ID), nil, nil, 200)
		for _, hidden := range []int64{internal, draft} {
			call("GET", fmt.Sprintf("%s/articles/%d/media/", prefix, hidden), nil, nil, 404)
			call("GET", fmt.Sprintf("%s/articles/%d/svgs/%d/", prefix, hidden, svg.ID), nil, nil, 404)
		}
	}
	call("GET", fmt.Sprintf("/stranger/articles/%d/media/", public), nil, nil, 404)
	// A contact token never plays an unscanned video, even with a valid signature.
	exec(`UPDATE `+articleMediaTable+` SET scan_status='unscanned', scan_scope='' WHERE id=?`, v.ID)
	call("GET", fmt.Sprintf("/service_desk/media/videos/%d/stream/?t=%s", v.ID, s.streamToken(v.ID, true, time.Now().Add(time.Minute))), nil, nil, 409)
	call("GET", fmt.Sprintf("/service_desk/media/videos/%d/stream/?t=%s", v.ID, s.streamToken(v.ID, false, time.Now().Add(time.Minute))), nil, map[string]string{"Range": "bytes=0-0"}, 206)
	var list mediaList
	data, _ = call("GET", fmt.Sprintf("/portal/articles/%d/media/", public), nil, nil, 200)
	json.Unmarshal(data, &list)
	if len(list.Videos) != 0 {
		t.Fatal("unscanned video listed for a contact")
	}

	// Janitor: detached media and stale uploads go after 24 h, orphaned objects after 1 h.
	data, _ = call("POST", article(public)+"videos/", []byte(`{"name":"stale.mp4","size":100}`), nil, 201)
	var stale articleMediaView
	json.Unmarshal(data, &stale)
	exec(`UPDATE `+articleMediaTable+` SET created_at=now()-interval '25 hours' WHERE id=?`, stale.ID)
	exec(`UPDATE `+articleMediaTable+` SET detached_at=now()-interval '25 hours' WHERE id=?`, infected.ID)
	var infectedKey string
	db.Table(articleMediaTable).Where("id=?", infected.ID).Pluck("object_key", &infectedKey)
	orphan := store.mediaDir() + strings.Repeat("cd", 16)
	foreign := store.mediaDir() + "not-ours"
	fake.with(func() {
		fake.objects[orphan], fake.modified[orphan] = []byte("x"), time.Now().Add(-2*time.Hour)
		fake.objects[foreign], fake.modified[foreign] = []byte("x"), time.Now().Add(-2*time.Hour)
	})
	if err := s.sweepArticleMedia(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var left []int64
	db.Table(articleMediaTable).Where("record_id=?", public).Order("id").Pluck("id", &left)
	if len(left) != 2 || left[0] != v.ID || left[1] != svg.ID {
		t.Fatalf("after sweep: %v", left)
	}
	fake.with(func() {
		if _, ok := fake.objects[orphan]; ok {
			t.Error("orphan kept")
		}
		if _, ok := fake.objects[infectedKey]; ok {
			t.Error("detached object kept")
		}
		if _, ok := fake.objects[foreign]; !ok {
			t.Error("foreign key removed")
		}
		if len(fake.uploads) != 0 {
			t.Error("stale multipart upload not aborted")
		}
	})
	// Removing the article (cascade) leaves objects the sweep removes.
	var videoKey string
	db.Table(articleMediaTable).Where("id=?", v.ID).Pluck("object_key", &videoKey)
	exec(`DELETE FROM go_service_record WHERE id=?`, public)
	fake.with(func() { fake.modified[videoKey] = time.Now().Add(-2 * time.Hour) })
	if err := s.sweepArticleMedia(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	fake.with(func() {
		if _, ok := fake.objects[videoKey]; ok {
			t.Error("object of removed article kept")
		}
	})
	// Removing one SVG drops row and object at once.
	data, _ = call("POST", article(internal)+"svgs/", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`), nil, 201)
	json.Unmarshal(data, &svg)
	call("DELETE", fmt.Sprintf(article(internal)+"svgs/%d/", svg.ID), nil, nil, 204)
	call("GET", fmt.Sprintf(article(internal)+"svgs/%d/", svg.ID), nil, nil, 404)
}
