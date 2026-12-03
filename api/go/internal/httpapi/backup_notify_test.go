package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"gorm.io/gorm"
)

func notifyRule(zone, from, to string) backupNotifyRule {
	r := backupNotifyRule{Scope: "global"}
	r.Quiet = &backupNotifyQuiet{from, to, zone}
	return r
}

func TestBackupNotifyQuietAndDigestOverDST(t *testing.T) {
	at := func(text string) time.Time {
		v, err := time.Parse(time.RFC3339, text)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	night, early := notifyRule("Europe/Berlin", "22:00", "06:00"), notifyRule("Europe/Berlin", "02:30", "03:30")
	for _, tc := range []struct {
		rule backupNotifyRule
		at   string
		want bool
	}{
		{night, "2026-03-28T20:59:00Z", false}, {night, "2026-03-28T21:00:00Z", true}, // winter time
		{night, "2026-03-29T03:59:00Z", true}, {night, "2026-03-29T04:00:00Z", false}, // summer time ends it an hour earlier in UTC
		{night, "2026-10-25T04:59:00Z", true}, {night, "2026-10-25T05:00:00Z", false},
		{early, "2026-03-29T00:59:00Z", false}, {early, "2026-03-29T01:00:00Z", true}, {early, "2026-03-29T01:30:00Z", false}, // 02:30 does not exist
		{early, "2026-10-25T00:30:00Z", true}, {early, "2026-10-25T01:30:00Z", true}, {early, "2026-10-25T02:30:00Z", false}, // 02:30 exists twice
	} {
		if got := tc.rule.quiet(at(tc.at)); got != tc.want {
			t.Fatal(tc.rule.Quiet, tc.at, got)
		}
	}
	r := notifyRule("Europe/Berlin", "22:00", "06:00")
	r.Digest, r.DigestTime, r.DigestWeekday, r.CreatedAt = "daily", "02:30", 1, at("2026-01-01T00:00:00Z")
	seen := map[string]int{}
	last := ""
	for now := at("2026-03-28T12:00:00Z"); now.Before(at("2026-03-31T12:00:00Z")); now = now.Add(5 * time.Minute) {
		if date, due := r.digestDue(now); due && date != last {
			seen[date]++
			last = date
		}
	}
	if len(seen) != 4 || seen["2026-03-29"] != 1 || seen["2026-03-30"] != 1 {
		t.Fatal(seen)
	}
	r.CreatedAt = at("2026-03-29T12:00:00Z")
	if _, due := r.digestDue(at("2026-03-29T13:00:00Z")); due {
		t.Fatal("report from before the rule")
	}
	r.Digest, r.CreatedAt = "weekly", at("2026-01-01T00:00:00Z")
	if date, due := r.digestDue(at("2026-03-30T12:00:00Z")); !due || date != "2026-03-30" {
		t.Fatal(date, due) // a Monday
	}
	if _, due := r.digestDue(at("2026-04-01T12:00:00Z")); due {
		t.Fatal("Wednesday")
	}
}

func TestBackupNotifyAddress(t *testing.T) {
	for _, bad := range []string{"", "a", "a@b", "a@b..de", "Name <a@b.de>", "a@b.de,c@d.de", "a@b.de\r\nBcc: x@y.de", "a b@c.de", "ü@b.de", `"a"@b.de`, "a@[127.0.0.1]", strings.Repeat("a", 65) + "@b.de"} {
		if got, ok := backupNotifyAddress(bad); ok {
			t.Fatal(bad, got)
		}
	}
	if got, ok := backupNotifyAddress("Max.Muster+backup@Example.DE"); !ok || got != "max.muster+backup@example.de" {
		t.Fatal(got, ok)
	}
}

type notifyTest struct {
	*backupPlanFixture
	now  time.Time
	mail []backupNotifyMessage
}

func newNotifyTest(t *testing.T) *notifyTest {
	f := newBackupPlanFixture(t)
	f.exec(`INSERT INTO accounts_role_can_view_clients(role_id,client_id) VALUES(8,1)`)
	f.exec(`INSERT INTO accounts_user(id,username,is_superuser,is_active) VALUES(901,'root',true,true)`)
	x := &notifyTest{backupPlanFixture: f, now: time.Now().UTC().Add(-2 * time.Second)} // clocks differ a little
	x.p = &accounts.Principal{User: accounts.User{ID: 1, Username: "root", IsSuperuser: true}}
	rules := "/notify/"
	f.app.Get(rules, backupNotifyPermission, f.s.backupNotifyList)
	f.app.Post(rules, backupNotifyPermission, f.s.auditBackupControl("notify-create"), f.s.backupNotifySave)
	f.app.Put(rules+":rule_id/", backupNotifyPermission, f.s.auditBackupControl("notify-update"), f.s.backupNotifySave)
	f.app.Delete(rules+":rule_id/", backupNotifyPermission, f.s.auditBackupControl("notify-delete"), f.s.backupNotifyDelete)
	f.app.Post(rules+":rule_id/test/", backupNotifyPermission, f.s.auditBackupControl("notify-test"), f.s.backupNotifyTest)
	f.app.Get("/history/", backupNotifyPermission, f.s.backupNotifyHistory)
	return x
}

func (x *notifyTest) rule(scope, email, more string) backupNotifyRule {
	x.t.Helper()
	id := map[string]string{"global": "", "client": `"client_id":1,`, "site": `"site_id":1,`, "client2": `"client_id":2,`}[scope]
	raw := x.call("POST", "/notify/", `{"enabled":true,"scope":"`+strings.TrimSuffix(scope, "2")+`",`+id+`"events":["backup_failed","backup_success","no_plan","lease_expired","controller_unreachable","storage_low"],"min_severity":"info","emails":["`+email+`"],"matrix_channels":[],"quiet":null`+more+`}`, 201)
	var r backupNotifyRule
	if err := json.Unmarshal([]byte(raw), &r); err != nil || r.Version != 1 || len(r.Emails) != 1 {
		x.t.Fatal(raw, err)
	}
	return r
}

func (x *notifyTest) problem(event string, site int64, label string) backupNotifyProblem {
	p := backupNotifyProblem{Key: fmt.Sprint(event, site, label), Event: event, Severity: "critical", Label: label, Since: x.now}
	if site > 0 {
		p.SiteID = &site
	}
	return p
}

func (x *notifyTest) evaluate(problems ...backupNotifyProblem) int {
	x.t.Helper()
	site := func(id int64) *backupNotifySite {
		return &backupNotifySite{SiteID: id, probed: true, reached: true, identity: true, accepted: true, known: true, allProfiles: true}
	}
	snapshot := &backupNotifySnapshot{problems: problems, sites: map[int64]*backupNotifySite{1: site(1), 2: site(2)}, checked: map[string]bool{"rmm_disk_low": true}}
	var n int
	if err := x.db.Transaction(func(tx *gorm.DB) (err error) { n, err = backupNotifyEvaluate(tx, x.now, snapshot); return }); err != nil {
		x.t.Fatal(err)
	}
	return n
}

func (x *notifyTest) deliver(send backupNotifySender) {
	x.t.Helper()
	x.mail = nil
	for {
		_, more, err := backupNotifyDeliver(context.Background(), x.db, func(ctx context.Context, db *gorm.DB, m backupNotifyMessage) error {
			x.mail = append(x.mail, m)
			if send != nil {
				return send(ctx, db, m)
			}
			return nil
		})
		if err != nil {
			x.t.Fatal(err)
		}
		if !more {
			return
		}
	}
}

func TestBackupNotifyScopesPostgres(t *testing.T) {
	x := newNotifyTest(t)
	x.rule("global", "all@example.de", "")
	x.rule("client", "one@example.de", "")
	x.rule("site", "one@example.de", "") // the same recipient hears of it once
	x.rule("client2", "two@example.de", "")
	if n := x.evaluate(x.problem("backup_failed", 1, "HOST-A"), x.problem("backup_failed", 1, "HOST-B"), x.problem("backup_failed", 2, "HOST-SECRET"), x.problem("storage_low", 0, "CONTROL")); n != 3 {
		t.Fatal(n)
	}
	if n := x.evaluate(x.problem("backup_failed", 1, "HOST-A"), x.problem("backup_failed", 1, "HOST-B"), x.problem("backup_failed", 2, "HOST-SECRET"), x.problem("storage_low", 0, "CONTROL")); n != 0 {
		t.Fatal("repeated", n)
	}
	x.deliver(nil)
	for _, m := range x.mail {
		text := m.Subject + m.Body
		global := m.Recipient == "all@example.de"
		if strings.Contains(text, "HOST-SECRET") != (global || m.Recipient == "two@example.de") || strings.Contains(text, "HOST-A") != (global || m.Recipient == "one@example.de") || strings.Contains(text, "CONTROL") != global || strings.Contains(text, "Geheimkunde") != (global || m.Recipient == "two@example.de") {
			t.Fatal(m.Recipient, text)
		}
		if m.Recipient == "one@example.de" && (strings.Count(m.Body, "C / S") != 1 || !strings.Contains(text, "HOST-B")) {
			t.Fatal("not grouped", text)
		}
	}
	// The end, once, to the same people only.
	if n := x.evaluate(x.problem("backup_failed", 2, "HOST-SECRET")); n != 2 {
		t.Fatal(n)
	}
	if n := x.evaluate(x.problem("backup_failed", 2, "HOST-SECRET")); n != 0 {
		t.Fatal(n)
	}
	x.deliver(nil)
	if len(x.mail) != 2 || x.mail[0].Kind != "resolved" || strings.Contains(fmt.Sprint(x.mail), "HOST-SECRET") {
		t.Fatal(x.mail)
	}
	// Rights: scoped users manage and see only what they may see completely.
	list := x.call("GET", "/history/", "", 200)
	if !strings.Contains(list, `"state":"sent"`) || !strings.Contains(list, `"event":"backup_failed"`) || !strings.Contains(list, `"channel":"email"`) || !strings.Contains(list, `"host":"2 Einträge"`) {
		t.Fatal(list)
	}
	body := func(scope string) string {
		return `{"enabled":true,"scope":"` + scope + `,"events":["backup_failed"],"emails":["one@example.de"]}`
	}
	x.p = &accounts.Principal{User: accounts.User{ID: 10, Username: "ten"}, Role: &accounts.Role{ID: 8, CanManageSites: true}} // client 1
	x.call("POST", "/notify/", body(`global"`), 403)
	x.call("POST", "/notify/", body(`client","client_id":2`), 403)
	x.call("POST", "/notify/", body(`site","site_id":2`), 403)
	x.call("POST", "/notify/", body(`client","client_id":1`), 201)
	for _, path := range []string{"/notify/", "/history/"} {
		if out := x.call("GET", path, "", 200); strings.Contains(out, "two@example.de") || strings.Contains(out, "all@example.de") || !strings.Contains(out, "one@example.de") {
			t.Fatal(out)
		}
	}
	x.call("DELETE", "/notify/1/", "", 404)
	x.p = &accounts.Principal{User: accounts.User{ID: 9, Username: "nine"}, Role: &accounts.Role{ID: 7, CanManageSites: true, CanEditCoreSettings: true}} // site 1 only
	x.call("POST", "/notify/", body(`client","client_id":1`), 403)
	x.call("POST", "/notify/", body(`global"`), 403)
	x.call("POST", "/notify/", body(`site","site_id":1`), 201)
	x.p.Role.CanManageSites, x.p.Role.CanEditCoreSettings = false, false
	x.call("GET", "/notify/", "", 403)
	x.p = &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: true}}
	for field, value := range map[string]string{"events": `["x"]`, "emails": `["x"]`, "matrix_channels": `[99]`, "min_severity": `"error"`, "repeat_hours": `721`, "digest": `"x"`, "quiet": `{"from":"22:00","to":"22:00","timezone":"UTC"}`, "unknown": `1`} {
		in := map[string]json.RawMessage{"enabled": json.RawMessage("true"), "scope": json.RawMessage(`"global"`), "events": json.RawMessage(`["backup_failed"]`), "emails": json.RawMessage(`["a@example.de"]`)}
		in[field] = json.RawMessage(value)
		raw, _ := json.Marshal(in)
		x.call("POST", "/notify/", string(raw), 400)
	}
	x.call("DELETE", "/notify/1/?version=7", "", 409)
	x.call("DELETE", "/notify/1/?version=1", "", 204)
}

