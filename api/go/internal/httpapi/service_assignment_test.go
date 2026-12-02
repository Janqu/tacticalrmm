package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Runs after the RMM fixtures: agent context-agent-31 lives at site 31, check 8991 exists.
func testServiceAssignmentPostgres(t *testing.T, tx *gorm.DB, call func(string, string, string, string, int) []byte) {
	t.Helper()
	user := func(name string, superuser bool, role *int64) int64 {
		t.Helper()
		var id int64
		if err := tx.Raw(`INSERT INTO accounts_user (password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,role_id)
		VALUES ('',?,?,'','','',false,now(),true,false,false,false,'','',10,'',0,'','','','','',false,false,?) RETURNING id`, superuser, name, role).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	role := accounts.Role{Name: "Assign site 1", CanManageTickets: true}
	if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard").Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec(`INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,1)`, role.ID).Error; err != nil {
		t.Fatal(err)
	}
	alice, bob, carol := user("assign-alice", true, nil), user("assign-bob", false, &role.ID), user("assign-carol", true, nil)
	rules := fmt.Sprintf(`{"rules":[
		{"name":"Drucker","enabled":true,"keywords":[" DRUCKER "],"assignee_id":%d,"team":"Hardware"},
		{"name":"Aus","enabled":false,"assignee_id":%d},
		{"name":"Rotation","enabled":true,"round_robin":[%d,%d]}]}`, carol, carol, bob, alice)
	call("PUT", "/desk/assignment-rules/", `{"rules":[{"name":"Beides","assignee_id":1,"round_robin":[1]}]}`, "admin", 400)
	call("PUT", "/desk/assignment-rules/", rules, "limited", 403)
	call("PUT", "/desk/assignment-rules/", rules, "admin", 200)
	staff := func(extra string) serviceRecord {
		t.Helper()
		var r serviceRecord
		if err := json.Unmarshal(call("POST", "/desk/tickets/", `{"site_id":1,"title":"Ticket","body":"Body","status":"open","priority":"normal"`+extra+`}`, "admin", 201), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	assignee := func(r serviceRecord) int64 {
		if r.AssigneeID == nil {
			return 0
		}
		return *r.AssigneeID
	}
	// First match wins over the catch-all rotation; keyword match ignores case and finds the body.
	printer := staff(`,"body":"Der Drucker druckt nicht"`)
	if assignee(printer) != carol || printer.Team != "Hardware" || printer.AssigneeName != "assign-carol" {
		t.Fatalf("first-match rule not applied: %+v", printer)
	}
	var note string
	if err := tx.Table("go_service_comment").Select("body").Where("record_id=? AND NOT public AND author='system:assignment'", printer.ID).Scan(&note).Error; err != nil || !strings.Contains(note, "Regel „Drucker“") {
		t.Fatalf("assignment note missing: %q %v", note, err)
	}
	// Dry run shows the next rotation user and does not move the cursor.
	for range 2 {
		if preview := string(call("POST", "/desk/assignment-rules/test/", `{"site_id":1,"title":"Mail","channel":"email"}`, "admin", 200)); !strings.Contains(preview, `"name":"Rotation"`) || !strings.Contains(preview, fmt.Sprintf(`"id":%d`, bob)) {
			t.Fatalf("preview: %s", preview)
		}
	}
	if first, second := staff(""), staff(""); assignee(first) != bob || assignee(second) != alice {
		t.Fatalf("rotation order: %d %d", assignee(first), assignee(second))
	}
	// A manual assignee is never overridden and does not move the rotation.
	if manual := staff(fmt.Sprintf(`,"assignee_id":%d`, carol)); assignee(manual) != carol {
		t.Fatalf("manual assignee overridden: %+v", manual)
	}
	// RMM path at site 31: next in rotation is bob, who has no access there, so alice gets it.
	var agentID int64
	if err := tx.Table("agents_agent").Select("id").Where("agent_id='context-agent-31'").Scan(&agentID).Error; err != nil || agentID == 0 {
		t.Fatal("missing RMM fixture", err)
	}
	agent, err := readRow(tx, "agents_agent", agentID, false)
	if err != nil {
		t.Fatal(err)
	}
	alert := map[string]any{"agent_id": agentID, "assigned_check_id": 8991, "alert_type": "check", "message": "Assignment fixture", "severity": "warning", "alert_time": time.Now().UTC(), "resolved": false, "snoozed": false, "hidden": true}
	if err := tx.Table("alerts_alert").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(alert).Error; err != nil {
		t.Fatal(err)
	}
	alertID := int64(checkResultInt(alert["id"]))
	if err := syncServiceRMMTicket(tx, alertID, agent, map[string]any{"check_create_ticket": true}, "check", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var rmm serviceRecord
	if err := tx.Table("go_service_record r").Select("r.*").Joins("JOIN go_service_rmm_ticket l ON l.record_id=r.id").Where("l.alert_id=?", alertID).Take(&rmm).Error; err != nil {
		t.Fatal(err)
	}
	if assignee(rmm) != alice {
		t.Fatalf("RMM ticket not assigned past user without site access: %+v", rmm.AssigneeID)
	}
	if next := staff(""); assignee(next) != bob {
		t.Fatalf("rotation cursor after skip: %d", assignee(next))
	}
}
