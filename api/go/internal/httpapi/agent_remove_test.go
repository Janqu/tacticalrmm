package httpapi

import (
	"context"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
)

func TestUninstallSupported(t *testing.T) {
	for _, plat := range []string{"windows", "linux", "darwin"} {
		if !uninstallSupported(plat) {
			t.Fatal(plat)
		}
	}
	if uninstallSupported("freebsd") || uninstallSupported("windows;evil") {
		t.Fatal("invalid platform accepted")
	}
}

func TestAgentUninstallAcknowledged(t *testing.T) {
	if !agentUninstallAcknowledged("ok") {
		t.Fatal("valid acknowledgement rejected")
	}
	for _, reply := range []any{nil, "OK", "uninstalling", map[string]any{"status": "ok"}} {
		if agentUninstallAcknowledged(reply) {
			t.Fatalf("invalid acknowledgement accepted: %#v", reply)
		}
	}
}

func TestAgentRemovalQueuePostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	url, _ := bulkPeer(t)
	f.s.NATS = &agentbus.Client{URL: url}
	f.s.AgentRemovalsEnabled = true

	if got := f.call("DELETE", "/agents/"+writeVisible+"/", "scoped-key", "", 200); got != `"win-host will now be uninstalled."` {
		t.Fatal(got)
	}
	if f.count("agents_agent", "id=21") != 1 {
		t.Fatal("agent deleted before worker")
	}
	if f.count("go_agent_removal", "stage='pending' AND agent_pk=21") != 1 {
		t.Fatal("removal not queued")
	}
	f.call("DELETE", "/agents/"+writeVisible+"/", "scoped-key", "", 200)
	if f.count("go_agent_removal", "true") != 1 {
		t.Fatal("duplicate removal intent")
	}

	// finishAgentRemoval is exercised without the session advisory lock so it
	// stays on the fixture transaction (search_path + uncommitted rows).
	var jobID int64
	if err := f.tx.Table("go_agent_removal").Select("id").Where("agent_pk=21").Scan(&jobID).Error; err != nil {
		t.Fatal(err)
	}
	job := agentRemoval{ID: jobID, AgentPK: 21, AgentID: writeVisible, Hostname: "win-host", Platform: "windows", RequestedBy: "scoped"}
	if err := finishAgentRemoval(f.tx, job); err != nil {
		t.Fatal(err)
	}
	if f.count("agents_agent", "id=21") != 0 || f.count("go_agent_removal", "stage='done'") != 1 {
		t.Fatal("finish did not delete agent")
	}

	// Rows left by the previous MeshCentral stage are completed locally and
	// repeated completion remains harmless.
	f.exec("UPDATE go_agent_removal SET stage='mesh' WHERE id=?", jobID)
	if err := completeLegacyAgentRemoval(f.tx, jobID); err != nil {
		t.Fatal(err)
	}
	if err := completeLegacyAgentRemoval(f.tx, jobID); err != nil {
		t.Fatal(err)
	}
	if f.count("go_agent_removal", "id=? AND stage='done'", jobID) != 1 || f.count("go_mesh_sync", "true") != 0 {
		t.Fatal("legacy mesh stage was not completed locally")
	}

	f.exec(`INSERT INTO qdt_snmp_snmpdevice (id, site_id, probe_agent_id, name) VALUES (1, 11, 23, 'switch')`)
	f.call("DELETE", "/agents/"+writeLinux+"/", "scoped-key", "", 409)
}

func TestAgentRemovalWorkerStatementsPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_AGENT_WRITES_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL test database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	t.Cleanup(func() { pool.Close() })
	for _, sql := range []string{
		`CREATE TEMP TABLE go_agent_removal (id bigint,agent_pk bigint,agent_id text,hostname text,platform text,mesh_node_id text,requested_by text,stage text,updated_at timestamptz)`,
		`INSERT INTO go_agent_removal VALUES (1,1,'test','test','windows','','test','pending','2000-01-01')`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: db}
	processed, err := s.ProcessAgentRemovals(context.Background())
	if !processed || err == nil || !strings.Contains(err.Error(), "agent removal requires NATS") {
		t.Fatalf("processed=%v error=%v", processed, err)
	}
	var updated bool
	if err := db.Raw(`SELECT updated_at > '2000-01-02'::timestamptz FROM go_agent_removal WHERE id=1`).Scan(&updated).Error; err != nil || !updated {
		t.Fatalf("timestamp update: %v %v", updated, err)
	}
	var locks int64
	if err := db.Raw(`SELECT count(*) FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory'`).Scan(&locks).Error; err != nil || locks != 0 {
		t.Fatalf("leaked locks=%d error=%v", locks, err)
	}
}
