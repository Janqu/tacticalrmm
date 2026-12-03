package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
)

const keyTestProfile = "00000000-0000-0000-0000-000000000001"
const keyTestRepo = "00000000-0000-0000-0000-000000000002"
const keyTestPassword = "SECRET password one"

func keyTestToken(permissions ...string) string {
	raw, _ := json.Marshal(map[string]any{"permissions": permissions})
	return "e30." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func TestBackupControlGrantAccess(t *testing.T) {
	for token, want := range map[string][2]bool{
		keyTestToken("key:read"):              {true, false},
		keyTestToken("key:read", "key:write"): {false, true},
		keyTestToken("key:read", "read"):      {false, false},
		keyTestToken():                        {false, false},
		"opaque":                              {false, false},
	} {
		if got := [2]bool{backupControlGrantAccess(token, false), backupControlGrantAccess(token, true)}; got != want {
			t.Fatal(token, got, want)
		}
	}
}

func TestBackupControlKeyErrorsHideAgentText(t *testing.T) {
	for text, want := range map[string]string{
		"wrong password or damaged key package":                                                 "öffnet",
		"local key differs from the repository's first recovery package; refusing a second key": "anderen Schlüssel",
		"refusing to overwrite a different existing key":                                        "nicht ersetzt",
		"first recovery package unavailable: HTTP 404":                                          "Version 1",
		"open C:\\Secret\\path: access denied":                                                  "Agent-Protokoll",
		"current password required to prove that the new package holds the same key":            "Version 1 stimmt nicht",
		"backup encryption key is missing; restore the original key":                            "fehlt",
		"key package TLS certificate verification failed":                                       "Zertifikat",
		"repository recovery package belongs to a different key; refusing replacement":          "anderen Schlüssel",
	} {
		if got := backupControlKeyError(text).Error(); !strings.Contains(got, want) || strings.Contains(got, "Secret") {
			t.Fatal(text, got)
		}
	}
}

func TestBackupControlKeysPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, name := range []string{"094_backup_control.sql", "097_backup_control_admin.sql", "098_backup_control_notify.sql", "099_backup_control_approval.sql"} {
		sql, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Exec(string(sql)).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{
		`INSERT INTO accounts_role(id,name) VALUES(7,'Scoped')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(11,'Nord',1,false,'{}'),(12,'Hidden',1,false,'{}')`,
		`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,11)`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id) VALUES(21,'agent-one','one',11),(22,'agent-new','new',11),(23,'agent-foreign','foreign',12)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	packages := map[string]string{"recovery": `{"version":1,"repo_id":"` + keyTestRepo + `","salt":"` + base64.StdEncoding.EncodeToString(make([]byte, 32)) + `","sealed":"` + base64.StdEncoding.EncodeToString(make([]byte, 72)) + `"}`}
	writeGrant, dataDown, mode, wrongSum := false, false, "online", false
	var upstream *httptest.Server
	upstream = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v1/identity":
			io.WriteString(w, `{"tenant":"t","role":"operator"}`)
		case r.URL.Path == "/v1/profiles/"+keyTestProfile:
			json.NewEncoder(w).Encode(backupControlProfile{ID: keyTestProfile, AgentID: "agent-one", RepoID: keyTestRepo, StorageMode: mode})
		case strings.HasSuffix(r.URL.Path, "/key-token"):
			object := "recovery"
			if v := r.URL.Query().Get("version"); v != "1" {
				object += "-" + v
			}
			token := keyTestToken("key:read")
			if r.URL.Query().Get("access") == "write" || writeGrant {
				token = keyTestToken("key:read", "key:write")
			}
			json.NewEncoder(w).Encode(map[string]any{"data_token": token, "data_url": upstream.URL, "expires_at": time.Now().Add(time.Minute), "key_package_url": upstream.URL + "/v1/repos/" + keyTestRepo + "/keys/" + object})
		case strings.HasPrefix(r.URL.Path, "/v1/repos/"+keyTestRepo+"/keys/"):
			if dataDown {
				http.Error(w, "down", 503)
				return
			}
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+keyTestToken("key:read") {
				t.Error("data server reached with other access", r.Method)
			}
			raw, ok := packages[strings.TrimPrefix(r.URL.Path, "/v1/repos/"+keyTestRepo+"/keys/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			sum := sha256.Sum256([]byte(raw))
			if wrongSum {
				sum[0]++
			}
			w.Header().Set("X-Content-SHA256", hex.EncodeToString(sum[:]))
			io.WriteString(w, raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	x := &controlAdminTest{t: t, db: db, p: &accounts.Principal{User: accounts.User{ID: 9, Username: "op"}, Role: &accounts.Role{ID: 7, CanRestoreBackups: true}}}
	x.s = backupControlTestKey(t)
	x.s.DB = db
	broker := fakeBroker(t)
	x.s.NATS = &agentbus.Client{URL: broker}
	row := backupControlConnection{SiteID: 11, Name: "n", BaseURL: upstream.URL, Tenant: "t", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	var err error
	if row.TokenCipher, err = x.s.backupControlEncrypt(row, "site-token"); err != nil {
		t.Fatal(err)
	}
	if err = db.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	type message struct {
		agent   string
		payload map[string]any
	}
	var sent []message
	agentError, versions := "", true
	nc, err := nats.Connect(broker)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	for _, agent := range []string{"agent-one", "agent-new"} {
		if _, err = nc.Subscribe(agent, func(m *nats.Msg) {
			var v map[string]any
			if codec.NewDecoderBytes(m.Data, msgpackHandle()).Decode(&v) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			reply := map[string]any{"protocol": 2, "secure_transport": true, "scoped_repository_key_package": true, "repository_key_package_versions": versions}
			if v["func"] == "backup_key" {
				payload, _ := v["payload"].(map[string]any)
				sent = append(sent, message{agent, payload})
				reply = map[string]any{"ok": true, "package": "sealed-package-text"}
				if agentError != "" {
					reply = map[string]any{"error": agentError}
				}
			}
			var raw []byte
			_ = codec.NewEncoderBytes(&raw, msgpackHandle()).Encode(reply)
			_ = m.Respond(raw)
		}); err != nil {
			t.Fatal(err)
		}
	}
	nc.Flush()
	x.app = fiber.New(fiber.Config{ErrorHandler: x.s.handleError})
	x.app.Use(func(c fiber.Ctx) error { c.Locals("principal", x.p); return c.Next() })
	const base = "/sites/:site_id/profiles/:profile_id/"
	x.app.Get(base+"key-status/", x.s.backupControlKeyStatus)
	x.app.Get(base+"key-package/:version/", x.s.auditBackupControl("key-package"), x.s.backupControlKeyPackage)
	x.app.Post(base+"key-password/", x.s.auditBackupControl("key-password"), x.s.backupControlKeyPassword)
	x.app.Post(base+"key-test/", x.s.auditBackupControl("key-test"), x.s.backupControlKeyTest)
	x.app.Post(base+"key-recover/", x.s.auditBackupControl("key-recover"), x.s.backupControlKeyRecover)
	path := "/sites/11/profiles/" + keyTestProfile + "/"
	last := func() message {
		mu.Lock()
		defer mu.Unlock()
		if len(sent) == 0 {
			return message{}
		}
		return sent[len(sent)-1]
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(sent) }
	set := func(change func()) { mu.Lock(); defer mu.Unlock(); change() }

	// Scope and status.
	x.call("GET", "/sites/12/profiles/"+keyTestProfile+"/key-status/", "", 404)
	body := x.call("GET", path+"key-status/", "", 200)
	if !strings.Contains(body, `"not_checked"`) || !strings.Contains(body, `"stored"`) || !strings.Contains(body, `"stored_at":null`) || count() != 0 {
		t.Fatal(body)
	}
	if body = x.call("GET", path+"key-status/?agent=1", "", 200); !strings.Contains(body, `"present"`) || last().payload["operation"] != "export" || len(last().payload["password"].(string)) != 64 {
		t.Fatal(body)
	}
	set(func() { agentError = "backup encryption key is missing; restore the original key" })
	if body = x.call("GET", path+"key-status/?agent=1", "", 200); !strings.Contains(body, `"missing"`) {
		t.Fatal(body)
	}
	set(func() { agentError = "read error"; dataDown = true })
	if body = x.call("GET", path+"key-status/?agent=1", "", 200); !strings.Contains(body, `"unknown"`) || !strings.Contains(body, `"unavailable"`) {
		t.Fatal(body)
	}
	set(func() { agentError = ""; dataDown = false; mode = "local" })
	if body = x.call("GET", path+"key-status/", "", 200); !strings.Contains(body, `"state":"local"`) {
		t.Fatal(body)
	}
	x.call("GET", path+"key-package/1/", "", 409)
	set(func() { mode = "online" })

	// Download: exact bytes, checked.
	if body = x.call("GET", path+"key-package/1/", "", 200); body != packages["recovery"] {
		t.Fatal(body)
	}
	for _, bad := range []string{"0", "2", "100", "x"} {
		x.call("GET", path+"key-package/"+bad+"/", "", 404)
	}
	set(func() { wrongSum = true })
	x.call("GET", path+"key-package/1/", "", 502)
	set(func() { wrongSum = false })

	// Test: read-only and refused when the controller would allow writing.
	test := `{"version":1,"password":"` + keyTestPassword + `"}`
	x.call("POST", path+"key-test/", test, 200)
	if m := last().payload; m["operation"] != "publish" || m["key_package_token"] != keyTestToken("key:read") || m["key_package_path"] != nil {
		t.Fatal(m)
	}
	set(func() { writeGrant = true })
	before := count()
	x.call("POST", path+"key-test/", test, 502)
	if count() != before {
		t.Fatal("agent asked with write access")
	}
	set(func() { writeGrant = false; agentError = "wrong password or damaged key package" })
	if body = x.call("POST", path+"key-test/", test, 409); strings.Contains(body, "damaged") {
		t.Fatal(body)
	}
	set(func() { agentError = "" })
	x.call("POST", path+"key-test/", `{"version":2,"password":"`+keyTestPassword+`"}`, 404)
	x.call("POST", path+"key-test/", `{"version":1,"password":"short"}`, 400)

	// Password change: next version only, with proof or an explicit decision.
	change := func(version, current, forgotten string) string {
		return `{"version":` + version + `,"current_password":"` + current + `","forgotten":` + forgotten + `,"password":"` + keyTestPassword + ` two"}`
	}
	x.call("POST", path+"key-password/", change("1", keyTestPassword, "false"), 400)
	x.call("POST", path+"key-password/", change("2", "", "false"), 400)
	x.call("POST", path+"key-password/", change("2", keyTestPassword, "true"), 400)
	x.call("POST", path+"key-password/", change("3", keyTestPassword, "false"), 404)
	x.call("POST", path+"key-password/", change("2", keyTestPassword, "false"), 200)
	if m := last().payload; m["operation"] != "publish" || m["current_password"] != keyTestPassword || m["password_forgotten"] != nil || !strings.HasSuffix(m["key_package_url"].(string), "/keys/recovery-2") || m["key_package_token"] != keyTestToken("key:read", "key:write") {
		t.Fatal(m)
	}
	x.call("POST", path+"key-password/", change("2", "", "true"), 200)
	if m := last().payload; m["password_forgotten"] != "true" || m["current_password"] != nil {
		t.Fatal(m)
	}
	set(func() { versions = false })
	x.call("POST", path+"key-password/", change("2", keyTestPassword, "false"), 409)

	// Recovery reaches devices of this site only.
	recover := func(agent string) string {
		return `{"agent_id":"` + agent + `","version":1,"password":"` + keyTestPassword + `"}`
	}
	before = count()
	x.call("POST", path+"key-recover/", recover("agent-foreign"), 404)
	if count() != before {
		t.Fatal("foreign device asked")
	}
	x.call("POST", path+"key-recover/", recover("agent-new"), 200)
	if m := last(); m.agent != "agent-new" || m.payload["operation"] != "recover" {
		t.Fatal(m)
	}
	var audit []map[string]any
	if err = db.Table("logs_auditlog").Find(&audit).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(audit)
	for _, text := range []string{x.all.String(), string(raw)} {
		if strings.Contains(text, "SECRET") || strings.Contains(text, "sealed-package-text") || strings.Contains(text, "e30.") || strings.Contains(text, "site-token") {
			t.Fatal("secret leaked", text)
		}
	}
	for _, want := range []string{"key-password", "key-test", "key-recover", "key-package"} {
		if !strings.Contains(string(raw), want) {
			t.Fatal("missing audit", want)
		}
	}
}
