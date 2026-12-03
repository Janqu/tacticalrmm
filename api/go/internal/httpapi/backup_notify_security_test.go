package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"gorm.io/gorm"
)

func TestBackupNotifyText(t *testing.T) {
	for in, want := range map[string]string{
		"a\x00b\r\nc": "a b  c", "x\u202egpj.exe": "xgpj.exe", "a\u200bb\u2028c\u2029d\ufeff": "abcd", "hey @room @ROOM @rOom": "hey @ room @ ROOM @ rOom",
		"@\u200broom": "@ room", "\xff": "?", "Büro ✓": "Büro ✓",
	} {
		if got := backupNotifyText(in); got != want {
			t.Fatalf("%q: %q", in, got)
		}
	}
	if got := backupNotifyStored(strings.Repeat("ä", 500)); len([]rune(got)) != 200 {
		t.Fatal(len([]rune(got)))
	}
	if _, err := backupControlOrigin("https://" + strings.Repeat("a.", 150) + "de"); err == nil {
		t.Fatal("overlong origin accepted")
	}
}

func (x *notifyTest) open(event string) (n int64) {
	x.t.Helper()
	if err := x.db.Table("qdt_backup_notify_incident").Where("event=? AND resolved_at IS NULL", event).Count(&n).Error; err != nil {
		x.t.Fatal(err)
	}
	return
}

func (x *notifyTest) pass() *backupNotifySnapshot {
	x.t.Helper()
	out, err := x.s.backupNotifyGather(x.t.Context(), x.now, BackupNotifyOptions{DiskFreePercent: 10}, false)
	if err != nil {
		x.t.Fatal(err)
	}
	if err = x.db.Transaction(func(tx *gorm.DB) error { _, err := backupNotifyEvaluate(tx, x.now, out); return err }); err != nil {
		x.t.Fatal(err)
	}
	return out
}

// What could not be checked in time has not ended, and one controller costs the others nothing.
func TestBackupNotifyProbeTimePostgres(t *testing.T) {
	x := newNotifyTest(t)
	oldProbe, oldSite := backupNotifyProbeTime, backupNotifySiteTime
	defer func() { backupNotifyProbeTime, backupNotifySiteTime = oldProbe, oldSite }()
	var mode atomic.Value
	mode.Store("down")
	var lookups atomic.Int64
	release := make(chan struct{})
	defer close(release)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/identity":
			fmt.Fprint(w, `{"tenant":"t","role":"operator"}`)
		case r.URL.Path == "/v1/profiles":
			rows := []backupControlProfile{}
			if mode.Load() == "down" { // more than one list holds
				rows = make([]backupControlProfile, backupNotifyListLimit)
			}
			json.NewEncoder(w).Encode(rows)
		case r.URL.Path == "/v1/alerts":
			alerts := []string{}
			for n := range 60 {
				alerts = append(alerts, fmt.Sprintf(`{"kind":"backup_failed","profile_id":"00000000-0000-0000-0000-%012d","since":"0001-01-01T00:00:00Z"}`, n))
			}
			fmt.Fprint(w, "["+strings.Join(alerts, ",")+"]")
		case strings.HasPrefix(r.URL.Path, "/v1/profiles/"):
			lookups.Add(1)
			fmt.Fprint(w, `{"id":"x","name":"N\u0000N\u202e @room","agent_id":"agent-1"}`)
		case r.URL.Path == "/v1/runs":
			fmt.Fprint(w, `[]`)
		case r.URL.Path == "/v1/health":
			if mode.Load() == "gone" {
				w.WriteHeader(500)
				return
			}
			fmt.Fprintf(w, `{"data_url":"https://%s"}`, r.Host)
		case r.URL.Path == "/readyz":
			switch mode.Load() {
			case "down":
				w.WriteHeader(503)
			case "hang":
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
		}
	}))
	defer upstream.Close()
	setBackupTestUpstream(t, x.s, 1, upstream)
	x.pass()
	if x.open("data_unreachable") != 1 {
		t.Fatal("not noticed")
	}
	if n := lookups.Load(); n != backupNotifyLookups {
		t.Fatal("lookups", n)
	}
	var labels []string
	if x.db.Table("qdt_backup_notify_incident").Where("event='backup_failed'").Pluck("label", &labels); len(labels) == 0 || strings.ContainsAny(fmt.Sprint(labels), "\x00\u202e") || strings.Contains(fmt.Sprint(labels), "@room") {
		t.Fatal(labels)
	}
	mode.Store("hang")
	backupNotifyProbeTime = 300 * time.Millisecond
	began := time.Now()
	if x.pass(); x.open("data_unreachable") != 1 || time.Since(began) > 10*time.Second {
		t.Fatal("resolved without an answer", time.Since(began))
	}
	mode.Store("gone") // neither does a controller that no longer names it
	if x.pass(); x.open("data_unreachable") != 1 {
		t.Fatal("resolved without knowing the addresses")
	}
	backupNotifyProbeTime = oldProbe
	mode.Store("up")
	if x.pass(); x.open("data_unreachable") != 0 {
		t.Fatal("not resolved")
	}
}

