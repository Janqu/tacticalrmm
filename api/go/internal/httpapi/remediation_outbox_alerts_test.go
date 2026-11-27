package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestRemediationOutboxWarningsPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := db.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"004_matrix_delivery_queue.sql", "005_task_dispatch.sql", "008_push_delivery_queue.sql", "033_alert_action_queue.sql", "057_remediation_outbox_status.sql", "058_remediation_outbox_alerts.sql", "058_remediation_outbox_alerts.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	addJobAgent(t, db, 1, "linux", "amd64", "1", time.Now())
	addJobAgent(t, db, 2, "linux", "amd64", "1", time.Now())
	exec(`INSERT INTO clients_client(id,name) VALUES(2,'Foreign');INSERT INTO clients_site(id,name,client_id) VALUES(2,'Foreign',2);UPDATE agents_agent SET site_id=2 WHERE id=2;
 INSERT INTO alerts_matrixchannel(id,name,homeserver,room_id,token_key,enabled,severities,send_resolved) VALUES(1,'Ops','https://matrix.invalid','!ops:test','test',true,'["warning"]',true);
 INSERT INTO agents_agent_matrix_channels(agent_id,matrixchannel_id) VALUES(1,1),(2,1);
 INSERT INTO accounts_user(id,username,is_active,is_superuser,is_installer_user) VALUES(1,'operator',true,true,false),(2,'installer',true,true,true);
 INSERT INTO agents_pushtoken(id,user_id,token) VALUES(1,1,'test-only'),(2,2,'installer-test-only');`)
	s := &Server{DB: db, MatrixDeliveriesEnabled: true, PushDeliveriesEnabled: true, PushSender: &PushSender{}, AlertActionsEnabled: true}
	count := func(table, where string, want int64) {
		t.Helper()
		var n int64
		if err := db.Table(table).Where(where).Count(&n).Error; err != nil || n != want {
			t.Fatalf("%s %s: %d want %d: %v", table, where, n, want, err)
		}
	}
	observe := func(agent, id, rev int64, phase string) {
		t.Helper()
		if err := storeRemediationOutbox(db, agent, remediationOutboxSnapshot{Entries: []remediationOutboxSummary{{DispatchID: id, TaskID: 1, Revision: rev, Phase: phase, LastError: "Stored report retained."}}}); err != nil {
			t.Fatal(err)
		}
	}
	monitor := func(now time.Time) {
		t.Helper()
		if err := s.MonitorRemediationOutbox(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	var at time.Time
	observe(1, 1, 1, "result")
	if err := db.Table("go_remediation_outbox_status").Select("first_seen_at").Where("dispatch_id=1").Scan(&at).Error; err != nil {
		t.Fatal(err)
	}
	monitor(at.Add(15*time.Minute - time.Nanosecond))
	count("alerts_alert", "true", 0)
	// Status refreshes, phase changes and replay attempts must not reset the age.
	observe(1, 1, 2, "blocked")
	monitor(at.Add(15 * time.Minute))
	count("alerts_alert", "true", 1)
	count("alerts_matrixdelivery", "event='failure:warning'", 1)
	count("qdt_push_delivery_queue", "true", 1)
	var alert struct {
		ID                              int64
		Message                         string
		AssignedCheckID, AssignedTaskID *int64
	}
	if err := db.Table("alerts_alert").Take(&alert).Error; err != nil {
		t.Fatal(err)
	}
	if alert.AssignedCheckID != nil || alert.AssignedTaskID != nil || !strings.Contains(alert.Message, "Status ist veraltet") {
		t.Fatal(alert)
	}
	// Even enabled template action handling cannot turn this notification into a repair.
	if err := db.Transaction(func(tx *gorm.DB) error { return s.enqueueAlertAction(tx, alert.ID, false) }); err != nil {
		t.Fatal(err)
	}
	count("qdt_alert_action_queue", "true", 0)
	count("qdt_task_dispatch", "true", 0)
	monitor(at.Add(time.Hour))
	observe(1, 1, 3, "check_result")
	monitor(at.Add(2 * time.Hour))
	count("alerts_alert", "true", 1)
	count("alerts_matrixdelivery", "true", 1)
	count("qdt_push_delivery_queue", "true", 1)
	// A partial/empty status message and explicit absence are not delivery proof.
	if err := storeRemediationOutbox(db, 1, remediationOutboxSnapshot{Truncated: true}); err != nil {
		t.Fatal(err)
	}
	observe(1, 1, 4, "absent")
	monitor(at.Add(3 * time.Hour))
	count("alerts_alert", "resolved=false", 1)
	// Recovery closes this same alert and queues its single Matrix recovery event.
	observe(1, 1, 5, "done")
	monitor(at.Add(4 * time.Hour))
	monitor(at.Add(5 * time.Hour))
	count("alerts_alert", "resolved=true", 1)
	count("alerts_matrixdelivery", "event='resolved'", 1)
	count("qdt_push_delivery_queue", "true", 1)
	if err := db.Table("alerts_alert").Take(&alert).Error; err != nil || !strings.Contains(alert.Message, "keinen neuen Gerätezustand") {
		t.Fatal(alert, err)
	}

	// Concurrent monitor processes and restarts still create only one warning.
	observe(1, 2, 1, "invalid")
	exec("UPDATE go_remediation_outbox_status SET first_seen_at=? WHERE dispatch_id=2", at)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			worker := &Server{DB: db, MatrixDeliveriesEnabled: true}
			errs <- worker.MonitorRemediationOutbox(context.Background(), at.Add(time.Hour))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	count("alerts_alert", "true", 2)
	count("alerts_matrixdelivery", "event='failure:warning'", 2)
	var second int64
	db.Table("go_remediation_outbox_status").Select("alert_id").Where("dispatch_id=2").Scan(&second)
	exec("UPDATE alerts_alert SET snoozed=true WHERE id=?", second)
	monitor(at.Add(2 * time.Hour))
	count("alerts_alert", "snoozed=true", 1)
	exec("UPDATE alerts_alert SET resolved=true WHERE id=?", second)
	monitor(at.Add(3 * time.Hour))
	count("alerts_alert", "true", 2)
	if err := db.Transaction(func(tx *gorm.DB) error { _, err := database.DeleteAlerts(tx, []int64{second}); return err }); err != nil {
		t.Fatal(err)
	}
	monitor(at.Add(4 * time.Hour))
	count("alerts_alert", "true", 1)
	count("go_remediation_outbox_status", "dispatch_id=2 AND warned_at IS NOT NULL AND alert_id IS NULL", 1)

	// Maintenance suppresses new warnings, without discarding the observation age.
	observe(2, 3, 1, "busy")
	exec("UPDATE go_remediation_outbox_status SET first_seen_at=? WHERE dispatch_id=3", at)
	exec("UPDATE agents_agent SET maintenance_mode=true WHERE id=2")
	monitor(at.Add(time.Hour))
	count("alerts_alert", "agent_id=2", 0)
	exec("UPDATE agents_agent SET maintenance_mode=false WHERE id=2")
	monitor(at.Add(2 * time.Hour))
	count("alerts_alert", "agent_id=2", 1)
	// Existing agent scope also protects the warning in the dashboard/list.
	exec(`INSERT INTO accounts_role(id,name) VALUES(1,'Scoped');INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(1,1)`)
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "reader"}, Role: &accounts.Role{ID: 1, CanListAlerts: true}})
		return c.Next()
	})
	app.Patch("/alerts/", s.queryAlerts)
	req := httptest.NewRequest("PATCH", "/alerts/", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || strings.Contains(string(body), "remediation-3") || !strings.Contains(string(body), "remediation-1") || !json.Valid(body) {
		t.Fatalf("scoped alerts: %d %s", res.StatusCode, body)
	}
	count("qdt_task_dispatch", "true", 0)
	count("qdt_alert_action_queue", "true", 0)
}

func TestRemediationOutboxWarningRollbackPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	for _, name := range []string{"057_remediation_outbox_status.sql", "058_remediation_outbox_alerts.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Exec(string(raw)).Error; err != nil {
			t.Fatal(err)
		}
	}
	addJobAgent(t, db, 1, "linux", "amd64", "1", time.Now())
	if err := storeRemediationOutbox(db, 1, remediationOutboxSnapshot{Entries: []remediationOutboxSummary{{DispatchID: 1, Phase: "blocked"}}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE go_remediation_outbox_status SET first_seen_at=now()-interval '1 hour'").Error; err != nil {
		t.Fatal(err)
	}
	// Missing push-token table simulates failure after alert creation inside the transaction.
	if err := db.Exec("ALTER TABLE agents_pushtoken RENAME TO unavailable_push_tokens").Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db, PushDeliveriesEnabled: true, PushSender: &PushSender{}}
	if s.MonitorRemediationOutbox(context.Background(), time.Now()) == nil {
		t.Fatal("expected notification failure")
	}
	var n int64
	db.Table("alerts_alert").Count(&n)
	if n != 0 {
		t.Fatal("alert transition did not roll back")
	}
	db.Table("go_remediation_outbox_status").Where("warned_at IS NOT NULL").Count(&n)
	if n != 0 {
		t.Fatal("warning lost after rolled-back notification")
	}
	s.PushDeliveriesEnabled = false
	if err := s.MonitorRemediationOutbox(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	db.Table("alerts_alert").Count(&n)
	if n != 1 {
		t.Fatal("warning did not recover", n)
	}
}
