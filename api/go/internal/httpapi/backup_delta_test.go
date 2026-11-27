package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBackupDeltaReplicaAndRestorePostgres(t *testing.T) {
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
	schema := fmt.Sprintf("backup_delta_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	exec(`CREATE TABLE accounts_user(id bigint PRIMARY KEY);INSERT INTO accounts_user VALUES(1);
 CREATE TABLE clients_client(id bigint PRIMARY KEY,name text); INSERT INTO clients_client VALUES(1,'Client 1'),(2,'Client 2');
 CREATE TABLE clients_site(id bigint PRIMARY KEY,client_id bigint);INSERT INTO clients_site VALUES(1,1),(2,2);
 CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint);
 INSERT INTO agents_agent VALUES(1,'source','Source',1),(2,'nas','NAS',1),(3,'foreign','Other customer',2);`)
	for _, name := range []string{"012_backup.sql", "013_backup_chunk_limit.sql", "014_backup_storage_targets.sql", "015_backup_delta.sql", "016_backup_replicas.sql", "017_backup_restores.sql", "018_backup_archive_destinations.sql", "019_backup_retention_versions.sql", "020_backup_lan.sql", "021_backup_hooks.sql", "022_backup_vss.sql", "026_backup_verification.sql"} {
		data, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	central, err := os.ReadFile("../../deploy/central-operations.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.ReplaceAll(strings.ReplaceAll(string(central), "BEGIN;", ""), "COMMIT;", ""))
	exec(`ALTER TABLE agents_agent ADD COLUMN plat text DEFAULT 'linux';
 CREATE TABLE scripts_script(id bigint PRIMARY KEY,name text,shell text,script_body text,run_as_user bool,args text[],env_vars text[],supported_platforms text[]);
 INSERT INTO scripts_script VALUES(1,'Prepare','shell','#!/bin/sh',false,ARRAY['--export'],ARRAY['MODE=backup'],ARRAY['linux']),
 (2,'Windows only','powershell','exit 0',false,ARRAY[]::text[],ARRAY[]::text[],ARRAY['windows']),
 (3,'User session','shell','exit 0',true,ARRAY[]::text[],ARRAY[]::text[],ARRAY['linux']);
 CREATE TABLE accounts_role_can_view_clients(role_id bigint,client_id bigint);
 CREATE TABLE accounts_role_can_view_sites(role_id bigint,site_id bigint);`)
	repo := "00000000-0000-0000-0000-000000000001"
	exec(`INSERT INTO qdt_backup_profile(id,agent_id,repo_id) VALUES(1,1,?)`, repo)
	exec(`INSERT INTO qdt_backup_destination(agent_id,name,path) VALUES(2,'NAS','/backup')`)
	exec(`INSERT INTO qdt_backup_run(id,profile_id,agent_id) VALUES(1,1,1),(2,1,1)`)
	exec(`INSERT INTO qdt_backup_manifest(run_id,repo_id,size,content) VALUES(1,?,3,?)`, repo, []byte("one"))
	blob := strings.Repeat("a", 64)
	exec(`INSERT INTO qdt_backup_blob(repo_id,blob_id,size,content) VALUES(?,?,3,?)`, repo, blob, []byte("abc"))
	badBlob := strings.Repeat("b", 64)
	exec(`INSERT INTO qdt_backup_blob(repo_id,blob_id,size,content) VALUES(?,?,4,?)`, repo, badBlob, []byte("bad"))
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	var who int64 = 1
	superuser := true
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: superuser}, Role: &accounts.Role{ID: 1}})
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{AgentID: &who})
		return c.Next()
	})
	app.Get("/profiles/", s.backupProfiles)
	app.Get("/runs/", s.backupRuns)
	app.Delete("/runs/:pk/", s.backupDeleteRun)
	app.Get("/access/:access/blobs/:blob/", s.backupAccessObject)
	app.Post("/payload/:pk/", func(c fiber.Ctx) error {
		var body backupRestoreRequest
		if err := c.Bind().Body(&body); err != nil {
			return err
		}
		_, payload, err := s.backupRestorePayload(c, body)
		if err != nil {
			return err
		}
		return c.JSON(payload)
	})
	app.Patch("/profiles/:pk/", s.backupWriteProfile)
	app.Post("/check/:repo/", s.backupAgentCheckBlobs)
	app.Get("/previous/:repo/", s.backupAgentPreviousManifest)
	app.Post("/status/", s.backupAgentUpdate)
	app.Get("/agents/", s.backupReplicaAgents)
	app.Post("/next/", s.backupReplicaNext)
	app.Get("/copy/:pk/objects/", s.backupReplicaObjects)
	app.Get("/copy/:pk/blobs/:blob/", s.backupReplicaObject)
	app.Get("/copy/:pk/manifest/", s.backupReplicaObject)
	app.Post("/copy/:pk/status/", s.backupReplicaStatus)
	app.Get("/restore/:pk/blobs/:blob/", s.backupReplicaRestoreObject)
	app.Post("/restore-status/:pk/", s.backupRestoreUpdate)
	app.Get("/restores/:pk/", s.backupRestores)
	app.Post("/restore-start/:pk/", s.backupRestore)
	app.Post("/verify/:pk/", s.backupVerify)
	call := func(method, path, body, lease string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Backup-Lease", lease)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return data
	}
	call("PATCH", "/profiles/1/", `{"vss_mode":"required","paths":["C:\\Data"]}`, "", 400)
	exec("UPDATE agents_agent SET plat='windows' WHERE id=1")
	call("PATCH", "/profiles/1/", `{"vss_mode":"required","paths":["\\\\nas\\share"]}`, "", 400)
	call("PATCH", "/profiles/1/", `{"vss_mode":"required","paths":["C:\\Data"]}`, "", 200)
	var vssProfile backupProfile
	if err := tx.Table("qdt_backup_profile").Where("id=1").Take(&vssProfile).Error; err != nil {
		t.Fatal(err)
	}
	if backupJobPayload("https://api.example.test", vssProfile, 1)["vss_mode"] != "required" {
		t.Fatal("VSS mode missing from agent job")
	}
	call("PATCH", "/profiles/1/", `{"vss_mode":"off","paths":["/data"]}`, "", 200)
	exec("UPDATE agents_agent SET plat='linux' WHERE id=1")
	hooks := `{"hooks":{"pre":{"script_id":1,"timeout":90},"post_when":"always","pre_failure":"abort"}}`
	superuser = false
	call("PATCH", "/profiles/1/", hooks, "", 403)
	superuser = true
	call("PATCH", "/profiles/1/", `{"hooks":{"pre":{"script_id":2,"timeout":90}}}`, "", 400)
	call("PATCH", "/profiles/1/", `{"hooks":{"pre":{"script_id":3,"timeout":90}}}`, "", 400)
	call("PATCH", "/profiles/1/", `{"hooks":{"pre":{"script_id":999,"timeout":90}}}`, "", 400)
	call("PATCH", "/profiles/1/", hooks, "", 200)
	var withHooks backupProfile
	if err := tx.Table("qdt_backup_profile").Where("id=1").Take(&withHooks).Error; err != nil {
		t.Fatal(err)
	}
	hookPayload, err := s.backupHookPayload(tx, 1, withHooks.Hooks)
	if err != nil {
		t.Fatal(err)
	}
	pre := hookPayload["pre"].(map[string]any)
	if pre["code"] != "#!/bin/sh" || pre["args"].([]string)[0] != "--export" || pre["env_vars"].([]string)[0] != "MODE=backup" {
		t.Fatalf("hook payload: %+v", hookPayload)
	}
	if strings.Contains(string(call("GET", "/profiles/", "", "", 200)), "#!/bin/sh") {
		t.Fatal("script body leaked into profile")
	}
	superuser = false
	call("PATCH", "/profiles/1/", `{"hooks":{}}`, "", 403)
	call("PATCH", "/profiles/1/", `{"name":"change scripted profile"}`, "", 403)
	superuser = true
	call("PATCH", "/profiles/1/", `{"hooks":{}}`, "", 200)
	call("POST", "/status/", `{"id":1,"status":"success","hook_results":[{"phase":"post","script_id":1,"name":"Cleanup","status":"failed","exit_code":7,"stdout":"secret"}]}`, "", 200)
	var hookRun backupRun
	if err := tx.Table("qdt_backup_run").Where("id=1").Take(&hookRun).Error; err != nil {
		t.Fatal(err)
	}
	if hookRun.Status != "success" || !strings.Contains(string(hookRun.HookResults), "failed") || strings.Contains(string(hookRun.HookResults), "secret") {
		t.Fatalf("script warning lost or blocked restore: %+v", hookRun)
	}
	exec("UPDATE qdt_backup_run SET status='queued' WHERE id=1")
	if err := backupMarkCancelRequested(tx, 1); err != nil {
		t.Fatal(err)
	}
	if active, err := backupProfileHasActiveRun(tx, 1); err != nil || !active {
		t.Fatal("cancel request released active-run protection", err)
	}
	call("DELETE", "/runs/1/", "", "", 409)
	call("POST", "/status/", `{"id":1,"status":"canceled","exit_code":130}`, "", 200)
	if err := tx.Table("qdt_backup_run").Where("id=1").Take(&hookRun).Error; err != nil {
		t.Fatal(err)
	}
	if hookRun.Status != "canceled" || hookRun.FinishedAt == nil {
		t.Fatal("missing agent cancellation completion")
	}
	if err := backupMarkCancelRequested(tx, 1); err != nil {
		t.Fatal(err)
	}
	var finalStatus string
	if err := tx.Table("qdt_backup_run").Select("status").Where("id=1").Scan(&finalStatus).Error; err != nil || finalStatus != "canceled" {
		t.Fatal("late cancellation changed terminal status", err)
	}
	exec("UPDATE qdt_backup_run SET status='queued',error='' WHERE id=1")
	call("PATCH", "/profiles/1/", `{"replica_agent":"source","replica_path":"/backup"}`, "", 400)
	call("PATCH", "/profiles/1/", `{"replica_agent":"foreign","replica_path":"/backup"}`, "", 400)
	call("PATCH", "/profiles/1/", `{"replica_agent":"nas","replica_path":"/backup"}`, "", 200)
	call("PATCH", "/profiles/1/", `{"name":"renamed"}`, "", 200)
	var current backupProfile
	if err := tx.Table("qdt_backup_profile").Where("id=1").Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	if current.RepoID.String() != repo || current.ReplicaAgentID == nil || *current.ReplicaAgentID != 2 {
		t.Fatalf("edit lost repository/target: %+v", current)
	}
	agents := call("GET", "/agents/?source=source", "", "", 200)
	if strings.Contains(string(agents), "foreign") || !strings.Contains(string(agents), "nas") {
		t.Fatalf("target scope: %s", agents)
	}
	body := `{"blob_ids":["` + blob + `","` + strings.Repeat("b", 64) + `"]}`
	found := call("POST", "/check/"+repo+"/", body, "", 200)
	if !strings.Contains(string(found), blob) || strings.Contains(string(found), strings.Repeat("b", 64)) {
		t.Fatal(string(found))
	}
	who = 2
	call("POST", "/check/"+repo+"/", body, "", 404)
	who = 1
	call("POST", "/check/"+repo+"/", `{"blob_ids":["../bad"]}`, "", 400)
	call("GET", "/previous/"+repo+"/", "", "", 404)
	call("POST", "/status/", `{"id":2,"status":"success"}`, "", 409)
	call("POST", "/status/", `{"id":1,"status":"success","bytes_total":1000,"bytes_reused":900,"files_unchanged":2}`, "", 200)
	if string(call("GET", "/previous/"+repo+"/", "", "", 200)) != "one" {
		t.Fatal("wrong previous manifest")
	}
	call("POST", "/status/", `{"id":1,"bytes_total":-1}`, "", 400)
	call("POST", "/next/", "", "", 204)
	who = 2
	raw := call("POST", "/next/", "", "", 200)
	var job backupReplica
	if err := json.Unmarshal(raw, &job); err != nil {
		t.Fatal(err)
	}
	call("POST", "/next/", "", "", 204)
	call("GET", "/copy/1/objects/", "", "", 403)
	objects := call("GET", "/copy/1/objects/", "", job.Lease.String(), 200)
	if !strings.Contains(string(objects), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") {
		t.Fatalf("missing transfer checksum %s", objects)
	}
	if strings.Contains(string(objects), badBlob) {
		t.Fatalf("corrupt blob listed for transfer: %s", objects)
	}
	if string(call("GET", "/copy/1/blobs/"+blob+"/", "", job.Lease.String(), 200)) != "abc" {
		t.Fatal("wrong object")
	}
	call("GET", "/copy/1/blobs/"+badBlob+"/", "", job.Lease.String(), 404)
	if string(call("GET", "/copy/1/manifest/", "", job.Lease.String(), 200)) != "one" {
		t.Fatal("wrong manifest object")
	}
	exec(`UPDATE qdt_backup_manifest SET size=4,content='bad' WHERE run_id=1`)
	call("GET", "/copy/1/manifest/", "", job.Lease.String(), 404)
	exec(`UPDATE qdt_backup_manifest SET size=3,content='one' WHERE run_id=1`)
	who = 3
	call("GET", "/copy/1/objects/", "", job.Lease.String(), 404)
	call("GET", "/restore/1/blobs/"+blob+"/", "", "", 404)
	who = 2
	call("POST", "/copy/1/status/", `{"status":"failed","error":"disk full"}`, job.Lease.String(), 200)
	exec("UPDATE qdt_backup_replica SET retry_at=now()-interval '1 second' WHERE run_id=1")
	raw = call("POST", "/next/", "", "", 200)
	previous := job.Lease
	if err := json.Unmarshal(raw, &job); err != nil {
		t.Fatal(err)
	}
	call("GET", "/copy/1/objects/", "", previous.String(), 404)
	call("POST", "/copy/1/status/", `{"status":"success","bytes_copied":3}`, job.Lease.String(), 200)
	call("POST", "/next/", "", "", 204)
	who = 1
	call("POST", "/status/", `{"id":1,"status":"success"}`, "", 200) // retry of source callback must not reset copy
	var count int64
	tx.Table("qdt_backup_replica").Where("status='success'").Count(&count)
	if count != 1 {
		t.Fatal("source callback reset copy")
	}
	exec("INSERT INTO qdt_backup_restore(id,run_id,agent_id) VALUES(1,1,1)")
	who = 2
	call("POST", "/restore-status/1/", `{"status":"success"}`, "", 404)
	who = 1
	call("POST", "/restore-status/1/", `{"status":"running","files":1,"bytes_restored":30,"destination":"/restore/new"}`, "", 200)
	call("POST", "/restore-status/1/", `{"status":"success","files":2,"bytes_restored":50}`, "", 200)
	call("POST", "/restore-status/1/", `{"status":"running"}`, "", 409)
	rows := call("GET", "/restores/1/", "", "", 200)
	if !strings.Contains(string(rows), "success") {
		t.Fatal(string(rows))
	}
	call("POST", "/payload/1/", `{"target_agent":"foreign"}`, "", 404)
	grantRaw := call("POST", "/payload/1/", `{"target_agent":"nas"}`, "", 200)
	var payload map[string]any
	if err := json.Unmarshal(grantRaw, &payload); err != nil {
		t.Fatal(err)
	}
	accessURL := payload["blob_url"].(string)
	token := strings.Split(strings.TrimSuffix(accessURL, "/blobs/"), "/")
	endpoint := "/access/" + token[len(token)-1] + "/blobs/" + blob + "/"
	who = 3
	call("GET", endpoint, "", "", 404)
	who = 2
	call("GET", endpoint, "", "", 200)
	exec("DELETE FROM agents_agent WHERE id=1")
	profiles := call("GET", "/profiles/?archived=true", "", "", 200)
	if !strings.Contains(string(profiles), "Source") || strings.Contains(string(profiles), `"archived_at":null`) {
		t.Fatalf("archive lost: %s", profiles)
	}
	var preserved int64
	tx.Table("qdt_backup_manifest").Where("run_id=1").Count(&preserved)
	if preserved != 1 {
		t.Fatal("deleting source removed manifest")
	}
	call("GET", endpoint, "", "", 200)
	call("POST", "/payload/1/", `{"target_agent":"nas"}`, "", 200)
	call("POST", "/payload/1/", `{}`, "", 409)
	exec("UPDATE qdt_backup_access SET expires_at=now()-interval '1 second'")
	call("GET", endpoint, "", "", 404)

	// Retention keeps the requested versions, unfinished copies, and archived repositories.
	exec("INSERT INTO qdt_backup_profile(id,agent_id,repo_id,retention_mode,retention_versions) VALUES(2,2,'00000000-0000-0000-0000-000000000002','versions',2)")
	exec("INSERT INTO qdt_backup_run(id,profile_id,agent_id,status,created_at) SELECT n,2,2,'success',now()-(20-n)*interval '1 day' FROM generate_series(10,14) n")
	exec("INSERT INTO qdt_backup_replica(run_id,agent_id,repo_id,path) VALUES(10,2,'00000000-0000-0000-0000-000000000002','/backup')")
	if _, err := s.PruneBackupRetention(context.Background(), time.Now(), false); err != nil {
		t.Fatal(err)
	}
	var retained []int64
	tx.Table("qdt_backup_run").Where("profile_id=2").Order("id").Pluck("id", &retained)
	if fmt.Sprint(retained) != "[10 13 14]" {
		t.Fatalf("retention versions/protection: %v", retained)
	}
	tx.Table("qdt_backup_manifest").Where("run_id=1").Count(&preserved)
	if preserved != 1 {
		t.Fatal("archived snapshot pruned")
	}
	// Server workers must never claim a LAN-only job, and only its source may read the leased data.
	exec("UPDATE qdt_backup_replica SET transfer_mode='lan',lease='00000000-0000-0000-0000-000000000009',retry_at=now()-interval '1 second' WHERE run_id=10")
	call("POST", "/next/", "", "", 204)
	exec("UPDATE qdt_backup_replica SET status='running',retry_at=now()+interval '15 minutes' WHERE run_id=10")
	call("GET", "/copy/10/objects/", "", "00000000-0000-0000-0000-000000000009", 200)
	who = 3
	call("GET", "/copy/10/objects/", "", "00000000-0000-0000-0000-000000000009", 404)
	who = 2
	s.NATS = &agentbus.Client{}
	call("POST", "/restore-start/1/", `{"paths":["/only/this.txt"]}`, "", 409)
	call("POST", "/verify/1/", `{"destination":"/must-not-write"}`, "", 400)
	call("POST", "/verify/1/", `{"paths":["/partial"]}`, "", 400)
	call("POST", "/verify/1/", `{"target_agent":"nas"}`, "", 409)
	exec("INSERT INTO qdt_backup_restore(id,run_id,agent_id,operation,source) VALUES(900,1,2,'verify','primary'),(901,1,2,'verify','replica')")
	result := tx.Exec("INSERT INTO qdt_backup_restore(id,run_id,agent_id,operation,source) VALUES(902,1,2,'verify','primary') ON CONFLICT DO NOTHING")
	if result.Error != nil || result.RowsAffected != 0 {
		t.Fatal("duplicate active verification accepted", result.Error)
	}
	var checks []map[string]any
	if err := json.Unmarshal(call("GET", "/restores/1/?operation=verify&source=replica", "", "", 200), &checks); err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || checks[0]["source"] != "replica" || checks[0]["operation"] != "verify" {
		t.Fatalf("verification history: %+v", checks)
	}
	who = 3
	call("POST", "/restore-status/901/", `{"status":"success"}`, "", 404)
	who = 2
	call("POST", "/restore-status/901/", `{"status":"failed","error":"corrupt block"}`, "", 200)
	call("POST", "/restore-status/901/", `{"status":"success"}`, "", 409)
	superuser = false
	exec("INSERT INTO accounts_role_can_view_clients VALUES(1,2)")
	if err := json.Unmarshal(call("GET", "/restores/1/?operation=verify", "", "", 200), &checks); err != nil {
		t.Fatal(err)
	}
	if len(checks) != 0 {
		t.Fatal("verification history leaked across customers")
	}

}
