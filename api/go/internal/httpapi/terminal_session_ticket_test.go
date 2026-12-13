package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/database"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func storeTerminalTicket(t *testing.T, s *Server, agent string, now time.Time) remoteSessionTicket {
	t.Helper()
	ticket, ok := s.storeRemoteSessionTicket(remoteSessionTicket{ID: uuid.NewString(), AgentID: agent, Hostname: "host", UserID: 7, Username: "alice",
		TokenDigest: "digest", Kind: remoteSessionKindTerminal, ExpiresAt: now.Add(remoteTicketTTL)}, now)
	if !ok {
		t.Fatal("ticket not stored")
	}
	return ticket
}

func TestTerminalTicketExpiredReusedAndKindBound(t *testing.T) {
	s := &Server{}
	now := time.Now()
	ticket := storeTerminalTicket(t, s, "agent-a", now)
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindDesktop, now); ok {
		t.Fatal("terminal ticket accepted as desktop ticket")
	}
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindTerminal, now); ok {
		t.Fatal("failed claim did not consume ticket")
	}
	ticket = storeTerminalTicket(t, s, "agent-a", now)
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindTerminal, now.Add(remoteTicketTTL+time.Second)); ok {
		t.Fatal("expired ticket accepted")
	}
	ticket = storeTerminalTicket(t, s, "agent-a", now)
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-b", remoteSessionKindTerminal, now); ok {
		t.Fatal("ticket accepted for another agent")
	}
	ticket = storeTerminalTicket(t, s, "agent-a", now)
	if got, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindTerminal, now); !ok || got.UserID != 7 || got.TokenDigest != "digest" {
		t.Fatal("valid ticket rejected or lost its user binding")
	}
	if _, ok := s.claimRemoteSessionTicketKind(ticket.ID, "agent-a", remoteSessionKindTerminal, now); ok {
		t.Fatal("ticket reused")
	}
	desktop, _ := s.newRemoteSessionTicket("agent-a", "host", 7, "alice", "digest", now)
	if _, err := s.terminalTicketPrincipal(context.Background(), desktop, now); err == nil {
		t.Fatal("desktop ticket accepted for the terminal")
	}
}

func TestTerminalWSRejectsMissingOrForeignTicket(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{Origins: []string{wsTestOrigin}})
	// Fremde Herkunft: 403, ohne das Ticket zu verbrauchen; unbekanntes Ticket: 401 wie ohne Token.
	for origin, want := range map[string]int{"": 403, "https://evil.example": 403, wsTestOrigin: 401} {
		req := httptestRequest("/ws/agent/" + wsTestAgent + "/terminal/" + uuid.NewString() + "/")
		req.Header.Set("Origin", origin)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("origin %q: %d", origin, res.StatusCode)
		}
	}
}

func TestTerminalSessionAuditsStartAndEndWithoutInput(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	type event struct {
		name     string
		metadata map[string]any
	}
	events := make(chan event, 4)
	url, done := serveWS(t, func(w *wsConn) {
		s.terminalSession(w, terminalSession{agentID: wsTestAgent, sessionID: uuid.NewString(), plat: "linux", defaultShell: "bash",
			record: func(_ context.Context, name string, metadata map[string]any) error {
				events <- event{name, metadata}
				return nil
			}})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start"})
	if got := agent.next(); got["func"] != "terminal_start" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"action": "input", "data": "geheim-passwort\r"})
	if got := agent.next(); got["func"] != "terminal_input" {
		t.Fatal(got)
	}
	ws.Close()
	waitDone(t, done)
	start, end := <-events, <-events
	if start.name != "start" || start.metadata["shell"] != "bash" {
		t.Fatal(start)
	}
	if end.name != "end" || end.metadata["duration_seconds"].(int64) < 0 {
		t.Fatal(end)
	}
	for _, e := range []event{start, end} {
		raw, _ := json.Marshal(e.metadata)
		if strings.Contains(string(raw), "geheim") {
			t.Fatal("terminal input reached the audit", string(raw))
		}
	}
}

