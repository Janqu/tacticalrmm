package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt in with a disposable local PostgreSQL container. Only newly created,
// uniquely named databases and roles are changed, never the Compose database.
func TestPostgresUpgrade(t *testing.T) {
	container := os.Getenv("QDT_UPGRADE_TEST_CONTAINER")
	if container == "" {
		t.Skip("set QDT_UPGRADE_TEST_CONTAINER for disposable DB integration")
	}
	host, err := localDockerHost()
	if err != nil {
		t.Fatal(err)
	}
	root := repository(t)
	original, err := buildUpgradeSQL(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"repeat_and_grants", "migration_failure", "grant_failure", "missing_baseline", "schema_drift"} {
		t.Run(scenario, func(t *testing.T) {
			psql := func(database, sql string, atomic, success bool) string {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				args := []string{"--host", host, "exec", "-i", container, "psql", "-X", "--host=/var/run/postgresql", "-U", "postgres", "-d", database, "--set=ON_ERROR_STOP=1", "--tuples-only", "--no-align"}
				if atomic {
					args = append(args, "--single-transaction")
				}
				cmd := exec.CommandContext(ctx, "docker", append(args, "-f", "-")...)
				cmd.Env, cmd.Stdin = dockerEnvironment(), strings.NewReader(sql)
				output, err := cmd.Output()
				if (err == nil) != success {
					t.Fatalf("psql success=%v, want %v: %v", err == nil, success, err)
				}
				return strings.TrimSpace(string(output))
			}
			db := fmt.Sprintf("qdt_upgrade_test_%d", time.Now().UnixNano())
			role := db + "_app"
			psql("postgres", "CREATE DATABASE "+db+";", false, true)
			t.Cleanup(func() {
				psql("postgres", "DROP DATABASE IF EXISTS "+db+" WITH (FORCE);", false, true)
				psql("postgres", "DROP ROLE IF EXISTS "+role+";", false, true)
			})
			psql("postgres", "CREATE ROLE "+role+" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;", false, true)
			for _, name := range []string{"000_initial.sql", "001_mesh_sync.sql", "002_script_note_completion.sql", "004_matrix_delivery_queue.sql", "005_task_dispatch.sql"} {
				psql(db, read(t, filepath.Join(root, "api/go/migrations", name)), false, true)
			}
			psql(db, "INSERT INTO clients_client(name,block_policy_inheritance,failing_checks) VALUES('existing customer',false,'{}'); INSERT INTO go_mesh_sync(id,generation,completed_generation) VALUES(1,7,3);", false, true)
			sql := strings.ReplaceAll(original, "ON DATABASE qdt_rmm TO qdt_rmm", "ON DATABASE "+db+" TO "+role)
			sql = strings.ReplaceAll(sql, "TO qdt_rmm;", "TO "+role+";")
			check := func(query, want string) {
				t.Helper()
				if got := psql(db, query, false, true); got != want {
					t.Fatalf("query %s: got %q, want %q", query, got, want)
				}
			}
			switch scenario {
			case "repeat_and_grants":
				psql(db, sql, true, true)
				psql(db, sql, true, true)
				check("SELECT rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication FROM pg_roles WHERE rolname='"+role+"';", "f")
				for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
					for _, table := range existingColumns {
						check("SELECT has_table_privilege('"+role+"','"+table[0]+"','"+privilege+"');", "t")
					}
				}
				psql(db, "SET ROLE "+role+"; INSERT INTO clients_client(name,block_policy_inheritance,failing_checks) VALUES('application write',false,'{}'); UPDATE go_mesh_sync SET generation=8 WHERE id=1;", false, true)
				psql(db, "CREATE TABLE upgrade_future_grant(id bigserial PRIMARY KEY);", false, true)
				psql(db, "SET ROLE "+role+"; INSERT INTO upgrade_future_grant DEFAULT VALUES;", false, true)
				check("SELECT name FROM clients_client ORDER BY id LIMIT 1;", "existing customer")
				check("SELECT generation||':'||completed_generation FROM go_mesh_sync;", "8:3")
				// Migration 109 survived the double apply: one boolean column, false by default, writable by the app role.
				check("SELECT data_type||':'||is_nullable||':'||column_default FROM information_schema.columns WHERE table_name='accounts_role' AND column_name='can_send_device_messages';", "boolean:NO:false")
				check("SELECT has_column_privilege('"+role+"','accounts_role','can_send_device_messages','UPDATE');", "t")
			case "migration_failure", "grant_failure":
				marker := "CREATE TABLE IF NOT EXISTS qdt_inventory_digest_claim"
				if scenario == "grant_failure" {
					marker = "GRANT USAGE ON SCHEMA public TO " + role + ";"
				}
				if !strings.Contains(sql, marker) {
					t.Fatal("failure injection marker missing")
				}
				psql(db, strings.Replace(sql, marker, "SELECT 1/0;\n"+marker, 1), true, false)
				for _, table := range existingColumns {
					check("SELECT to_regclass('"+table[0]+"') IS NULL;", "t")
				}
				check("SELECT count(*) FROM information_schema.columns WHERE table_name='checks_check' AND column_name='hardware_config';", "0")
				check("SELECT has_table_privilege('"+role+"','clients_client','SELECT');", "f")
			case "missing_baseline":
				psql(db, "DROP TABLE go_mesh_sync;", false, true)
				psql(db, sql, true, false)
				check("SELECT to_regclass('qdt_email_delivery_queue') IS NULL;", "t")
			case "schema_drift":
				psql(db, "CREATE TABLE qdt_email_delivery_queue(alert_id text); INSERT INTO qdt_email_delivery_queue VALUES('preserve drifted data');", false, true)
				psql(db, sql, true, false)
				check("SELECT alert_id FROM qdt_email_delivery_queue;", "preserve drifted data")
				check("SELECT to_regclass('qdt_inventory_digest_claim') IS NULL;", "t")
			}
			if scenario != "repeat_and_grants" {
				check("SELECT name FROM clients_client;", "existing customer")
				if scenario != "missing_baseline" {
					check("SELECT generation||':'||completed_generation FROM go_mesh_sync;", "7:3")
				}
			}
		})
	}
}
