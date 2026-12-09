package httpapi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		img.Set(x, 0, color.RGBA{R: uint8(x), A: 255})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestProcessAvatar(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 300, 200)), nil); err != nil {
		t.Fatal(err)
	}
	// A polyglot tail after the image data must not survive re-encoding.
	out, err := processAvatar(append(jpg.Bytes(), []byte("<script>POLYGLOT</script>")...))
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "png" || cfg.Width != 256 || cfg.Height != 256 || bytes.Contains(out, []byte("POLYGLOT")) || len(out) > 100_000 {
		t.Fatalf("output %s %+v %d %v", format, cfg, len(out), err)
	}
	if out, err := processAvatar(testPNG(t, 1, 3)); err != nil || len(out) == 0 {
		t.Fatalf("tiny image: %v", err)
	}
	// Decompression bomb: a valid header announcing 50000x50000 pixels.
	bomb := testPNG(t, 1, 1)
	binary.BigEndian.PutUint32(bomb[16:], 50000)
	binary.BigEndian.PutUint32(bomb[20:], 50000)
	binary.BigEndian.PutUint32(bomb[29:], crc32.ChecksumIEEE(bomb[12:29]))
	// Within the old limits, now too large: 4097 px wide, or 4096x4000 (16.4 MP).
	wide, big := testPNG(t, 1, 1), testPNG(t, 1, 1)
	for b, size := range map[*[]byte][2]uint32{&wide: {4097, 10}, &big: {4096, 4000}} {
		binary.BigEndian.PutUint32((*b)[16:], size[0])
		binary.BigEndian.PutUint32((*b)[20:], size[1])
		binary.BigEndian.PutUint32((*b)[29:], crc32.ChecksumIEEE((*b)[12:29]))
	}
	for name, data := range map[string][]byte{"4097 px": wide, "16.4 MP": big} {
		if _, err := processAvatar(data); err == nil || err.Error() != "Bildabmessungen sind zu groß." {
			t.Errorf("%s not refused by the size cap: %v", name, err)
		}
	}
	gif := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	for name, data := range map[string][]byte{"empty": nil, "text": []byte("hello"), "gif": gif, "bomb": bomb, "too wide": testPNG(t, 9000, 1), "4097 px": wide, "16.4 MP": big,
		"truncated": testPNG(t, 64, 64)[:60], "oversized": make([]byte, avatarMaxUpload+1)} {
		if _, err := processAvatar(data); err == nil {
			t.Errorf("%s accepted", name)
		} else if fe, ok := err.(*fiber.Error); !ok || fe.Code != 400 {
			t.Errorf("%s: %v", name, err)
		}
	}
	// With both decode slots taken, further uploads are turned away at once.
	avatarDecodes <- struct{}{}
	avatarDecodes <- struct{}{}
	_, err = processAvatar(testPNG(t, 8, 8))
	<-avatarDecodes
	<-avatarDecodes
	if fe, ok := err.(*fiber.Error); !ok || fe.Code != 503 {
		t.Fatalf("busy decoder: %v", err)
	}
	if !avatarLargeUpload("PUT", "/service_desk/avatars/contacts/12/") || avatarLargeUpload("POST", "/service_desk/avatars/me/") || avatarLargeUpload("PUT", "/service_desk/avatars/contacts/x/") {
		t.Fatal("upload limit routing")
	}
}

