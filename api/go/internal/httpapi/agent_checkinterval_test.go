package httpapi

import (
	"encoding/json"
	"testing"

	"gorm.io/gorm"
)

// Uses the real-token, isolated-schema fixture in TestAgentStatusPostgres.
func testAgentCheckInterval(t *testing.T, db *gorm.DB, id int64, agentID, token, otherToken string, call func(string, string, string, string, int) []byte) {
	t.Helper()
	// Only policy IDs are read from settings; shadow this otherwise unrelated table.
	for _, q := range []string{
		`CREATE TEMP TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int) ON COMMIT DROP`,
		`INSERT INTO core_coresettings(id) VALUES(1)`,
		`INSERT INTO automation_policy(id,name,active,enforced) VALUES(91,'Interval policy',true,false)`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	path := "/api/v3/" + agentID + "/checkinterval/"
	call("GET", path, "", otherToken, 404)
	call("GET", path, "", "", 401)
	check := func(want int) {
		t.Helper()
		got, err := effectiveAgentCheckInterval(db, id, agentID)
		if err != nil || got != want {
			t.Fatalf("interval=%d want %d: %v", got, want, err)
		}
		var response struct {
			Agent    int64 `json:"agent"`
			Interval int   `json:"check_interval"`
		}
		if err := json.Unmarshal(call("GET", path, "", token, 200), &response); err != nil {
			t.Fatal(err)
		}
		if response.Agent != id || response.Interval < want+1 || response.Interval > want+60 {
			t.Fatalf("interval response: %+v", response)
		}
	}
	check(120)
	insertCheck := func(checkID int, agent, policy any, interval int, ip string) {
		t.Helper()
		err := db.Exec(`INSERT INTO checks_check(id,agent_id,policy_id,check_type,ip,run_interval,overridden_by_policy,email_alert,text_alert,dashboard_alert,fails_b4_alert,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy)
 VALUES(?,?,?,'ping',?,?,false,false,false,false,1,false,false,false)`, checkID, agent, policy, ip, interval).Error
		if err != nil {
			t.Fatal(err)
		}
	}
	insertCheck(71, id, nil, 30, "192.0.2.1")
	check(30)
	insertCheck(72, id, nil, 5, "192.0.2.2")
	check(15)
	if err := db.Exec("DELETE FROM checks_check WHERE id IN (71,72)").Error; err != nil {
		t.Fatal(err)
	}
	insertCheck(73, nil, 91, 20, "192.0.2.3")
	if err := db.Exec("UPDATE clients_site SET workstation_policy_id=91 WHERE id=1").Error; err != nil {
		t.Fatal(err)
	}
	check(20)
	if err := db.Exec("UPDATE agents_agent SET block_policy_inheritance=true WHERE id=?", id).Error; err != nil {
		t.Fatal(err)
	}
	check(120)
	if err := db.Exec("UPDATE agents_agent SET check_interval=0 WHERE id=?", id).Error; err != nil {
		t.Fatal(err)
	}
	check(15)
}
