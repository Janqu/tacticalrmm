package httpapi

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestDetailAppliedPoliciesBatchPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`ALTER TABLE automation_policy ADD COLUMN name text, ADD COLUMN created_time timestamptz, ADD COLUMN modified_time timestamptz`)
	exec(`ALTER TABLE automation_policy_excluded_agents ADD COLUMN id bigint`)
	exec(`INSERT INTO automation_policy(id,name,active,enforced) VALUES (6,'Client policy',true,false)`)
	exec(`UPDATE agents_agent SET policy_id=5 WHERE id=21`)
	exec(`UPDATE clients_client SET server_policy_id=6 WHERE id=1`)
	exec(`UPDATE core_coresettings SET server_policy_id=5`)
	queries := 0
	if err := db.Callback().Query().Before("gorm:query").Register("test:policy_batch", func(tx *gorm.DB) {
		if tx.Statement.Table == "automation_policy p" || tx.Statement.Table == "p" {
			queries++
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Callback().Query().Remove("test:policy_batch") })
	check := func(want map[string]int64) {
		t.Helper()
		queries = 0
		got, err := detailAppliedPolicies(db, 21)
		if err != nil {
			t.Fatal(err)
		}
		if queries != 1 {
			t.Fatalf("policy queries=%d, want 1", queries)
		}
		for _, key := range []string{"agent_policy", "site_policy", "client_policy", "default_policy"} {
			id, exists := want[key]
			if !exists {
				if got[key] != nil {
					t.Fatalf("%s should be null: %v", key, got[key])
				}
			} else if policy, ok := got[key].(AutomationPolicyRow); !ok || policy.ID != id {
				t.Fatalf("%s=%v want policy %d", key, got[key], id)
			}
		}
	}
	check(map[string]int64{"agent_policy": 5, "site_policy": 5, "client_policy": 6, "default_policy": 5})
	exec(`UPDATE agents_agent SET block_policy_inheritance=true WHERE id=21`)
	check(map[string]int64{"agent_policy": 5})
	exec(`UPDATE agents_agent SET block_policy_inheritance=false WHERE id=21`)
	exec(`INSERT INTO automation_policy_excluded_agents(policy_id,agent_id) VALUES(5,21)`)
	check(map[string]int64{"client_policy": 6})
	exec(`DELETE FROM automation_policy WHERE id=6`)
	if _, err := detailAppliedPolicies(db, 21); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("missing policy: %v", err)
	}
}
