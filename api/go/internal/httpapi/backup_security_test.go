package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBackupNetworkRestorePathRejected(t *testing.T) {
	for _, path := range []string{`\\nas\share`, `//nas/share`, `\\?\UNC\nas\share`, `//?/UNC/nas/share`, `\??\UNC\nas\share`, `/\nas\share`, `\/nas/share`} {
		if !backupNetworkPath(path) {
			t.Fatalf("share accepted: %q", path)
		}
	}
	for _, path := range []string{"", `D:\Restore`, "/srv/restore", `C:/Restore`} {
		if backupNetworkPath(path) {
			t.Fatalf("local path rejected: %q", path)
		}
	}
	app := fiber.New()
	app.Post("/recovery/", (&Server{}).backupControlRecovery)
	req := httptest.NewRequest("POST", "/recovery/", strings.NewReader(`{"kind":"restore","agent_id":"a","source_location":"online","restore_path":"\\\\attacker\\share"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 400 || !strings.Contains(string(body), "Netzwerkfreigaben") {
		t.Fatalf("share restore target: %d %s", res.StatusCode, body)
	}
}

func TestBackupInspectContentNeedsScriptRights(t *testing.T) {
	for _, tt := range []struct {
		role *accounts.Role
		op   string
		want int
	}{
		{&accounts.Role{CanRestoreBackups: true}, "content", 403},
		// Past the permission check the missing database answers; only the 403 matters here.
		{&accounts.Role{CanRestoreBackups: true}, "list", -1},
		{&accounts.Role{CanRestoreBackups: true, CanRunScripts: true}, "content", -1},
	} {
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{Role: tt.role})
			return c.Next()
		})
		app.Post("/inspect/:pk/", func(c fiber.Ctx) (err error) {
			defer func() {
				if recover() != nil {
					err = fiber.NewError(599, "past permission check")
				}
			}()
			return (&Server{}).backupInspect(c)
		})
		req := httptest.NewRequest("POST", "/inspect/1/", strings.NewReader(`{"operation":"`+tt.op+`","path":"C:\\Windows\\System32\\config\\SAM"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if (tt.want == 403) != (res.StatusCode == 403) {
			t.Fatalf("%s with %+v: status %d", tt.op, tt.role, res.StatusCode)
		}
	}
}

func TestBackupS3EndpointGuard(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "169.254.169.254", "fd00:ec2::254", "0.0.0.0", "::ffff:127.0.0.1", "fe80::1%eth0"} {
		if backupS3DialControl("tcp", netJoin(host), nil) == nil {
			t.Fatalf("%s allowed", host)
		}
	}
	for _, host := range []string{"192.168.1.20", "10.0.0.5", "172.16.3.4", "203.0.113.9", "fd12:3456::1"} {
		if err := backupS3DialControl("tcp", netJoin(host), nil); err != nil {
			t.Fatalf("%s blocked: %v", host, err)
		}
	}
	// A storage test against this host fails without telling the browser why.
	hits := 0
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer local.Close()
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/test/", s.backupStorageTest)
	req := httptest.NewRequest("POST", "/test/", strings.NewReader(`{"name":"x","endpoint":"`+local.URL+`","region":"eu","bucket":"b","access_key":"a","secret_key":"s"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 502 || hits != 0 || strings.Contains(string(body), "127.0.0.1") {
		t.Fatalf("loopback storage test: %d hits=%d %s", res.StatusCode, hits, body)
	}
	// The operator's environment config may still use a local MinIO.
	trusted := BackupS3Config{Endpoint: local.URL, Region: "eu", Bucket: "b", AccessKey: "a", SecretKey: "s", trusted: true}
	if err := trusted.put(t.Context(), "k", []byte("x")); err != nil || hits != 1 {
		t.Fatalf("trusted endpoint: %v hits=%d", err, hits)
	}
}

func netJoin(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:443"
	}
	return host + ":443"
}

// backupFakeS3 honours If-None-Match: * like AWS and MinIO, or answers 501 like storage without it.
type backupFakeS3 struct {
	mu          sync.Mutex
	objects     map[string]string
	conditional bool
	puts        int
}

func (f *backupFakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.URL.Path
	switch r.Method {
	case http.MethodPut:
		if r.Header.Get("If-None-Match") == "*" {
			if !f.conditional {
				w.WriteHeader(http.StatusNotImplemented)
				return
			}
			if _, ok := f.objects[key]; ok {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
		}
		body, _ := io.ReadAll(r.Body)
		f.objects[key] = string(body)
		f.puts++
	case http.MethodGet, http.MethodHead:
		body, ok := f.objects[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func TestBackupS3PutNewKeepsExistingObject(t *testing.T) {
	backupS3AllowLoopback(t)
	for _, conditional := range []bool{true, false} {
		fake := &backupFakeS3{objects: map[string]string{}, conditional: conditional}
		server := httptest.NewServer(fake)
		cfg := BackupS3Config{Endpoint: server.URL, Region: "eu", Bucket: "b", AccessKey: "a", SecretKey: "s"}
		created, err := cfg.putNew(t.Context(), "repos/r/blobs/x", []byte("first"))
		if err != nil || !created {
			t.Fatalf("conditional=%v first put: %v %v", conditional, created, err)
		}
		created, err = cfg.putNew(t.Context(), "repos/r/blobs/x", []byte("second"))
		if err != nil || created || fake.objects["/b/repos/r/blobs/x"] != "first" {
			t.Fatalf("conditional=%v overwrite: %v %v %q", conditional, created, err, fake.objects)
		}
		server.Close()
	}
}

func TestBackupAgentCannotRewriteFinishedBackupPostgres(t *testing.T) {
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for disposable local PostgreSQL")
	}
	backupS3AllowLoopback(t)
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
	schema := strings.ReplaceAll("backup_sec_test_"+uuid.NewString(), "-", "_")
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE clients_site(id bigint PRIMARY KEY,client_id bigint); INSERT INTO clients_site VALUES(1,1),(2,1),(3,2)`)
	exec(`CREATE TABLE accounts_user(id bigint PRIMARY KEY)`)
	exec(`CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint); INSERT INTO agents_agent VALUES(1,'agent-1','Agent',1),(2,'agent-2','Other',2)`)
	for _, name := range []string{"012_backup.sql", "013_backup_chunk_limit.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql", "016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql", "019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql"} {
		sql, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(sql))
	}
	fake := &backupFakeS3{objects: map[string]string{}, conditional: true}
	s3 := httptest.NewServer(fake)
	defer s3.Close()
	repo := uuid.New()
	exec(`INSERT INTO qdt_backup_storage(id,name,enabled,endpoint,region,bucket,access_key,secret_key) VALUES(1,'Fake',true,?,'eu','bucket','AK','SK')`, s3.URL)
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,site_id,source_agent,source_hostname,repo_id,storage_id) VALUES(1,1,1,'agent-1','Agent',?,1)`, repo)

	agentID := int64(1)
	s := &Server{DB: tx, Logger: slog.New(slog.DiscardHandler)}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &agentID})
		return c.Next()
	})
	app.Put("/blobs/:repo/:blob/", s.backupAgentBlob)
	app.Put("/runs/:pk/manifest/", s.backupAgentManifest)
	app.Post("/status/", s.backupAgentUpdate)
	call := func(method, path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
		}
	}
	stored := func(table, where string, args ...any) string {
		t.Helper()
		var row struct{ Content []byte }
		if err := tx.Table(table).Select("content").Where(where, args...).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return string(row.Content)
	}
	blobKey := func(blob string) string { return "/bucket/repos/" + repo.String() + "/blobs/" + blob }

	blob := strings.Repeat("a", 64)
	call("PUT", "/blobs/"+repo.String()+"/"+blob+"/", "first", 201)
	call("PUT", "/blobs/"+repo.String()+"/"+blob+"/", "evil", 201)
	if got := stored("qdt_backup_blob", "blob_id=?", blob); got != "first" || fake.objects[blobKey(blob)] != "first" {
		t.Fatalf("blob overwritten: db %q s3 %q", got, fake.objects[blobKey(blob)])
	}
	// Only S3 holds this one: the database indexes the S3 copy, not the upload.
	s3Only := strings.Repeat("b", 64)
	fake.objects[blobKey(s3Only)] = "original"
	call("PUT", "/blobs/"+repo.String()+"/"+s3Only+"/", "evil", 201)
	if got := stored("qdt_backup_blob", "blob_id=?", s3Only); got != "original" || fake.objects[blobKey(s3Only)] != "original" {
		t.Fatalf("S3-only blob overwritten: db %q s3 %q", got, fake.objects[blobKey(s3Only)])
	}

	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id,status) VALUES(1,1,1,'running'),(2,1,1,'success'),(3,1,1,'queued')`)
	call("POST", "/status/", `{"id":1,"status":"running","files":3}`, 200)
	call("PUT", "/runs/1/manifest/", "m1", 201)
	call("PUT", "/runs/1/manifest/", "m1", 201) // a retry after a lost response
	call("PUT", "/runs/1/manifest/", "m2", 409)
	call("POST", "/status/", `{"id":1,"status":"success","files":5}`, 200)
	call("POST", "/status/", `{"id":1,"status":"failed","error":"rewritten"}`, 409)
	call("POST", "/status/", `{"id":1,"files":0}`, 409)
	call("POST", "/status/", `{"id":1,"status":"success","files":0}`, 200) // a retried final report is a no-op
	if got := stored("qdt_backup_manifest", "run_id=1"); got != "m1" || fake.objects["/bucket/repos/"+repo.String()+"/runs/1/manifest"] != "m1" {
		t.Fatalf("manifest rewritten: %q", got)
	}
	var run struct {
		Status string
		Files  int
		Error  string
	}
	if err := tx.Table("qdt_backup_run").Select("status,files,error").Where("id=1").Take(&run).Error; err != nil {
		t.Fatal(err)
	}
	if run.Status != "success" || run.Files != 5 || run.Error != "" {
		t.Fatalf("finished run changed: %+v", run)
	}
	call("PUT", "/runs/2/manifest/", "late", 409)
	call("POST", "/status/", `{"id":3,"status":"failed","error":"no source"}`, 200)
	call("POST", "/status/", `{"id":99,"status":"failed"}`, 404)

	// Migration 131: a move inside the client takes the profile along, a move to another client detaches it.
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,site_id,source_agent,source_hostname,repo_id) VALUES(2,2,1,'agent-2','Other',?)`, uuid.New())
	sql, err := os.ReadFile("../../migrations/131_backup_profile_follows_site.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(sql))
	exec(string(sql)) // idempotent
	profile := func(id int) (site int64, agent *int64) {
		t.Helper()
		var row struct {
			SiteID  int64
			AgentID *int64
		}
		if err := tx.Table("qdt_backup_profile").Select("site_id,agent_id").Where("id=?", id).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.SiteID, row.AgentID
	}
	if site, _ := profile(2); site != 2 {
		t.Fatalf("left-behind profile not repaired: site %d", site)
	}
	exec(`UPDATE agents_agent SET site_id=2 WHERE id=1`)
	if site, agent := profile(1); site != 2 || agent == nil {
		t.Fatalf("same-client move: site %d agent %v", site, agent)
	}
	exec(`UPDATE agents_agent SET site_id=3 WHERE id=1`)
	if site, agent := profile(1); site != 2 || agent != nil {
		t.Fatalf("other-client move: site %d agent %v", site, agent)
	}
}
