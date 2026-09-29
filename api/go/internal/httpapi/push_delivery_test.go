package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPushDisabled(t *testing.T) {
	s := &Server{}
	if err := s.enqueuePushAlert(nil, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.RunPushDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.deliverOnePush(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestPushDeliveryQueue(t *testing.T) {
	if os.Getenv("TRMM_PUSH_DB_TEST") != "1" {
		t.Skip("isolated local PostgreSQL opt-in")
	}
	const dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	adminPool, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer adminPool.Close()
	schema := fmt.Sprintf("push_delivery_test_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	db, err := gorm.Open(postgres.Open(dsn+"?search_path="+schema), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`CREATE TABLE clients_client(id bigint PRIMARY KEY,name text)`,
		`CREATE TABLE clients_site(id bigint PRIMARY KEY,client_id bigint,name text)`,
		`CREATE TABLE agents_agent(id bigint PRIMARY KEY,site_id bigint,hostname text,maintenance_mode bool)`,
		`CREATE TABLE alerts_alert(id bigint PRIMARY KEY,agent_id bigint,severity text,message text,alert_type text,hidden bool,resolved bool,snoozed bool)`,
		`CREATE TABLE accounts_user(id bigint PRIMARY KEY,is_active bool,is_superuser bool,is_installer_user bool,agent_id bigint,role_id bigint)`,
		`CREATE TABLE accounts_role(id bigint PRIMARY KEY,is_superuser bool,can_list_alerts bool)`,
		`CREATE TABLE accounts_role_can_view_clients(role_id bigint,client_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites(role_id bigint,site_id bigint)`,
		`CREATE TABLE agents_pushtoken(id bigint PRIMARY KEY,token text,user_id bigint)`,
		`INSERT INTO clients_client VALUES(1,'Client'),(2,'Other')`,
		`INSERT INTO clients_site VALUES(1,1,'Site'),(2,2,'Other')`,
		`INSERT INTO agents_agent VALUES(1,1,'host',false)`,
		`INSERT INTO alerts_alert VALUES(1,1,'warning','Disk full','check',false,false,false)`,
		`INSERT INTO accounts_role VALUES(1,false,true),(2,false,true),(3,false,false)`,
		`INSERT INTO accounts_role_can_view_sites VALUES(1,2)`,
		`INSERT INTO accounts_role_can_view_clients VALUES(2,1)`,
		`INSERT INTO accounts_user VALUES(1,true,true,false,NULL,NULL),(2,true,false,false,NULL,1),(3,false,true,false,NULL,NULL),(4,true,true,true,NULL,NULL),(5,true,true,false,1,NULL),(6,true,false,false,NULL,3),(7,true,false,false,NULL,2)`,
		`INSERT INTO agents_pushtoken SELECT id,'token-'||id,id FROM accounts_user`,
	} {
		exec(q)
	}
	migration, err := os.ReadFile("../../migrations/008_push_delivery_queue.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	s := &Server{DB: db, Logger: slog.Default(), PushDeliveriesEnabled: true, PushSender: &PushSender{}}
	queue := func() {
		t.Helper()
		if err := db.Transaction(func(tx *gorm.DB) error { return s.enqueuePushAlert(tx, 1) }); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int64) {
		t.Helper()
		var n int64
		if err := db.Table("qdt_push_delivery_queue").Count(&n).Error; err != nil || n != want {
			t.Fatalf("queue count %d want %d: %v", n, want, err)
		}
	}
	state := func(want string) {
		t.Helper()
		var states []string
		if err := db.Table("qdt_push_delivery_queue").Pluck("state", &states).Error; err != nil {
			t.Fatal(err)
		}
		if len(states) == 0 {
			t.Fatal("missing claim")
		}
		for _, got := range states {
			if got != want {
				t.Fatalf("state %s want %s", got, want)
			}
		}
	}
	var sends atomic.Int32
	send := func(context.Context, string, string, string) error {
		sends.Add(1)
		var claimed int64
		if err := db.Table("qdt_push_delivery_queue").Where("state='sending'").Count(&claimed).Error; err != nil || claimed < 1 {
			return errors.New("claim not committed before send")
		}
		return nil
	}
	deliver := func(fn func(context.Context, string, string, string) error) {
		t.Helper()
		if err := s.deliverOnePush(context.Background(), fn); err != nil {
			t.Fatal(err)
		}
	}
	queue()
	queue()
	count(2)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.deliverOnePush(context.Background(), send); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if sends.Load() != 2 {
		t.Fatal("duplicate/missing send", sends.Load())
	}
	state("sent")
	// Keep one allowed device for focused cancellation/error cases.
	exec(`DELETE FROM agents_pushtoken WHERE id=7`)
	reset := func() {
		t.Helper()
		exec(`DELETE FROM qdt_push_delivery_queue`)
		exec(`UPDATE alerts_alert SET hidden=false,resolved=false,snoozed=false`)
		exec(`UPDATE agents_agent SET site_id=1,maintenance_mode=false`)
		exec(`UPDATE accounts_user SET is_active=true WHERE id=1`)
		exec(`UPDATE agents_pushtoken SET user_id=1 WHERE id=1`)
	}
	for _, change := range []string{`UPDATE alerts_alert SET hidden=true`, `UPDATE alerts_alert SET resolved=true`, `UPDATE alerts_alert SET snoozed=true`, `UPDATE agents_agent SET maintenance_mode=true`, `UPDATE agents_agent SET site_id=2`, `UPDATE accounts_user SET is_active=false WHERE id=1`, `UPDATE agents_pushtoken SET user_id=2 WHERE id=1`, `UPDATE qdt_push_delivery_queue SET expires_at=now()-interval '1 second'`} {
		reset()
		queue()
		exec(change)
		deliver(send)
		state("cancelled")
	}
	if sends.Load() != 2 {
		t.Fatal("revoked delivery escaped", sends.Load())
	}
	reset()
	exec(`UPDATE alerts_alert SET hidden=true`)
	queue()
	count(0)
	reset()
	queue()
	deliver(func(context.Context, string, string, string) error { return errors.New("connection reset") })
	state("failed")
	deliver(send)
	if sends.Load() != 2 {
		t.Fatal("ambiguous send replayed")
	}
	reset()
	queue()
	deliver(func(context.Context, string, string, string) error {
		return &PushDeliveryError{RetryAfter: time.Minute}
	})
	state("pending")
	deliver(send)
	if sends.Load() != 2 {
		t.Fatal("retry ignored delay")
	}
	exec(`UPDATE qdt_push_delivery_queue SET next_attempt_at=now()-interval '1 second'`)
	deliver(send)
	state("sent")
	reset()
	queue()
	exec(`UPDATE qdt_push_delivery_queue SET attempts=4`)
	deliver(func(context.Context, string, string, string) error {
		return &PushDeliveryError{RetryAfter: time.Minute}
	})
	state("failed")
	// Do not delete a registration handed over while its old send was in flight.
	reset()
	queue()
	deliver(func(context.Context, string, string, string) error {
		exec(`UPDATE agents_pushtoken SET user_id=2 WHERE id=1`)
		return &PushDeliveryError{Unregistered: true}
	})
	var tokens int64
	if err := db.Table("agents_pushtoken").Where("id=1").Count(&tokens).Error; err != nil || tokens != 1 {
		t.Fatal("new owner token deleted", err)
	}
	state("failed")
	reset()
	queue()
	deliver(func(context.Context, string, string, string) error { return &PushDeliveryError{Unregistered: true} })
	count(0)
	if err := db.Table("agents_pushtoken").Where("id=1").Count(&tokens).Error; err != nil || tokens != 0 {
		t.Fatal("dead token not pruned", err)
	}
	// Failed queue insertion must abort the enclosing alert creation transaction.
	exec(`INSERT INTO agents_pushtoken VALUES(1,'restored-token',1)`)
	exec(`ALTER TABLE qdt_push_delivery_queue ADD CONSTRAINT reject_push CHECK(false) NOT VALID`)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO alerts_alert SELECT 2,agent_id,severity,message,alert_type,hidden,resolved,snoozed FROM alerts_alert WHERE id=1`).Error; err != nil {
			return err
		}
		return s.enqueuePushAlert(tx, 2)
	})
	if err == nil {
		t.Fatal("queue failure hidden")
	}
	var alerts int64
	if err := db.Table("alerts_alert").Where("id=2").Count(&alerts).Error; err != nil || alerts != 0 {
		t.Fatal("alert survived queue rollback", err)
	}
	// Exercise the actual task-result alert helper, including its push hook.
	exec(`ALTER TABLE qdt_push_delivery_queue DROP CONSTRAINT reject_push`)
	exec(`ALTER TABLE alerts_alert ADD COLUMN assigned_task_id bigint, ADD COLUMN assigned_check_id bigint, ADD COLUMN alert_time timestamptz`)
	exec(`CREATE SEQUENCE callback_alert_ids START 100`)
	exec(`ALTER TABLE alerts_alert ALTER COLUMN id SET DEFAULT nextval('callback_alert_ids')`)
	exec(`ALTER TABLE agents_agent ADD COLUMN agent_id text DEFAULT 'callback-agent', ADD COLUMN plat text DEFAULT 'linux', ADD COLUMN monitoring_type text DEFAULT 'server', ADD COLUMN policy_id bigint, ADD COLUMN block_policy_inheritance bool DEFAULT false`)
	for _, table := range []string{"clients_client", "clients_site"} {
		exec("ALTER TABLE " + table + " ADD COLUMN block_policy_inheritance bool DEFAULT false, ADD COLUMN server_policy_id bigint, ADD COLUMN workstation_policy_id bigint")
	}
	exec(`CREATE TABLE core_coresettings(id bigint,server_policy_id bigint,workstation_policy_id bigint)`)
	exec(`INSERT INTO core_coresettings VALUES(1,NULL,NULL)`)
	exec(`CREATE TABLE alerts_matrixchannel(id bigint,enabled bool)`)
	exec(`CREATE TABLE agents_agent_matrix_channels(agent_id bigint,matrixchannel_id bigint)`)
	exec(`CREATE TABLE alerts_alerttemplate_matrix_channels(alerttemplate_id bigint,matrixchannel_id bigint)`)
	agent, err := readRow(db, "agents_agent", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	task := map[string]any{"id": 123, "name": "Backup", "dashboard_alert": true, "alert_severity": "error"}
	callback := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := s.taskRunnerAlerts(tx, agent, task, "failing", time.Now().UTC())
			return err
		})
	}
	if err := callback(); err != nil {
		t.Fatal(err)
	}
	count(1)
	if err := callback(); err != nil {
		t.Fatal(err)
	}
	count(1)
	exec(`ALTER TABLE qdt_push_delivery_queue ADD CONSTRAINT reject_callback_push CHECK(false) NOT VALID`)
	task["id"] = 124
	if err := callback(); err == nil {
		t.Fatal("callback ignored push queue failure")
	}
	if err := db.Table("alerts_alert").Where("assigned_task_id=124").Count(&alerts).Error; err != nil || alerts != 0 {
		t.Fatal("callback alert escaped rollback", err)
	}

	t.Run("CreateAlertHTTPPush", func(t *testing.T) {
		exec(`ALTER TABLE qdt_push_delivery_queue DROP CONSTRAINT reject_callback_push`)
		exec(`DELETE FROM qdt_push_delivery_queue`)
		app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
		app.Post("/alerts/", func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, IsActive: true, IsSuperuser: true}})
			return s.createAlert(c)
		})
		call := func(body string, want int) {
			t.Helper()
			req := httptest.NewRequest("POST", "/alerts/", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			response, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != want {
				t.Fatalf("create status %d want %d", response.StatusCode, want)
			}
		}
		call(`{"agent":1,"alert_type":"custom","severity":"error","message":"Manual"}`, 200)
		count(1)
		call(`{"agent":1,"message":"Hidden","hidden":true}`, 200)
		call(`{"message":"No agent"}`, 200)
		call(`{"agent":1,"resolved":true}`, 200)
		count(1)
		call(`{"agent":999}`, 400)
		count(1)
		exec(`ALTER TABLE qdt_push_delivery_queue ADD CONSTRAINT reject_manual_push CHECK(false) NOT VALID`)
		var before int64
		if err := db.Table("alerts_alert").Count(&before).Error; err != nil {
			t.Fatal(err)
		}
		call(`{"agent":1,"message":"Atomic rollback"}`, 500)
		var after int64
		if err := db.Table("alerts_alert").Count(&after).Error; err != nil || after != before {
			t.Fatal("manual create escaped queue rollback", err)
		}
	})

}
