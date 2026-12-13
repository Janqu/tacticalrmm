package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func backupS3AllowLoopback(t *testing.T) {
	blocked := backupS3BlockedAddr
	backupS3BlockedAddr = func(addr netip.Addr) bool { return !addr.IsLoopback() && blocked(addr) }
	t.Cleanup(func() { backupS3BlockedAddr = blocked })
}

func TestBackupS3ObjectKey(t *testing.T) {
	cfg := BackupS3Config{Prefix: "/tenant/a/"}
	if got := cfg.objectKey("repos", "r", "blobs", "b"); got != "tenant/a/repos/r/blobs/b" {
		t.Fatal(got)
	}
}

func TestBackupRepoFromS3Key(t *testing.T) {
	if got := backupRepoFromS3Key("repos/8b5f/blobs/abc"); got != "8b5f" {
		t.Fatalf("got %q", got)
	}
	if got := backupRepoFromS3Key("other/8b5f"); got != "" {
		t.Fatalf("unexpected repo %q", got)
	}
}

func TestBackupS3AuthorizationShape(t *testing.T) {
	cfg := BackupS3Config{Endpoint: "https://s3.example.test", Region: "eu", Bucket: "bucket", AccessKey: "AK", SecretKey: "SK"}
	u, _ := url.Parse("https://s3.example.test/bucket/key")
	req := &http.Request{Method: http.MethodPut, URL: u, Header: http.Header{}}
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	auth := cfg.authorization(req, now, sha256Hex([]byte("body")))
	for _, part := range []string{"AWS4-HMAC-SHA256 Credential=AK/20260928/eu/s3/aws4_request", "SignedHeaders=host;x-amz-content-sha256;x-amz-date", "Signature="} {
		if !strings.Contains(auth, part) {
			t.Fatal(auth)
		}
	}
}

func TestBackupS3DeleteAuthorizationShape(t *testing.T) {
	cfg := BackupS3Config{Endpoint: "https://s3.example.test", Region: "eu", Bucket: "bucket", AccessKey: "AK", SecretKey: "SK"}
	u, _ := url.Parse("https://s3.example.test/bucket/health/test.txt")
	req := &http.Request{Method: http.MethodDelete, URL: u, Header: http.Header{}}
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	auth := cfg.authorization(req, now, sha256Hex(nil))
	if !strings.Contains(auth, "AWS4-HMAC-SHA256 Credential=AK/20260928/eu/s3/aws4_request") {
		t.Fatal(auth)
	}
}

func TestBackupS3SettingsValidation(t *testing.T) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"endpoint":"s3.local","secret_key":""}`), &input); err != nil {
		t.Fatal(err)
	}
	values, problems := backupS3SettingsValues(input, "existing-secret")
	if len(problems["endpoint"]) == 0 {
		t.Fatalf("bad endpoint accepted: %#v", problems)
	}
	if values["secret_key"] != "existing-secret" {
		t.Fatalf("empty secret did not keep existing secret: %#v", values)
	}

	input["endpoint"] = json.RawMessage(`"https://s3.local"`)
	_, problems = backupS3SettingsValues(input, "")
	if len(problems) > 0 {
		t.Fatalf("valid settings rejected: %#v", problems)
	}
}

func TestBackupS3FailedUploadRemovesLocalBlobPostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := strings.ReplaceAll("backup_s3_test_"+uuid.NewString(), "-", "_")
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint); INSERT INTO agents_agent VALUES(1,'agent-1','Agent',1)`)
	for _, name := range []string{"012_backup.sql", "014_backup_storage_targets.sql", "018_backup_archive_destinations.sql"} {
		sql, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
	}
	backupS3AllowLoopback(t)
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer s3.Close()
	repo := uuid.New()
	exec(`INSERT INTO qdt_backup_storage(id,name,enabled,endpoint,region,bucket,access_key,secret_key) VALUES(1,'Broken',true,?,'eu','bucket','AK','SK')`, s3.URL)
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,site_id,source_agent,source_hostname,repo_id,storage_id) VALUES(1,1,1,'agent-1','Agent',?,1)`, repo)

	agentID := int64(1)
	s := &Server{DB: tx}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	})
	app.Put("/blobs/:repo/:blob/", s.backupAgentBlob)
	app.Head("/blobs/:repo/:blob/", s.backupAgentBlobExists)
	app.Get("/blobs/:repo/:blob/", s.backupAgentBlobDownload)
	app.Put("/runs/:pk/manifest/", s.backupAgentManifest)
	app.Get("/runs/:pk/manifest/", s.backupAgentManifestDownload)
	blob := strings.Repeat("a", 64)
	res, err := app.Test(httptest.NewRequest(http.MethodPut, "/blobs/"+repo.String()+"/"+blob+"/", strings.NewReader("encrypted")))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d want 502: %s", res.StatusCode, data)
	}
	var count int64
	if err := tx.Table("qdt_backup_blob").Where("repo_id=? AND blob_id=?", repo, blob).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("local blob survived failed S3 upload")
	}
	badBlob := strings.Repeat("b", 64)
	exec(`INSERT INTO qdt_backup_blob(repo_id,blob_id,size,content) VALUES(?,?,4,'bad')`, repo, badBlob)
	res, err = app.Test(httptest.NewRequest(http.MethodHead, "/blobs/"+repo.String()+"/"+badBlob+"/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("corrupt blob HEAD status %d want 404", res.StatusCode)
	}
	res, err = app.Test(httptest.NewRequest(http.MethodGet, "/blobs/"+repo.String()+"/"+badBlob+"/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("corrupt blob GET status %d want 404", res.StatusCode)
	}
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id) VALUES(1,1,1)`)
	exec(`INSERT INTO qdt_backup_manifest(run_id,repo_id,size,content) VALUES(1,?,3,'old')`, repo)
	res, err = app.Test(httptest.NewRequest(http.MethodPut, "/runs/1/manifest/", strings.NewReader("new")))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ = io.ReadAll(res.Body)
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("manifest status %d want 409: %s", res.StatusCode, data)
	}
	var content []byte
	if err := tx.Table("qdt_backup_manifest").Select("content").Where("run_id=1").Scan(&content).Error; err != nil {
		t.Fatal(err)
	}
	if string(content) != "old" {
		t.Fatalf("manifest changed after failed S3 upload: %q", content)
	}
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id) VALUES(2,1,1)`)
	exec(`INSERT INTO qdt_backup_manifest(run_id,repo_id,size,content) VALUES(2,?,4,'bad')`, repo)
	res, err = app.Test(httptest.NewRequest(http.MethodGet, "/runs/2/manifest/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("corrupt manifest GET status %d want 404", res.StatusCode)
	}
}
