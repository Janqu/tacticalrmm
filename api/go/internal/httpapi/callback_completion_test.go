package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/mailer"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Disposable database only: TRMM_CALLBACK_TEST_DSN must name a loopback *_test DB.
func callbackTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("TRMM_CALLBACK_TEST_DSN")
	if dsn == "" {
		t.Skip("set TRMM_CALLBACK_TEST_DSN to a disposable loopback *_test PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("callback_test_%d", time.Now().UnixNano())
	migration, err := os.ReadFile("../../migrations/027_agent_callback_completion.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"CREATE SCHEMA " + schema, "SET search_path TO " + schema,
		`CREATE TABLE clients_client (id bigint PRIMARY KEY,name text)`,
		`CREATE TABLE clients_site (id bigint PRIMARY KEY,client_id bigint,name text)`,
		`CREATE TABLE agents_agent (id integer PRIMARY KEY,agent_id text,hostname text,site_id bigint,boot_time double precision)`,
		`CREATE TABLE agents_agenthistory (id bigint PRIMARY KEY,agent_id integer,script_results jsonb)`,
		`CREATE TABLE agents_note (id bigserial PRIMARY KEY)`,
		`CREATE TABLE core_coresettings (id bigint PRIMARY KEY,agent_debug_level text,smtp_host text,smtp_port integer,smtp_from_email text,smtp_from_name text,smtp_requires_auth boolean,smtp_host_user text,smtp_host_password text,email_alert_recipients jsonb)`,
		`CREATE TABLE logs_debuglog (id bigserial PRIMARY KEY,entry_time timestamptz,agent_id integer,log_level text,log_type text,message text)`,
		`INSERT INTO clients_client VALUES (1,'Client ü')`, `INSERT INTO clients_site VALUES (1,1,'Site')`,
		`INSERT INTO agents_agent VALUES (31,'agent-31','Host ü',1,1000)`,
		`INSERT INTO core_coresettings VALUES (1,'info','127.0.0.1',25,'rmm@example.test','Named','f','','','["ops@example.test"]')`,
		string(migration),
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(statement, err)
		}
	}
	migration002, err := os.ReadFile("../../migrations/002_script_note_completion.sql")
	if err != nil || db.Exec(string(migration002)).Error != nil {
		t.Fatal("note completion migration", err)
	}
	conn, _ := db.DB()
	conn.SetMaxOpenConns(1) // keep search_path on the single session
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + schema + " CASCADE"); conn.Close() })
	return db
}

