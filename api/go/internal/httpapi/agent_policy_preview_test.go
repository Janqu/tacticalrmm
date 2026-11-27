package httpapi

import (
	"database/sql"
	"gorm.io/gorm"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPolicyPreviewAuthentication(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	response, err := app.Test(httptest.NewRequest("GET", "/agents/example/policy-preview/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal(response.StatusCode)
	}
}

func TestPolicyPreviewPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	addJobAgent(t, db, 1, "windows", "amd64", "2.11.0", time.Now())
	for _, query := range []string{
		`UPDATE agents_agent SET agent_id='preview',monitoring_type='server',block_policy_inheritance=false WHERE id=1`,
		`INSERT INTO automation_policy(id,name,active,enforced) VALUES(10,'global',true,false),(20,'customer',true,false),(30,'site',true,false),(40,'device',true,false)`,
		`UPDATE core_coresettings SET server_policy_id=10`,
		`UPDATE clients_client SET server_policy_id=20`,
		`UPDATE clients_site SET server_policy_id=30`,
		`UPDATE agents_agent SET policy_id=40 WHERE id=1`,
		`INSERT INTO winupdate_winupdatepolicy(id,policy_id,critical,important,run_time_frequency,run_time_day) VALUES(10,10,'ignore','ignore','daily',12),(20,20,'manual','manual','daily',15),(30,30,'approve','approve','daily',18)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func() patchPolicyPreview {
		t.Helper()
		var result patchPolicyPreview
		err := db.Transaction(func(tx *gorm.DB) error { var err error; result, err = previewAgentPolicy(tx, "preview"); return err }, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := read()
	if result.ParentPolicyID != 30 || result.Values["critical"] != "approve" || result.Sources["critical"] != "site" || len(result.Layers) != 4 {
		t.Fatalf("preview: %+v", result)
	}
	var count int64
	if err := db.Table("winupdate_winupdatepolicy").Where("agent_id=1").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("preview wrote defaults: %d %v", count, err)
	}
	if err := db.Exec(`INSERT INTO winupdate_winupdatepolicy(id,agent_id,critical,important,moderate,low,other,reboot_after_install,run_time_frequency,reprocess_failed_inherit) VALUES(50,1,'manual','inherit','inherit','inherit','inherit','inherit','inherit',true)`).Error; err != nil {
		t.Fatal(err)
	}
	result = read()
	if result.Values["critical"] != "manual" || result.Sources["critical"] != "device_override" || result.Sources["important"] != "site" {
		t.Fatalf("override: %+v", result)
	}
	for _, query := range []string{`UPDATE clients_site SET block_policy_inheritance=true`, `UPDATE automation_policy SET active=false WHERE id=30`} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	result = read()
	if result.ParentPolicyID != 0 || result.Layers[1].Status != "inactive_or_excluded" || result.Layers[2].Status != "blocked" || result.Layers[3].Status != "blocked" {
		t.Fatalf("blocks: %+v", result)
	}
	for _, query := range []string{`UPDATE clients_site SET block_policy_inheritance=false`, `INSERT INTO automation_policy_excluded_agents(policy_id,agent_id) VALUES(20,1)`} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	result = read()
	if result.ParentPolicyID != 10 || result.Layers[2].Status != "inactive_or_excluded" {
		t.Fatalf("exclusion: %+v", result)
	}
	if err := db.Exec(`UPDATE agents_agent SET policy_id=10 WHERE id=1`).Error; err != nil {
		t.Fatal(err)
	}
	result = read()
	if result.Layers[3].Status != "duplicate" || result.Sources["important"] != "device" {
		t.Fatalf("duplicate: %+v", result)
	}
}
