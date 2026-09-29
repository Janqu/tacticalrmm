package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSNMPMailSemantics(t *testing.T) {
	if err := (&Server{}).enqueueSNMPNotifications(nil, 1, false); err != nil {
		t.Fatal(err)
	}

	m := alertMailContext{prefix: "snmp", alert: map[string]any{"message": "raw metric", "resolved": true, "snoozed": true, "severity": "warning"}, agent: map[string]any{"maintenance_mode": true}, source: map[string]any{"email_alerts": true, "name": "Printer", "notification_client_name": "Client"}, template: map[string]any{"email_from": "override@example.test", "email_recipients": []any{"recipient@example.test"}}, core: map[string]any{"smtp_host": "localhost", "smtp_port": 25, "smtp_from_email": "global@example.test", "notify_on_warning_alerts": false}}
	if !m.allowed(false, time.Now()) || m.allowed(true, time.Now()) {
		t.Fatal("SNMP must send initial email independently of ordinary alert severity/maintenance flags, never recovery")
	}
	message, err := alertMailMessage(nil, m, false)
	if err != nil || message.Subject != "Client - Printer" || message.Body != "raw metric" || message.From != "override@example.test" || len(message.Recipients) != 1 {
		t.Fatalf("message=%+v error=%v", message, err)
	}
	m.alert["email_sent"] = time.Now()
	if m.allowed(false, time.Now()) {
		t.Fatal("SNMP email replay")
	}
}

