package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func TestTicketAIMask(t *testing.T) {
	in := `Passwort: Sommer2024! und Kennwort ist "geheim 12", PIN=4711.
Login https://admin:hunter22@router.local/ ok, Authorization: Bearer abcdefghijklmnop123
JWT eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U
Key sk-ABCDEFGHIJKLMNOPQRSTUV und AKIAABCDEFGHIJKLMNOP, Hash 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
Kontakt m.weber@praxis-weber.de, Tel. +49 221 1234567 oder 0221/7654321.
-----BEGIN RSA PRIVATE KEY-----
MIIEowIBAAKCAQEA
-----END RSA PRIVATE KEY-----
Outlook 2021 Build 16.0.17928, IP 10.0.0.24, Ticket #16 am 04.12.2026.`
	out := ticketAIMask(in)
	for _, secret := range []string{"Sommer2024", "geheim 12", "4711", "hunter22", "abcdefghijklmnop123", "eyJhbGci", "sk-ABCDEF", "AKIAABCD", "9f86d0818", "m.weber@", "1234567", "7654321", "MIIEowIBAAKCAQEA"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q survived:\n%s", secret, out)
		}
	}
	for _, keep := range []string{"Passwort: [entfernt]", "Outlook 2021 Build 16.0.17928", "10.0.0.24", "Ticket #16", "04.12.2026", "[E-Mail]", "[Telefon]"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("lost %q:\n%s", keep, out)
		}
	}
	if got := ticketAIPlain("<!--qdt-rich--><p>Hallo &amp; <strong>danke</strong></p><p>Zweite</p>"); got != "Hallo & danke\nZweite" {
		t.Fatalf("rich text: %q", got)
	}
}

func TestTicketAITerms(t *testing.T) {
	terms := ticketAITerms("Outlook stürzt ab", "Bitte helfen: Outlook stürzt bei PDF-Anhang ab, 2024 seit Update 12345 grüße")
	want := []string{"outlook", "stürzt", "helfen", "anhang", "seit", "update"}
	if strings.Join(terms, ",") != strings.Join(want, ",") {
		t.Fatalf("terms %v", terms)
	}
	for _, term := range terms {
		if strings.ContainsAny(term, "|&!:()'\\ ") {
			t.Fatalf("unsafe tsquery term %q", term)
		}
	}
	if len(ticketAITerms(strings.Repeat("wort", 1), strings.Repeat("alpha beta gamma delta epsilon zeta theta iota kappa lambda omikron sigma omega tauon myon pion kaon ", 2))) != 16 {
		t.Fatal("terms not capped at 16")
	}
}

const ticketAIValid = `{"summary":"Outlook stürzt bei PDF-Anhängen ab.","category":"E-Mail","priority":"HIGH","priority_reason":"Arbeitsplatz am Empfang blockiert.","urgency":"high","impact":"medium","sentiment":"negative","missing_info":["Seit wann genau?",""],"causes":["PDF-Vorschau-Add-in"],"next_steps":["Add-in deaktivieren","Office reparieren"],"confidence":85,"citations":[11,"#12",999,11],"customer_reply":"Guten Tag, vielen Dank für Ihre Meldung.","internal_note":"Siehe [#11]."}`

