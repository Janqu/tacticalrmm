package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestValidatePortalScreenshot(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if kind, err := validatePortalScreenshot(data.Bytes()); err != nil || kind != "png" {
		t.Fatalf("valid PNG: %s %v", kind, err)
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if kind, err := validatePortalScreenshot(jpg.Bytes()); err != nil || kind != "jpeg" {
		t.Fatalf("valid JPEG: %s %v", kind, err)
	}
	var wide bytes.Buffer
	if err := png.Encode(&wide, image.NewRGBA(image.Rect(0, 0, 16001, 1))); err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{nil, []byte("not an image"), data.Bytes()[:30], make([]byte, 5*1024*1024+1), wide.Bytes()} {
		if _, err := validatePortalScreenshot(input); err == nil {
			t.Fatal("invalid screenshot accepted")
		}
	}
}

func testWebM(docType string) []byte {
	header := append([]byte{0x42, 0x86, 0x81, 0x01, 0x42, 0x82, byte(0x80 | len(docType))}, docType...)
	data := append([]byte{0x1A, 0x45, 0xDF, 0xA3, byte(0x80 | len(header))}, header...)
	return append(data, 0x18, 0x53, 0x80, 0x67)
}

func TestValidatePortalAttachment(t *testing.T) {
	webm := testWebM("webm")
	oversized := append(append([]byte{}, webm...), make([]byte, 8*1024*1024)...)
	valid := []struct {
		kind, ext, mime string
		data            []byte
	}{
		{"video", "webm", "video/webm", webm},
		{"eventlog", "txt", "text/plain; charset=utf-8", []byte("Fehler 41: Kernel-Power\nÄnderung")},
		{"problems", "txt", "text/plain; charset=utf-8", []byte("x")},
	}
	for _, tc := range valid {
		if ext, mime, err := validatePortalAttachment(tc.kind, tc.data); err != nil || ext != tc.ext || mime != tc.mime {
			t.Fatalf("valid %s: %s %s %v", tc.kind, ext, mime, err)
		}
	}
	invalid := []struct {
		kind string
		data []byte
	}{
		{"video", nil},
		{"video", []byte{0x1A}},
		{"video", testWebM("matroska")},
		{"video", webm[:8]},
		{"video", append([]byte("RIFF"), webm[4:]...)},
		{"video", oversized},
		{"eventlog", nil},
		{"eventlog", []byte{0xff, 0xfe, 'a'}},
		{"eventlog", []byte("a\x00b")},
		{"problems", make([]byte, 2*1024*1024+1)},
		{"problems", []byte{0xc3}},
		{"audio", []byte("x")},
		{"file", []byte("x")},
	}
	for _, tc := range invalid {
		if _, _, err := validatePortalAttachment(tc.kind, tc.data); err == nil {
			t.Fatalf("invalid %s accepted (%d bytes)", tc.kind, len(tc.data))
		}
	}
	if _, _, err := validatePortalAttachment("eventlog", []byte(strings.Repeat("a", 2*1024*1024))); err != nil {
		t.Fatalf("2 MiB event log rejected: %v", err)
	}
	if _, _, err := validatePortalAttachment("screenshot", webm); err == nil {
		t.Fatal("WebM accepted as screenshot")
	}
}

func testPortalScreenshotAccess(t *testing.T, db *gorm.DB, call func(string, string, string, string, bool, int) ([]byte, *http.Response), sessions ...string) {
	t.Helper()
	for _, name := range []string{"067_service_portal_screenshots.sql", "102_service_attachments.sql", "103_service_attachment_s3.sql", "104_service_ticket_plus.sql", "144_service_portal_attachments.sql"} {
		migration, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := db.Exec(string(migration)).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	alice, other := sessions[0], sessions[1]
	created, _ := call("POST", "tickets/", `{"title":"Screenshot access test","body":"Screenshot"}`, alice, true, 201)
	var ticket struct{ ID int64 }
	if err := json.Unmarshal(created, &ticket); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("tickets/%d/screenshots/", ticket.ID)
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"data": pngData.Bytes(), "request_id": "aaaaaaaa-1111-4111-8111-111111111111"})
	if err != nil {
		t.Fatal(err)
	}
	call("POST", path, string(payload), "", true, 401)
	call("POST", path, string(payload), alice, false, 403)
	call("POST", path, string(payload), other, true, 404)
	call("POST", path, `{"data":"YmFk","request_id":"dddddddd-1111-4111-8111-111111111111"}`, alice, true, 400)
	uploaded, _ := call("POST", path, string(payload), alice, true, 201)
	var file struct{ ID int64 }
	if err := json.Unmarshal(uploaded, &file); err != nil || file.ID < 1 {
		t.Fatalf("upload: %s %v", uploaded, err)
	}
	duplicate, _ := call("POST", path, string(payload), alice, true, 201)
	var repeated struct{ ID int64 }
	if err := json.Unmarshal(duplicate, &repeated); err != nil || repeated.ID != file.ID {
		t.Fatal("upload retry created a second screenshot")
	}
	var different bytes.Buffer
	if err := png.Encode(&different, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	changed, _ := json.Marshal(map[string]any{"data": different.Bytes(), "request_id": "aaaaaaaa-1111-4111-8111-111111111111"})
	call("POST", path, string(changed), alice, true, 409)
	download := fmt.Sprintf("%s%d/", path, file.ID)
	data, res := call("GET", download, "", alice, true, 200)
	if !bytes.Equal(data, pngData.Bytes()) || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("invalid download")
	}
	call("GET", download, "", other, true, 404)
	call("GET", path, "", other, true, 404)
	listing, _ := call("GET", path, "", alice, true, 200)
	var list struct{ Results []portalScreenshotFile }
	if err := json.Unmarshal(listing, &list); err != nil || len(list.Results) != 1 || list.Results[0].ID != file.ID {
		t.Fatalf("list: %s %v", listing, err)
	}
	for _, hidden := range []string{`"data"`, `"actor"`, `"request_id"`, `"record_id"`} {
		if strings.Contains(string(listing), hidden) {
			t.Fatalf("screenshot list leaks %s", hidden)
		}
	}
	role := accounts.Role{Name: "Screenshot scoped reader", CanListSites: true}
	if err := db.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,3)", role.ID).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db}
	staff := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	staff.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{Username: "screenshot-reader", IsSuperuser: true}}
		switch c.Get("X-Test-Actor") {
		case "limited":
			p.User.IsSuperuser = false
			p.Role = &role
		case "installer":
			p.User.IsInstallerUser = true
		case "agent":
			agentID := int64(1)
			p.User.AgentID = &agentID
		}
		c.Locals("principal", p)
		return c.Next()
	})
	staff.Get("/staff/:kind/:pk/screenshots/", serviceReadPermission, s.portalScreenshots)
	staff.Get("/staff/:kind/:pk/screenshots/:file/", serviceReadPermission, s.portalScreenshotDownload)
	staffCall := func(path, actor string, want int) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Test-Actor", actor)
		res, err := staff.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("staff screenshot %s (%s): %d, want %d", path, actor, res.StatusCode, want)
		}
	}
	staffPath := "/staff/" + download
	staffCall(staffPath, "reader", 200)
	for _, actor := range []string{"limited", "installer", "agent"} {
		want := 403
		if actor == "limited" {
			want = 404
		}
		staffCall(staffPath, actor, want)
	}
	var otherRecord struct{ ID int64 }
	if err := db.Table("go_service_record").Select("id").Where("kind='tickets' AND site_id=1 AND id<>?", ticket.ID).Order("id").Take(&otherRecord).Error; err != nil {
		t.Fatal(err)
	}
	staffCall(fmt.Sprintf("/staff/tickets/%d/screenshots/%d/", otherRecord.ID, file.ID), "reader", 404)
	if err := db.Exec("UPDATE go_service_record SET portal_visible=false WHERE id=?", ticket.ID).Error; err != nil {
		t.Fatal(err)
	}
	call("GET", download, "", alice, true, 404)
	staffCall(staffPath, "reader", 200)
	if err := db.Exec("UPDATE go_service_record SET portal_visible=true,status='closed' WHERE id=?", ticket.ID).Error; err != nil {
		t.Fatal(err)
	}
	second, _ := json.Marshal(map[string]any{"data": pngData.Bytes(), "request_id": "bbbbbbbb-1111-4111-8111-111111111111"})
	call("POST", path, string(second), alice, true, 201)
	var state struct {
		Status  string
		Version int64
	}
	if err := db.Table("go_service_record").Where("id=?", ticket.ID).Take(&state).Error; err != nil || state.Status != "open" || state.Version != 3 {
		t.Fatalf("upload state: %+v %v", state, err)
	}
	if err := db.Exec("INSERT INTO go_service_portal_screenshot(record_id,actor,name,mime,data) SELECT record_id,actor,name,mime,data FROM go_service_portal_screenshot CROSS JOIN generate_series(1,18) WHERE id=?", file.ID).Error; err != nil {
		t.Fatal(err)
	}
	third, _ := json.Marshal(map[string]any{"data": pngData.Bytes(), "request_id": "cccccccc-1111-4111-8111-111111111111"})
	call("POST", path, string(third), alice, true, 429)
	testPortalHilfeAttachments(t, db, call, path, ticket.ID, alice)
}