func TestUpdateRebootClaimPostgres(t *testing.T) {
	db := callbackTestDB(t)
	claim := func() *updateRebootClaim {
		t.Helper()
		var got *updateRebootClaim
		if err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			got, err = claimUpdateReboot(tx, 31)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	setState := func(state string) {
		if err := db.Exec("UPDATE qdt_winupdate_reboot SET state=?", state).Error; err != nil {
			t.Fatal(err)
		}
	}
	first := claim()
	if first == nil || first.AgentID != "agent-31" || first.Generation != 1 {
		t.Fatal("first completion must claim", first)
	}
	for _, state := range []string{"claimed", "published", "uncertain"} {
		setState(state)
		if claim() != nil {
			t.Fatal("retry in the same boot session must not reboot again:", state)
		}
	}
	db.Exec("UPDATE agents_agent SET boot_time=1001") // Windows boot_time jitter
	if claim() != nil {
		t.Fatal("jitter is the same boot session")
	}
	setState("failed") // definitely unsent: a retry may claim again
	if again := claim(); again == nil || again.Generation != 2 {
		t.Fatal("failed claim must be retryable", again)
	}
	setState("published")
	db.Exec("UPDATE agents_agent SET boot_time=5000")
	if next := claim(); next == nil || next.Generation != 3 {
		t.Fatal("a new boot session must allow the next reboot", next)
	}
	var logs int64
	db.Table("logs_debuglog").Where("log_type='win_updates' AND message='Host ü is rebooting after updates were installed.'").Count(&logs)
	if logs != 3 {
		t.Fatal("one log per claimed reboot, got", logs)
	}
	db.Exec("UPDATE agents_agent SET boot_time=NULL")
	db.Exec("UPDATE qdt_winupdate_reboot SET boot_time=NULL,state='published'")
	if claim() != nil {
		t.Fatal("unknown boot time is treated as the same session")
	}
}

func TestScriptEmailBody(t *testing.T) {
	body, err := scriptEmailBody("S", json.RawMessage(`{"retcode":0,"execution_time":0.12345,"stdout":"out ü","stderr":null,"id":5}`))
	if err != nil || body != "S\nReturn code: 0\nExecution time: 0.1235 seconds\nStdout: out ü\nStderr: None" {
		t.Fatalf("%q %v", body, err)
	}
	if body, _ := scriptEmailBody("S", json.RawMessage(`{"retcode":1,"execution_time":2,"stdout":"","stderr":"e"}`)); body != "S\nReturn code: 1\nExecution time: 2.0000 seconds\nStdout: \nStderr: e" {
		t.Fatalf("%q", body)
	}
	for _, raw := range []string{``, `null`, `[]`, `{"retcode":0,"stdout":"","stderr":""}`, `{"retcode":0,"execution_time":"1","stdout":"","stderr":""}`, `{"execution_time":1,"stdout":"","stderr":""}`} {
		if _, err := scriptEmailBody("S", json.RawMessage(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestScriptEmailRecipients(t *testing.T) {
	parse := func(raw string) ([]string, error) {
		var input map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Fatal(err)
		}
		return scriptEmailRecipients(input)
	}
	if got, err := parse(`{"emailMode":"default","emails":["ignored"]}`); err != nil || len(got) != 0 || got == nil {
		t.Fatal(got, err)
	}
	if got, err := parse(`{"emailMode":"custom","emails":["a@example.test","B <b@example.test>"]}`); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	for _, raw := range []string{`{}`, `{"emailMode":null}`, `{"emailMode":"custom"}`, `{"emailMode":"custom","emails":[]}`, `{"emailMode":"custom","emails":[1]}`, `{"emailMode":"custom","emails":["not an address"]}`, `{"emailMode":"custom","emails":["a@example.test\r\nBcc: x@example.test"]}`} {
		if _, err := parse(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestScriptEmailCompletionPostgres(t *testing.T) {
	db := callbackTestDB(t)
	s := &Server{DB: db, EmailDeliveriesEnabled: true}
	var sent []mailer.Message
	var settings []mailer.Settings
	sendErr := error(nil)
	send := func(_ context.Context, cfg mailer.Settings, message mailer.Message) error {
		sent, settings = append(sent, message), append(settings, cfg)
		return sendErr
	}
	queue := func(history int64, recipients []string) {
		t.Helper()
		if err := db.Exec("INSERT INTO agents_agenthistory (id,agent_id) VALUES (?,31)", history).Error; err != nil {
			t.Fatal(err)
		}
		if err := queueScriptEmail(db, 31, history, "Host ü", "Script", recipients, 10); err != nil {
			t.Fatal(err)
		}
	}
	complete := func(history int64, results string) {
		t.Helper()
		if err := db.Transaction(func(tx *gorm.DB) error {
			return completeScriptEmail(tx, history, map[string]json.RawMessage{"script_results": json.RawMessage(results)})
		}); err != nil {
			t.Fatal(err)
		}
	}
	stateOf := func(history int64) string {
		var state string
		db.Raw("SELECT state FROM qdt_script_email_delivery WHERE history_id=?", history).Scan(&state)
		return state
	}
	deliver := func() {
		t.Helper()
		if err := s.deliverOneScriptEmail(context.Background(), send); err != nil {
			t.Fatal(err)
		}
	}

	result := `{"retcode":0,"execution_time":1,"stdout":"ok","stderr":"","id":100}`
	queue(100, []string{})
	deliver()
	if len(sent) != 0 || stateOf(100) != "awaiting_result" {
		t.Fatal("nothing is sent before the result callback")
	}
	complete(100, result)
	complete(100, result) // duplicate callback
	complete(100, `{"retcode":1,"execution_time":1,"stdout":"different","stderr":"","id":100}`)
	deliver()
	deliver()
	if len(sent) != 1 || stateOf(100) != "sent" {
		t.Fatal("exactly one email per execution", len(sent), stateOf(100))
	}
	want := "Client ü, Site, Host ü Script Results"
	if sent[0].Subject != want || !strings.HasPrefix(sent[0].Body, want+"\nReturn code: 0\n") || len(sent[0].Recipients) != 0 ||
		settings[0].FromName != "" || len(settings[0].Recipients) != 1 || settings[0].Recipients[0] != "ops@example.test" {
		t.Fatalf("message %+v settings %+v", sent[0], settings[0])
	}
	complete(100, result)
	deliver()
	if len(sent) != 1 {
		t.Fatal("replay after delivery must not send again")
	}

	// Ambiguous SMTP outcome: failed, logged, never retried.
	queue(101, []string{"custom@example.test"})
	complete(101, result)
	sendErr = errors.New("SMTP acceptance: timeout")
	deliver()
	sendErr = nil
	deliver()
	if len(sent) != 2 || stateOf(101) != "failed" || sent[1].Recipients[0] != "custom@example.test" {
		t.Fatal("failed delivery must not be retried", len(sent), stateOf(101))
	}

	// Malformed result: no email, as Django's task would fail.
	queue(102, nil)
	complete(102, `{"stdout":"x"}`)
	deliver()
	if stateOf(102) != "failed" || len(sent) != 2 {
		t.Fatal("malformed result must fail without email")
	}

	// No result before the deadline: timeout log, late callback sends nothing.
	queue(103, nil)
	db.Exec("UPDATE qdt_script_email_delivery SET expires_at=now()-interval '1 second' WHERE history_id=103")
	deliver()
	complete(103, result)
	deliver()
	var logs int64
	db.Table("logs_debuglog").Where("agent_id=31 AND log_type='scripting' AND log_level='error' AND message='Host ü(31) timed out running script.'").Count(&logs)
	if stateOf(103) != "timed_out" || logs != 1 || len(sent) != 2 {
		t.Fatal("timeout handling", stateOf(103), logs)
	}

	// Pending rows past their delivery deadline are cancelled, not replayed.
	queue(104, nil)
	complete(104, result)
	db.Exec("UPDATE qdt_script_email_delivery SET expires_at=now()-interval '1 second' WHERE history_id=104")
	deliver()
	if stateOf(104) != "cancelled" || len(sent) != 2 {
		t.Fatal("expired backlog must not be sent")
	}

	// A definitely unsent publication closes the row.
	queue(105, nil)
	if err := cancelScriptEmail(context.Background(), db, 105); err != nil || stateOf(105) != "cancelled" {
		t.Fatal(err, stateOf(105))
	}
}

func TestLegacyNoteAdoptionPostgres(t *testing.T) {
	db := callbackTestDB(t)
	db.Exec(`INSERT INTO agents_agenthistory VALUES (200,31,NULL),(201,31,'{"stdout":"done","id":201}')`)
	input := func(stdout string, id int) map[string]json.RawMessage {
		return map[string]json.RawMessage{"script_results": json.RawMessage(fmt.Sprintf(`{"id":%d,"stdout":%q}`, id, stdout))}
	}
	adopt := func(history int64, in map[string]json.RawMessage) (bool, error) {
		var adopted bool
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			adopted, err = adoptLegacyNoteHistory(tx, history, 31, in)
			return err
		})
		return adopted, err
	}
	if adopted, err := adopt(200, input("x", 200)); !adopted || err != nil {
		t.Fatal("unfinished legacy history must be adopted", adopted, err)
	}
	var markers int64
	db.Table("go_script_note_completion").Where("history_id=200 AND agent_id=31 AND payload_identity IS NULL").Count(&markers)
	if markers != 1 {
		t.Fatal("adoption must create a pending marker")
	}
	if adopted, err := adopt(201, input("done", 201)); adopted || err != nil {
		t.Fatal("identical replay of a Django-completed history is acknowledged without a note", adopted, err)
	}
	if _, err := adopt(201, input("other", 201)); err == nil || !strings.Contains(err.Error(), "already completed") {
		t.Fatal("different result for a completed history must conflict", err)
	}
}
