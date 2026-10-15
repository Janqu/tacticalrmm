package httpapi

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPolicySyncEnqueueAndProcessPostgres(t *testing.T) {
	if os.Getenv("TRMM_POLICY_SYNC_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_POLICY_SYNC_TEST_POSTGRES=1 for disposable local PostgreSQL")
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
	schema := fmt.Sprintf("policy_sync_test_%d", time.Now().UnixNano())
	migration, err := os.ReadFile("../../migrations/034_policy_sync.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"CREATE SCHEMA " + schema, "SET LOCAL search_path TO " + schema,
		`CREATE TABLE clients_client(id bigint PRIMARY KEY,name text,alert_template_id bigint,server_policy_id bigint,workstation_policy_id bigint,block_policy_inheritance bool DEFAULT false)`,
		`CREATE TABLE clients_site(id bigint PRIMARY KEY,name text,client_id bigint,alert_template_id bigint,server_policy_id bigint,workstation_policy_id bigint,block_policy_inheritance bool DEFAULT false)`,
		`CREATE TABLE agents_agent(id bigint PRIMARY KEY,agent_id text,hostname text,site_id bigint,monitoring_type text,policy_id bigint,alert_template_id bigint,block_policy_inheritance bool DEFAULT false)`,
		`CREATE TABLE automation_policy(id bigint PRIMARY KEY,active bool,enforced bool,alert_template_id bigint)`,
		`CREATE TABLE automation_policy_excluded_agents(policy_id bigint,agent_id bigint)`,
		`CREATE TABLE automation_policy_excluded_sites(policy_id bigint,site_id bigint)`,
		`CREATE TABLE automation_policy_excluded_clients(policy_id bigint,client_id bigint)`,
		`CREATE TABLE core_coresettings(id bigint PRIMARY KEY,alert_template_id bigint,server_policy_id bigint,workstation_policy_id bigint)`,
		`CREATE TABLE alerts_alerttemplate(id bigint PRIMARY KEY,is_active bool,exclude_workstations bool,exclude_servers bool)`,
		`CREATE TABLE alerts_alerttemplate_excluded_agents(alerttemplate_id bigint,agent_id bigint)`,
		`CREATE TABLE alerts_alerttemplate_excluded_sites(alerttemplate_id bigint,site_id bigint)`,
		`CREATE TABLE alerts_alerttemplate_excluded_clients(alerttemplate_id bigint,client_id bigint)`,
		`INSERT INTO clients_client(id,name) VALUES(1,'Client')`,
		`INSERT INTO clients_site(id,name,client_id,alert_template_id) VALUES(11,'Visible',1,92),(12,'Hidden',1,NULL)`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id,monitoring_type) VALUES(21,'agent-visible','Visible',11,'server'),(22,'agent-hidden','Hidden',12,'server')`,
		`INSERT INTO core_coresettings(id,alert_template_id) VALUES(1,91)`,
		`INSERT INTO alerts_alerttemplate VALUES(91,true,false,false),(92,true,false,false)`,
		string(migration),
	} {
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(sql, err)
		}
	}
	s := &Server{DB: tx}
	if ran, err := s.ProcessPolicySync(t.Context()); err != nil || ran {
		t.Fatalf("empty queue: %v %v", ran, err)
	}
	if err := enqueuePolicySync(tx); err != nil {
		t.Fatal(err)
	}
	if ran, err := s.ProcessPolicySync(t.Context()); err != nil || !ran {
		t.Fatalf("sync: %v %v", ran, err)
	}
	if ran, err := s.ProcessPolicySync(t.Context()); err != nil || ran {
		t.Fatalf("duplicate sync: %v %v", ran, err)
	}
	chosen := func(id, want int64) {
		t.Helper()
		var value int64
		if err := tx.Table("agents_agent").Select("COALESCE(alert_template_id,0)").Where("id=?", id).Scan(&value).Error; err != nil || value != want {
			t.Fatalf("agent %d: got %d want %d: %v", id, value, want, err)
		}
	}
	chosen(21, 92)
	chosen(22, 91)
}
