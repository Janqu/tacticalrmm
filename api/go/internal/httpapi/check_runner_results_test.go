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

func TestCheckResultsPostgres(t *testing.T) {
	if os.Getenv("TRMM_CHECK_RESULTS_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_CHECK_RESULTS_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	schema := fmt.Sprintf("check_results_test_%d", time.Now().UnixNano())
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
		`ALTER TABLE checks_check ADD COLUMN hardware_config jsonb NOT NULL DEFAULT '{}'::jsonb`,
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Status test',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Local',1,false,'{}')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerCheckResults(app)
	app.Post("/enroll/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "test-installer", IsSuperuser: true}})
		return c.Next()
	}, s.enrollAgent)
	lastLimitations := ""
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
		lastLimitations = res.Header.Get("X-QDT-Migration-Limitations")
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
	exec := func(query string, args ...any) {
		t.Helper()
		if err := tx.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TEMP TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int) ON COMMIT DROP`)
	exec(`INSERT INTO core_coresettings(id) VALUES(1)`)
	exec(`INSERT INTO checks_check(id,agent_id,check_type,disk,run_interval,overridden_by_policy,email_alert,text_alert,dashboard_alert,fails_b4_alert,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy,error_threshold,alert_severity)
 VALUES(71,?,'diskspace','/',120,false,false,false,true,2,false,false,false,10,'warning'),(72,?,'diskspace','/',120,false,false,false,true,1,false,false,false,10,'warning')`, agents[0].PK, agents[1].PK)
	path := "/api/v3/checkrunner/"
	payload := func(check int, agentID string, percent int) string {
		return fmt.Sprintf(`{"id":%d,"agent_id":%q,"exists":true,"percent_used":%d,"more_info":"test result"}`, check, agentID, percent)
	}
	call("PATCH", path, payload(71, ids[0], 99), "", 401)
	call("PATCH", path, payload(71, ids[1], 99), agents[0].Token, 404)
	call("PATCH", path, payload(72, ids[0], 99), agents[0].Token, 404)
	count := func(table, where string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := tx.Table(table).Where(where, args...).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("checks_checkresult", "true") != 0 {
		t.Fatal("denied result created")
	}
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	if count("alerts_alert", "true") != 0 {
		t.Fatal("alert before threshold")
	}
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	if count("alerts_alert", "assigned_check_id=71 AND resolved=false AND hidden=false AND severity='error'") != 1 {
		t.Fatal("missing visible failing alert")
	}
	if count("checks_checkresult", "assigned_check_id=71 AND fail_count=2 AND status='failing'") != 1 {
		t.Fatal("failure count lost")
	}
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	if count("alerts_alert", "true") != 1 {
		t.Fatal("duplicate alert")
	}
	exec("UPDATE alerts_alert SET snoozed=true,snooze_until=NOW()+interval '1 hour'")
	call("PATCH", path, payload(71, ids[0], 10), agents[0].Token, 200)
	if count("alerts_alert", "resolved=true AND resolved_on IS NOT NULL AND snoozed=false AND snooze_until IS NULL") != 1 {
		t.Fatal("recovery did not clear snooze")
	}
	if count("checks_checkresult", "assigned_check_id=71 AND fail_count=0 AND status='passing'") != 1 {
		t.Fatal("recovery state incorrect")
	}
	if count("checks_checkhistory", "check_id=71") != 4 {
		t.Fatal("history missing")
	}
	// Configured external delivery is visible but never marked delivered or silently discarded.
	exec("UPDATE checks_check SET email_alert=true WHERE id=71")
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	if lastLimitations != "check-notification-and-remediation-dispatch" {
		t.Fatal("missing migration limitation response header")
	}
	if count("logs_debuglog", "message LIKE 'QDT Go migration:%'") != 1 {
		t.Fatal("missing or duplicated migration warning")
	}
	if count("alerts_alert", "email_sent IS NOT NULL OR sms_sent IS NOT NULL") != 0 {
		t.Fatal("delivery falsely recorded")
	}
	// A failed history insert must roll back the result update and preserve open alert.
	exec(`ALTER TABLE checks_checkhistory ADD CONSTRAINT smoke_failure CHECK(y<>90) NOT VALID`)
	before := count("checks_checkhistory", "check_id=71")
	call("PATCH", path, payload(71, ids[0], 10), agents[0].Token, 500)
	if count("checks_checkhistory", "check_id=71") != before || count("checks_checkresult", "assigned_check_id=71 AND fail_count=3 AND status='failing'") != 1 || count("alerts_alert", "assigned_check_id=71 AND resolved=false") != 1 {
		t.Fatal("failed result transaction leaked writes")
	}
	exec(`ALTER TABLE checks_checkhistory DROP CONSTRAINT smoke_failure`)
	// Maintenance preserves the open alert and still stores passing result/history.
	exec("UPDATE agents_agent SET maintenance_mode=true WHERE id=?", agents[0].PK)
	call("PATCH", path, payload(71, ids[0], 10), agents[0].Token, 200)
	if count("alerts_alert", "assigned_check_id=71 AND resolved=false") != 1 {
		t.Fatal("maintenance unexpectedly resolved alert")
	}
	// Fresh agents inherit active templates without a materialized agent FK.
	exec("UPDATE agents_agent SET maintenance_mode=false,alert_template_id=NULL WHERE id=?", agents[0].PK)
	exec("UPDATE checks_check SET email_alert=false,dashboard_alert=false,fails_b4_alert=1 WHERE id=71")
	call("PATCH", path, payload(71, ids[0], 10), agents[0].Token, 200)
	for _, id := range []int{91, 92, 93} {
		exec(`INSERT INTO alerts_alerttemplate(id,name,is_active,action_type,action_timeout,resolved_action_type,resolved_action_timeout,check_dashboard_alert_severity,check_email_alert_severity,check_text_alert_severity,task_dashboard_alert_severity,task_email_alert_severity,task_text_alert_severity,check_always_alert)
   VALUES(?,'Inherited',true,'script',90,'script',90,ARRAY['info'],'{}','{}','{}','{}','{}',true)`, id)
	}
	exec("UPDATE clients_site SET alert_template_id=92 WHERE id=1")
	exec("ALTER TABLE core_coresettings ADD COLUMN alert_template_id integer")
	exec("UPDATE core_coresettings SET alert_template_id=91")
	exec("INSERT INTO automation_policy(id,name,active,enforced,alert_template_id) VALUES(91,'Alert policy',true,false,93)")
	exec("UPDATE agents_agent SET policy_id=91 WHERE id=?", agents[0].PK)
	choose := func(want int) {
		t.Helper()
		agent, err := readRow(tx, "agents_agent", agents[0].PK, false)
		if err != nil {
			t.Fatal(err)
		}
		template, err := effectiveCheckAlertTemplate(tx, agent)
		if err != nil || checkResultInt(template["id"]) != want {
			t.Fatalf("template got %v want %d err %v", template["id"], want, err)
		}
	}
	choose(93)
	exec("INSERT INTO alerts_alerttemplate_excluded_agents(alerttemplate_id,agent_id) VALUES(93,?)", agents[0].PK)
	choose(92)
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	if count("alerts_alert", "assigned_check_id=71 AND resolved=false AND hidden=true") != 1 {
		t.Fatal("severity filter ignored")
	}
	exec("UPDATE alerts_alerttemplate SET check_dashboard_alert_severity='{}' WHERE id=92")
	call("PATCH", path, payload(71, ids[0], 99), agents[0].Token, 200)
	if count("alerts_alert", "assigned_check_id=71 AND resolved=false AND hidden=false") != 1 {
		t.Fatal("empty severity filter must permit all severities")
	}
	exec("UPDATE alerts_alerttemplate SET is_active=false WHERE id=92")
	choose(91)
	exec("UPDATE alerts_alerttemplate SET exclude_workstations=true WHERE id=91")
	choose(0)
	hardwareCallbackIntegration(t, tx, agents[0].PK, ids[0], agents[0].Token)

}