func TestAvatarAccessPostgres(t *testing.T) {
	f := newPortalUsersFixture(t)
	app := fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	f.s.registerServicePortal(app)
	user, admin, foreign := f.contacts["user@kunde"], f.contacts["admin@kunde"], f.contacts["admin@fremd"]
	for _, u := range []struct {
		id   int
		name string
	}{{10, "assigned"}, {11, "unrelated"}, {12, "commenter"}} {
		if err := f.tx.Exec(`INSERT INTO accounts_user (id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
			VALUES (?,'',false,?,'','','',true,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false)`, u.id, u.name).Error; err != nil {
			t.Fatal(err)
		}
		data, _ := processAvatar(testPNG(t, 40, 40))
		f.tx.Exec(`INSERT INTO go_avatar(user_id,data,etag) VALUES(?,?,'x')`, u.id, data)
	}
	var ticket int64
	f.tx.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,portal_visible,portal_client_id,requester_id,assignee_id)
		VALUES('tickets',1,'Drucker','kaputt','open','normal','x',true,1,?,10) RETURNING id`, user.ID).Scan(&ticket)
	f.tx.Exec(`INSERT INTO go_service_comment(record_id,body,author,public,source) VALUES(?,'Erledigt','commenter',true,'staff'),(?,'intern','unrelated',false,'staff')`, ticket, ticket)

	get := func(path, session, etag string, want int) *http.Response {
		t.Helper()
		req := httptest.NewRequest("GET", "https://api.example.test/service_desk/portal/"+path, nil)
		req.AddCookie(&http.Cookie{Name: portalCookie, Value: session})
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("GET %s: %d want %d", path, res.StatusCode, want)
		}
		return res
	}
	put := func(session string, body []byte, want int) {
		t.Helper()
		req := httptest.NewRequest("PUT", "https://api.example.test/service_desk/portal/avatar/", bytes.NewReader(body))
		req.Header.Set("X-Portal-Request", "1")
		req.AddCookie(&http.Cookie{Name: portalCookie, Value: session})
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("PUT avatar: %d want %d", res.StatusCode, want)
		}
	}
	us := f.sessions[user.Email]
	put(us, []byte("not an image"), 400)
	put(us, testPNG(t, 500, 300), 204)
	res := get("avatar/", us, "", 200)
	if res.Header.Get("Content-Type") != "image/png" || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || res.Header.Get("ETag") == "" {
		t.Fatalf("headers: %v", res.Header)
	}
	get("avatar/", us, res.Header.Get("ETag"), 304)
	contactPath := fmt.Sprintf("avatars/contacts/%d/", user.ID)
	get(contactPath, f.sessions[admin.Email], "", 200)
	get(contactPath, f.sessions[foreign.Email], "", 404)
	// Technicians: only those assigned to or publicly commenting on visible tickets.
	get("avatars/users/10/", us, "", 200)
	get("avatars/users/12/", us, "", 200)
	get("avatars/users/11/", us, "", 404)
	get("avatars/users/10/", f.sessions[foreign.Email], "", 404)
	f.tx.Exec(`INSERT INTO go_service_portal_client(client_id,ticket_visibility) VALUES(1,'own')`)
	get("avatars/users/10/", f.sessions[f.contacts["lager@kunde"].Email], "", 404)
	get("avatars/users/10/", us, "", 200)
	// Comment projections name the technician so the portal can show the picture.
	detail := f.portal(t, app, "GET", fmt.Sprintf("tickets/%d/", ticket), "", us, 200)
	if !bytes.Contains(detail, []byte(`"author_user_id":12`)) || bytes.Contains(detail, []byte("intern")) {
		t.Fatalf("detail: %s", detail)
	}

	// Customer admins may remove, not upload, pictures of their own users.
	f.portal(t, app, "DELETE", fmt.Sprintf("users/%d/avatar/", user.ID), "", f.sessions[foreign.Email], 404)
	f.portal(t, app, "DELETE", fmt.Sprintf("users/%d/avatar/", user.ID), "", us, 404)
	f.portal(t, app, "DELETE", fmt.Sprintf("users/%d/avatar/", user.ID), "", f.sessions[admin.Email], 204)
	get("avatar/", us, "", 404)

	// Staff: contact avatars follow the site scope.
	staff := fiber.New(fiber.Config{ErrorHandler: f.s.handleError})
	staff.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 10, Username: "assigned"}, Role: &f.role})
		return c.Next()
	})
	staff.Put("/c/:pk/", inventoryWritePermission, f.s.staffContactAvatar)
	staff.Get("/c/:pk/", ticketReadPermission, f.s.staffContactAvatar)
	staff.Delete("/me/", staffAvatarPermission, f.s.staffOwnAvatar)
	staff.Get("/me/", staffAvatarPermission, f.s.staffOwnAvatar)
	portalUsersCall(t, staff, "PUT", fmt.Sprintf("/c/%d/", foreign.ID), string(testPNG(t, 8, 8)), 404)
	portalUsersCall(t, staff, "PUT", fmt.Sprintf("/c/%d/", user.ID), string(testPNG(t, 8, 8)), 204)
	portalUsersCall(t, staff, "GET", fmt.Sprintf("/c/%d/", user.ID), "", 200)
	portalUsersCall(t, staff, "GET", "/me/", "", 200)
	portalUsersCall(t, staff, "DELETE", "/me/", "", 204)
	portalUsersCall(t, staff, "GET", "/me/", "", 404)
	if f.count(t, "logs_auditlog", "message='Staff avatar removed' AND username='assigned'") != 1 {
		t.Fatal("avatar audit")
	}
}
