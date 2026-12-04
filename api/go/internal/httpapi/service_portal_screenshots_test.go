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

func testPortalScreenshotAccess(t *testing.T, db *gorm.DB, call func(string, string, string, string, bool, int) ([]byte, *http.Response), sessions ...string) {
	t.Helper()
	for _, name := range []string{"067_service_portal_screenshots.sql", "102_service_attachments.sql", "103_service_attachment_s3.sql", "104_service_ticket_plus.sql"} {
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
}