func TestSNMPNotificationsPostgres(t *testing.T) {
	if os.Getenv("TRMM_SNMP_NOTIFICATIONS_TEST") != "1" {
		t.Skip("isolated local PostgreSQL opt-in")
	}
	const dsn = "postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminPool, _ := admin.DB()
	defer adminPool.Close()
	schema := fmt.Sprintf("snmp_notifications_test_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	db, err := gorm.Open(postgres.Open(dsn+"?search_path="+schema), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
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
		`CREATE TABLE agents_agent(id bigint PRIMARY KEY,site_id bigint,hostname text,maintenance_mode bool,monitoring_type text)`,
		`CREATE TABLE alerts_alert(id serial PRIMARY KEY,agent_id bigint,severity text,message text,alert_type text,hidden bool DEFAULT false,resolved bool DEFAULT false,snoozed bool DEFAULT false,email_sent timestamptz,resolved_email_sent timestamptz,alert_time timestamptz,resolved_on timestamptz,snooze_until timestamptz)`,
		`CREATE TABLE qdt_snmp_snmpdevice(id bigint PRIMARY KEY,site_id bigint,name text,email_alerts bool)`,
		`CREATE TABLE qdt_snmp_snmpdevice_matrix_channels(snmpdevice_id bigint,matrixchannel_id bigint)`,
		`CREATE TABLE alerts_matrixchannel(id bigint PRIMARY KEY,name text,homeserver text,room_id text,token_key text,enabled bool,severities jsonb,send_resolved bool)`,
		`CREATE TABLE alerts_matrixdelivery(id serial PRIMARY KEY,channel_id bigint,alert_id integer REFERENCES alerts_alert(id) ON DELETE CASCADE,event text,transaction_id uuid UNIQUE,body text,sent_at timestamptz,last_error text,UNIQUE(channel_id,alert_id,event))`,
		`CREATE TABLE core_globalkvstore(id bigint,name text,value text)`,
		`CREATE TABLE core_coresettings(id bigint,smtp_host text,smtp_port int,smtp_from_email text,email_alert_recipients jsonb)`,
		`CREATE TABLE accounts_user(id bigint PRIMARY KEY,is_active bool,is_superuser bool,is_installer_user bool,agent_id bigint,role_id bigint)`,
		`CREATE TABLE accounts_role(id bigint PRIMARY KEY,is_superuser bool,can_list_alerts bool)`,
		`CREATE TABLE accounts_role_can_view_clients(role_id bigint,client_id bigint)`,
		`CREATE TABLE accounts_role_can_view_sites(role_id bigint,site_id bigint)`,
		`CREATE TABLE agents_pushtoken(id bigint PRIMARY KEY,token text,user_id bigint)`,
		`INSERT INTO clients_client VALUES(1,'Client'),(2,'Other')`,
		`INSERT INTO clients_site VALUES(1,1,'Site'),(2,2,'Other')`,
		`INSERT INTO qdt_snmp_snmpdevice VALUES(1,1,'Printer',true)`,
		`INSERT INTO core_coresettings VALUES(1,'localhost',25,'sender@example.test','["global@example.test"]')`,
		`INSERT INTO core_globalkvstore VALUES(1,'bot','fixture-token')`,
		`INSERT INTO accounts_role VALUES(1,false,true),(2,false,true)`,
		`INSERT INTO accounts_role_can_view_sites VALUES(1,1),(2,2)`,
		`INSERT INTO accounts_user VALUES(1,true,false,false,NULL,1),(2,true,false,false,NULL,2)`,
		`INSERT INTO agents_pushtoken VALUES(1,'visible',1),(2,'foreign',2)`,
	} {
		exec(q)
	}
	for _, name := range []string{"004_matrix_delivery_queue.sql", "006_email_delivery_queue.sql", "008_push_delivery_queue.sql", "011_snmp_alert_context.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	var matrixCalls atomic.Int32
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errcode":"M_NOT_FOUND"}`)
			return
		}
		matrixCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("wrong token")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"event_id":"$fixture"}`)
	}))
	defer mock.Close()
	exec(`INSERT INTO alerts_matrixchannel VALUES(1,'Mock',?,'!room:test','bot',true,'["warning"]',true),(2,'Unassigned',?,'!foreign:test','bot',true,'["warning"]',true)`, mock.URL, mock.URL)
	exec(`INSERT INTO qdt_snmp_snmpdevice_matrix_channels VALUES(1,1)`)
	s := &Server{DB: db, EmailDeliveriesEnabled: true, MatrixDeliveriesEnabled: true, PushDeliveriesEnabled: true, PushSender: &PushSender{}}
	create := func(id int) {
		t.Helper()
		exec(`INSERT INTO alerts_alert(id,severity,message,alert_type) VALUES(?,'warning','toner low','custom')`, id)
		exec(`INSERT INTO qdt_snmp_alert_context VALUES(?,1,1)`, id)
	}
	queue := func(id int, recovery bool) {
		t.Helper()
		if err := db.Transaction(func(tx *gorm.DB) error { return s.enqueueSNMPNotifications(tx, int64(id), recovery) }); err != nil {
			t.Fatal(err)
		}
	}
	count := func(q string, want int64) {
		t.Helper()
		var n int64
		if err := db.Raw(q).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("%s = %d want %d", q, n, want)
		}
	}
	create(1)
	queue(1, false)
	queue(1, false)
	count(`SELECT count(*) FROM qdt_email_delivery_queue`, 1)
	count(`SELECT count(*) FROM alerts_matrixdelivery`, 1)
	count(`SELECT count(*) FROM qdt_push_delivery_queue WHERE user_id=1`, 1)
	count(`SELECT count(*) FROM qdt_push_delivery_queue WHERE user_id=2`, 0)
	if err := s.deliverOneEmail(t.Context(), func(_ context.Context, _ mailer.Settings, m mailer.Message) error {
		if m.Subject != "Client - Printer" || m.Body != "toner low" {
			t.Errorf("mail=%+v", m)
		}
		var state string
		db.Raw(`SELECT state FROM qdt_email_delivery_queue WHERE alert_id=1`).Scan(&state)
		if state != "sending" {
			t.Error("uncommitted SMTP claim")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.deliverOnePush(t.Context(), func(_ context.Context, token, title, body string) error {
		if token != "visible" || !strings.Contains(body, "Client / Site / Printer") {
			t.Errorf("push=%s %s %s", token, title, body)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.deliverOneMatrix(t.Context(), mock.Client()); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE alerts_alert SET resolved=true WHERE id=1`)
	queue(1, true)
	count(`SELECT count(*) FROM qdt_email_delivery_queue`, 1)
	count(`SELECT count(*) FROM qdt_push_delivery_queue`, 1)
	count(`SELECT count(*) FROM alerts_matrixdelivery WHERE event='resolved'`, 1)
	if err := s.deliverOneMatrix(t.Context(), mock.Client()); err != nil {
		t.Fatal(err)
	}
	if matrixCalls.Load() != 2 {
		t.Fatalf("matrix requests=%d", matrixCalls.Load())
	}
	create(2)
	queue(2, false)
	attempts := 0
	if err := s.deliverOneEmail(t.Context(), func(context.Context, mailer.Settings, mailer.Message) error {
		attempts++
		return errors.New("ambiguous secret")
	}); err != nil {
		t.Fatal(err)
	}
	queue(2, false)
	if err := s.deliverOneEmail(t.Context(), func(context.Context, mailer.Settings, mailer.Message) error { attempts++; return nil }); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("SMTP retried ambiguous outcome %d", attempts)
	}
	// A rollback must remove every native outbox row, including the Matrix ledger.
	create(3)
	sentinel := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := s.enqueueSNMPNotifications(tx, 3, false); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM qdt_email_delivery_queue WHERE alert_id=3`, 0)
	count(`SELECT count(*) FROM alerts_matrixdelivery WHERE alert_id=3`, 0)
	count(`SELECT count(*) FROM qdt_push_delivery_queue WHERE alert_id=3`, 0)
	// A device move must invalidate all workers before any transport call.
	queue(3, false)
	exec(`UPDATE qdt_snmp_snmpdevice SET site_id=2 WHERE id=1`)
	forbiddenMail := func(context.Context, mailer.Settings, mailer.Message) error {
		t.Error("sent moved device mail")
		return nil
	}
	forbiddenPush := func(context.Context, string, string, string) error { t.Error("sent moved device push"); return nil }
	for i := 0; i < 3; i++ {
		if err := s.deliverOneEmail(t.Context(), forbiddenMail); err != nil {
			t.Fatal(err)
		}
		if err := s.deliverOnePush(t.Context(), forbiddenPush); err != nil {
			t.Fatal(err)
		}
		if err := s.deliverOneMatrix(t.Context(), mock.Client()); err != nil {
			t.Fatal(err)
		}
	}
	if matrixCalls.Load() != 2 {
		t.Fatal("sent moved device Matrix")
	}
	count(`SELECT count(*) FROM qdt_email_delivery_queue WHERE alert_id=3 AND state='cancelled'`, 1)
	exec(`DELETE FROM qdt_snmp_snmpdevice WHERE id=1`)
	origin, err := loadSNMPAlertOrigin(db, 3)
	if err != nil || origin == nil || origin.Device != nil || origin.SiteID != 1 {
		t.Fatalf("lost tombstone scope: %+v %v", origin, err)
	}
	exec(`DELETE FROM alerts_alert WHERE id=3`)
	count(`SELECT count(*) FROM qdt_snmp_alert_context WHERE alert_id=3`, 0)

	// Exercise the actual ingest transition with all native delivery flags enabled.
	exec(`CREATE TABLE qdt_snmp_snmpalert(id bigserial PRIMARY KEY,device_id bigint,metric text,severity text,alert_id integer,created_time timestamptz,UNIQUE(device_id,metric))`)
	exec(`SELECT setval('alerts_alert_id_seq',100,true)`)
	exec(`INSERT INTO qdt_snmp_snmpdevice VALUES(2,1,'Ingest printer',true)`)
	exec(`INSERT INTO qdt_snmp_snmpdevice_matrix_channels VALUES(2,1)`)
	device := snmpPollDevice{ID: 2, SiteID: 1, Name: "Ingest printer", IP: "192.0.2.2", DeviceType: "printer", SiteName: "Site", ClientName: "Client", Thresholds: "{}"}
	evaluate := func(value float64) error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := s.evaluateSNMPPoll(tx, device, []snmpIngestMetric{{Name: "supply.black", Value: &value}}, true, time.Now())
			return err
		})
	}
	if err := evaluate(15); err != nil {
		t.Fatal(err)
	}
	if err := evaluate(15); err != nil {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM qdt_snmp_alert_context WHERE device_id=2`, 1)
	count(`SELECT count(*) FROM qdt_email_delivery_queue WHERE alert_id>100`, 1)
	count(`SELECT count(*) FROM alerts_matrixdelivery WHERE alert_id>100`, 1)
	count(`SELECT count(*) FROM qdt_push_delivery_queue WHERE alert_id>100`, 1)
	if err := evaluate(50); err != nil {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM qdt_snmp_snmpalert WHERE device_id=2`, 0)
	count(`SELECT count(*) FROM qdt_snmp_alert_context WHERE device_id=2`, 1)
	count(`SELECT count(*) FROM alerts_matrixdelivery WHERE alert_id>100 AND event='resolved'`, 1)
	count(`SELECT count(*) FROM qdt_email_delivery_queue WHERE alert_id>100`, 1)
	err = db.Transaction(func(tx *gorm.DB) error {
		value := 15.0
		if _, err := s.evaluateSNMPPoll(tx, device, []snmpIngestMetric{{Name: "supply.black", Value: &value}}, true, time.Now()); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	count(`SELECT count(*) FROM qdt_snmp_alert_context WHERE device_id=2`, 1)
	count(`SELECT count(*) FROM qdt_email_delivery_queue WHERE alert_id>100`, 1)
	count(`SELECT count(*) FROM alerts_matrixdelivery WHERE alert_id>100`, 2)
	count(`SELECT count(*) FROM qdt_push_delivery_queue WHERE alert_id>100`, 1)
}
