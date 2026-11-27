package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/net/websocket"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestMeshCentralVersionAndDigest(t *testing.T) {
	t.Setenv("MESH_VER", "   ")
	if got := meshCentralVersion(); got != "1.2.5" {
		t.Fatalf("default MESH_VER %q", got)
	}
	t.Setenv("MESH_VER", "9.9.9")
	if got := meshCentralVersion(); got != "9.9.9" {
		t.Fatalf("env MESH_VER %q", got)
	}

	dir := t.TempDir()
	t.Setenv("MESH_AGENT_CACHE_DIR", dir)
	data := []byte("MESHBINARY")
	if _, err := cacheMeshAgent("windows", "amd64", data); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	got, ok := cachedMeshAgentDigest("windows", "amd64")
	if !ok || got != want {
		t.Fatalf("cachedMeshAgentDigest=%q,%v want %q,true", got, ok, want)
	}
	if _, ok := cachedMeshAgentDigest("linux", "amd64"); ok {
		t.Fatal("missing cache entry should miss")
	}
}

func TestMeshAgentCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MESH_AGENT_CACHE_DIR", dir)
	first := []byte("MESHBINARY-v1")
	got, err := cacheMeshAgent("linux", "amd64", first)
	if err != nil || string(got) != string(first) {
		t.Fatalf("cache write: %q %v", got, err)
	}
	path := filepath.Join(dir, "mesh-linux-amd64")
	if raw, err := os.ReadFile(path); err != nil || string(raw) != string(first) {
		t.Fatalf("cache file: %q %v", raw, err)
	}
	// Same digest returns cached bytes without rewrite issues.
	got, err = cacheMeshAgent("linux", "amd64", append([]byte(nil), first...))
	if err != nil || string(got) != string(first) {
		t.Fatalf("cache hit: %q %v", got, err)
	}
	second := []byte("MESHBINARY-v2")
	got, err = cacheMeshAgent("linux", "amd64", second)
	if err != nil || string(got) != string(second) {
		t.Fatalf("cache replace: %q %v", got, err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != string(second) {
		t.Fatalf("replaced file: %q %v", raw, err)
	}
	t.Setenv("MESH_AGENT_CACHE_DIR", "off")
	got, err = cacheMeshAgent("linux", "amd64", []byte("nocache"))
	if err != nil || string(got) != "nocache" {
		t.Fatalf("cache disabled: %q %v", got, err)
	}
}

func TestMeshDeployHelpers(t *testing.T) {
	// Vectors from Django core/tests.py (DOCKER_BUILD base).
	t.Setenv("MESH_WS_URL", "ws://tactical-meshcentral:4443")
	for _, tc := range []struct {
		ident      int
		plat, want string
	}{
		{4, "windows", "http://tactical-meshcentral:4443/meshagents?id=4&meshid=abc123&installflags=0"},
		{10005, "darwin", "http://tactical-meshcentral:4443/meshagents?id=abc123&installflags=2&meshinstall=10005"},
		{6, "linux", "http://tactical-meshcentral:4443/meshagents?id=abc123&installflags=2&meshinstall=6"},
	} {
		if got, err := meshAgentURL(tc.ident, tc.plat, "abc123"); err != nil || got != tc.want {
			t.Errorf("meshAgentURL %v: %q %v", tc, got, err)
		}
	}
	for _, tc := range []struct {
		plat, goarch string
		ident        int
		ok           bool
	}{
		{"windows", "amd64", meshIdentWin64, true},
		{"windows", "386", meshIdentWin32, true},
		{"darwin", "arm64", meshIdentDarwin, true},
		{"linux", "amd64", meshIdentLinux64, true},
		{"linux", "386", meshIdentLinux32, true},
		{"linux", "arm64", meshIdentLinuxArm64, true},
		{"linux", "arm", meshIdentLinuxArmHF, true},
		{"linux", "mips", 0, false},
		{"freebsd", "amd64", 0, false},
	} {
		got, ok := meshAgentIdent(tc.plat, tc.goarch)
		if ok != tc.ok || got != tc.ident {
			t.Errorf("meshAgentIdent(%q,%q)=%d,%v want %d,%v", tc.plat, tc.goarch, got, ok, tc.ident, tc.ok)
		}
	}
	canonical := "0f5c5b0e-7c39-4d4e-9a35-3e7e0b6c2a11"
	for _, in := range []string{canonical, strings.ToUpper(canonical), "{" + canonical + "}", "urn:uuid:" + canonical, strings.ReplaceAll(canonical, "-", "")} {
		if got, ok := pythonUUID(in); !ok || got != canonical {
			t.Errorf("pythonUUID(%q) = %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "x", canonical + "0", "zz5c5b0e-7c39-4d4e-9a35-3e7e0b6c2a11"} {
		if _, ok := pythonUUID(in); ok {
			t.Errorf("pythonUUID(%q) accepted", in)
		}
	}
	for raw, want := range map[string]int{`true`: 1, `1`: 1, `1.0`: 1, `"t"`: 1, `"True"`: 1, `"1"`: 1, `false`: 0, `0`: 0, `"f"`: 0, `"False"`: 0, `"0"`: 0, `null`: -1, `"yes"`: -1, `2`: -1, `[]`: -1} {
		v, ok := djangoBoolean(json.RawMessage(raw))
		got := -1
		if ok {
			got = map[bool]int{true: 1, false: 0}[v]
		}
		if got != want {
			t.Errorf("djangoBoolean(%s) = %d want %d", raw, got, want)
		}
	}
	for raw, want := range map[string]bool{`true`: true, `1`: true, `"x"`: true, `[0]`: true, `false`: false, `0`: false, `0.0`: false, `""`: false, `null`: false, `[]`: false, `{}`: false, ``: false} {
		if runSyncTask(json.RawMessage(raw)) != want {
			t.Errorf("runSyncTask(%s) != %v", raw, want)
		}
	}
	for raw, ok := range map[string]bool{`"2030-01-02T03:04:05+0100"`: true, `"2030-01-02T03:04:05+01:00"`: true, `"2030-01-02T03:04:05Z"`: true, `"2030-01-02T03:04:05"`: false, `"2030-01-02"`: false, `5`: false} {
		if _, got := parseDeploymentExpiry(json.RawMessage(raw)); got != ok {
			t.Errorf("parseDeploymentExpiry(%s) = %v", raw, got)
		}
	}
}

func TestMeshDeployRoutesRequireAuthentication(t *testing.T) {
	app := New(nil, nil, Config{})
	for _, r := range [][2]string{{"POST", "/api/v3/meshexe/"}, {"POST", "/api/v3/syncmesh/"}, {"POST", "/api/v3/meshhealth/"}, {"POST", "/api/v3/choco/"},
		{"GET", "/api/v3/abcdefghijklmnopqrstuvwxyz/meshreinstall/"}, {"GET", "/clients/deployments/"}, {"POST", "/clients/deployments/"}, {"DELETE", "/clients/deployments/1/"}} {
		res, err := app.Test(httptest.NewRequest(r[0], r[1], nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Errorf("%v status %d want 401", r, res.StatusCode)
		}
	}
}

// fakeMeshCentral answers the meshes control request and serves /meshagents.
func fakeMeshCentral(t *testing.T, queries *[]string) *httptest.Server {
	mux := http.NewServeMux()
	mux.Handle("/control.ashx", websocket.Handler(func(conn *websocket.Conn) {
		defer conn.Close()
		var request map[string]any
		if websocket.JSON.Receive(conn, &request) != nil {
			return
		}
		_ = websocket.JSON.Send(conn, map[string]any{"action": "meshes", "responseid": "meshctrl", "meshes": []any{map[string]any{"_id": "mesh//GROUP@id", "name": "TacticalRMM"}}})
	}))
	mux.HandleFunc("/meshagents", func(w http.ResponseWriter, r *http.Request) {
		*queries = append(*queries, r.URL.RawQuery)
		_, _ = w.Write([]byte("MESHBINARY"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Setenv("MESH_WS_URL", "ws"+strings.TrimPrefix(server.URL, "http"))
	return server
}

func meshDeployDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("TRMM_REPORT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_REPORT_TEST_POSTGRES=1 for local test container")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tx := db.Begin()
	t.Cleanup(func() { tx.Rollback() })
	schema := fmt.Sprintf("mesh_deploy_test_%d", time.Now().UnixNano())
	migration, err := os.ReadFile("../../migrations/001_mesh_sync.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema,
		strings.NewReplacer("BEGIN;", "", "COMMIT;", "").Replace(string(migration)),
		`CREATE TABLE clients_client (id bigint PRIMARY KEY, name text)`,
		`CREATE TABLE clients_site (id bigint PRIMARY KEY, name text, client_id bigint)`,
		`CREATE TABLE agents_agent (id bigint PRIMARY KEY, agent_id text, plat text, goarch text, mesh_node_id varchar(255), choco_installed boolean NOT NULL DEFAULT false, mesh_health jsonb)`,
		`CREATE TABLE accounts_role (id bigint PRIMARY KEY, name text, is_superuser boolean NOT NULL DEFAULT false, can_list_deployments boolean NOT NULL DEFAULT false, can_manage_deployments boolean NOT NULL DEFAULT false)`,
		`CREATE TABLE accounts_user (id bigint PRIMARY KEY, username text, is_active boolean NOT NULL DEFAULT true, is_superuser boolean NOT NULL DEFAULT false, is_installer_user boolean NOT NULL DEFAULT false, agent_id bigint, role_id bigint)`,
		`CREATE TABLE accounts_apikey (id bigint PRIMARY KEY, key text, expiration timestamptz, user_id bigint)`,
		`CREATE TABLE accounts_role_can_view_clients (role_id bigint, client_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites (role_id bigint, site_id bigint)`,
		`CREATE TABLE authtoken_token (key varchar(40) PRIMARY KEY, user_id bigint, created timestamptz)`,
		`CREATE TABLE knox_authtoken (digest varchar(128) PRIMARY KEY, token_key varchar(8) NOT NULL, user_id integer NOT NULL, created timestamptz NOT NULL, expiry timestamptz, setup_only boolean NOT NULL DEFAULT false)`,
		`CREATE TABLE clients_deployment (id integer GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, uid uuid NOT NULL, site_id integer NOT NULL, mon_type varchar(255) NOT NULL, goarch varchar(255) NOT NULL, expiry timestamptz, created timestamptz, auth_token_id varchar(128) NOT NULL REFERENCES knox_authtoken(digest), token_key varchar(255) NOT NULL, install_flags jsonb)`,
		`CREATE TABLE core_coresettings (id bigint PRIMARY KEY, mesh_username text, mesh_token text, mesh_device_group text)`,
		`INSERT INTO clients_client VALUES (1,'Client A'),(2,'Client B')`,
		`INSERT INTO clients_site VALUES (11,'Site A',1),(12,'Site B',2)`,
		`INSERT INTO agents_agent VALUES (21,'agent-one-abcdefghijklmnop','windows','amd64','old',false),(22,'agent-two-abcdefghijklmnop','windows','386','keep',false),(23,'agent-linux-abcdefghijklmnop','linux','amd64','lnx',false)`,
		`INSERT INTO accounts_role VALUES (7,'Scoped',false,true,true),(8,'Lister',false,true,false)`,
		`INSERT INTO accounts_user (id,username,is_superuser,is_installer_user,agent_id,role_id) VALUES (1,'admin',true,false,NULL,NULL),(2,'scoped',false,false,NULL,7),(3,'lister',false,false,NULL,8),(5,'installer',false,true,NULL,NULL),(6,'installer2',false,true,NULL,NULL),(31,'agent-one',false,false,21,NULL),(32,'agent-two',false,false,22,NULL),(33,'agent-linux',false,false,23,NULL)`,
		`INSERT INTO accounts_apikey VALUES (1,'sha256:'||encode(sha256(convert_to('admin-key','UTF8')),'hex'),NULL,1),(2,'sha256:'||encode(sha256(convert_to('scoped-key','UTF8')),'hex'),NULL,2),(3,'sha256:'||encode(sha256(convert_to('lister-key','UTF8')),'hex'),NULL,3)`,
		`INSERT INTO accounts_role_can_view_sites VALUES (7,11)`,
		`INSERT INTO authtoken_token VALUES ('agent-one-token',31,now()),('agent-linux-token',33,now()),('admin-drf-token',1,now())`,
		`INSERT INTO core_coresettings VALUES (1,'Admin','` + strings.Repeat("01", 32) + `','TacticalRMM')`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(statement, err)
		}
	}
	return tx
}

func TestMeshCallbacksAndDeploymentsPostgres(t *testing.T) {
	tx := meshDeployDB(t)
	var queries []string
	fakeMeshCentral(t, &queries)
	s := &Server{DB: tx, Auth: accounts.Authenticator{DB: tx}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerAgentMeshCallbacks(app)
	s.registerAgentChocoCallback(app)
	s.registerClientDeployments(app)

	type reply struct {
		status int
		body   string
		header http.Header
	}
	call := func(method, path string, headers map[string]string, body string) reply {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return reply{res.StatusCode, string(data), res.Header}
	}
	expect := func(r reply, status int, body string) {
		t.Helper()
		if r.status != status || (body != "" && r.body != body) {
			t.Fatalf("got %d %s want %d %s", r.status, r.body, status, body)
		}
	}
	scalar := func(q string, args ...any) string {
		t.Helper()
		var v *string
		if err := tx.Raw(q, args...).Scan(&v).Error; err != nil {
			t.Fatal(err)
		}
		if v == nil {
			return "<nil>"
		}
		return *v
	}
	agent := map[string]string{"Authorization": "Token agent-one-token"}
	linuxAgent := map[string]string{"Authorization": "Token agent-linux-token"}
	admin := map[string]string{"X-API-KEY": "admin-key"}
	scoped := map[string]string{"X-API-KEY": "scoped-key"}
	lister := map[string]string{"X-API-KEY": "lister-key"}

	// Choco: bound to the authenticated agent, body agent_id ignored.
	expect(call("POST", "/api/v3/choco/", map[string]string{"Authorization": "Token admin-drf-token"}, `{"installed":true}`), 404, `{"detail":"No Agent matches the given query."}`)
	expect(call("POST", "/api/v3/choco/", map[string]string{"Authorization": "Token wrong"}, `{"installed":true}`), 401, "")
	expect(call("POST", "/api/v3/choco/", agent, `{"agent_id":"agent-two-abcdefghijklmnop","installed":true}`), 200, `"ok"`)
	if got := scalar("SELECT string_agg(choco_installed::text, ',' ORDER BY id) FROM agents_agent"); got != "true,false,false" {
		t.Fatalf("choco state %s", got)
	}
	expect(call("POST", "/api/v3/choco/", agent, `{"installed":"maybe"}`), 400, "")
	expect(call("POST", "/api/v3/choco/", agent, `{}`), 400, "")
	expect(call("POST", "/api/v3/choco/", agent, `{"installed":"0"}`), 200, `"ok"`)
	if got := scalar("SELECT choco_installed::text FROM agents_agent WHERE id=21"); got != "false" {
		t.Fatalf("choco reset %s", got)
	}

	// Retired Mesh callbacks remain authenticated and readable, but are inert.
	expect(call("POST", "/api/v3/syncmesh/", agent, `{"agent_id":"agent-two-abcdefghijklmnop","nodeid":"newnode"}`), 200, `"ok"`)
	if got := scalar("SELECT string_agg(mesh_node_id, ',' ORDER BY id) FROM agents_agent"); got != "node,keep,lnx" {
		t.Fatalf("mesh nodes %s", got)
	}
	if got := scalar("SELECT count(*)::text FROM go_mesh_sync"); got != "0" {
		t.Fatal("sync enqueued without run_sync_task")
	}
	expect(call("POST", "/api/v3/syncmesh/", agent, `{"nodeid":"newnode","run_sync_task":true}`), 200, `"ok"`)
	if got := scalar("SELECT count(*)::text FROM go_mesh_sync"); got != "0" {
		t.Fatalf("retired sync enqueued work: %s", got)
	}
	expect(call("POST", "/api/v3/syncmesh/", agent, `{"run_sync_task":true}`), 200, `"ok"`)
	expect(call("POST", "/api/v3/syncmesh/", agent, `{"nodeid":5}`), 200, `"ok"`)

	// Retired health reports are acknowledged without storing diagnostics.
	expect(call("POST", "/api/v3/meshhealth/", agent, `{}`), 200, `"ok"`)
	expect(call("POST", "/api/v3/meshhealth/", agent, `{"exists":true,"service_ok":true,"service":"active","session":"wayland","mesh_ver":"1.2.5"}`), 200, `"ok"`)
	if got := scalar("SELECT mesh_health FROM agents_agent WHERE id=22"); got != "" && got != "null" {
		t.Fatalf("other agent mesh_health touched: %s", got)
	}
	expect(call("POST", "/api/v3/meshhealth/", agent, `{"exists":"yes"}`), 200, `"ok"`)

	// Reinstall/hash routes no longer contact MeshCentral or serve binaries.
	expect(call("GET", "/api/v3/agent-two-abcdefghijklmnop/meshreinstall/", agent, ""), 410, `"MeshCentral reconciliation is retired."`)
	r := call("GET", "/api/v3/agent-one-abcdefghijklmnop/meshreinstall/", agent, "")
	expect(r, 410, `"MeshCentral reconciliation is retired."`)
	r = call("GET", "/api/v3/agent-linux-abcdefghijklmnop/meshreinstall/", linuxAgent, "")
	expect(r, 410, `"MeshCentral reconciliation is retired."`)

	// MeshHash: digest without binary body; wrong agent id → 404.
	t.Setenv("MESH_VER", "1.2.5")
	expect(call("GET", "/api/v3/agent-two-abcdefghijklmnop/meshhash/", agent, ""), 410, `"MeshCentral reconciliation is retired."`)
	r = call("GET", "/api/v3/agent-one-abcdefghijklmnop/meshhash/", agent, "")
	expect(r, 410, `"MeshCentral reconciliation is retired."`)

	// MeshExe: installer (Knox/API key) authentication, arch matrix including Linux.
	expect(call("POST", "/api/v3/meshexe/", agent, `{"goarch":"amd64","plat":"windows"}`), 401, "")
	expect(call("POST", "/api/v3/meshexe/", admin, `{"goarch":"mips","plat":"linux"}`), 410, `"MeshCentral provisioning is retired; install the native agent with -nomesh."`)
	expect(call("POST", "/api/v3/meshexe/", admin, `[]`), 410, `"MeshCentral provisioning is retired; install the native agent with -nomesh."`)
	r = call("POST", "/api/v3/meshexe/", admin, `{"goarch":"amd64","plat":"linux"}`)
	expect(r, 410, `"MeshCentral provisioning is retired; install the native agent with -nomesh."`)
	r = call("POST", "/api/v3/meshexe/", admin, `{"goarch":"arm64","plat":"darwin"}`)
	expect(r, 410, `"MeshCentral provisioning is retired; install the native agent with -nomesh."`)
	if err := tx.Exec("UPDATE core_coresettings SET mesh_device_group='missing'").Error; err != nil {
		t.Fatal(err)
	}
	expect(call("POST", "/api/v3/meshexe/", admin, `{"goarch":"386","plat":"windows"}`), 410, `"MeshCentral provisioning is retired; install the native agent with -nomesh."`)
	expect(call("GET", "/api/v3/agent-one-abcdefghijklmnop/meshreinstall/", agent, ""), 410, `"MeshCentral reconciliation is retired."`)

	// Deployments.
	expect(call("GET", "/clients/deployments/", admin, ""), 200, `[]`)
	body := func(site int) string {
		return fmt.Sprintf(`{"site":%d,"expires":"2030-01-02T03:04:05+0100","agenttype":"workstation","goarch":"amd64","power":true,"ping":false,"rdp":1}`, site)
	}
	expect(call("POST", "/clients/deployments/", lister, body(11)), 403, "")
	expect(call("POST", "/clients/deployments/", scoped, body(12)), 403, "")
	expect(call("POST", "/clients/deployments/", admin, body(99)), 404, `{"detail":"No Site matches the given query."}`)
	expect(call("POST", "/clients/deployments/", admin, strings.Replace(body(11), "+0100", "", 1)), 400, `"expire date is invalid"`)
	expect(call("POST", "/clients/deployments/", admin, `{"site":11}`), 400, "")
	expect(call("POST", "/clients/deployments/", scoped, body(11)), 200, `"The deployment was added successfully"`)
	expect(call("POST", "/clients/deployments/", admin, body(12)), 200, `"The deployment was added successfully"`)
	if got := scalar("SELECT string_agg(k.user_id::text || ':' || to_char(k.expiry AT TIME ZONE 'UTC','YYYY-MM-DD HH24:MI:SS') || ':' || (d.token_key LIKE k.token_key || '%')::text, ',' ORDER BY d.id) FROM clients_deployment d JOIN knox_authtoken k ON k.digest = d.auth_token_id"); got != "5:2030-01-02 02:04:05:true,5:2030-01-02 02:04:05:true" {
		t.Fatalf("knox tokens %s", got)
	}
	var listed []map[string]any
	r = call("GET", "/clients/deployments/", scoped, "")
	if json.Unmarshal([]byte(r.body), &listed) != nil || len(listed) != 1 || listed[0]["site_name"] != "Site A" || listed[0]["client_name"] != "Client A" ||
		listed[0]["expiry"] != "2030-01-02T02:04:05Z" || listed[0]["mon_type"] != "workstation" || fmt.Sprint(listed[0]["install_flags"]) != "map[ping:false power:true rdp:1]" {
		t.Fatalf("scoped list %s", r.body)
	}
	expect(call("HEAD", "/clients/deployments/", lister, ""), 403, "")
	r = call("GET", "/clients/deployments/", lister, "")
	if json.Unmarshal([]byte(r.body), &listed) != nil || len(listed) != 2 {
		t.Fatalf("unscoped role list %s", r.body)
	}
	ids := map[string]string{}
	for _, d := range listed {
		ids[d["site_name"].(string)] = fmt.Sprint(d["id"])
		ids["uid "+d["site_name"].(string)] = d["uid"].(string)
	}

	// GenerateAgent: link lookup, then explicit EXE wrapping limitation.
	expect(call("GET", "/clients/not-a-uuid/deploy/", nil, ""), 400, `"invalid"`)
	expect(call("GET", "/clients/0f5c5b0e-7c39-4d4e-9a35-3e7e0b6c2a11/deploy/", nil, ""), 404, `{"detail":"No Deployment matches the given query."}`)
	expect(call("GET", "/clients/{"+strings.ToUpper(ids["uid Site A"])+"}/deploy/", nil, ""), 501, "")

	expect(call("DELETE", "/clients/deployments/"+ids["Site B"]+"/", scoped, ""), 403, "")
	expect(call("DELETE", "/clients/deployments/999/", admin, ""), 404, `{"detail":"No Deployment matches the given query."}`)
	expect(call("DELETE", "/clients/deployments/"+ids["Site A"]+"/", scoped, ""), 200, `"The deployment was deleted"`)
	if got := scalar("SELECT count(*)::text || '/' || (SELECT count(*) FROM knox_authtoken)::text FROM clients_deployment"); got != "1/1" {
		t.Fatalf("after delete %s", got)
	}
}
