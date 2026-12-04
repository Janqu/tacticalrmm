package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/avscan"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestPortalAttachmentName(t *testing.T) {
	for raw, want := range map[string]string{"Rechnung.pdf": "Rechnung.pdf", `C:\Users\x\Bild 1.png`: "Bild 1.png", "../../etc/passwd": "passwd", "log\x00.txt": "log.txt", "archiv.zip": "archiv.zip", "notes.txt. ": "notes.txt"} {
		if got, err := portalAttachmentName(raw); err != nil || got != want {
			t.Fatalf("%q: %q %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "setup.exe", "Rechnung.pdf.exe", "skript.PS1", "start.bat", "link.lnk", "x.js", "a.exe.txt", "disk.iso", strings.Repeat("a", 121)} {
		if _, err := portalAttachmentName(raw); err == nil {
			t.Fatalf("%q accepted", raw)
		}
	}
	if attachmentMIME("seite.html") != "application/octet-stream" || attachmentMIME("bild.svg") != "application/octet-stream" || attachmentMIME("a.pdf") != "application/pdf" {
		t.Fatal("active content types must be served as octet-stream")
	}
	for method, want := range map[string]bool{"POST /service_desk/portal/tickets/12/attachments/": true, "GET /service_desk/portal/tickets/12/attachments/": false, "POST /service_desk/portal/tickets/x/attachments/": false, "POST /service_desk/portal/tickets/12/screenshots/": false} {
		parts := strings.SplitN(method, " ", 2)
		if portalAttachmentUpload(parts[0], parts[1]) != want {
			t.Fatalf("%s: want %v", method, want)
		}
	}
}

// testPortalAttachmentAccess covers raw uploads, limits, the scan gate and permissions.
func testPortalAttachmentAccess(t *testing.T, db *gorm.DB, s *Server, call func(string, string, string, string, bool, int) ([]byte, *http.Response), alice, other string) {
	t.Helper()
	// A fresh app gets its own write rate limiter; the earlier portal checks used most of it.
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	upload := func(path, cookie, kind, name, key string, body []byte, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", "https://api.example.test/service_desk/portal/"+path+"?kind="+kind+"&name="+url.QueryEscape(name), strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Portal-Request", "1")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: portalCookie, Value: cookie})
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("upload %s: %d want %d: %s", name, res.StatusCode, want, data)
		}
		out := map[string]any{}
		_ = json.Unmarshal(data, &out)
		return out
	}
	var ticket struct{ ID int64 }
	if err := db.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,body_text,category,author,status,priority,portal_visible,portal_client_id,article_software_name)
		SELECT 'tickets',site_id,'Attachment test','Files','Files','','alice','open','normal',true,client_id,'' FROM go_service_contact WHERE email='alice@example.test' RETURNING id`).Scan(&ticket).Error; err != nil || ticket.ID == 0 {
		t.Fatal(err)
	}
	path := fmt.Sprintf("tickets/%d/attachments/", ticket.ID)
	key := func(n int) string { return fmt.Sprintf("bbbbbbbb-2222-4222-8222-%012d", n) }

	// Without a scanner every file is stored as unscanned.
	s.Scanner = nil
	upload(path, "", "file", "notes.txt", key(1), []byte("hello"), 401)
	upload(path, other, "file", "notes.txt", key(1), []byte("hello"), 404)
	upload(path, alice, "file", "notes.txt", "", []byte("hello"), 400)
	upload(path, alice, "file", "setup.exe", key(1), []byte("MZ"), 400)
	upload(path, alice, "file", "Rechnung.pdf.exe", key(1), []byte("MZ"), 400)
	upload(path, alice, "other", "notes.txt", key(1), []byte("hello"), 400)
	upload(path, alice, "file", "empty.txt", key(1), nil, 413)
	upload(path, alice, "diagnosis", "geraetediagnose.json", key(1), []byte("not json"), 400)
	upload(path, alice, "diagnosis", "geraetediagnose.txt", key(1), []byte(`{"a":1}`), 400)
	notes := upload(path, alice, "file", "notes.txt", key(1), []byte("hello"), 201)
	if notes["scan_status"] != avscan.Unscanned || notes["kind"] != "file" || notes["size"] != float64(5) {
		t.Fatalf("unscanned upload: %v", notes)
	}
	if again := upload(path, alice, "file", "notes.txt", key(1), []byte("hello"), 201); again["id"] != notes["id"] {
		t.Fatal("retry stored a second file")
	}
	upload(path, alice, "file", "notes.txt", key(1), []byte("other content"), 409)
	diagnosis := upload(path, alice, "diagnosis", "geraetediagnose-PC1-20261204.json", key(2), []byte(`{"device":"PC1"}`), 201)
	if diagnosis["mime"] != "application/json" || diagnosis["kind"] != "diagnosis" {
		t.Fatalf("diagnosis: %v", diagnosis)
	}
	notesPath := fmt.Sprintf("%s%v/", path, notes["id"])
	call("GET", notesPath, "", alice, true, 409)
	call("GET", notesPath, "", other, true, 404)
	listing, _ := call("GET", path, "", alice, true, 200)
	for _, hidden := range []string{`"data"`, `"actor"`, `"request_id"`, `"record_id"`, "alice@"} {
		if strings.Contains(string(listing), hidden) {
			t.Fatalf("attachment list leaks %s: %s", hidden, listing)
		}
	}
	if !strings.Contains(string(listing), "notes.txt") || !strings.Contains(string(listing), `"scanner":false`) {
		t.Fatalf("listing: %s", listing)
	}
	if shots, _ := call("GET", fmt.Sprintf("tickets/%d/screenshots/", ticket.ID), "", alice, true, 200); strings.Contains(string(shots), "notes.txt") {
		t.Fatal("old screenshot clients must not receive files")
	}
	call("GET", fmt.Sprintf("tickets/%d/screenshots/%v/", ticket.ID, notes["id"]), "", alice, true, 404)

	// Technicians need an explicit confirmation for unscanned files; it is audited.
	staff := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	staff.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "attachment-staff", IsSuperuser: true}})
		return c.Next()
	})
	staff.Get("/staff/:kind/:pk/attachments/", serviceReadPermission, s.portalScreenshots)
	staff.Get("/staff/:kind/:pk/attachments/:file/", serviceReadPermission, s.portalScreenshotDownload)
	staffGet := func(path string, want int) string {
		t.Helper()
		res, err := staff.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("staff %s: %d want %d: %s", path, res.StatusCode, want, data)
		}
		return string(data)
	}
	staffFile := fmt.Sprintf("/staff/tickets/%d/attachments/%v/", ticket.ID, notes["id"])
	staffGet(staffFile, 409)
	if staffGet(staffFile+"?unscanned=1", 200) != "hello" {
		t.Fatal("confirmed download differs")
	}
	var audits int64
	db.Table("logs_auditlog").Where("username='attachment-staff' AND message LIKE 'Unscanned ticket attachment%'").Count(&audits)
	if audits != 1 {
		t.Fatal("unscanned download not audited")
	}

	// With clamd: EICAR is blocked for everyone, clean files are served.
	s.Scanner = fakeClamd(t)
	infected := upload(path, alice, "file", "eicar.txt", key(3), append([]byte("prefix "), testEICAR()...), 201)
	if infected["scan_status"] != avscan.Infected || infected["scan_signature"] != "Eicar-Test-Signature" {
		t.Fatalf("eicar: %v", infected)
	}
	infectedPath := fmt.Sprintf("%s%v/", path, infected["id"])
	if data, _ := call("GET", infectedPath, "", alice, true, 403); !strings.Contains(string(data), "Virus gefunden: Eicar-Test-Signature") {
		t.Fatalf("infected download: %s", data)
	}
	staffGet(fmt.Sprintf("/staff/tickets/%d/attachments/%v/?unscanned=1", ticket.ID, infected["id"]), 403)
	detail, _ := call("GET", fmt.Sprintf("tickets/%d/", ticket.ID), "", alice, true, 200)
	if !strings.Contains(string(detail), "Virus gefunden: Eicar-Test-Signature in Anhang eicar.txt") || strings.Contains(string(detail), "Datei angehängt: eicar.txt") {
		t.Fatalf("ticket must show the virus: %s", detail)
	}
	db.Table("logs_auditlog").Where("action='virus_found' AND username='virenscanner'").Count(&audits)
	if audits != 1 {
		t.Fatal("infected upload not audited")
	}
	clean := upload(path, alice, "file", "bericht.pdf", key(4), []byte("%PDF-1.4 clean"), 201)
	data, res := call("GET", fmt.Sprintf("%s%v/", path, clean["id"]), "", alice, true, 200)
	if string(data) != "%PDF-1.4 clean" || res.Header.Get("X-QDT-Scan") != avscan.Clean || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("clean download: %q %v", data, res.Header)
	}

	// The worker scans rows written by an older binary and retries scanner failures.
	var queued int64
	db.Raw("INSERT INTO go_service_portal_screenshot(record_id,actor,name,mime,data) VALUES(?,'old','alt.png','image/png',?) RETURNING id", ticket.ID, testEICAR()).Scan(&queued)
	if err := s.scanPortalAttachment(context.Background(), queued); err != nil {
		t.Fatal(err)
	}
	var row portalScreenshotFile
	db.Table(portalScreenshotTable).Where("id=?", queued).Take(&row)
	if row.ScanStatus != avscan.Infected || row.Kind != "screenshot" {
		t.Fatalf("worker verdict: %+v", row)
	}
	db.Exec("UPDATE go_service_portal_screenshot SET scan_status='unscanned' WHERE id=?", notes["id"])
	s.Scanner = &avscan.Scanner{Network: "tcp", Address: "127.0.0.1:1", MaxBytes: 1 << 20, Timeout: 200 * 1e6}
	if err := s.scanPortalAttachment(context.Background(), int64(notes["id"].(float64))); err != nil {
		t.Fatal(err)
	}
	var retried portalScreenshotFile
	db.Table(portalScreenshotTable).Where("id=?", notes["id"]).Take(&retried)
	if retried.ScanStatus != avscan.Unscanned || retried.ScanAttempts != 1 {
		t.Fatalf("retry bookkeeping: %+v", retried.ScanStatus)
	}

	// Per-ticket quota counts files and diagnoses, not screenshots.
	db.Exec("INSERT INTO go_service_portal_screenshot(record_id,actor,name,mime,data,kind,scan_status) SELECT ?,'x','f.txt','text/plain','x','file','clean' FROM generate_series(1,?)", ticket.ID, attachmentTicketFiles)
	s.Scanner = nil
	upload(path, alice, "file", "one-more.txt", key(5), []byte("x"), 429)

	// S3: the same flow stores encrypted objects; PostgreSQL keeps only the wrapped key.
	fake, store := newFakeS3(t, false)
	s.Attachments, s.Scanner = store, fakeClamd(t)
	defer func() { s.Attachments = nil }()
	var s3Ticket struct{ ID int64 }
	db.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,body_text,category,author,status,priority,portal_visible,portal_client_id,article_software_name)
		SELECT 'tickets',site_id,'S3 test','Files','Files','','alice','closed','normal',true,client_id,'' FROM go_service_contact WHERE email='alice@example.test' RETURNING id`).Scan(&s3Ticket)
	s3Path := fmt.Sprintf("tickets/%d/attachments/", s3Ticket.ID)
	secret := []byte("%PDF-1.4 vertraulicher Inhalt")
	var s3Row portalScreenshotFile
	stored := upload(s3Path, alice, "file", "vertrag.pdf", key(10), secret, 201)
	db.Table(portalScreenshotTable).Where("id=?", stored["id"]).Take(&s3Row)
	if s3Row.Storage != "s3" || s3Row.Data != nil || s3Row.ObjectKey == nil || s3Row.KeyID == nil || len(s3Row.EncKey) == 0 || s3Row.Size != int64(len(secret)) {
		t.Fatalf("s3 row: %+v", row)
	}
	if strings.Contains(*s3Row.ObjectKey, "vertrag") || bytes.Contains(fake.get(*s3Row.ObjectKey), []byte("vertraulich")) || fake.count() != 1 {
		t.Fatal("object key or body leaks plaintext")
	}
	if got, _ := call("GET", fmt.Sprintf("%s%v/", s3Path, stored["id"]), "", alice, true, 200); !bytes.Equal(got, secret) {
		t.Fatalf("s3 download: %q", got)
	}
	if listing, _ := call("GET", s3Path, "", alice, true, 200); !strings.Contains(string(listing), fmt.Sprintf(`"size":%d`, len(secret))) {
		t.Fatalf("s3 listing size: %s", listing)
	}
	if again := upload(s3Path, alice, "file", "vertrag.pdf", key(10), secret, 201); again["id"] != stored["id"] || fake.count() != 1 {
		t.Fatal("s3 retry stored a second object")
	}
	upload(s3Path, alice, "file", "vertrag.pdf", key(10), []byte("anderer Inhalt"), 409)
	var reopened serviceRecord
	db.Table("go_service_record").Where("id=?", s3Ticket.ID).Take(&reopened)
	if reopened.Status != "open" {
		t.Fatal("s3 upload did not reopen the ticket")
	}
	// Infected files are never uploaded.
	if bad := upload(s3Path, alice, "file", "eicar.txt", key(11), testEICAR(), 201); bad["scan_status"] != avscan.Infected || fake.count() != 1 {
		t.Fatalf("infected file reached S3: %v", bad)
	}
	// A swapped wrapped key (row binding) is refused, not served.
	db.Exec("UPDATE go_service_portal_screenshot SET enc_key=(SELECT enc_key FROM go_service_portal_screenshot WHERE id=?) WHERE id=?", stored["id"], stored["id"])
	second := upload(s3Path, alice, "file", "zweite.txt", key(12), []byte("zweite Datei"), 201)
	db.Exec("UPDATE go_service_portal_screenshot SET enc_key=(SELECT enc_key FROM go_service_portal_screenshot WHERE id=?) WHERE id=?", stored["id"], second["id"])
	call("GET", fmt.Sprintf("%s%v/", s3Path, second["id"]), "", alice, true, 502)
	// The background scanner decrypts S3 rows for rescans.
	db.Exec("UPDATE go_service_portal_screenshot SET scan_status='unscanned' WHERE id=?", stored["id"])
	if err := s.scanPortalAttachment(context.Background(), int64(stored["id"].(float64))); err != nil {
		t.Fatal(err)
	}
	db.Table(portalScreenshotTable).Where("id=?", stored["id"]).Take(&s3Row)
	if s3Row.ScanStatus != avscan.Clean {
		t.Fatalf("rescan of s3 row: %s", s3Row.ScanStatus)
	}
	// S3 failure: no row, no object, 503.
	store.Endpoint = "http://127.0.0.1:1"
	upload(s3Path, alice, "file", "offline.txt", key(13), []byte("x"), 503)
	store.Endpoint = fake.endpoint
	var reserved int64
	db.Table(portalScreenshotTable).Where("storage='uploading'").Count(&reserved)
	if reserved != 0 {
		t.Fatal("failed upload left a reservation")
	}
	// Janitor: stale reservations and objects without a row (deleted attachment or ticket) go.
	db.Exec("DELETE FROM go_service_portal_screenshot WHERE id=?", second["id"])
	stale, _ := store.newObjectKey()
	db.Exec(`INSERT INTO go_service_portal_screenshot(record_id,actor,name,mime,kind,scan_status,storage,object_key,size,created_at) VALUES(?,'x','s.txt','text/plain','file','clean','uploading',?,1,now()-interval '2 hours')`, s3Ticket.ID, stale)
	store.Put(context.Background(), stale, 0, []byte("x"))
	foreign := "qdt/test/attachments/not-ours.txt"
	fake.mu.Lock()
	fake.objects[foreign], fake.modified[foreign] = []byte("x"), time.Now()
	fake.mu.Unlock()
	if err := s.sweepAttachmentObjects(context.Background()); err != nil || fake.count() != 3 { // the stale reservation goes at once
		t.Fatalf("young orphans must survive the grace period: %v %d", err, fake.count())
	}
	fake.age(2 * time.Hour)
	if err := s.sweepAttachmentObjects(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.count() != 2 || fake.get(*s3Row.ObjectKey) == nil || fake.get(foreign) == nil {
		t.Fatalf("janitor removed the wrong objects: %d", fake.count())
	}
	db.Table(portalScreenshotTable).Where("storage='uploading'").Count(&reserved)
	if reserved != 0 {
		t.Fatal("stale reservation not removed")
	}
	// Move: existing PostgreSQL rows go to S3, infected ones stay, rerun is a no-op.
	var inDB int64
	db.Table(portalScreenshotTable).Where("storage='db' AND scan_status<>'infected'").Count(&inDB)
	var log strings.Builder
	if err := s.MoveAttachmentsToS3(context.Background(), true, 0, &log); err != nil || fake.count() != 2 {
		t.Fatalf("dry run changed something: %v", err)
	}
	if err := s.MoveAttachmentsToS3(context.Background(), false, 0, &log); err != nil {
		t.Fatal(err)
	}
	var left, infectedLeft int64
	db.Table(portalScreenshotTable).Where("storage='db' AND scan_status<>'infected'").Count(&left)
	db.Table(portalScreenshotTable).Where("storage='db' AND scan_status='infected'").Count(&infectedLeft)
	if inDB == 0 || left != 0 || infectedLeft == 0 || int64(fake.count()) != 2+inDB {
		t.Fatalf("move: %d before, %d left, %d objects: %s", inDB, left, fake.count(), log.String())
	}
	if body := staffGet(staffFile+"?unscanned=1", 200); body != "hello" {
		t.Fatalf("moved attachment differs: %q", body)
	}
	if err := s.MoveAttachmentsToS3(context.Background(), false, 0, &log); err != nil || int64(fake.count()) != 2+inDB {
		t.Fatal("second move run must be a no-op")
	}
}
