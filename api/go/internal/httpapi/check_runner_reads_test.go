package httpapi

import (
	"encoding/json"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"testing"
)

func testAgentCheckRunner(t *testing.T, db *gorm.DB, id int64, agentID, token, otherToken string, call func(string, string, string, string, int) []byte) {
	t.Helper()
	for _, q := range []string{
		`DELETE FROM checks_check`,
		`UPDATE agents_agent SET block_policy_inheritance=false,check_interval=120,plat='windows'`,
		`UPDATE automation_policy SET enforced=true WHERE id=91`,
		`INSERT INTO scripts_script(id,name,shell,script_type,favorite,script_body,script_hash,code_base64,default_timeout,hidden,run_as_user,env_vars,supported_platforms) VALUES(81,'Test','cmd','userdefined',false,'echo {{greeting}}','hash','',30,false,false,ARRAY['STATIC=yes'],ARRAY['windows'])`,
		`INSERT INTO scripts_scriptsnippet(name,code,"desc",shell) VALUES('greeting','hello','','cmd')`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	insert := func(pk int, agent, policy, script any, kind, ip string, interval int) {
		t.Helper()
		if err := db.Exec(`INSERT INTO checks_check(id,agent_id,policy_id,script_id,check_type,ip,run_interval,overridden_by_policy,email_alert,text_alert,dashboard_alert,fails_b4_alert,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy,script_args,env_vars) VALUES(?,?,?,?,?,?,?,false,false,false,false,1,false,false,false,ARRAY['{{agent.hostname}}'],ARRAY['HOST={{agent.hostname}}'])`, pk, agent, policy, script, kind, ip, interval).Error; err != nil {
			t.Fatal(err)
		}
	}
	insert(101, id, nil, nil, "ping", "192.0.2.1", 5)
	insert(102, nil, 91, nil, "ping", "192.0.2.1", 30)
	insert(103, id, nil, 81, "script", "", 120)
	checkURL := "/api/v3/" + agentID + "/checkrunner/"
	forceURL := "/api/v3/" + agentID + "/runchecks/"
	for _, path := range []string{checkURL, forceURL} {
		call("GET", path, "", otherToken, 404)
		call("GET", path, "", "", 401)
	}
	read := func(path string, want int) []map[string]any {
		t.Helper()
		var out struct {
			Agent  int64            `json:"agent"`
			Checks []map[string]any `json:"checks"`
		}
		if err := json.Unmarshal(call("GET", path, "", token, 200), &out); err != nil {
			t.Fatal(err)
		}
		if out.Agent != id || len(out.Checks) != want {
			t.Fatalf("runner response agent=%d checks=%d want=%d", out.Agent, len(out.Checks), want)
		}
		for _, row := range out.Checks {
			if _, ok := row["policy"]; ok {
				t.Fatal("excluded serializer field leaked")
			}
		}
		return out.Checks
	}
	rows := read(checkURL, 2)
	for _, row := range rows {
		if row["id"] == float64(101) {
			t.Fatal("overridden check dispatched")
		}
	}
	for _, row := range rows {
		if row["id"] == float64(103) {
			script := row["script"].(map[string]any)
			if script["code"] != "echo hello" || script["script_hash"] != "hash" {
				t.Fatalf("script serialization: %v", script)
			}
			args := row["script_args"].([]any)
			env := row["env_vars"].([]any)
			if len(args) != 1 || args[0] != "enrollment-test" || len(env) != 1 || env[0] != "HOST=enrollment-test" {
				t.Fatalf("script expansion: %v %v", args, env)
			}
		}
	}
	// Checks sharing a script reuse it within one response.
	var record struct{ Payload json.RawMessage }
	if err := db.Raw("SELECT to_jsonb(ch) AS payload FROM checks_check ch WHERE id=103").Scan(&record).Error; err != nil {
		t.Fatal(err)
	}
	payload := record.Payload
	scripts := newRunnerScripts()
	if _, err := runnerCheckPayloadCached(db, id, payload, scripts); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE scripts_script SET script_body='changed' WHERE id=81").Error; err != nil {
		t.Fatal(err)
	}
	cached, err := runnerCheckPayloadCached(db, id, payload, scripts)
	fresh, freshErr := runnerCheckPayload(db, id, payload)
	if err != nil || freshErr != nil || cached["script"].(fiber.Map)["code"] != "echo hello" || fresh["script"].(fiber.Map)["code"] != "changed" {
		t.Fatalf("script cache: %v %v %v %v", cached["script"], fresh["script"], err, freshErr)
	}
	if err := db.Exec("UPDATE scripts_script SET script_body='echo {{greeting}}' WHERE id=81").Error; err != nil {
		t.Fatal(err)
	}
	if interval, err := effectiveAgentCheckInterval(db, id, agentID); err != nil || interval != 30 {
		t.Fatalf("overridden interval not excluded: %d %v", interval, err)
	}
	if err := db.Exec(`INSERT INTO checks_checkresult(agent_id,assigned_check_id,status,last_run,fail_count) VALUES(?,102,'passing',now(),0),(?,103,'passing',now(),0)`, id, id).Error; err != nil {
		t.Fatal(err)
	}
	read(checkURL, 0)
	read(forceURL, 2)
	if err := db.Exec(`UPDATE checks_checkresult SET last_run=now()-interval '31 seconds' WHERE assigned_check_id=102`).Error; err != nil {
		t.Fatal(err)
	}
	rows = read(checkURL, 1)
	if rows[0]["id"] != float64(102) {
		t.Fatal("wrong due check")
	}
	if err := db.Exec(`UPDATE agents_agent SET block_policy_inheritance=true WHERE id=?`, id).Error; err != nil {
		t.Fatal(err)
	}
	rows = read(forceURL, 2)
	found := false
	for _, row := range rows {
		if row["id"] == float64(101) {
			found = true
		}
	}
	if !found {
		t.Fatal("direct check not restored")
	}
}