func TestParseTicketAIResult(t *testing.T) {
	allowed := map[int64]bool{11: true, 12: true}
	out, err := parseTicketAIResult("Hier ist das Ergebnis:\n```json\n"+ticketAIValid+"\n```", allowed)
	if err != nil {
		t.Fatal(err)
	}
	if out.Priority != "high" || out.Confidence != 0.85 || len(out.MissingInfo) != 1 || fmt.Sprint(out.Citations) != "[11 12]" {
		t.Fatalf("normalised result: %+v", out)
	}
	for name, content := range map[string]string{
		"no json":       "Das Ticket betrifft Outlook.",
		"broken":        `{"summary": "x",`,
		"priority":      strings.Replace(ticketAIValid, `"HIGH"`, `"sofort"`, 1),
		"sentiment":     strings.Replace(ticketAIValid, `"negative"`, `"wütend"`, 1),
		"urgency":       strings.Replace(ticketAIValid, `"urgency":"high"`, `"urgency":"extrem"`, 1),
		"confidence":    strings.Replace(ticketAIValid, `"confidence":85`, `"confidence":-1`, 1),
		"confidence ty": strings.Replace(ticketAIValid, `"confidence":85`, `"confidence":"hoch"`, 1),
		"summary":       strings.Replace(ticketAIValid, `"Outlook stürzt bei PDF-Anhängen ab."`, `"  "`, 1),
		"reply":         strings.Replace(ticketAIValid, `"Guten Tag, vielen Dank für Ihre Meldung."`, `""`, 1),
		"steps":         strings.Replace(ticketAIValid, `["Add-in deaktivieren","Office reparieren"]`, `[]`, 1),
		"category":      strings.Replace(ticketAIValid, `"E-Mail"`, `"`+strings.Repeat("x", 81)+`"`, 1),
		"list type":     strings.Replace(ticketAIValid, `["PDF-Vorschau-Add-in"]`, `"PDF"`, 1),
	} {
		if _, err := parseTicketAIResult(content, allowed); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

// fakeTicketAIProvider answers with the queued contents and records every request body.
func fakeTicketAIProvider(t *testing.T, replies ...string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer hz-key" {
			w.WriteHeader(401)
			return
		}
		bodies = append(bodies, string(raw))
		reply := replies[min(len(bodies), len(replies))-1]
		if reply == "500" {
			w.WriteHeader(500)
			return
		}
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
		w.Write(data)
	}))
	t.Cleanup(server.Close)
	return server, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), bodies...) }
}

func TestTicketAIJobRetriesOnce(t *testing.T) {
	server, bodies := fakeTicketAIProvider(t, "Leider kein JSON", ticketAIValid)
	job := ticketAIJob{provider: aiProvider{"hetzner", server.URL, "hz-key", "m", "Hetzner AI"}, messages: []map[string]string{{"role": "user", "content": "x"}}, allowed: map[int64]bool{11: true}}
	out, err := job.complete(context.Background())
	if err != nil || fmt.Sprint(out.Citations) != "[11]" {
		t.Fatalf("%+v %v", out, err)
	}
	sent := bodies()
	if len(sent) != 2 || !strings.Contains(sent[1], "letzte Antwort war ungültig") || !strings.Contains(sent[0], `"max_tokens":1800`) {
		t.Fatalf("retry request: %v", sent)
	}
	server, bodies = fakeTicketAIProvider(t, "nein", "immer noch nein", ticketAIValid)
	job.provider.url = server.URL
	if _, err := job.complete(context.Background()); err == nil || !strings.Contains(err.Error(), "zweiten Versuch") || len(bodies()) != 2 {
		t.Fatalf("second invalid answer: %v (%d calls)", err, len(bodies()))
	}
	server, bodies = fakeTicketAIProvider(t, "500")
	job.provider.url = server.URL
	if _, err := job.complete(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 500") || len(bodies()) != 1 {
		t.Fatalf("provider error: %v", err)
	}
	job.provider.token = "wrong"
	if _, err := job.complete(context.Background()); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("key leaked or accepted: %v", err)
	}
}

