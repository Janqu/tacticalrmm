package httpapi

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMatrixWorkerDisabled(t *testing.T) {
	if err := (&Server{}).RunMatrixDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := (&Server{}).enqueueMatrixAlert(nil, 1, false); err != nil {
		t.Fatal(err)
	}
}
func TestMatrixDeliveryPostgres(t *testing.T) {
	if os.Getenv("TRMM_MATRIX_DELIVERY_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_MATRIX_DELIVERY_TEST_POSTGRES=1 for isolated local PostgreSQL and TLS mock")
	}
	var mu sync.Mutex
	transactions := []string{}
	fail := true
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer test-only-token" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"errcode":"M_UNAUTHORIZED"}`)
			return
		}
		if r.Method == "GET" {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errcode":"M_NOT_FOUND"}`)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		transactions = append(transactions, r.URL.Path)
		if fail {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"errcode":"M_UNKNOWN"}`)
			return
		}
		fmt.Fprint(w, `{"event_id":"$test"}`)
	}))
	defer mock.Close()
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
	schema := fmt.Sprintf("matrix_delivery_test_%d", time.Now().UnixNano())
	exec := func(q string, args ...any) {
		t.Helper()
		if err := tx.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	for _, sql := range []string{
		`CREATE TABLE clients_client(id int,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE clients_site(id int,client_id int,block_policy_inheritance bool,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE agents_agent(id int,agent_id text,hostname text,site_id int,plat text,monitoring_type text,policy_id int,block_policy_inheritance bool,maintenance_mode bool)`,
		`CREATE TABLE core_coresettings(id int,server_policy_id int,workstation_policy_id int)`,
		`CREATE TABLE alerts_alert(id int NOT NULL,agent_id int,alert_time timestamptz,severity text,message text,snoozed bool,resolved bool)`,
		`CREATE TABLE alerts_matrixchannel(id int,name text,homeserver text,room_id text,token_key text,enabled bool,severities jsonb,send_resolved bool)`,
		`CREATE TABLE alerts_alerttemplate_matrix_channels(alerttemplate_id int,matrixchannel_id int)`,
		`CREATE TABLE agents_agent_matrix_channels(agent_id int,matrixchannel_id int)`,
		`CREATE TABLE core_globalkvstore(name text,value text)`,
		`CREATE TABLE alerts_matrixdelivery(id serial PRIMARY KEY,channel_id int,alert_id int,event text,transaction_id uuid UNIQUE,body text,sent_at timestamptz,last_error text,UNIQUE(channel_id,alert_id,event))`,
		`INSERT INTO clients_client VALUES(1,false,NULL,NULL)`,
		`INSERT INTO clients_site VALUES(1,1,false,NULL,NULL)`,
		`INSERT INTO agents_agent VALUES(1,'matrix-agent','Test host',1,'linux','server',NULL,false,false)`,
		`INSERT INTO core_coresettings VALUES(1,NULL,NULL)`,
		`INSERT INTO agents_agent_matrix_channels VALUES(1,1)`,
		`INSERT INTO core_globalkvstore VALUES('bot','test-only-token')`,
	} {
		exec(sql)
	}
	migration, err := os.ReadFile("../../migrations/004_matrix_delivery_queue.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(`INSERT INTO alerts_matrixchannel VALUES(1,'Mock',?,'!room:test','bot',true,'["warning"]',true)`, mock.URL)
	addAlert := func(id int) {
		t.Helper()
		exec(`INSERT INTO alerts_alert(id,agent_id,alert_time,severity,message,snoozed,resolved) VALUES(?,1,now(),'warning','Failure',false,false)`, id)
	}
	count := func(want int64) {
		t.Helper()
		var n int64
		if err := tx.Table("qdt_matrix_delivery_queue").Count(&n).Error; err != nil || n != want {
			t.Fatalf("queue=%d want%d: %v", n, want, err)
		}
	}
	enqueue := func(id int, recovery bool) {
		t.Helper()
		if err := (&Server{MatrixDeliveriesEnabled: true}).enqueueMatrixAlert(tx, int64(id), recovery); err != nil {
			t.Fatal(err)
		}
	}
	worker := &Server{DB: tx, MatrixDeliveriesEnabled: true}
	deliver := func() {
		t.Helper()
		if err := worker.deliverOneMatrix(t.Context(), mock.Client()); err != nil {
			t.Fatal(err)
		}
	}
	addAlert(1)
	enqueue(1, false)
	enqueue(1, false)
	count(1)
	// Recovery waits for successful failure delivery; retry keeps its UUID.
	exec(`UPDATE alerts_alert SET resolved=true WHERE id=1`)
	enqueue(1, true)
	count(2)
	deliver()
	var state string
	if err := tx.Table("qdt_matrix_delivery_queue").Where("delivery_id=1").Pluck("state", &state).Error; err != nil || state != "pending" {
		t.Fatalf("retry state %s %v", state, err)
	}
	deliver()
	mu.Lock()
	if len(transactions) != 1 {
		t.Fatal("recovery overtook failed attempt")
	}
	fail = false
	mu.Unlock()
	exec(`UPDATE qdt_matrix_delivery_queue SET next_attempt_at=now()`)
	deliver()
	exec(`UPDATE qdt_matrix_delivery_queue SET next_attempt_at=now()`)
	deliver()
	mu.Lock()
	if len(transactions) != 3 || transactions[0] != transactions[1] || transactions[1] == transactions[2] {
		t.Fatalf("transaction order/dedup: %v", transactions)
	}
	mu.Unlock()
	var sent int64
	if err := tx.Table("qdt_matrix_delivery_queue").Where("state='sent'").Count(&sent).Error; err != nil || sent != 2 {
		t.Fatalf("sent=%d %v", sent, err)
	}
	// Old Python outbox rows remain untouched and are never adopted.
	addAlert(2)
	exec(`INSERT INTO alerts_matrixdelivery(channel_id,alert_id,event,transaction_id,body,last_error) VALUES(1,2,'failure:warning','00000000-0000-0000-0000-000000000002','old','')`)
	enqueue(2, false)
	count(2)
	addAlert(4)
	exec(`UPDATE alerts_alert SET snoozed=true WHERE id=4`)
	enqueue(4, false)
	count(2)
	addAlert(5)
	exec(`UPDATE agents_agent SET maintenance_mode=true`)
	enqueue(5, false)
	count(2)
	exec(`UPDATE agents_agent SET maintenance_mode=false`)
	addAlert(6)
	exec(`UPDATE alerts_alert SET severity='info' WHERE id=6`)
	enqueue(6, false)
	count(2)
	// Re-check suppression at delivery time, not only while enqueuing.
	addAlert(7)
	enqueue(7, false)
	exec(`UPDATE alerts_alert SET snoozed=true WHERE id=7`)
	deliver()
	if err := tx.Raw(`SELECT q.state FROM qdt_matrix_delivery_queue q JOIN alerts_matrixdelivery d ON d.id=q.delivery_id WHERE d.alert_id=7`).Scan(&state).Error; err != nil || state != "cancelled" {
		t.Fatalf("snooze state %s %v", state, err)
	}
	addAlert(8)
	enqueue(8, false)
	exec(`UPDATE qdt_matrix_delivery_queue SET expires_at=now()-interval '1 second' WHERE state='pending'`)
	deliver()
	if err := tx.Raw(`SELECT q.state FROM qdt_matrix_delivery_queue q JOIN alerts_matrixdelivery d ON d.id=q.delivery_id WHERE d.alert_id=8`).Scan(&state).Error; err != nil || state != "failed" {
		t.Fatalf("expiry state %s %v", state, err)
	}
	addAlert(9)
	enqueue(9, false)
	exec(`UPDATE alerts_matrixchannel SET room_id='!changed:test'`)
	deliver()
	mu.Lock()
	if len(transactions) != 3 {
		t.Fatal("suppressed delivery sent")
	}
	mu.Unlock()
	exec(`UPDATE alerts_matrixchannel SET room_id='!room:test'`)
	addAlert(10)
	enqueue(10, false)
	mu.Lock()
	fail = true
	mu.Unlock()
	for i := 0; i < 5; i++ {
		exec(`UPDATE qdt_matrix_delivery_queue SET next_attempt_at=now() WHERE state='pending'`)
		deliver()
	}
	if err := tx.Raw(`SELECT q.state FROM qdt_matrix_delivery_queue q JOIN alerts_matrixdelivery d ON d.id=q.delivery_id WHERE d.alert_id=10`).Scan(&state).Error; err != nil || state != "failed" {
		t.Fatalf("retry cap %s %v", state, err)
	}
	exec(`UPDATE alerts_alert SET resolved=true WHERE id=10`)
	enqueue(10, true)
	var recovery int64
	if err := tx.Table("alerts_matrixdelivery").Where("alert_id=10 AND event='resolved'").Count(&recovery).Error; err != nil || recovery != 0 {
		t.Fatal("recovery enqueued without deliverable failure")
	}
	// Outbox creation rolls back with its enclosing alert transition.
	addAlert(11)
	var before, after int64
	if err := tx.Table("qdt_matrix_delivery_queue").Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("forced transition rollback")
	err = tx.Transaction(func(inner *gorm.DB) error {
		if err := worker.enqueueMatrixAlert(inner, 11, false); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if err := tx.Table("qdt_matrix_delivery_queue").Count(&after).Error; err != nil || after != before {
		t.Fatalf("outbox escaped rollback: %d %d %v", before, after, err)
	}
	// A genuine severity transition on a long-running incident is not historical replay.
	addAlert(12)
	exec(`UPDATE alerts_alert SET alert_time=now()-interval '1 day' WHERE id=12`)
	enqueue(12, false)
	if err := tx.Table("qdt_matrix_delivery_queue").Count(&after).Error; err != nil || after != before+1 {
		t.Fatalf("long-running transition rejected: %d %v", after, err)
	}
	// Exercise real check-result hooks, including RETURNING id and transition-only enqueue.
	exec(`ALTER TABLE alerts_alert ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (START WITH 1000)`)
	exec(`ALTER TABLE alerts_alert ADD COLUMN assigned_check_id int, ADD COLUMN alert_type text, ADD COLUMN hidden bool, ADD COLUMN snooze_until timestamptz, ADD COLUMN resolved_on timestamptz`)
	exec(`CREATE TABLE autotasks_automatedtask(assigned_check_id int,enabled bool)`)
	agent, err := readRow(tx, "agents_agent", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	check := map[string]any{"id": 7000, "check_type": "ping", "name": "Transition test", "alert_severity": "warning", "fails_b4_alert": 1, "dashboard_alert": true}
	update := map[string]any{"status": "failing", "fail_count": 1, "alert_severity": "warning"}
	if err := tx.Table("qdt_matrix_delivery_queue").Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	hook := func(prior int) {
		t.Helper()
		limited, warn, err := worker.checkResultAlerts(tx, agent, check, update, prior, time.Now().UTC())
		if err != nil || limited || warn {
			t.Fatalf("check hook: limited=%v warn=%v %v", limited, warn, err)
		}
	}
	hook(0)
	count(before + 1)
	hook(1)
	count(before + 1)
	update["status"] = "passing"
	hook(1)
	count(before + 2)
	addAlert(13)
	exec(`UPDATE alerts_alert SET assigned_check_id=7001,alert_time=now()-interval '1 day' WHERE id=13`)
	check["id"] = 7001
	update["status"] = "failing"
	hook(2)
	count(before + 2)
	// No actual URL outside the local TLS mock was contacted.
	mu.Lock()
	defer mu.Unlock()
	for _, path := range transactions {
		if !strings.Contains(path, "/send/m.room.message/") {
			t.Fatalf("unexpected call %s", path)
		}
	}
}