func TestBackupNotifyTimingPostgres(t *testing.T) {
	x := newNotifyTest(t)
	x.now = time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	x.rule("client", "a@example.de", `,"repeat_hours":2`)
	x.exec(`UPDATE qdt_backup_notify_rule SET created_at='2027-01-01'`)
	failed := x.problem("backup_failed", 1, "A")
	step := func(after time.Duration, want int, problems ...backupNotifyProblem) {
		t.Helper()
		x.now = x.now.Add(after)
		if n := x.evaluate(problems...); n != want {
			t.Fatal(x.now, n, want)
		}
	}
	quiet := func(on bool) {
		value := "null"
		if on {
			value = `{"from":"00:00","to":"23:59","timezone":"UTC"}`
		}
		x.exec(`UPDATE qdt_backup_notify_rule SET settings=jsonb_set(settings,'{quiet}',?::jsonb)`, value)
	}
	step(0, 1, failed)
	step(119*time.Minute, 0, failed)
	step(time.Minute, 1, failed) // reminder
	step(time.Minute, 1)         // end
	// A short outage is no message, neither its beginning nor its end.
	down := x.problem("controller_unreachable", 1, "")
	step(0, 0, down)
	step(10*time.Minute, 0)
	step(0, 0, down)
	step(15*time.Minute, 1, down)
	step(0, 1)
	// Missing plans once a week per recipient, whatever else happens.
	plan := func(host string) backupNotifyProblem {
		p := x.problem("no_plan", 1, host)
		p.Severity = "info"
		return p
	}
	step(0, 1, plan("P1"))
	step(24*time.Hour, 0, plan("P1"), plan("P2"))
	step(24*time.Hour, 0, plan("P2"))
	step(5*24*time.Hour, 1, plan("P2"))
	// Finished things are told once, and only from after the rule.
	success := x.problem("backup_success", 1, "S")
	success.Since = x.now.Add(-365 * 24 * time.Hour)
	step(0, 0, plan("P2"), success)
	success.Key, success.Since = "new", x.now
	step(0, 1, plan("P2"), success)
	step(3*time.Hour, 0, plan("P2"), success)
	step(time.Hour, 0, plan("P2"))
	// Quiet hours hold everything back; what ended meanwhile is never mentioned.
	quiet(true)
	other := x.problem("backup_failed", 1, "B")
	step(0, 0, plan("P2"), failed, other)
	step(time.Hour, 0, plan("P2"), other)
	quiet(false)
	step(time.Hour, 1, plan("P2"), other)
	quiet(true)
	step(0, 0, plan("P2"))
	quiet(false)
	step(time.Hour, 1, plan("P2")) // its end follows
	// Unknown is not better: an unreachable site ends nothing.
	step(0, 1, plan("P2"), failed)
	snapshot := &backupNotifySnapshot{sites: map[int64]*backupNotifySite{1: {probed: true}}, checked: map[string]bool{}}
	if err := x.db.Transaction(func(tx *gorm.DB) error {
		n, err := backupNotifyEvaluate(tx, x.now, snapshot)
		if n != 0 {
			t.Error(n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The report comes once per date, with the numbers of its scope only.
	x.exec(`UPDATE qdt_backup_notify_rule SET settings=settings||'{"digest":"daily","digest_time":"07:00"}'::jsonb`)
	step(0, 1, plan("P2"), failed)
	step(time.Minute, 0, plan("P2"), failed)
	var body string
	if err := x.db.Raw(`SELECT body FROM qdt_backup_notify_outbox WHERE kind='digest'`).Scan(&body).Error; err != nil || !strings.Contains(body, "Offene Störungen: 1") || strings.Contains(body, "Geheim") {
		t.Fatal(body, err)
	}
}

func TestBackupNotifyOutboxPostgres(t *testing.T) {
	x := newNotifyTest(t)
	rule := x.rule("global", "a@example.de", "")
	failed := x.problem("backup_failed", 1, "A")
	expire := func() {
		x.exec(`UPDATE qdt_backup_notify_outbox SET lease_until=now()-interval '1 second' WHERE state='sending'`)
		x.exec(`UPDATE qdt_backup_notify_outbox SET next_attempt_at=now()-interval '1 second'`)
	}
	state := func() (s string) {
		if err := x.db.Raw(`SELECT state FROM qdt_backup_notify_outbox ORDER BY id DESC LIMIT 1`).Scan(&s).Error; err != nil {
			t.Fatal(err)
		}
		return
	}
	// A pass that dies while evaluating stored nothing, so the next one queues it once.
	crash := errors.New("crash")
	snapshot := &backupNotifySnapshot{problems: []backupNotifyProblem{failed}, sites: map[int64]*backupNotifySite{}, checked: map[string]bool{}}
	if err := x.db.Transaction(func(tx *gorm.DB) error {
		if _, err := backupNotifyEvaluate(tx, x.now, snapshot); err != nil {
			return err
		}
		return crash
	}); !errors.Is(err, crash) {
		t.Fatal(err)
	}
	if n := x.evaluate(failed); n != 1 {
		t.Fatal(n)
	}
	// One that dies while sending: nobody else sends before the lease ends, then once.
	func() {
		defer func() { _ = recover() }()
		x.deliver(func(context.Context, *gorm.DB, backupNotifyMessage) error { panic("killed") })
	}()
	x.deliver(nil)
	if len(x.mail) != 0 || state() != "sending" {
		t.Fatal(x.mail, state())
	}
	expire()
	first := ""
	x.deliver(func(_ context.Context, _ *gorm.DB, m backupNotifyMessage) error {
		first = m.TransactionID
		return errBackupNotifyAmbiguous
	})
	// Killed and then unconfirmed: a third attempt would be more harm than use.
	if len(x.mail) != 1 || first == "" || state() != "uncertain" {
		t.Fatal(x.mail, state())
	}
	expire()
	if x.deliver(nil); len(x.mail) != 0 || x.evaluate(failed) != 0 {
		t.Fatal(x.mail)
	}
	// A server that refuses for a while gets the same message later; its end waits behind it.
	other := x.problem("backup_failed", 1, "B")
	if n := x.evaluate(failed, other); n != 1 {
		t.Fatal(n)
	}
	refuse := func(context.Context, *gorm.DB, backupNotifyMessage) error { return errors.New("refused") }
	x.deliver(refuse)
	if n := x.evaluate(failed); n != 1 || state() != "pending" {
		t.Fatal(n, state())
	}
	if x.deliver(nil); len(x.mail) != 0 {
		t.Fatal("end before its beginning", x.mail)
	}
	expire()
	if x.deliver(nil); len(x.mail) != 2 || x.mail[0].Kind != "open" || x.mail[1].Kind != "resolved" {
		t.Fatal(x.mail)
	}
	// Given up after five attempts, but told again while the problem lasts.
	third := x.problem("backup_failed", 1, "C")
	if n := x.evaluate(failed, third); n != 1 {
		t.Fatal(n)
	}
	for range backupNotifyAttempts {
		x.deliver(refuse)
		expire()
	}
	if state() != "failed" || x.evaluate(failed, third) != 1 {
		t.Fatal(state())
	}
	// A rule without this recipient sends nothing that still waits.
	path, changed := fmt.Sprintf("/notify/%d/", rule.ID), `{"enabled":true,"scope":"global","events":["backup_failed"],"emails":["b@example.de"],"version":1}`
	x.call("PUT", path, changed, 200)
	x.call("PUT", path, changed, 409)
	if x.deliver(nil); len(x.mail) != 0 || state() != "canceled" {
		t.Fatal(x.mail, state())
	}
	if n := x.evaluate(failed, third); n != 1 {
		t.Fatal("new recipient", n)
	}
	if x.deliver(nil); len(x.mail) != 1 || x.mail[0].Recipient != "b@example.de" {
		t.Fatal(x.mail)
	}
	// Two passes at once never take the same message.
	x.exec(`UPDATE qdt_backup_notify_outbox SET state='pending',next_attempt_at=now() WHERE recipient='b@example.de'`)
	results := make(chan bool, 4)
	for range 4 {
		go func() {
			sent, _, _ := backupNotifyDeliver(context.Background(), x.db, func(context.Context, *gorm.DB, backupNotifyMessage) error {
				time.Sleep(200 * time.Millisecond)
				return nil
			})
			results <- sent
		}()
	}
	n := 0
	for range 4 {
		if <-results {
			n++
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
}

func TestBackupNotifyPassPostgres(t *testing.T) {
	x := newNotifyTest(t)
	mode := "ok"
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "denied" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/identity":
			fmt.Fprint(w, `{"tenant":"t","role":"operator"}`)
		case "/v1/profiles":
			fmt.Fprint(w, `[{"id":"p1","name":"Daten","agent_id":"agent-1"},{"id":"p3","name":"Fremd","agent_id":"agent-3"}]`)
		case "/v1/alerts":
			fmt.Fprint(w, `[{"kind":"backup_failed","profile_id":"p1","since":"2026-01-01T00:00:00Z"},{"kind":"backup_failed","profile_id":"p3","since":"2026-01-01T00:00:00Z"}]`)
		case "/v1/runs":
			fmt.Fprint(w, `[]`)
		case "/v1/health":
			fmt.Fprintf(w, `{"storage":{"free_bytes":4,"total_bytes":100},"data_url":"https://%s"}`, r.Host)
		case "/readyz":
			if mode == "data" {
				w.WriteHeader(503)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	setBackupTestUpstream(t, x.s, 1, upstream)
	gather := func() string {
		t.Helper()
		out, err := x.s.backupNotifyGather(t.Context(), x.now, BackupNotifyOptions{DiskFreePercent: 10}, false)
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		for _, p := range out.problems {
			text += p.Event + ":" + p.Label + " "
		}
		return text
	}
	if got := gather(); got != "backup_failed:host-1 no_plan:host-2 storage_low:"+strings.TrimPrefix(upstream.URL, "https://")+" " {
		t.Fatal(got) // neither the foreign device of this tenant nor the site without a connection
	}
	mode = "data"
	if got := gather(); !strings.Contains(got, "data_unreachable") {
		t.Fatal(got)
	}
	mode = "denied"
	if got := gather(); got != "token_failing: " {
		t.Fatal(got)
	}
	upstream.Close()
	if got := gather(); got != "controller_unreachable: " {
		t.Fatal(got)
	}
	// A local mail server, up to the received message.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	received := make(chan string, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(conn, "220 x\r\n")
			lines, data, text := bufio.NewScanner(conn), false, ""
			for lines.Scan() {
				line := lines.Text()
				switch {
				case data && line == ".":
					received <- text
					data = false
					fmt.Fprint(conn, "250 ok\r\n")
				case data:
					text += line + "\n"
				case line == "DATA":
					data = true
					fmt.Fprint(conn, "354 go\r\n")
				default:
					fmt.Fprint(conn, "250 ok\r\n")
				}
			}
			conn.Close()
		}
	}()
	x.exec(`UPDATE core_coresettings SET smtp_host='127.0.0.1',smtp_port=?,smtp_from_email='rmm@example.de',smtp_requires_auth=false`, listener.Addr().(*net.TCPAddr).Port)
	rule := x.rule("global", "a@example.de", "")
	path := fmt.Sprintf("/notify/%d/test/", rule.ID)
	x.call("POST", path, `{"recipient":"other@example.de"}`, 400)
	if out := x.call("POST", path, `{}`, 200); !strings.Contains(out, `"detail":"Testnachricht`) {
		t.Fatal(out)
	}
	if got := <-received; !strings.Contains(got, "TESTNACHRICHT") || !strings.Contains(got, "To: <a@example.de>") || !strings.Contains(got, "Message-ID: <") {
		t.Fatal(got)
	}
	x.call("POST", path, `{}`, 429)
	dry, err := x.s.RunBackupNotify(t.Context(), x.now.Add(time.Hour), BackupNotifyOptions{DryRun: true})
	if err != nil || dry.Sent != 0 {
		t.Fatal(dry, err)
	}
	var n int64
	if x.db.Table("qdt_backup_notify_incident").Count(&n); n != 0 {
		t.Fatal("dry run stored something")
	}
	x.evaluate(x.problem("backup_failed", 1, "A"))
	stats, err := x.s.RunBackupNotify(t.Context(), time.Now(), BackupNotifyOptions{Deadline: time.Now().Add(time.Minute)})
	if err != nil || stats.Sent < 1 {
		t.Fatal(stats, err)
	}
	if got := <-received; !strings.Contains(got, "fehlgeschlagen") {
		t.Fatal(got)
	}
}
