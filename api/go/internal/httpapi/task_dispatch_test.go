package httpapi

import (
	"bufio"
	"context"
	"fmt"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/ugorji/go/codec"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func taskDispatchPeer(t *testing.T, disconnect bool) (string, <-chan map[string]any) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	received := make(chan map[string]any, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprint(conn, "INFO {\"server_id\":\"fixture\",\"version\":\"2.10.0\",\"proto\":1,\"max_payload\":1048576}\r\n")
		reader := bufio.NewReader(conn)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			parts := strings.Fields(line)
			if len(parts) == 0 {
				continue
			}
			switch parts[0] {
			case "PING":
				fmt.Fprint(conn, "PONG\r\n")
			case "PUB":
				if len(parts) != 3 {
					return
				}
				n, err := strconv.Atoi(parts[2])
				if err != nil || n > 1<<20 {
					return
				}
				body := make([]byte, n+2)
				if _, err := io.ReadFull(reader, body); err != nil {
					return
				}
				payload := map[string]any{}
				handle := new(codec.MsgpackHandle)
				handle.RawToString = true
				if err := codec.NewDecoderBytes(body[:n], handle).Decode(&payload); err != nil {
					return
				}
				payload["subject"] = parts[1]
				received <- payload
				if disconnect {
					return
				}
			}
		}
	}()
	return "nats://" + listener.Addr().String(), received
}
func TestTaskDispatchDisabled(t *testing.T) {
	s := &Server{}
	if err := s.RunTaskDispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.enqueueCheckTasks(nil, 1, 1, "episode"); err != nil {
		t.Fatal(err)
	}
}
func TestTaskDispatchPostgres(t *testing.T) {
	if os.Getenv("TRMM_TASK_DISPATCH_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_TASK_DISPATCH_TEST_POSTGRES=1; only local fake NATS is used")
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
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("dispatch_test_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	for _, sql := range []string{
		`CREATE TABLE clients_client(id int PRIMARY KEY,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE clients_site(id int PRIMARY KEY,client_id int,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE agents_agent(id int PRIMARY KEY,agent_id text,hostname text,site_id int,plat text,monitoring_type text,policy_id int,block_policy_inheritance bool,maintenance_mode bool,last_seen timestamptz,offline_time int)`,
		`CREATE TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE accounts_user(id int,agent_id int,username text,is_active bool,is_staff bool,is_superuser bool,is_installer_user bool)`,
		`CREATE TABLE authtoken_token(user_id int,key text)`,
		`CREATE TABLE scripts_script(id int,supported_platforms text[])`,
		`CREATE TABLE checks_check(id int PRIMARY KEY,agent_id int,policy_id int,check_type text,disk text,ip text,svc_name text,script_id int,log_name text,event_id int)`,
		`CREATE TABLE checks_checkresult(agent_id int,assigned_check_id int,status text)`,
		`CREATE TABLE autotasks_automatedtask(id int PRIMARY KEY,agent_id int,policy_id int,assigned_check_id int,enabled bool,actions jsonb,task_supported_platforms text[])`,
		`INSERT INTO clients_client VALUES(1,false,NULL,NULL)`,
		`INSERT INTO clients_site VALUES(1,1,false,NULL,NULL)`,
		`INSERT INTO agents_agent VALUES(1,'agent-test','Host',1,'linux','server',NULL,false,false,now(),5),(2,'other-agent','Other',1,'linux','server',NULL,false,false,now(),5)`,
		`INSERT INTO core_coresettings VALUES(1,NULL,NULL)`,
		`INSERT INTO accounts_user VALUES(1,1,'agent-test',true,false,false,false)`,
		`INSERT INTO authtoken_token VALUES(1,'test-token')`,
		`INSERT INTO checks_check(id,agent_id,check_type,ip) VALUES(1,1,'ping','192.0.2.1'),(2,2,'ping','192.0.2.2')`,
		`INSERT INTO checks_checkresult VALUES(1,1,'failing')`,
		`INSERT INTO autotasks_automatedtask VALUES(1,1,NULL,1,true,'[{"type":"cmd","shell":"sh","command":"echo test","timeout":10}]',ARRAY['linux']),(2,2,NULL,1,true,'[]',ARRAY['linux']),(3,1,NULL,1,false,'[]',ARRAY['linux'])`,
	} {
		exec(sql)
	}
	migration, err := os.ReadFile("../../migrations/005_task_dispatch.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	confirmation, err := os.ReadFile("../../migrations/054_remediation_confirmation.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(confirmation))
	limitsMigration, err := os.ReadFile("../../deploy/remediation-limits.sql")
	if err != nil {
		t.Fatal(err)
	}
	// Already inside an isolated transaction; retain its ownership.
	exec(strings.ReplaceAll(strings.ReplaceAll(string(limitsMigration), "BEGIN;", ""), "COMMIT;", ""))
	exec(`UPDATE autotasks_automatedtask SET remediation_max_24h=100,remediation_cooldown_minutes=0`)

	s := &Server{DB: tx, TaskDispatchEnabled: true}
	enqueue := func(episode string) {
		t.Helper()
		if err := s.enqueueCheckTasks(tx, 1, 1, episode); err != nil {
			t.Fatal(err)
		}
	}
	state := func(episode, want string) {
		t.Helper()
		var got string
		if err := tx.Table("qdt_task_dispatch").Select("state").Where("episode_key=?", episode).Scan(&got).Error; err != nil || got != want {
			t.Fatalf("%s state=%s want=%s %v", episode, got, want, err)
		}
	}
	dispatch := func() {
		t.Helper()
		if err := s.dispatchOneTask(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	enqueue("one")
	enqueue("one")
	var count int64
	if err := tx.Table("qdt_task_dispatch").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("dedup/scoping %d %v", count, err)
	}
	if err := s.enqueueCheckTasks(tx, 1, 2, "foreign"); err != nil {
		t.Fatal(err)
	}
	url, received := taskDispatchPeer(t, false)
	s.NATS = &agentbus.Client{URL: url}
	dispatch()
	state("one", "published")
	select {
	case payload := <-received:
		if payload["func"] != "remediate" || checkResultInt(payload["taskpk"]) != 1 || payload["subject"] != "agent-test" || payload["payload"] == nil {
			t.Fatalf("wire payload %v", payload)
		}
	case <-time.After(time.Second):
		t.Fatal("missing publication")
	}
	dispatch()
	select {
	case <-received:
		t.Fatal("duplicate dispatch")
	default:
	}
	// Confirmed completion must not release the execution budget or cooldown.
	exec(`UPDATE qdt_task_dispatch SET state='succeeded',started_at=now(),task_finished_at=now(),verified_at=now(),verification_status='passing' WHERE episode_key='one'`)
	exec(`UPDATE autotasks_automatedtask SET remediation_max_24h=1 WHERE id=1`)
	enqueue("budget")
	dispatch()
	state("budget", "cancelled")
	exec(`UPDATE autotasks_automatedtask SET remediation_max_24h=100,remediation_cooldown_minutes=30 WHERE id=1`)
	enqueue("cooldown")
	dispatch()
	state("cooldown", "cancelled")
	exec(`UPDATE autotasks_automatedtask SET remediation_cooldown_minutes=0,remediation_start_hour=1,remediation_end_hour=1 WHERE id=1`)
	enqueue("window")
	dispatch()
	state("window", "cancelled")
	exec(`UPDATE autotasks_automatedtask SET remediation_start_hour=0,remediation_end_hour=24 WHERE id=1`)
	enqueue("two")
	s.TaskDispatchEnabled = false
	if err := s.cancelCheckTasks(tx, 1, 1); err != nil {
		t.Fatal(err)
	}
	state("two", "cancelled")
	s.TaskDispatchEnabled = true
	enqueue("three")
	url, received = taskDispatchPeer(t, true)
	s.NATS = &agentbus.Client{URL: url}
	dispatch()
	state("three", "uncertain")
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("ambiguous send did not reach mock")
	}
	dispatch()
	state("three", "uncertain")
	enqueue("offline")
	exec(`UPDATE agents_agent SET last_seen=now()-interval '1 hour' WHERE id=1`)
	dispatch()
	state("offline", "cancelled")
	exec(`UPDATE agents_agent SET last_seen=now() WHERE id=1`)
	enqueue("expired")
	exec(`UPDATE qdt_task_dispatch SET expires_at=now()-interval '1 second' WHERE episode_key='expired'`)
	dispatch()
	state("expired", "failed")
	enqueue("disabled")
	exec(`UPDATE autotasks_automatedtask SET enabled=false WHERE id=1`)
	dispatch()
	state("disabled", "cancelled")
	exec(`UPDATE autotasks_automatedtask SET enabled=true WHERE id=1`)
	enqueue("recovered")
	exec(`UPDATE checks_checkresult SET status='passing'`)
	dispatch()
	state("recovered", "cancelled")
	exec(`UPDATE checks_checkresult SET status='failing'`)
	enqueue("crashed")
	exec(`UPDATE qdt_task_dispatch SET state='claimed',claimed_at=now()-interval '2 minutes' WHERE episode_key='crashed'`)
	dispatch()
	state("crashed", "uncertain")
	enqueue("prepublish")
	s.NATS = nil
	for i := 0; i < 3; i++ {
		exec(`UPDATE qdt_task_dispatch SET next_attempt_at=now() WHERE episode_key='prepublish'`)
		dispatch()
	}
	state("prepublish", "failed")
	// Check recovery while disabled must never leave an old pending episode revived.
	enqueue("before-disabled-recovery")
	s.TaskDispatchEnabled = false
	if err := s.cancelCheckTasks(tx, 1, 1); err != nil {
		t.Fatal(err)
	}
	s.TaskDispatchEnabled = true
	enqueue("new-failure")
	state("before-disabled-recovery", "cancelled")
	state("new-failure", "pending")
}
