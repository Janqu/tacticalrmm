package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAgentEnrollmentPostgres(t *testing.T) {
	if os.Getenv("TRMM_ENROLLMENT_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_ENROLLMENT_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	schema := fmt.Sprintf("enrollment_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	sqlText := strings.ReplaceAll(string(sql), "public", schema)
	if err := tx.Exec(sqlText).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO clients_client (id,name,block_policy_inheritance,failing_checks) VALUES (1,'Local enrollment test',false,'{}')`,
		`INSERT INTO clients_site (id,name,client_id,block_policy_inheritance,failing_checks) VALUES (1,'Allowed',1,false,'{}'),(2,'Denied',1,false,'{}')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Exec("ALTER TABLE accounts_role ADD COLUMN can_view_mdm boolean NOT NULL DEFAULT false, ADD COLUMN can_manage_mdm boolean NOT NULL DEFAULT false, ADD COLUMN can_manage_usb boolean NOT NULL DEFAULT false, ADD COLUMN can_remote_input boolean DEFAULT true, ADD COLUMN can_remote_clipboard boolean DEFAULT true").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Create(&accounts.Role{ID: 7, Name: "Scoped", CanInstallAgents: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(7,1)").Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx}
	p := &accounts.Principal{User: accounts.User{Username: "test-installer"}, Role: &accounts.Role{ID: 7, CanInstallAgents: true}}
	app := fiber.New(fiber.Config{ErrorHandler: func(c fiber.Ctx, err error) error {
		if e, ok := err.(*fiber.Error); ok {
			return c.Status(e.Code).SendString(e.Message)
		}
		return c.Status(500).SendString(err.Error())
	}})
	s.Login.SecretKey = strings.Repeat("test-secret-", 4)
	s.AgentAPIURL = "http://localhost:8088"
	s.LatestAgentVersion = "2.11.1-qdt16"
	artifacts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/2.11.1-qdt16/manifest.json" {
			fmt.Fprintf(w, `{"version":"2.11.1-qdt16","artifacts":[{"file":"qdt-rmm-agent-linux-amd64","sha256":"%s"}]}`, strings.Repeat("ab", 32))
			return
		}
		if r.Method == http.MethodHead && r.URL.Path == "/2.11.1-qdt16/qdt-rmm-agent-linux-amd64" {
			w.Header().Set("Content-Length", "128")
			return
		}
		http.NotFound(w, r)
	}))
	defer artifacts.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = artifacts.Client().Transport
	defer func() { http.DefaultTransport = transport }()
	s.AgentArtifactBaseURL = artifacts.URL + "/2.11.1-qdt16"
	p.User.ID = 42
	app.Post("/generate/", func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() }, require("can_install_agents"), s.agentInstaller)
	for _, tc := range []struct{ site, client, hours, status int }{
		{1, 1, 1, 200}, {1, 1, 25, 200}, {1, 1, 168, 200}, {1, 1, 720, 200},
		{1, 1, 0, 400}, {1, 1, -1, 400}, {1, 1, 721, 400},
		{2, 1, 1, 403}, {1, 2, 1, 400},
	} {
		before := time.Now().Unix()
		payload := fmt.Sprintf(`{"installMethod":"manual","site":%d,"client":%d,"expires":%d,"agenttype":"server","plat":"linux","goarch":"amd64"}`, tc.site, tc.client, tc.hours)
		req := httptest.NewRequest("POST", "/generate/", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Fatalf("installer status got %d want %d", res.StatusCode, tc.status)
		}
		if tc.status == 200 {
			var output map[string]string
			if json.Unmarshal(body, &output) != nil || !strings.Contains(output["cmd"], "-m installui") || strings.Contains(output["cmd"], "-auth") || output["token"] == "" || output["url"] != s.AgentArtifactBaseURL+"/qdt-rmm-agent-linux-amd64" {
				t.Fatal("invalid installer response")
			}
			scope, err := verifyInstaller(output["token"], s.Login.SecretKey, time.Now())
			if err != nil || scope.Site != 1 || scope.User != 42 {
				t.Fatal("invalid generated scope")
			}
			if scope.Expires < before+int64(tc.hours)*3600 || scope.Expires > time.Now().Unix()+int64(tc.hours)*3600 {
				t.Fatalf("installer did not retain requested validity of %d hours", tc.hours)
			}
		}
	}
	app.Post("/", func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() }, requireEnrollment, s.enrollAgent)
	call := func(input map[string]json.RawMessage, want int) []byte {
		t.Helper()
		body, _ := json.Marshal(input)
		req := httptest.NewRequest("POST", "/", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("want %d got %d: %s", want, res.StatusCode, got)
		}
		return got
	}
	denied := enrollmentInput()
	denied["site"] = json.RawMessage(`2`)
	call(denied, 403)
	body := call(enrollmentInput(), 200)
	var response struct {
		PK    int64  `json:"pk"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatal(err)
	}
	if response.PK == 0 || len(response.Token) != 40 {
		t.Fatal("missing registration credentials")
	}
	agentUser, err := accounts.AuthenticateAgentToken(t.Context(), tx, "Token "+response.Token)
	if err != nil {
		t.Fatal(err)
	}
	if agentUser.AgentID == nil || *agentUser.AgentID != response.PK {
		t.Fatal("token does not belong to new agent")
	}
	call(enrollmentInput(), 409)
	var audits int64
	tx.Table("logs_auditlog").Count(&audits)
	if audits != 1 {
		t.Fatalf("audit count: %d", audits)
	}
	var days string
	if err := tx.Raw("SELECT run_time_days::text FROM winupdate_winupdatepolicy WHERE agent_id=?", response.PK).Scan(&days).Error; err != nil {
		t.Fatal(err)
	}
	if days != "{5,6}" {
		t.Fatalf("policy days: %s", days)
	}
	if err := tx.Exec(`ALTER TABLE logs_auditlog ADD CONSTRAINT reject_enrollment CHECK (false) NOT VALID`).Error; err != nil {
		t.Fatal(err)
	}
	failed := enrollmentInput()
	failed["agent_id"] = json.RawMessage(`"ZYXWVUTSRQPONMLKJIHGFEDCBAabcdefghi"`)
	call(failed, 500)
	for _, table := range []string{"agents_agent", "accounts_user", "authtoken_token", "winupdate_winupdatepolicy"} {
		var count int64
		if err := tx.Table(table).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("partial enrollment in %s: %d", table, count)
		}
	}
}