// testPortalHilfeAttachments covers videos and text reports sent by the QDT Hilfe app as JSON.
func testPortalHilfeAttachments(t *testing.T, db *gorm.DB, call func(string, string, string, string, bool, int) ([]byte, *http.Response), path string, ticketID int64, alice string) {
	t.Helper()
	upload := func(kind, requestID string, data []byte, want int) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{"data": data, "request_id": requestID, "kind": kind})
		if err != nil {
			t.Fatal(err)
		}
		out, _ := call("POST", path, string(body), alice, true, want)
		return out
	}
	upload("video", "eeeeeeee-1111-4111-8111-111111111111", testWebM("matroska"), 400)
	upload("eventlog", "eeeeeeee-1111-4111-8111-111111111111", []byte("a\x00b"), 400)
	upload("file", "eeeeeeee-1111-4111-8111-111111111111", []byte("a"), 400)
	for _, tc := range []struct {
		kind, requestID, prefix, mime, comment string
		data                                   []byte
	}{
		{"video", "eeeeeeee-1111-4111-8111-111111111111", "Video-", "video/webm", "Video gesendet: ", testWebM("webm")},
		{"eventlog", "ffffffff-1111-4111-8111-111111111111", "Ereignisprotokoll-", "text/plain; charset=utf-8", "Ereignisprotokoll gesendet: ", []byte("Ereignis 41")},
		{"problems", "abababab-1111-4111-8111-111111111111", "Probleme-", "text/plain; charset=utf-8", "Problembericht gesendet: ", []byte("Drucker offline")},
	} {
		var got portalScreenshotFile
		if err := json.Unmarshal(upload(tc.kind, tc.requestID, tc.data, 201), &got); err != nil || got.Kind != tc.kind || !strings.HasPrefix(got.Name, tc.prefix) || got.MIME != tc.mime {
			t.Fatalf("%s upload: %+v %v", tc.kind, got, err)
		}
		var retry portalScreenshotFile
		if err := json.Unmarshal(upload(tc.kind, tc.requestID, tc.data, 201), &retry); err != nil || retry.ID != got.ID {
			t.Fatalf("%s retry created a second file", tc.kind)
		}
		// Without a scanner the verdict is "unscanned": only technicians get such files.
		if err := db.Exec("UPDATE go_service_portal_screenshot SET scan_status='clean' WHERE id=?", got.ID).Error; err != nil {
			t.Fatal(err)
		}
		body, res := call("GET", fmt.Sprintf("%s%d/", path, got.ID), "", alice, true, 200)
		if !bytes.Equal(body, tc.data) || res.Header.Get("Content-Type") != tc.mime {
			t.Fatalf("%s download: %q %s", tc.kind, body, res.Header.Get("Content-Type"))
		}
		var comments int64
		if err := db.Table("go_service_comment").Where("record_id=? AND public AND body=?", ticketID, tc.comment+got.Name).Count(&comments).Error; err != nil || comments != 1 {
			t.Fatalf("%s comment: %d %v", tc.kind, comments, err)
		}
	}
	// Same bytes under the same request_id but a different kind is a different upload.
	upload("eventlog", "abababab-1111-4111-8111-111111111111", []byte("Drucker offline"), 409)
	// The legacy screenshots/ list shows Hilfe-app kinds but never arbitrary files.
	if err := db.Exec("INSERT INTO go_service_portal_screenshot(record_id,actor,kind,name,mime,data,scan_status) VALUES(?, 'x', 'file', 'x.pdf', 'application/pdf', 'x', 'clean')", ticketID).Error; err != nil {
		t.Fatal(err)
	}
	listing, _ := call("GET", path, "", alice, true, 200)
	var list struct{ Results []portalScreenshotFile }
	if err := json.Unmarshal(listing, &list); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, file := range list.Results {
		kinds[file.Kind]++
	}
	if kinds["video"] != 1 || kinds["eventlog"] != 1 || kinds["problems"] != 1 || kinds["file"] != 0 || kinds["screenshot"] < 20 {
		t.Fatalf("legacy list kinds: %v", kinds)
	}
	if err := db.Exec("SAVEPOINT portal_kind_check").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO go_service_portal_screenshot(record_id,actor,kind,name,mime,data) VALUES(?, 'x', 'audio', 'x', 'audio/ogg', 'x')", ticketID).Error; err == nil {
		t.Fatal("unknown kind accepted by the table")
	}
	if err := db.Exec("ROLLBACK TO SAVEPOINT portal_kind_check").Error; err != nil {
		t.Fatal(err)
	}
}