func TestBackupNotifyProbeAddresses(t *testing.T) {
	var asked atomic.Int64
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer upstream.Close()
	client := upstream.Client()
	if got := backupNotifyReady(t.Context(), client, backupNotifyProbe{"", upstream.URL, false}); got != "private" || asked.Load() != 0 {
		t.Fatal("loopback asked", got)
	}
	for _, origin := range []string{"https://169.254.169.254", "https://[::1]:1", "https://10.0.0.1", "https://localhost:1"} {
		if got := backupNotifyReady(t.Context(), client, backupNotifyProbe{"", origin, false}); got != "private" {
			t.Fatal(origin, got)
		}
	}
	if got := backupNotifyReady(t.Context(), client, backupNotifyProbe{"", upstream.URL, true}); got != "up" {
		t.Fatal(got)
	}
	old := urlActionPublicAddr
	urlActionPublicAddr = func(netip.Addr) bool { return true }
	defer func() { urlActionPublicAddr = old }()
	if got := backupNotifyReady(t.Context(), client, backupNotifyProbe{"", upstream.URL, false}); got != "up" {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := backupNotifyReady(ctx, client, backupNotifyProbe{"", upstream.URL, true}); got != "" {
		t.Fatal(got)
	}
	// Asked once per certificate and address, and answered per certificate.
	asked.Store(0)
	site := func(ca string, client *http.Client) *backupNotifySite {
		return &backupNotifySite{client: client, ca: ca, dataURLs: []string{upstream.URL}, dataApproved: map[string]bool{upstream.URL: true}}
	}
	out := &backupNotifySnapshot{sites: map[int64]*backupNotifySite{1: site("A", client), 2: site("A", client), 3: site("B", &http.Client{Transport: &http.Transport{}})}}
	states := backupNotifyProbeAll(t.Context(), out, []backupControlConnection{{SiteID: 1}, {SiteID: 2}, {SiteID: 3}})
	if asked.Load() != 1 || len(states) != 2 || states[backupNotifyProbe{"A", upstream.URL, true}] != "up" || states[backupNotifyProbe{"B", upstream.URL, true}] != "down" {
		t.Fatal(asked.Load(), states)
	}
}

func TestBackupNotifyIsolationPostgres(t *testing.T) {
	x := newNotifyTest(t)
	x.rule("global", "a@example.de", "")
	good := x.problem("backup_failed", 2, "GOOD")
	// Keys from before this version stay the same problem.
	x.exec(`INSERT INTO qdt_backup_notify_incident(key,event,severity,site_id,label,detail,since,opened_at) VALUES(?,?,'critical',2,'GOOD','',now()-interval '1 hour',now()-interval '1 hour')`, good.Key, good.Event)
	if n := x.evaluate(good); n != 1 || x.open("backup_failed") != 1 {
		t.Fatal(n)
	}
	if n := x.evaluate(good); n != 0 {
		t.Fatal("told again", n)
	}
	// Anything may be in a key, and what one site cannot store harms no other.
	odd := x.problem("backup_failed", 1, "ODD")
	odd.Key = "\x00\xff" + strings.Repeat("k", 100000)
	if n := x.evaluate(good, odd); n != 1 || x.open("backup_failed") != 2 {
		t.Fatal(n)
	}
	broken := x.problem("backup_failed", 1, "BROKEN")
	broken.Detail = "\x00"
	snapshot := &backupNotifySnapshot{problems: []backupNotifyProblem{broken, x.problem("backup_failed", 2, "NEW")}, checked: map[string]bool{},
		sites: map[int64]*backupNotifySite{1: {SiteID: 1, known: true}, 2: {SiteID: 2, known: true}}}
	if err := x.db.Transaction(func(tx *gorm.DB) error { _, err := backupNotifyEvaluate(tx, x.now, snapshot); return err }); err != nil {
		t.Fatal(err)
	}
	if snapshot.failed[1] == nil || snapshot.failed[2] != nil {
		t.Fatal(snapshot.failed)
	}
	var open []string
	x.db.Table("qdt_backup_notify_incident").Where("resolved_at IS NULL").Order("label").Pluck("label", &open)
	if fmt.Sprint(open) != "[NEW ODD]" { // GOOD ended, site 1 keeps what it had
		t.Fatal(open)
	}
}

func TestBackupNotifyRightsPostgres(t *testing.T) {
	x := newNotifyTest(t)
	x.exec(`INSERT INTO alerts_matrixchannel(id,name,homeserver,room_id,token_key,enabled,severities,send_resolved) VALUES(1,'Leitstand','https://m.example','!r:m','k',true,'[]',true),(2,'Zwei','https://m.example','!s:m','k',true,'[]',true)`)
	x.app.Get("/channels/", backupNotifyPermission, x.s.backupNotifyChannels)
	root := x.p
	body := func(channels, more string) string {
		return `{"enabled":true,"scope":"client","client_id":1,"events":["backup_failed"],"emails":["a@example.de"],"matrix_channels":` + channels + more + `}`
	}
	if out := x.call("GET", "/channels/", "", 200); !strings.Contains(out, "Leitstand") {
		t.Fatal(out)
	}
	x.exec(`UPDATE accounts_role SET can_manage_sites=true WHERE id=8`)
	x.exec(`INSERT INTO accounts_user(id,username,role_id,is_superuser,is_active) VALUES(902,'kunde',8,false,true)`)
	x.p = &accounts.Principal{User: accounts.User{ID: 902, Username: "kunde"}, Role: &accounts.Role{ID: 8, CanManageSites: true}}
	x.call("GET", "/channels/", "", 403)
	// The same answer whether a channel exists or not.
	for _, channels := range []string{"[1]", "[99]"} {
		if out := x.call("POST", "/notify/", body(channels, ""), 403); !strings.Contains(out, "channel_permission") {
			t.Fatal(out)
		}
	}
	x.p.Role.CanViewCoreSettings = true
	x.call("GET", "/channels/", "", 200)
	x.call("POST", "/notify/", body("[1]", ""), 403)
	x.p = root
	var rule backupNotifyRule
	if err := json.Unmarshal([]byte(x.call("POST", "/notify/", body("[1]", ""), 201)), &rule); err != nil {
		t.Fatal(err)
	}
	x.p = &accounts.Principal{User: accounts.User{ID: 902, Username: "kunde"}, Role: &accounts.Role{ID: 8, CanManageSites: true}}
	path := fmt.Sprintf("/notify/%d/", rule.ID)
	x.call("PUT", path, body("[1,2]", `,"version":1`), 403)
	x.call("PUT", path, body("[1]", `,"version":1`), 200) // kept
	x.call("PUT", path, strings.Replace(body("[1]", `,"version":2`), `"client","client_id":1`, `"site","site_id":1`, 1), 403)

	// The rule now is of this user, and ends with the rights.
	failed := x.problem("backup_failed", 1, "A")
	blocked := func(want bool) {
		t.Helper()
		x.p = root
		if out := x.call("GET", "/notify/", "", 200); strings.Contains(out, `"blocked"`) != want {
			t.Fatal(out)
		}
	}
	blocked(false)
	for undo, change := range map[string]string{
		`UPDATE accounts_role SET can_manage_sites=true WHERE id=8`:                   `UPDATE accounts_role SET can_manage_sites=false WHERE id=8`,
		`UPDATE accounts_user SET is_active=true WHERE id=902`:                        `UPDATE accounts_user SET is_active=false WHERE id=902`,
		`INSERT INTO accounts_role_can_view_clients(role_id,client_id) VALUES(8,1)`:   `UPDATE accounts_role_can_view_clients SET client_id=2 WHERE role_id=8`,
		`UPDATE qdt_backup_notify_rule SET created_by='kunde' WHERE created_by='weg'`: `UPDATE qdt_backup_notify_rule SET created_by='weg' WHERE created_by='kunde'`,
	} {
		x.exec(change)
		if n := x.evaluate(failed); n != 0 {
			t.Fatal(change, n)
		}
		blocked(true)
		x.exec(undo)
		blocked(false)
	}
	// What already waits is not sent, either.
	if n := x.evaluate(failed); n != 2 { // mail and Matrix
		t.Fatal(n)
	}
	x.exec(`UPDATE accounts_user SET is_active=false WHERE id=902`)
	if x.deliver(nil); len(x.mail) != 0 {
		t.Fatal(x.mail)
	}
	x.exec(`UPDATE accounts_user SET is_active=true WHERE id=902`)

	// A site that went to another customer takes no rule along.
	x.exec(`DELETE FROM qdt_backup_notify_rule`)
	x.rule("site", "s@example.de", "")
	x.exec(`UPDATE clients_site SET client_id=2 WHERE id=1`)
	blocked(true)
	if n := x.evaluate(failed); n != 0 {
		t.Fatal(n)
	}
}

func TestBackupNotifyTakeoverPostgres(t *testing.T) {
	x := newNotifyTest(t)
	x.now = time.Date(2027, 1, 4, 12, 0, 0, 0, time.UTC)
	x.rule("global", "boss@example.de", `,"repeat_hours":2`)
	narrow := x.rule("site", "boss@example.de", "") // never reminds
	failed := x.problem("backup_failed", 1, "A")
	step := func(after time.Duration, want int, problems ...backupNotifyProblem) {
		t.Helper()
		x.now = x.now.Add(after)
		if n := x.evaluate(problems...); n != want {
			t.Fatal(x.now, n, want)
		}
	}
	step(0, 1, failed)
	// Even if the narrower rule was the one that told.
	x.exec(`UPDATE qdt_backup_notify_notice SET rule_id=?`, narrow.ID)
	step(2*time.Hour, 1, failed)
	x.exec(`UPDATE qdt_backup_notify_notice SET rule_id=?`, narrow.ID)
	x.exec(`UPDATE qdt_backup_notify_rule SET enabled=false WHERE id=?`, narrow.ID)
	step(2*time.Hour, 1, failed)
	x.exec(`UPDATE qdt_backup_notify_notice SET rule_id=?`, narrow.ID)
	step(time.Minute, 1) // the end comes, too
}

func TestBackupNotifyLimitsPostgres(t *testing.T) {
	x := newNotifyTest(t)
	save := func(scope string, emails []string, want int) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"enabled": true, "scope": scope, "events": []string{"backup_failed"}, "emails": emails, "client_id": map[string]any{"client": 1}[scope]})
		return x.call("POST", "/notify/", string(raw), want)
	}
	var many []string
	for n := range backupNotifyRecipientLimit - 1 {
		many = append(many, fmt.Sprintf("u%d@example.de", n))
	}
	half := len(many) / 2
	if half > 20 {
		for n := 0; n < len(many); n += 20 {
			save("client", many[n:min(n+20, len(many))], 201)
		}
	}
	save("client", []string{"last@example.de"}, 201)
	if out := save("client", []string{"over@example.de"}, 409); !strings.Contains(out, "recipient_limit") {
		t.Fatal(out)
	}
	save("client", []string{"last@example.de"}, 201) // known recipients are no more
	for n := 0; n < backupNotifyRuleLimit; n++ {
		save("global", []string{"g@example.de"}, 201)
	}
	if out := save("global", []string{"g@example.de"}, 409); !strings.Contains(out, "rule_limit") {
		t.Fatal(out)
	}
	// Tests are counted per user, over all rules.
	var ids []int64
	x.db.Table("qdt_backup_notify_rule").Where("scope='global'").Order("id").Pluck("id", &ids)
	x.exec(`INSERT INTO qdt_backup_notify_outbox(rule_id,scope,kind,recipient,subject,body,state,transaction_id,requested_by) SELECT ?,'global','test','g@example.de','','','sent',gen_random_uuid(),'root' FROM generate_series(1,?)`, ids[0], backupNotifyTestLimit)
	if out := x.call("POST", fmt.Sprintf("/notify/%d/test/", ids[1]), `{}`, 429); !strings.Contains(out, "je Stunde") {
		t.Fatal(out)
	}
}