// Prüft gegen PostgreSQL (temporäre Tabellen in einer zurückgerollten Transaktion):
// fremdes Token, Einwilligungssperre für Terminal und Dateischreibwege, Audit-Eintrag.
func TestTerminalTicketPrincipalConsentAndAudit(t *testing.T) {
	dsn := os.Getenv("TERMINAL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TERMINAL_TEST_DATABASE_URL for PostgreSQL integration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal("test database unavailable")
	}
	pool, _ := db.DB()
	defer pool.Close()
	tx := db.WithContext(ctx).Begin()
	defer tx.Rollback()
	schema := `CREATE TEMP TABLE accounts_user (id integer PRIMARY KEY, username text, is_active boolean, is_superuser boolean, is_installer_user boolean, block_dashboard_login boolean, role_id integer);
 CREATE TEMP TABLE knox_authtoken (digest text PRIMARY KEY, token_key text, user_id integer, created timestamptz, expiry timestamptz, setup_only boolean);
 CREATE TEMP TABLE clients_site (id integer PRIMARY KEY, client_id integer);
 CREATE TEMP TABLE agents_agent (id integer PRIMARY KEY, agent_id text, hostname text, site_id integer);
 CREATE TEMP TABLE qdt_remote_consent (scope text, scope_id integer, mode text, on_timeout text, on_no_user text, timeout_seconds integer);
 CREATE TEMP TABLE logs_auditlog (id serial PRIMARY KEY,username text,agent text,agent_id text,entry_time timestamptz,action text,object_type text,before_value jsonb,after_value jsonb,message text,debug_info jsonb);
 INSERT INTO accounts_user VALUES (1,'alice',true,true,false,false,NULL),(2,'bob',true,true,false,false,NULL);
 INSERT INTO knox_authtoken VALUES ('alice-digest','a',1,now(),NULL,false),('bob-digest','b',2,now(),NULL,false);
 INSERT INTO clients_site VALUES (10,20);
 INSERT INTO agents_agent VALUES (5,'agent-a-0123456789abcdefgh','host-a',10);`
	if err := tx.Exec(schema).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), NATS: &agentbus.Client{URL: "nats://127.0.0.1:1"}}
	now := time.Now()
	ticket := remoteSessionTicket{AgentID: "agent-a-0123456789abcdefgh", UserID: 1, TokenDigest: "bob-digest", Kind: remoteSessionKindTerminal}
	if _, err := s.terminalTicketPrincipal(ctx, ticket, now); err == nil {
		t.Fatal("ticket accepted with another user's token")
	}
	ticket.TokenDigest = "alice-digest"
	if p, err := s.terminalTicketPrincipal(ctx, ticket, now); err != nil || p.User.Username != "alice" {
		t.Fatal("valid ticket rejected", err)
	}

	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	asAlice := func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, Username: "alice", IsSuperuser: true}, Token: &accounts.Token{Digest: "alice-digest", UserID: 1}})
		return c.Next()
	}
	app.Post("/agents/:agent_id/terminal/session/", asAlice, s.startTerminalSession)
	app.Post("/agents/:agent_id/files/mkdir/", asAlice, s.remoteAccessConsent, func(c fiber.Ctx) error { return c.SendStatus(204) })
	status := func(path string) int {
		res, err := app.Test(httptest.NewRequest("POST", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := status("/agents/agent-a-0123456789abcdefgh/terminal/session/"); got != 200 {
		t.Fatalf("terminal ticket without consent: %d", got)
	}
	if got := status("/agents/agent-a-0123456789abcdefgh/files/mkdir/"); got != 204 {
		t.Fatalf("file write without consent: %d", got)
	}
	if err := tx.Exec(`INSERT INTO qdt_remote_consent VALUES ('client',20,'ask',NULL,NULL,NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	if got := status("/agents/agent-a-0123456789abcdefgh/terminal/session/"); got != 409 {
		t.Fatalf("terminal ticket despite required consent: %d", got)
	}
	if got := status("/agents/agent-a-0123456789abcdefgh/files/mkdir/"); got != 409 {
		t.Fatalf("file write despite required consent: %d", got)
	}
	// Dieselbe Prüfung läuft alle 5 s und vor jedem Frame der offenen Sitzung.
	if _, err := s.terminalTicketPrincipal(ctx, ticket, now); err == nil {
		t.Fatal("open terminal session survives required consent")
	}

	record := s.terminalAuditor("alice", "host-a", "agent-a-0123456789abcdefgh", "sid", "192.0.2.1")
	if err := record(ctx, "end", map[string]any{"duration_seconds": int64(3), "shells": []string{"bash"}}); err != nil {
		t.Fatal(err)
	}
	var row struct{ Action, Message string }
	if err := tx.Raw(`SELECT action, message FROM logs_auditlog WHERE username='alice' AND agent_id='agent-a-0123456789abcdefgh' AND debug_info->>'ip'='192.0.2.1' AND (after_value->>'duration_seconds')::int=3`).Scan(&row).Error; err != nil || row.Action != "terminal_session" {
		t.Fatal("audit entry missing", err, row)
	}
}

// Wird während einer offenen Sitzung eine Einwilligung verlangt, scheitert der
// Validator: der nächste Frame beendet die Sitzung, ein neuer Start erreicht den Agent nicht.
func TestTerminalSessionClosesWhenConsentTurnsOn(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	var consentRequired atomic.Bool
	url, done := serveWS(t, func(w *wsConn) {
		s.terminalSession(w, terminalSession{agentID: wsTestAgent, sessionID: uuid.NewString(), plat: "linux", defaultShell: "bash",
			validate: func(context.Context) error {
				if consentRequired.Load() {
					return fiber.NewError(409, remoteConsentBlocked)
				}
				return nil
			}})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start"})
	if got := agent.next(); got["func"] != "terminal_start" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"action": "kill"})
	if got := agent.next(); got["func"] != "terminal_kill" {
		t.Fatal(got)
	}
	consentRequired.Store(true)
	sendJSON(t, ws, map[string]any{"action": "start"})
	waitDone(t, done)
	agent.none()
}

func TestTerminalStartAuditFailureKillsShell(t *testing.T) {
	broker := fakeBroker(t)
	agent := newFakeAgent(t, broker)
	s := testServer(broker)
	url, done := serveWS(t, func(w *wsConn) {
		s.terminalSession(w, terminalSession{agentID: wsTestAgent, sessionID: uuid.NewString(), plat: "linux", defaultShell: "bash",
			record: func(context.Context, string, map[string]any) error { return io.ErrUnexpectedEOF }})
	})
	ws := dialWS(t, url)
	sendJSON(t, ws, map[string]any{"action": "start"})
	if got := agent.next(); got["func"] != "terminal_start" {
		t.Fatal(got)
	}
	if got := agent.next(); got["func"] != "terminal_kill" {
		t.Fatal("shell kept running without audit", got)
	}
	if got := recvJSON(t, ws); got["action"] != "terminal_error" || got["code"] != "terminal_audit_failed" {
		t.Fatal(got)
	}
	sendJSON(t, ws, map[string]any{"action": "input", "data": "ls\r"}) // not started: dropped
	agent.none()
	ws.Close()
	waitDone(t, done)
}

// Offene Terminal-Tickets sind je Benutzer (8) und je Agent (4) begrenzt; der globale
// Speicher lässt sich so nur über viele Konten füllen.
func TestTerminalTicketPendingLimits(t *testing.T) {
	s := &Server{}
	now := time.Now()
	store := func(user int64, agent string) bool {
		_, ok := s.storeRemoteSessionTicket(remoteSessionTicket{ID: uuid.NewString(), AgentID: agent, UserID: user, TokenDigest: "d",
			Kind: remoteSessionKindTerminal, ExpiresAt: now.Add(remoteTicketTTL)}, now)
		return ok
	}
	for i := 0; i < 4; i++ {
		if !store(1, "agent-a") {
			t.Fatal("ticket below agent limit rejected", i)
		}
	}
	if store(2, "agent-a") {
		t.Fatal("fifth ticket for one agent accepted")
	}
	for i := 0; i < 4; i++ {
		if !store(1, "agent-"+strconv.Itoa(i+10)) {
			t.Fatal("ticket below user limit rejected", i)
		}
	}
	if store(1, "agent-z") {
		t.Fatal("ninth ticket for one user accepted")
	}
	if !store(2, "agent-z") {
		t.Fatal("limit of one user blocked another")
	}
	if _, ok := s.newRemoteSessionTicket("agent-y", "host", 1, "alice", "d", now); !ok {
		t.Fatal("terminal tickets count against the desktop limit")
	}
}

// Ohne Ticket meldet sich das Terminal wie cmd/dashinfo über das Sitzungscookie an; die
// Herkunftsprüfung gilt auch dafür. Rechte und Einwilligung prüft agentTerminalWS danach.
func TestTerminalWSAcceptsDashboardCookiePostgres(t *testing.T) {
	db := accountSecurityDB(t)
	s := securityServer(db)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(s.dashboardCookieMiddleware)
	app.Get("/ws/agent/:agent_id/terminal/:session_id/", s.terminalWSAuthenticate([]string{wsTestOrigin}), func(c fiber.Ctx) error {
		return c.SendString(principal(c).User.Username)
	})
	token := securitySession(t, db, 2, false)
	call := func(origin string, cookie string) (int, string) {
		t.Helper()
		req := httptestRequest("/ws/agent/" + wsTestAgent + "/terminal/" + uuid.NewString() + "/")
		req.Header.Set("Origin", origin)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: dashboardCookie, Value: cookie})
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	if status, body := call(wsTestOrigin, token); status != 200 || body != "admin" {
		t.Fatalf("cookie without ticket: %d %s", status, body)
	}
	if status, _ := call("https://evil.example", token); status != 403 {
		t.Fatalf("cookie from a foreign origin: %d", status)
	}
	if status, _ := call(wsTestOrigin, ""); status != 401 {
		t.Fatalf("neither ticket nor cookie: %d", status)
	}
	if status, _ := call(wsTestOrigin, strings.Repeat("0", 64)); status != 401 {
		t.Fatalf("unknown cookie token: %d", status)
	}
}
