package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/fernet/fernet-go"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestInventoryAttachmentsPostgres(t *testing.T) {
	if os.Getenv("TRMM_INVENTORY_ATTACHMENTS_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_INVENTORY_ATTACHMENTS_TEST_POSTGRES=1 for disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	schema := fmt.Sprintf("inventory_attachments_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(sql))).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	// Role permission columns the accounts.Role model writes.
	for _, f := range []string{"023_mdm", "030_usb_control", "045_mcp_permissions", "048_remote_permissions", "077_ticket_manager_role"} {
		m, err := os.ReadFile("../../migrations/" + f + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Exec(string(m)).Error; err != nil {
			t.Fatal(err)
		}
	}
	photoSource, err := os.ReadFile("../../migrations/116_portal_photo_source.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(string(photoSource)).Error; err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Status test',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Local',1,false,'{}')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{BodyLimit: 11 * 1024 * 1024, DisablePreParseMultipartForm: true, ErrorHandler: func(c fiber.Ctx, err error) error { t.Logf("handler error: %v", err); return s.handleError(c, err) }})

	app.Post("/enroll/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "test-installer", IsSuperuser: true}})
		return c.Next()
	}, s.enrollAgent)
	call := func(method, path, body, token string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Token "+token)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		result, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, want, result)
		}
		return result
	}
	type enrollment struct {
		PK    int64  `json:"pk"`
		Token string `json:"token"`
	}
	ids := []string{"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN", "ZYXWVUTSRQPONMLKJIHGFEDCBAabcdefghijklmn"}
	agents := make([]enrollment, 2)
	for i, id := range ids {
		input := enrollmentInput()
		input["agent_id"], _ = json.Marshal(id)
		body, _ := json.Marshal(input)
		if err := json.Unmarshal(call("POST", "/enroll/", string(body), "", 200), &agents[i]); err != nil {
			t.Fatal(err)
		}
		if agents[i].Token == "" || agents[i].PK == 0 {
			t.Fatal("enrollment credentials missing")
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	var actorID int64
	if err := tx.Table("accounts_user").Select("id").Where("username=?", ids[0]).Scan(&actorID).Error; err != nil {
		t.Fatal(err)
	}
	role := accounts.Role{Name: "Scoped inventory", CanManageSites: true, CanListSites: true}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)", role.ID)
	exec("INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(2,'Hidden',1,false,'{}')")
	app.Use(func(c fiber.Ctx) error {
		user := accounts.User{ID: actorID, Username: "inventory-tester", IsSuperuser: true}
		p := &accounts.Principal{User: user}
		switch c.Get("Authorization") {
		case "Token limited":
			p.User.IsSuperuser = false
			p.Role = &role
		case "Token readonly":
			p.User.IsSuperuser = false
			p.Role = &accounts.Role{CanListSites: true}
		case "Token installer":
			p.User.IsInstallerUser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	path := "/qdt_inventory/assets/"
	app.Post(path, inventoryWritePermission, s.inventoryWriteAsset)
	app.Add([]string{"PATCH", "PUT", "DELETE"}, path+":pk/", inventoryWritePermission, s.inventoryWriteAsset)
	app.Get(path+":pk/", inventoryReadPermission, s.inventoryAssetDetail)
	keyFile := filepath.Join(t.TempDir(), "attachments.key")
	if err := os.WriteFile(keyFile, []byte(attachmentFixtureKey), 0600); err != nil {
		t.Fatal(err)
	}
	s.InventoryAttachmentKeyFile = keyFile
	base := path + ":pk/attachments/"
	app.Get(base, inventoryReadPermission, s.inventoryAttachmentList)
	app.Post(base, inventoryWritePermission, s.inventoryAttachmentUpload)
	app.Get(base+":attachment/", inventoryReadPermission, s.inventoryAttachmentDownload)
	app.Delete(base+":attachment/", inventoryWritePermission, s.inventoryAttachmentDelete)
	var asset map[string]any
	if err := json.Unmarshal(call("POST", path, `{"site":1,"inventory_number":"ATT-1","name":"Attachment device"}`, "limited", 201), &asset); err != nil {
		t.Fatal(err)
	}
	id := int64(asset["id"].(float64))
	list := fmt.Sprintf("%s%d/attachments/", path, id)
	query := ""
	upload := func(name string, data []byte, token string, want int) []byte {
		t.Helper()
		body, kind := attachmentMultipart(t, name, data)
		req := httptest.NewRequest("POST", list+query, bytes.NewReader(body))
		req.Header.Set("Content-Type", kind)
		req.Header.Set("Authorization", "Token "+token)
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("upload got %d want %d: %s", res.StatusCode, want, out)
		}
		if res.Header.Get("Cache-Control") != "no-store" && want != 403 {
			t.Fatal("missing no-store")
		}
		return out
	}
	var result struct {
		ID   int64
		Name string
		Size int
	}
	if err := json.Unmarshal(upload("manual.txt", []byte("Confidential QDT attachment"), "limited", 201), &result); err != nil {
		t.Fatal(err)
	}
	if result.ID == 0 || result.Name != "manual.txt" {
		t.Fatal("invalid metadata")
	}
	var stored inventoryAttachment
	if err := tx.Table("qdt_inventory_assetattachment").Where("id=?", result.ID).Take(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored.Content, []byte("Confidential")) || bytes.Contains(stored.Name, []byte("manual.txt")) {
		t.Fatal("plaintext in stored fields")
	}
	download := fmt.Sprintf("%s%d/", list, result.ID)
	if got := string(call("GET", download, "", "limited", 200)); got != "Confidential QDT attachment" {
		t.Fatal("download mismatch")
	}
	req := httptest.NewRequest("GET", download, nil)
	req.Header.Set("Authorization", "Token limited")
	response, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("X-Content-Type-Options") != "nosniff" || response.Header.Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(response.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatal("unsafe download headers")
	}
	// A legacy Python cryptography Fernet token from 1985 must decrypt without TTL.
	exec(`INSERT INTO qdt_inventory_assetattachment(asset_id,encrypted_name,encrypted_content,size,uploaded_at) VALUES(?,?,?,?,now())`, id, []byte(attachmentFixtureName), []byte(attachmentFixtureContent), len("Legacy Python attachment"))
	var legacyID int64
	tx.Table("qdt_inventory_assetattachment").Select("max(id)").Scan(&legacyID)
	if got := string(call("GET", fmt.Sprintf("%s%d/", list, legacyID), "", "limited", 200)); got != "Legacy Python attachment" {
		t.Fatal("legacy Fernet incompatibility")
	}
	call("GET", list, "", "limited", 200)
	upload("bad.exe", []byte("text"), "limited", 400)
	upload("fake.png", []byte("<html>bad</html>"), "limited", 400)
	// Floor-plan photos must be real images and are marked for the portal;
	// ordinary uploads stay unmarked, i.e. internal.
	query = "?source=plan"
	upload("plan.txt", []byte("text"), "limited", 400)
	upload("plan.png", []byte("\x89PNG\r\n\x1a\nnot an image"), "limited", 400)
	upload("plan.png", testPNG(t, 4, 4), "limited", 201)
	query = ""
	upload("etikett.png", testPNG(t, 4, 4), "limited", 201)
	var sources []string
	tx.Table("qdt_inventory_assetattachment").Where("asset_id=? AND size=?", id, len(testPNG(t, 4, 4))).Order("id").Pluck("COALESCE(source,'')", &sources)
	if len(sources) != 2 || sources[0] != "plan" || sources[1] != "" {
		t.Fatalf("attachment sources: %v", sources)
	}
	exec("DELETE FROM qdt_inventory_assetattachment WHERE asset_id=? AND size=?", id, len(testPNG(t, 4, 4))) // keep the later counts unchanged
	upload("manual.txt", []byte("text"), "readonly", 403)
	exec("UPDATE qdt_inventory_asset SET site_id=2 WHERE id=?", id)
	call("GET", list, "", "limited", 404)
	call("GET", download, "", "limited", 404)
	call("DELETE", download, "", "limited", 404)
	exec("UPDATE qdt_inventory_asset SET site_id=1 WHERE id=?", id)
	s.InventoryAttachmentKeyFile = filepath.Join(t.TempDir(), "missing")
	call("GET", list, "", "limited", 503)
	upload("manual.txt", []byte("text"), "limited", 503)
	call("GET", download, "", "limited", 503)
	s.InventoryAttachmentKeyFile = keyFile
	var wrong fernet.Key
	if err := wrong.Generate(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, []byte(wrong.Encode()), 0600); err != nil {
		t.Fatal(err)
	}
	call("GET", download, "", "limited", 503)
	if err := os.WriteFile(keyFile, []byte(attachmentFixtureKey), 0600); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE qdt_inventory_assetattachment SET encrypted_content=decode('aa','hex') WHERE id=?", result.ID)
	call("GET", download, "", "limited", 503)
	// Missing or damaged cryptographic content can still be explicitly deleted.
	call("DELETE", download, "", "limited", 204)
	call("GET", download, "", "limited", 404)
	// Audit insertion failure rolls back attachment insertion and deletion.
	exec("SET CONSTRAINTS ALL IMMEDIATE")
	exec("ALTER TABLE qdt_inventory_assetevent ADD CONSTRAINT reject_attachment_events CHECK(false) NOT VALID")
	upload("rollback.txt", []byte("rollback test"), "limited", 500)
	call("DELETE", fmt.Sprintf("%s%d/", list, legacyID), "", "limited", 500)
	exec("ALTER TABLE qdt_inventory_assetevent DROP CONSTRAINT reject_attachment_events")
	var count int64
	tx.Table("qdt_inventory_assetattachment").Where("asset_id=?", id).Count(&count)
	if count != 1 {
		t.Fatal("audit failure leaked attachment changes")
	}
	for i := 0; i < 49; i++ {
		exec(`INSERT INTO qdt_inventory_assetattachment(asset_id,encrypted_name,encrypted_content,size,uploaded_at) VALUES(?,?,?,?,now())`, id, []byte(attachmentFixtureName), []byte(attachmentFixtureContent), len("Legacy Python attachment"))
	}
	upload("limit.txt", []byte("limit"), "limited", 400)
}

// Public interoperability fixtures generated with Python cryptography.Fernet.
const attachmentFixtureKey = "cw_0x689RpI-jtRR7oE8h_eQsKImvJapLeSbXpwF4e4="
const attachmentFixtureName = "gAAAAAAdwJ6wBdRBTnbNyBByjnmIhanGwFWii1HK-cy93G_Qe_WSYAZkMdro_EueFe4KQLVRZBMZKGQLf98aBwP1tGVkJdojZQ=="
const attachmentFixtureContent = "gAAAAAAdwJ6wcsXAQI0WmqTdJGE8hsZKHwxVHbyb5mAuw92WrrR4zpRWFyFnMpZgXbELkXSFEK0mryyKEN73zYSh59U6XLrJWC9XbzCSz4r-kSw6SAuLJ4c="

func attachmentMultipart(t *testing.T, name string, data []byte) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func TestAttachmentValidationAndLimits(t *testing.T) {
	body, kind := attachmentMultipart(t, "data.txt", bytes.Repeat([]byte("x"), inventoryAttachmentMax))
	if name, data, err := readAttachmentUpload(kind, body); err != nil || name != "data.txt" || len(data) != inventoryAttachmentMax {
		t.Fatalf("exact 10MiB failed: %v", err)
	}
	body, kind = attachmentMultipart(t, "data.txt", bytes.Repeat([]byte("x"), inventoryAttachmentMax+1))
	if _, _, err := readAttachmentUpload(kind, body); err == nil {
		t.Fatal("oversized upload accepted")
	}
	for _, name := range []string{"bad.exe", "bad\n.txt", "bad\x00.txt"} {
		if _, err := validAttachmentName(name); err == nil {
			t.Fatal("invalid filename accepted")
		}
	}
	if name, err := validAttachmentName(`C:\temp\file.txt`); err != nil || name != "file.txt" {
		t.Fatal("safe basename failed")
	}
	var duplicate bytes.Buffer
	writer := multipart.NewWriter(&duplicate)
	for i := 0; i < 2; i++ {
		part, err := writer.CreateFormFile("file", "same.txt")
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte("text"))
	}
	writer.Close()
	if _, _, err := readAttachmentUpload(writer.FormDataContentType(), duplicate.Bytes()); err == nil {
		t.Fatal("multiple uploaded files accepted")
	}

	key, err := fernet.DecodeKey(attachmentFixtureKey)
	if err != nil {
		t.Fatal(err)
	}
	if name, err := attachmentName([]byte(attachmentFixtureName), key); err != nil || name != "legacy.txt" {
		t.Fatal("Python filename incompatibility")
	}
}
