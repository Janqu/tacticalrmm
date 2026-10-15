package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAgentStatusPostgres(t *testing.T) {
	if os.Getenv("TRMM_STATUS_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_STATUS_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	schema := fmt.Sprintf("status_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(strings.ReplaceAll(string(sql), "public", schema)).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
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
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerAgentCallbacks(app)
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
		if i == 0 {
			// Legacy installers may still send this field; native enrollment
			// accepts the payload but never creates a Mesh identity.
			input["mesh_node_id"] = json.RawMessage(`"legacy-node"`)
		}
		body, _ := json.Marshal(input)
		if err := json.Unmarshal(call("POST", "/enroll/", string(body), "", 200), &agents[i]); err != nil {
			t.Fatal(err)
		}
		if agents[i].Token == "" || agents[i].PK == 0 {
			t.Fatal("enrollment credentials missing")
		}
	}
	var meshNode string
	if err := tx.Table("agents_agent").Select("mesh_node_id").Where("id=?", agents[0].PK).Scan(&meshNode).Error; err != nil || meshNode != "" {
		t.Fatalf("native enrollment retained mesh identity %q: %v", meshNode, err)
	}
	path := "/api/v3/" + ids[0] + "/config/"
	var config map[string]any
	if err := json.Unmarshal(call("GET", path, "", agents[0].Token, 200), &config); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"checkin_hello", "checkin_agentinfo", "checkin_winsvc", "checkin_pubip", "checkin_disks", "checkin_sw", "checkin_wmi"} {
		if interval, ok := config[key].(float64); !ok || interval <= 0 {
			t.Fatalf("invalid interval %s: %v", key, config[key])
		}
	}
	if _, ok := config["checkin_syncmesh"]; ok {
		t.Fatal("native check-in config still schedules syncmesh")
	}
	call("GET", path, "", agents[1].Token, 404)
	call("GET", path, "", "", 401)
	call("GET", path, "", "unknown-token", 401)
	if err := tx.Exec("UPDATE agents_agent SET last_seen=NULL").Error; err != nil {
		t.Fatal(err)
	}
	// Payload identity must never override the authenticated account.
	call("POST", "/api/v3/checkin/", fmt.Sprintf(`{"agent_id":%q}`, ids[1]), agents[0].Token, 200)
	var seenCount int64
	if err := tx.Table("agents_agent").Where("id=? AND last_seen IS NOT NULL", agents[0].PK).Count(&seenCount).Error; err != nil || seenCount != 1 {
		t.Fatalf("own heartbeat missing: %v", err)
	}
	if err := tx.Table("agents_agent").Where("id=? AND last_seen IS NOT NULL", agents[1].PK).Count(&seenCount).Error; err != nil || seenCount != 0 {
		t.Fatalf("heartbeat crossed agents: %v", err)
	}
	for _, body := range []string{`{"software":[{"name":"Demo","version":"1"}]}`, fmt.Sprintf(`{"agent_id":%q,"software":[{"name":"Demo","version":"2"}]}`, ids[1])} {
		call("POST", "/api/v3/software/", body, agents[0].Token, 200)
	}
	var count int64
	if err := tx.Table("software_installedsoftware").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("duplicate/foreign software rows: %d %v", count, err)
	}
	var software string
	if err := tx.Raw("SELECT software::text FROM software_installedsoftware WHERE agent_id=?", agents[0].PK).Scan(&software).Error; err != nil {
		t.Fatal(err)
	}
	var rows []map[string]string
	if err := json.Unmarshal([]byte(software), &rows); err != nil || len(rows) != 1 || rows[0]["version"] != "2" {
		t.Fatalf("software update: %s %v", software, err)
	}
	for _, body := range []string{`{}`, `{"software":null}`, `{"software":{}}`, `{"software":[null]}`, `{"software":[42]}`, `{"software":[{"name":42}]}`} {
		call("POST", "/api/v3/software/", body, agents[0].Token, 400)
	}
	call("POST", "/api/v3/software/", `{"software":[]}`, agents[0].Token, 200)
	if err := tx.Raw("SELECT software::text FROM software_installedsoftware WHERE agent_id=?", agents[0].PK).Scan(&software).Error; err != nil || software != "[]" {
		t.Fatalf("empty software inventory: %s %v", software, err)
	}
	testAgentCheckInterval(t, tx, agents[0].PK, ids[0], agents[0].Token, agents[1].Token, call)
	testAgentCheckRunner(t, tx, agents[0].PK, ids[0], agents[0].Token, agents[1].Token, call)
	if err := tx.Exec("UPDATE accounts_user SET is_active=false WHERE agent_id=?", agents[0].PK).Error; err != nil {
		t.Fatal(err)
	}
	for _, route := range []struct{ method, path, body string }{{"GET", path, ""}, {"GET", "/api/v3/" + ids[0] + "/checkinterval/", ""}, {"GET", "/api/v3/" + ids[0] + "/checkrunner/", ""}, {"GET", "/api/v3/" + ids[0] + "/runchecks/", ""}, {"POST", "/api/v3/checkin/", "{}"}, {"POST", "/api/v3/software/", `{"software":[]}`}} {
		call(route.method, route.path, route.body, agents[0].Token, 401)
	}
}