func TestTicketAIRoutesRequireAuth(t *testing.T) {
	app := NewServiceDesk(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	for _, route := range [][2]string{{"GET", "/service_desk/tickets/1/ai/"}, {"POST", "/service_desk/tickets/1/ai/analyze/"}, {"POST", "/service_desk/tickets/1/ai/2/feedback/"}, {"PUT", "/service_desk/ai/settings/"}} {
		res, err := app.Test(httptest.NewRequest(route[0], route[1], nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%v: %d", route, res.StatusCode)
		}
	}
	if timeoutForRequest("POST", "/service_desk/tickets/1/ai/analyze/") > 30*time.Second {
		t.Fatal("analysis start must stay a short request")
	}
}

// testServiceTicketAIPostgres runs inside TestServiceDeskPostgres (sites 1 visible / 2 hidden for
// the "Service desk" role) after 105 and 107 were applied twice.
func testServiceTicketAIPostgres(t *testing.T, db *gorm.DB) {
	exec := func(sql string, args ...any) {
		t.Helper()
		if e := db.Exec(sql, args...).Error; e != nil {
			t.Fatal(e)
		}
	}
	// The test schema has no core settings row; Django columns have no defaults.
	exec(`DO $$ DECLARE c text; BEGIN FOR c IN SELECT column_name FROM information_schema.columns WHERE table_name='core_coresettings' AND table_schema=current_schema() AND is_nullable='NO' AND column_name<>'id' LOOP EXECUTE format('ALTER TABLE core_coresettings ALTER COLUMN %I DROP NOT NULL', c); END LOOP; END $$`)
	exec(`DELETE FROM core_coresettings`)
	exec(`INSERT INTO core_coresettings(id,ai_provider,hetzner_token,hetzner_model) VALUES(1,'hetzner','hz-key','hz-model')`)
	previousURL, previousRun := aiProviderURLs["hetzner"], ticketAIRun
	ticketAIRun = func(job func()) { job() }
	defer func() { aiProviderURLs["hetzner"], ticketAIRun = previousURL, previousRun }()

	var restricted int64
	db.Table("accounts_role").Select("id").Where("name=?", "Service desk").Scan(&restricted)
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		p := &accounts.Principal{User: accounts.User{ID: 4242, Username: "ai-tester"}, Role: &accounts.Role{ID: restricted, CanListSites: true, CanManageSites: true}}
		switch c.Get("X-Role") {
		case "reader":
			p.Role = &accounts.Role{ID: restricted, CanListSites: true}
		case "blocked":
			p.User.BlockDashboardLogin = true
		case "admin":
			p.User.IsSuperuser = true
		}
		c.Locals("principal", p)
		return c.Next()
	})
	app.Get("/t/:pk/ai/", ticketReadPermission, s.ticketAIStatus)
	app.Post("/t/:pk/ai/analyze/", ticketWritePermission, s.ticketAIAnalyze)
	app.Post("/t/:pk/ai/:analysis/feedback/", ticketWritePermission, s.ticketAIFeedback)
	app.Put("/ai/settings/", serviceDeskAdminPermission, s.ticketAISettings)
	call := func(method, path, body, role string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Role", role)
		res, e := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): %d want %d %s", method, path, role, res.StatusCode, want, data)
		}
		return data
	}
	insert := func(kind string, site int64, title, body, status string) int64 {
		t.Helper()
		var id int64
		if e := db.Raw(`INSERT INTO go_service_record(kind,site_id,title,body,status,priority,author,category) VALUES(?,?,?,?,?,'normal','tester','E-Mail') RETURNING id`, kind, site, title, body, status).Scan(&id).Error; e != nil {
			t.Fatal(e)
		}
		return id
	}
	visible := insert("articles", 1, "Outlook-Absturz durch PDF-Vorschau", "Wenn Outlook beim Öffnen von PDF-Anhängen abstürzt, das Add-in für die PDF-Vorschau deaktivieren. Admin-Passwort: Geheim123", "open")
	hidden := insert("articles", 2, "Outlook Absturz Kunde B intern", "Outlook stürzt bei PDF-Anhang ab: Spezialfix nur für Kunde B.", "open")
	insert("articles", 1, "Drucker im Labor", "Tonerkartusche wechseln.", "open")
	solved := insert("tickets", 1, "Outlook stürzt bei PDF ab", "Outlook Absturz beim PDF-Anhang", "closed")
	hiddenSolved := insert("tickets", 2, "Outlook stürzt bei PDF ab (Standort B)", "Outlook Absturz PDF-Anhang", "closed")
	ticket := insert("tickets", 1, "Outlook stürzt bei PDF-Anhang ab", "Seit dem Update stürzt Outlook ab. Kennwort: Sommer2024! Rückruf an m.weber@praxis-weber.de oder 0221 1234567.", "open")
	foreign := insert("tickets", 2, "Outlook stürzt bei PDF-Anhang ab", "Standort B", "open")
	exec(`INSERT INTO go_service_comment(record_id,body,author,public,source) VALUES(?,?,?,true,'portal')`, ticket, "Der Fehler kommt sofort nach dem Doppelklick. Token: abc123def456ghi789", "m.weber@praxis-weber.de")

	// Full-text retrieval honours the scope and ranks title matches first.
	terms := ticketAITerms("Outlook stürzt bei PDF-Anhang ab")
	scoped := db.Table("go_service_record").Where("kind='articles' AND site_id=1")
	found, err := ticketAIFindArticles(scoped, terms, 5)
	if err != nil || len(found) == 0 || found[0].ID != visible || found[0].Rank <= found[len(found)-1].Rank && len(found) > 1 || strings.Contains(found[0].Excerpt, "Geheim123") || !strings.Contains(found[0].Excerpt, "Passwort: [entfernt]") {
		t.Fatalf("article search: %+v %v", found, err)
	}
	if found, err = ticketAIFindArticles(scoped, []string{"tonerkartusche"}, 5); err != nil || len(found) != 1 {
		t.Fatalf("substring fallback / single word: %+v %v", found, err)
	}
	if found, err = ticketAIFindArticles(scoped, []string{"nerkart"}, 5); err != nil || len(found) != 1 || found[0].Title != "Drucker im Labor" {
		t.Fatalf("substring fallback: %+v %v", found, err)
	}

	// Retrieval is limited to the ticket's client (product decision): articles released to its
	// client, sites or devices, or bound to one of its devices, plus untargeted articles. Articles
	// targeted only at other clients are dropped even when the technician may read them.
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(9201,'Kunde C',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(9203,'Kunde C Zentrale',9201,false,'{}')`)
	exec(`INSERT INTO agents_agent(id,agent_id,hostname,site_id,version,plat,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
		VALUES(9101,'ai-own','Own',1,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'',''),(9102,'ai-foreign','Foreign',9203,'1','windows','workstation',false,false,false,30,30,60,false,false,false,false,'','')`)
	target := func(id int64, column, value string) {
		exec(`UPDATE go_service_record SET `+column+`=?::jsonb WHERE id=?`, value, id)
	}
	ownClient := insert("articles", 1, "Outlook PDF Absturz Freigabe Kunde", "Outlook stürzt bei PDF ab, Freigabe für den eigenen Kunden.", "open")
	target(ownClient, "portal_client_ids", "[1]")
	ownSite := insert("articles", 1, "Outlook PDF Absturz Standort", "Outlook stürzt bei PDF ab, Standort.", "open")
	target(ownSite, "portal_site_ids", "[2]")
	ownDevice := insert("articles", 1, "Outlook PDF Absturz Gerät", "Outlook stürzt bei PDF ab, Gerät.", "open")
	target(ownDevice, "portal_agent_ids", "[9101]")
	mixed := insert("articles", 1, "Outlook PDF Absturz beide Kunden", "Outlook stürzt bei PDF ab, beide Kunden.", "open")
	target(mixed, "portal_client_ids", "[9201]")
	target(mixed, "portal_site_ids", "[1]")
	foreignClient := insert("articles", 1, "Outlook PDF Absturz Fremdkunde", "Outlook stürzt bei PDF ab: Sonderweg Fremdkunde.", "open")
	target(foreignClient, "portal_client_ids", "[9201]")
	foreignSite := insert("articles", 1, "Outlook PDF Absturz Fremdstandort", "Outlook stürzt bei PDF ab: Sonderweg Fremdstandort.", "open")
	target(foreignSite, "portal_site_ids", "[9203]")
	foreignDevice := insert("articles", 1, "Outlook PDF Absturz Fremdgerät", "Outlook stürzt bei PDF ab: Sonderweg Fremdgerät.", "open")
	target(foreignDevice, "portal_agent_ids", "[9102]")
	foreignBound := insert("articles", 1, "Outlook PDF Absturz Fremdbindung", "Outlook stürzt bei PDF ab: Sonderweg Fremdbindung.", "open")
	exec(`UPDATE go_service_record SET agent_id=9102 WHERE id=?`, foreignBound)
	ids := func(rows []ticketAIArticle) []int64 {
		out := []int64{}
		for _, a := range rows {
			out = append(out, a.ID)
		}
		slices.Sort(out)
		return out
	}
	found, err = ticketAIFindArticles(ticketAIClientArticles(scoped, 1), ticketAITerms("Outlook PDF Absturz"), 20)
	want := []int64{visible, ownClient, ownSite, ownDevice, mixed}
	slices.Sort(want)
	if err != nil || fmt.Sprint(ids(found)) != fmt.Sprint(want) {
		t.Fatalf("client-relevant articles: got %v want %v (%v)", ids(found), want, err)
	}
	if found, err = ticketAIFindArticles(ticketAIClientArticles(scoped, 9203), ticketAITerms("Outlook PDF Absturz"), 20); err != nil || slices.Contains(ids(found), ownClient) || !slices.Contains(ids(found), foreignClient) || !slices.Contains(ids(found), foreignSite) || !slices.Contains(ids(found), foreignDevice) || !slices.Contains(ids(found), foreignBound) || !slices.Contains(ids(found), visible) {
		t.Fatalf("articles for the other client: %v %v", ids(found), err)
	}

	path := fmt.Sprintf("/t/%d/ai/", ticket)
	var status struct {
		Analysis *ticketAIRow `json:"analysis"`
		Stale    bool         `json:"stale"`
		Articles []ticketAIArticle
		Similar  []ticketAISimilar
		Provider struct {
			Label      string
			Model      string
			Configured bool
		}
		CanAnalyze bool `json:"can_analyze"`
	}
	read := func(role string) {
		t.Helper()
		status.Analysis, status.Articles, status.Similar = nil, nil, nil
		if e := json.Unmarshal(call("GET", path, "", role, 200), &status); e != nil {
			t.Fatal(e)
		}
	}
	read("")
	if status.Analysis != nil || status.Provider.Label != "Hetzner AI" || status.Provider.Model != "hz-model" || !status.Provider.Configured || !status.CanAnalyze {
		t.Fatalf("initial status: %+v", status)
	}
	if len(status.Similar) == 0 || status.Similar[0].ID != solved || slices.ContainsFunc(status.Similar, func(r ticketAISimilar) bool { return r.ID == hiddenSolved }) {
		t.Fatalf("similar tickets must stay in scope (hidden %d): %+v", hiddenSolved, status.Similar)
	}

	// Permissions: read-only, blocked accounts, foreign sites.
	call("POST", path+"analyze/", "", "reader", 403)
	call("POST", path+"analyze/", "", "blocked", 403)
	call("POST", fmt.Sprintf("/t/%d/ai/analyze/", foreign), "", "", 404)
	call("GET", fmt.Sprintf("/t/%d/ai/", foreign), "", "", 404)

	// First answer invalid, second valid: the hidden article id the model invents is dropped.
	valid := strings.NewReplacer("[11,\"#12\",999,11]", fmt.Sprintf("[%d,%d]", visible, hidden), "[#11]", fmt.Sprintf("[#%d]", visible)).Replace(ticketAIValid)
	server, bodies := fakeTicketAIProvider(t, "kein json", valid)
	aiProviderURLs["hetzner"] = server.URL
	var started struct{ Analysis ticketAIRow }
	json.Unmarshal(call("POST", path+"analyze/", "", "", 202), &started)
	if started.Analysis.State != "pending" || started.Analysis.Provider != "hetzner" || started.Analysis.Model != "hz-model" || started.Analysis.CreatedBy != "ai-tester" {
		t.Fatalf("job row: %+v", started.Analysis)
	}
	sent := bodies()
	if len(sent) != 2 {
		t.Fatalf("provider calls: %d", len(sent))
	}
	for _, leak := range []string{"Sommer2024", "m.weber", "1234567", "abc123def456ghi789", "Geheim123", "Kunde B", "praxis-weber", "Sonderweg"} {
		if strings.Contains(sent[0], leak) {
			t.Fatalf("%q sent to provider: %s", leak, sent[0])
		}
	}
	if !strings.Contains(sent[0], fmt.Sprintf("[Artikel %d]", visible)) || !strings.Contains(sent[0], "Doppelklick") || !strings.Contains(sent[0], "Bekannte Kategorien: E-Mail") {
		t.Fatalf("context missing: %s", sent[0])
	}
	read("reader")
	if status.Analysis == nil || status.Analysis.State != "done" || status.Stale || len(status.Articles) != 1 || status.Articles[0].ID != visible {
		t.Fatalf("finished analysis: %+v", status)
	}
	var result ticketAIResult
	if e := json.Unmarshal(status.Analysis.Result, &result); e != nil || result.Priority != "high" || fmt.Sprint(result.Citations) != fmt.Sprint([]int64{visible}) {
		t.Fatalf("stored result: %s %v", status.Analysis.Result, e)
	}
	var audits int64
	db.Table("logs_auditlog").Where("message=? AND after_value::text NOT LIKE '%Sommer%'", "Ticket AI analysis requested").Count(&audits)
	if audits != 1 {
		t.Fatalf("audit entries: %d", audits)
	}

	// Feedback.
	analysisPath := fmt.Sprintf("%s%d/feedback/", path, started.Analysis.ID)
	call("POST", analysisPath, `{"value":5}`, "", 400)
	call("POST", analysisPath, `{"value":-1}`, "reader", 403)
	call("POST", analysisPath, `{"value":-1}`, "", 200)
	call("POST", fmt.Sprintf("/t/%d/ai/%d/feedback/", foreign, started.Analysis.ID), `{"value":1}`, "", 404)
	var feedback struct {
		Feedback   *int16
		FeedbackBy string
	}
	db.Table(ticketAITable).Select("feedback,feedback_by").Where("id=?", started.Analysis.ID).Scan(&feedback)
	if feedback.Feedback == nil || *feedback.Feedback != -1 || feedback.FeedbackBy != "ai-tester" {
		t.Fatalf("feedback: %+v", feedback)
	}

	// A new comment or ticket change marks the analysis as outdated.
	exec(`INSERT INTO go_service_comment(record_id,body,author,public) VALUES(?,'Neuer Stand','tech',false)`, ticket)
	read("")
	if !status.Stale {
		t.Fatal("analysis not marked outdated")
	}

	// Twice invalid output: a clear failure, the row is stored as failed.
	server, _ = fakeTicketAIProvider(t, "nein")
	aiProviderURLs["hetzner"] = server.URL
	call("POST", path+"analyze/", "", "", 202)
	read("")
	if status.Analysis.State != "failed" || !strings.Contains(status.Analysis.Error, "zweiten Versuch") || len(status.Articles) != 0 {
		t.Fatalf("failed analysis: %+v", status.Analysis)
	}

	// One pending job per ticket; a dead one is released after three minutes.
	exec(`INSERT INTO go_service_ticket_ai(record_id,provider,created_by,ticket_version) VALUES(?,'hetzner','x',1)`, ticket)
	call("POST", path+"analyze/", "", "", 409)
	exec(`UPDATE go_service_ticket_ai SET created_at=now()-interval '5 minutes' WHERE record_id=? AND state='pending'`, ticket)
	read("")
	if status.Analysis.State != "failed" {
		t.Fatal("dead job still pending")
	}
	server, _ = fakeTicketAIProvider(t, valid)
	aiProviderURLs["hetzner"] = server.URL
	call("POST", path+"analyze/", "", "", 202)

	// Rate limit per user from the job table (no Redis in the service-desk binary).
	exec(`INSERT INTO go_service_ticket_ai(record_id,provider,created_by,user_id,ticket_version,state) SELECT ?,'hetzner','ai-tester',4242,1,'done' FROM generate_series(1,6)`, ticket)
	call("POST", path+"analyze/", "", "", 429)
	exec(`DELETE FROM go_service_ticket_ai WHERE user_id=4242`)

	// Unconfigured provider.
	exec(`UPDATE core_coresettings SET hetzner_model=''`)
	call("POST", path+"analyze/", "", "", 503)
	exec(`UPDATE core_coresettings SET hetzner_model='hz-model'`)

	// Settings and automatic analysis of new tickets (default off).
	call("PUT", "/ai/settings/", `{"auto_analyze":true}`, "", 403)
	call("PUT", "/ai/settings/", `{}`, "admin", 400)
	if e := s.ticketAIAutoOnce(context.Background()); e != nil {
		t.Fatal(e)
	}
	var auto int64
	db.Table(ticketAITable).Where("created_by='automatisch'").Count(&auto)
	if auto != 0 {
		t.Fatal("automatic analysis ran while switched off")
	}
	call("PUT", "/ai/settings/", `{"auto_analyze":true}`, "admin", 200)
	exec(`UPDATE go_service_record SET created_at=now()-interval '1 hour' WHERE kind='tickets'`)
	fresh := insert("tickets", 2, "VPN trennt sich ständig", "VPN bricht alle 10 Minuten ab.", "open")
	// Automatic mode follows the same client rule: general knowledge from any site, nothing
	// released only to another client.
	vpnGeneral := insert("articles", 9203, "VPN trennt sich", "VPN-Client neu installieren, Allgemeinwissen.", "open")
	vpnForeign := insert("articles", 1, "VPN trennt sich Fremdkunde", "VPN Sonderweg nur für Kunde C.", "open")
	target(vpnForeign, "portal_client_ids", "[9201]")
	server, bodies = fakeTicketAIProvider(t, valid)
	aiProviderURLs["hetzner"] = server.URL
	if e := s.ticketAIAutoOnce(context.Background()); e != nil {
		t.Fatal(e)
	}
	if sent := bodies(); len(sent) != 1 || !strings.Contains(sent[0], fmt.Sprintf("[Artikel %d]", vpnGeneral)) || strings.Contains(sent[0], "Sonderweg") || strings.Contains(sent[0], fmt.Sprintf("[Artikel %d]", vpnForeign)) {
		t.Fatalf("automatic retrieval must stay client-relevant: %v", sent)
	}
	var autoRow ticketAIRow
	if e := db.Table(ticketAITable).Where("record_id=? AND created_by='automatisch'", fresh).Take(&autoRow).Error; e != nil || autoRow.State != "done" || autoRow.UserID != nil {
		t.Fatalf("automatic analysis: %+v %v", autoRow, e)
	}
	if e := s.ticketAIAutoOnce(context.Background()); e != nil {
		t.Fatal(e)
	}
	db.Table(ticketAITable).Where("record_id=?", fresh).Count(&auto)
	if auto != 1 {
		t.Fatalf("ticket analysed %d times", auto)
	}
	call("PUT", "/ai/settings/", `{"auto_analyze":false}`, "admin", 200)
}
